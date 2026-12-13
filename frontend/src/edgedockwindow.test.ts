import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";

const bridge = vi.hoisted(() => ({
  resize: vi.fn(),
  state: vi.fn(),
  setSide: vi.fn(),
  setYRatio: vi.fn(),
  setLockedPosition: vi.fn(),
  beginDrag: vi.fn(),
  dragTo: vi.fn(),
  endDrag: vi.fn(),
  listen: vi.fn(),
}));
vi.mock("@wailsio/runtime", () => ({ Events: { On: bridge.listen } }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  EdgeDockService: {
    Resize: bridge.resize,
    State: bridge.state,
    SetSide: bridge.setSide,
    SetYRatio: bridge.setYRatio,
    SetLockedPosition: bridge.setLockedPosition,
    BeginDrag: bridge.beginDrag,
    DragTo: bridge.dragTo,
    EndDrag: bridge.endDrag,
  },
}));

import EdgeDockWindow from "./EdgeDockWindow.vue";

let app: App | undefined;
afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  vi.clearAllMocks();
  vi.useRealTimers();
});

async function settle() {
  for (let i = 0; i < 8; i++) await Promise.resolve();
  await nextTick();
}

function fileDragEvent(type: string, types: string[] = ["Files"], relatedTarget: EventTarget | null = null) {
  const ev = new Event(type);
  Object.defineProperty(ev, "dataTransfer", { value: { types } });
  Object.defineProperty(ev, "relatedTarget", { value: relatedTarget });
  return ev;
}

describe("desktop island window", () => {
  it("waits for widening before showing details and applies the latest size after a rapid leave", async () => {
    vi.useFakeTimers();
    const { promise: expanding, resolve: finishExpand } = (Promise as PromiseConstructor & {
      withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void };
    }).withResolvers<void>();
    bridge.state.mockResolvedValue({ enabled: true, collapsed: false, locked: false, account: "" });
    bridge.listen.mockReturnValue(() => {});
    bridge.resize.mockImplementation((width: number) => width === 276 ? expanding : Promise.resolve());
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(EdgeDockWindow);
    app.mount(host);
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[56, 348]]);

    const stack = host.querySelector<HTMLElement>(".notch-stack")!;
    const ring = host.querySelector<HTMLElement>(".ring-item")!;
    stack.dispatchEvent(new MouseEvent("mouseenter"));
    ring.dispatchEvent(new MouseEvent("mouseenter"));
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[56, 348], [276, 348]]);
    expect(host.querySelector('[role="tooltip"]')).toBeNull();

    ring.dispatchEvent(new MouseEvent("mouseleave"));
    stack.dispatchEvent(new MouseEvent("mouseleave"));
    await nextTick();
    await vi.advanceTimersByTimeAsync(300);
    expect(bridge.resize.mock.calls).toEqual([[56, 348], [276, 348]]);
    finishExpand();
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[56, 348], [276, 348], [56, 348]]);
    expect(host.querySelector('[role="tooltip"]')).toBeNull();
  });

  it("resizes directly between handle and expanded bounds when peeking or dragging", async () => {
    vi.useFakeTimers();
    bridge.state.mockResolvedValue({ enabled: true, collapsed: true, locked: false, account: "acc-1" });
    bridge.listen.mockReturnValue(() => {});
    bridge.resize.mockResolvedValue(undefined);
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(EdgeDockWindow);
    app.mount(host);
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[18, 76]]);

    host.querySelector<HTMLElement>(".edge-handle")!.dispatchEvent(new MouseEvent("mouseenter"));
    await vi.advanceTimersByTimeAsync(130);
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[18, 76], [276, 348]]);
    expect(host.querySelector(".notch-stack")).not.toBeNull();

    const ring = host.querySelector<HTMLElement>(".ring-item")!;
    ring.dispatchEvent(new MouseEvent("mouseenter"));
    await nextTick();
    expect(host.querySelector('[role="tooltip"]')).not.toBeNull();

    ring.dispatchEvent(new MouseEvent("mouseleave"));
    host.querySelector<HTMLElement>(".notch-stack")!.dispatchEvent(new MouseEvent("mouseleave"));
    await nextTick();
    await vi.advanceTimersByTimeAsync(300);
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[18, 76], [276, 348], [18, 76]]);
    expect(host.querySelector(".edge-handle")).not.toBeNull();

    window.dispatchEvent(fileDragEvent("dragenter"));
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[18, 76], [276, 348], [18, 76], [276, 348]]);
    // Nested child dragleave does not collapse; window-exit dragleave (relatedTarget: null) collapses cleanly.
    window.dispatchEvent(fileDragEvent("dragenter"));
    window.dispatchEvent(fileDragEvent("dragleave", ["Files"], document.body));
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[18, 76], [276, 348], [18, 76], [276, 348]]);
    window.dispatchEvent(fileDragEvent("dragleave", ["Files"], null));
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[18, 76], [276, 348], [18, 76], [276, 348], [18, 76]]);
  });

  it("serializes and coalesces drag RPCs and mirrors side changes", async () => {
    const baseState = {
      enabled: true,
      collapsed: false,
      locked: false,
      side: "right",
      yRatio: 0.5,
      lockedPosition: false,
      account: "acc-1",
    };
    const { promise: beginPending, resolve: finishBegin } = (Promise as PromiseConstructor & {
      withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void };
    }).withResolvers<void>();
    bridge.state.mockResolvedValue(baseState);
    bridge.listen.mockReturnValue(() => {});
    bridge.resize.mockResolvedValue(undefined);
    bridge.beginDrag.mockReturnValue(beginPending);
    bridge.dragTo.mockResolvedValue({ side: "left", yRatio: 0.3 });
    bridge.endDrag.mockResolvedValue({ ...baseState, side: "left", yRatio: 0.25 });

    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(EdgeDockWindow);
    app.mount(host);
    await settle();

    const capsule = host.querySelector<HTMLElement>(".notch-capsule")!;
    const down = new MouseEvent("pointerdown", { bubbles: true, cancelable: true, button: 0, screenX: 1200, screenY: 400 });
    capsule.dispatchEvent(down);
    window.dispatchEvent(new MouseEvent("pointermove", { bubbles: true, screenX: 900, screenY: 360 }));
    window.dispatchEvent(new MouseEvent("pointermove", { bubbles: true, screenX: 600, screenY: 320 }));
    await settle();

    // BeginDrag has started; DragTo waits for BeginDrag and coalesces to the latest coordinates.
    expect(bridge.beginDrag).toHaveBeenCalledTimes(1);
    expect(bridge.dragTo).not.toHaveBeenCalled();

    finishBegin();
    await settle();
    expect(bridge.dragTo).toHaveBeenCalledTimes(1);
    expect(bridge.dragTo).toHaveBeenCalledWith(-600, -80);
    expect(host.querySelector<HTMLElement>(".edge-notch-host")!.classList.contains("side-left")).toBe(true);

    window.dispatchEvent(new MouseEvent("pointerup", { bubbles: true, screenX: 600, screenY: 320 }));
    await settle();
    expect(bridge.endDrag).toHaveBeenCalledWith(-600, -80);
  });

  it("ignores non-file or locked drags and sequences consecutive dock drags", async () => {
    const baseState = {
      enabled: true,
      collapsed: false,
      locked: true,
      side: "right",
      yRatio: 0.5,
      lockedPosition: false,
      account: "acc-1",
    };
    const { promise: endPending, resolve: finishEnd } = (Promise as PromiseConstructor & {
      withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void };
    }).withResolvers<typeof baseState>();
    let listener: ((event: { data: typeof baseState }) => void) | undefined;
    bridge.state.mockResolvedValue(baseState);
    bridge.listen.mockImplementation((_ev: string, cb: (event: { data: typeof baseState }) => void) => {
      listener = cb;
      return () => {};
    });
    bridge.resize.mockResolvedValue(undefined);
    bridge.beginDrag.mockResolvedValue(undefined);
    bridge.dragTo.mockResolvedValue({ side: "right", yRatio: 0.5 });
    bridge.endDrag.mockReturnValueOnce(endPending).mockResolvedValueOnce({ ...baseState, locked: false });

    const host = document.createElement("div");
    document.body.append(host);
    app = createApp(EdgeDockWindow);
    app.mount(host);
    await settle();

    // Locked or non-file dragenter never expands bounds.
    window.dispatchEvent(fileDragEvent("dragenter", ["Files"]));
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[56, 348]]);

    listener?.({ data: { ...baseState, locked: false } });
    await settle();
    window.dispatchEvent(fileDragEvent("dragenter", ["text/plain"]));
    await settle();
    expect(bridge.resize.mock.calls).toEqual([[56, 348]]);

    // Consecutive drag waits for previous EndDrag to resolve before BeginDrag.
    const capsule = host.querySelector<HTMLElement>(".notch-capsule")!;
    capsule.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true, button: 0, screenX: 1200, screenY: 400 }));
    window.dispatchEvent(new MouseEvent("pointermove", { bubbles: true, screenX: 1200, screenY: 430 }));
    window.dispatchEvent(new MouseEvent("pointerup", { bubbles: true, screenX: 1200, screenY: 430 }));
    await settle();
    expect(bridge.beginDrag).toHaveBeenCalledTimes(1);

    capsule.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true, button: 0, screenX: 1200, screenY: 430 }));
    window.dispatchEvent(new MouseEvent("pointermove", { bubbles: true, screenX: 1200, screenY: 460 }));
    await settle();
    expect(bridge.beginDrag).toHaveBeenCalledTimes(1);

    finishEnd({ ...baseState, locked: false });
    await settle();
    expect(bridge.beginDrag).toHaveBeenCalledTimes(2);
    window.dispatchEvent(new MouseEvent("pointerup", { bubbles: true, screenX: 1200, screenY: 460 }));
    await settle();
  });
});
