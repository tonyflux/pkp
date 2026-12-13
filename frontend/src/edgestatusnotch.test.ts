import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, reactive, type App } from "vue";
import EdgeStatusNotch from "./components/EdgeStatusNotch.vue";
import { computeContextRing, computeQuotaRing, computeTransferRing, type EdgeRingMetric } from "./edgedock";

const context = computeContextRing({
  playing: false, position: 0, duration: 0, playingName: "", syncPairs: [],
  indexProgress: null, aiUsed: 0, aiLimit: 0, pendingArrivals: 2,
});
let app: App | undefined;
afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  vi.useRealTimers();
});

function pointerEvent(type: string, init: MouseEventInit & { pointerId?: number } = {}) {
  if (typeof PointerEvent !== "undefined") {
    return new PointerEvent(type, { bubbles: true, cancelable: true, button: 0, pointerId: 1, ...init });
  }
  const ev = new MouseEvent(type, { bubbles: true, cancelable: true, button: 0, ...init });
  Object.defineProperty(ev, "pointerId", { value: init.pointerId ?? 1 });
  return ev;
}

describe("desktop edge island", () => {
  it("shows real values, opens ring actions, and keeps unknown progress empty", async () => {
    const trigger = vi.fn();
    const rings = [computeQuotaRing(null), computeTransferRing([], [], []), context];
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({ render: () => h(EdgeStatusNotch, { rings, collapsed: false, locked: false, onTrigger: trigger }) });
    app.mount(host);

    const buttons = Array.from(host.querySelectorAll<HTMLButtonElement>(".ring-item"));
    expect(buttons.map((button) => button.querySelector(".pct")?.textContent)).toEqual(["—", "0%", "2"]);
    for (const button of buttons) {
      expect(button.querySelector(".arc")).toBeNull();
    }
    buttons[1].click();
    expect(trigger).toHaveBeenCalledWith("transfers");
  });

  it("reflects transfer activity and failures without changing progress or actions", async () => {
    const trigger = vi.fn();
    const transfer = reactive<EdgeRingMetric>(computeTransferRing([], [], []));
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), transfer, context], collapsed: false, locked: false, onTrigger: trigger,
      }),
    });
    app.mount(host);
    const button = host.querySelector<HTMLButtonElement>('.ring-item[aria-label^="实时传输"]')!;
    expect(button.classList.contains("active")).toBe(false);
    Object.assign(transfer, { active: true, percent: 42, display: "42%" });
    await nextTick();
    expect(button.classList.contains("active")).toBe(true);
    expect(button.querySelector(".pct")?.textContent).toBe("42%");
    expect(button.querySelector(".arc")).not.toBeNull();
    Object.assign(transfer, { active: false, alert: true, display: "!", percent: 0 });
    await nextTick();
    expect(button.classList.contains("active")).toBe(false);
    expect(button.classList.contains("alert")).toBe(true);
    expect(button.querySelector(".arc")).toBeNull();
    button.click();
    expect(trigger).toHaveBeenCalledWith("transfers");
  });

  it("keeps the native bounds expanded while moving between rings and the menu", async () => {
    vi.useFakeTimers();
    const expand = vi.fn();
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), computeTransferRing([], [], []), context],
        collapsed: false, locked: false, expanded: true, onExpandBounds: expand,
      }),
    });
    app.mount(host);
    const stack = host.querySelector<HTMLElement>(".notch-stack")!;
    const buttons = Array.from(host.querySelectorAll<HTMLButtonElement>(".ring-item"));
    stack.dispatchEvent(new MouseEvent("mouseenter"));
    buttons[0].dispatchEvent(new MouseEvent("mouseenter"));
    await nextTick();
    expect(host.querySelector('[role="tooltip"]')?.textContent).toContain("云盘容量");
    expect(expand.mock.calls).toEqual([[true]]);

    buttons[0].dispatchEvent(new MouseEvent("mouseleave"));
    await nextTick();
    await vi.advanceTimersByTimeAsync(300);
    buttons[1].dispatchEvent(new MouseEvent("mouseenter"));
    await nextTick();
    expect(host.querySelectorAll('[role="tooltip"]')).toHaveLength(1);
    expect(host.querySelector('[role="tooltip"]')?.textContent).toContain("实时传输");
    expect(expand.mock.calls).toEqual([[true]]);

    window.dispatchEvent(new Event("blur"));
    buttons[1].dispatchEvent(new MouseEvent("mouseleave"));
    stack.dispatchEvent(new MouseEvent("mouseleave"));
    await nextTick();
    await vi.advanceTimersByTimeAsync(300);
    expect(expand.mock.calls).toEqual([[true], [false]]);
  });

  it("keeps the menu reachable and supports collapse, expand and redacted lock", async () => {
    vi.useFakeTimers();
    const collapsed = reactive({ value: false });
    const locked = reactive({ value: false });
    const expand = vi.fn();
    const open = vi.fn();
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), computeTransferRing([], [], []), context],
        collapsed: collapsed.value, locked: locked.value,
        expanded: true, onExpandBounds: expand, onOpen: open,
        onCollapse: (value: boolean) => { collapsed.value = value; },
      }),
    });
    app.mount(host);

    host.querySelector<HTMLButtonElement>('[aria-label="快捷操作与设置"]')!.click();
    await nextTick();
    expect(host.querySelector('[role="menu"]')).not.toBeNull();
    expect(expand).toHaveBeenCalledWith(true);
    Array.from(host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
      .find((button) => button.textContent?.includes("收起为贴边把手"))!.click();
    await nextTick();
    expect(host.querySelector('[aria-label="展开桌面浮窗"]')).not.toBeNull();

    host.querySelector<HTMLButtonElement>('[aria-label="展开桌面浮窗"]')!.click();
    locked.value = true;
    await nextTick();
    expect(host.textContent).not.toContain("2");
    host.querySelector<HTMLButtonElement>('[aria-label*="点击解锁 PKP"]')!.click();
    expect(open).toHaveBeenCalledWith("app");
  });

  it("hides tooltip and shrinks bounds when clicking a ring or losing window focus", async () => {
    vi.useFakeTimers();
    const expand = vi.fn();
    const trigger = vi.fn();
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), computeTransferRing([], [], []), context],
        collapsed: false,
        locked: false,
        expanded: true,
        onExpandBounds: expand,
        onTrigger: trigger,
      }),
    });
    app.mount(host);

    const stack = host.querySelector<HTMLElement>(".notch-stack")!;
    const aiRing = host.querySelectorAll<HTMLButtonElement>(".ring-item")[2];
    stack.dispatchEvent(new MouseEvent("mouseenter"));
    aiRing.dispatchEvent(new MouseEvent("mouseenter"));
    aiRing.focus();
    await nextTick();
    await vi.advanceTimersByTimeAsync(200);
    expect(host.querySelector('[role="tooltip"]')?.textContent).toContain("AI 助手");
    expect(expand.mock.calls).toEqual([[true]]);

    aiRing.click();
    await nextTick();
    await vi.advanceTimersByTimeAsync(200);
    expect(trigger).toHaveBeenCalledWith("assistant");
    expect(host.querySelector('[role="tooltip"]')).toBeNull();
    expect(document.activeElement).not.toBe(aiRing);
    expect(expand.mock.calls).toEqual([[true], [false]]);

    // Blur dismisses tooltip even when hostHovered is true.
    stack.dispatchEvent(new MouseEvent("mouseenter"));
    aiRing.dispatchEvent(new MouseEvent("mouseenter"));
    await nextTick();
    await vi.advanceTimersByTimeAsync(200);
    expect(host.querySelector('[role="tooltip"]')).not.toBeNull();
    window.dispatchEvent(new Event("blur"));
    await nextTick();
    await vi.advanceTimersByTimeAsync(200);
    expect(host.querySelector('[role="tooltip"]')).toBeNull();
    expect(expand.mock.calls).toEqual([[true], [false], [true], [false]]);
  });

  it("peeks on handle hover, offers pin in menu, and auto-collapses on leave", async () => {
    vi.useFakeTimers();
    const expand = vi.fn();
    const peek = vi.fn();
    const collapse = vi.fn();
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), computeTransferRing([], [], []), context],
        collapsed: true,
        locked: false,
        expanded: true,
        onExpandBounds: expand,
        onPeek: peek,
        onCollapse: collapse,
      }),
    });
    app.mount(host);

    const handle = host.querySelector<HTMLButtonElement>(".edge-handle")!;
    handle.dispatchEvent(new MouseEvent("mouseenter"));
    await vi.advanceTimersByTimeAsync(60);
    handle.dispatchEvent(new MouseEvent("mouseleave"));
    await vi.advanceTimersByTimeAsync(120);
    expect(peek).not.toHaveBeenCalled();
    expect(host.querySelector(".notch-stack")).toBeNull();

    handle.dispatchEvent(new MouseEvent("mouseenter"));
    await vi.advanceTimersByTimeAsync(130);
    await nextTick();
    expect(expand).toHaveBeenCalledWith(true);
    expect(peek).toHaveBeenCalledWith(true);
    expect(host.querySelector(".notch-stack")).not.toBeNull();

    host.querySelector<HTMLButtonElement>('[aria-label="快捷操作与设置"]')!.click();
    await nextTick();
    const menuItems = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'));
    expect(menuItems.some((item) => item.textContent?.includes("固定展开"))).toBe(true);
    expect(menuItems.some((item) => item.textContent?.includes("收起为贴边把手"))).toBe(false);
    menuItems.find((item) => item.textContent?.includes("固定展开"))!.click();
    await nextTick();
    expect(collapse).toHaveBeenCalledWith(false);

    // Hover again, then leave without clicking menu -> auto-collapses back to handle.
    host.querySelector<HTMLButtonElement>(".edge-handle")!.dispatchEvent(new MouseEvent("mouseenter"));
    await vi.advanceTimersByTimeAsync(130);
    await nextTick();
    const stack = host.querySelector<HTMLElement>(".notch-stack")!;
    stack.dispatchEvent(new MouseEvent("mouseleave"));
    await nextTick();
    await vi.advanceTimersByTimeAsync(300);
    await nextTick();
    expect(peek).toHaveBeenLastCalledWith(false);
    expect(expand).toHaveBeenLastCalledWith(false);
    expect(host.querySelector(".edge-handle")).not.toBeNull();

    // Clicking handle before peek delay cancels peek and uncollapses.
    host.querySelector<HTMLButtonElement>(".edge-handle")!.dispatchEvent(new MouseEvent("mouseenter"));
    await vi.advanceTimersByTimeAsync(50);
    host.querySelector<HTMLButtonElement>(".edge-handle")!.click();
    await vi.advanceTimersByTimeAsync(150);
    expect(collapse).toHaveBeenLastCalledWith(false);
    expect(peek).toHaveBeenCalledTimes(4);
  });

  it("mirrors layout for left edge and supports inline dock settings submenu", async () => {
    const onSide = vi.fn();
    const onYRatio = vi.fn();
    const onLockPosition = vi.fn();
    const state = reactive({ side: "left" as const, yRatio: 0.5, lockedPosition: false });
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), computeTransferRing([], [], []), context],
        collapsed: false,
        locked: false,
        expanded: true,
        side: state.side,
        yRatio: state.yRatio,
        lockedPosition: state.lockedPosition,
        onSide: (s) => {
          state.side = s as "left";
          onSide(s);
        },
        onYRatio: (y) => {
          state.yRatio = y;
          onYRatio(y);
        },
        onLockPosition: (v) => {
          state.lockedPosition = v;
          onLockPosition(v);
        },
      }),
    });
    app.mount(host);

    const aside = host.querySelector<HTMLElement>(".edge-notch-host")!;
    expect(aside.classList.contains("side-left")).toBe(true);

    host.querySelector<HTMLButtonElement>('[aria-label="快捷操作与设置"]')!.click();
    await nextTick();
    const mainItems = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'));
    mainItems.find((b) => b.textContent?.includes("停靠栏设置"))!.click();
    await nextTick();

    // Menu stays open in dock sub-view.
    expect(host.querySelector('[role="menu"]')).not.toBeNull();
    const radios = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]'));
    radios.find((b) => b.textContent?.trim() === "右侧")!.click();
    radios.find((b) => b.textContent?.trim() === "顶部")!.click();
    radios.find((b) => b.textContent?.trim() === "底部")!.click();
    host.querySelector<HTMLButtonElement>('[role="menuitemcheckbox"]')!.click();
    await nextTick();

    expect(onSide).toHaveBeenCalledWith("right");
    expect(onYRatio).toHaveBeenNthCalledWith(1, 0);
    expect(onYRatio).toHaveBeenNthCalledWith(2, 1);
    expect(onLockPosition).toHaveBeenCalledWith(true);
    expect(host.querySelector('[role="menu"]')).not.toBeNull();

    // Back returns to main menu.
    host.querySelector<HTMLButtonElement>(".menu-back")!.click();
    await nextTick();
    expect(Array.from(host.querySelectorAll('[role="menuitem"]')).some((b) => b.textContent?.includes("新建云添加"))).toBe(true);
  });

  it("supports thresholded edge dragging, survives document mouseleave, and respects lockedPosition", async () => {
    vi.useFakeTimers();
    const trigger = vi.fn();
    const expand = vi.fn();
    const dragStart = vi.fn();
    const dragMove = vi.fn();
    const dragEnd = vi.fn();
    const lockedPosition = reactive({ value: false });
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), computeTransferRing([], [], []), context],
        collapsed: false,
        locked: false,
        expanded: true,
        lockedPosition: lockedPosition.value,
        onTrigger: trigger,
        onExpandBounds: expand,
        onDragStart: dragStart,
        onDragMove: dragMove,
        onDragEnd: dragEnd,
      }),
    });
    app.mount(host);

    const capsule = host.querySelector<HTMLElement>(".notch-capsule")!;
    const firstRing = host.querySelectorAll<HTMLButtonElement>(".ring-item")[0];

    // Sub-threshold movement (< 5px) still behaves as a normal click.
    firstRing.dispatchEvent(pointerEvent("pointerdown", { screenX: 1400, screenY: 400 }));
    window.dispatchEvent(pointerEvent("pointermove", { screenX: 1398, screenY: 402 }));
    window.dispatchEvent(pointerEvent("pointerup", { screenX: 1398, screenY: 402 }));
    firstRing.click();
    expect(dragStart).not.toHaveBeenCalled();
    expect(trigger).toHaveBeenCalledWith("cleanup");

    // Drag >= 5px emits drag lifecycle, shrinks bounds, survives document mouseleave, and suppresses trailing click.
    host.querySelector<HTMLElement>(".notch-stack")!.dispatchEvent(new MouseEvent("mouseenter"));
    await nextTick();
    expect(expand).toHaveBeenCalledWith(true);

    capsule.dispatchEvent(pointerEvent("pointerdown", { screenX: 1400, screenY: 400 }));
    window.dispatchEvent(pointerEvent("pointermove", { screenX: 1400, screenY: 412 }));
    await nextTick();
    expect(dragStart).toHaveBeenCalledTimes(1);
    expect(dragMove).toHaveBeenCalledWith(0, 12);
    expect(expand).toHaveBeenLastCalledWith(false);

    // Document mouseleave mid-drag must not abort dragging.
    document.dispatchEvent(new MouseEvent("mouseleave"));
    window.dispatchEvent(pointerEvent("pointermove", { screenX: 900, screenY: 440 }));
    expect(dragMove).toHaveBeenLastCalledWith(-500, 40);

    window.dispatchEvent(pointerEvent("pointerup", { screenX: 900, screenY: 440 }));
    expect(dragEnd).toHaveBeenCalledWith(-500, 40);

    firstRing.click();
    expect(trigger).toHaveBeenCalledTimes(1);
    await vi.runAllTimersAsync();

    // Locked position disables drag completely.
    lockedPosition.value = true;
    await nextTick();
    capsule.dispatchEvent(pointerEvent("pointerdown", { screenX: 1400, screenY: 400 }));
    window.dispatchEvent(pointerEvent("pointermove", { screenX: 1400, screenY: 460 }));
    window.dispatchEvent(pointerEvent("pointerup", { screenX: 1400, screenY: 460 }));
    expect(dragStart).toHaveBeenCalledTimes(1);
  });

  it("cancels peek timer on handle pointerdown and finishes drag on lostpointercapture or collapse", async () => {
    vi.useFakeTimers();
    const peek = vi.fn();
    const dragEnd = vi.fn();
    const collapsed = reactive({ value: true });
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({
      render: () => h(EdgeStatusNotch, {
        rings: [computeQuotaRing(null), computeTransferRing([], [], []), context],
        collapsed: collapsed.value,
        locked: false,
        expanded: true,
        onPeek: peek,
        onDragEnd: dragEnd,
      }),
    });
    app.mount(host);

    const handle = host.querySelector<HTMLButtonElement>(".edge-handle")!;
    handle.dispatchEvent(new MouseEvent("mouseenter"));
    handle.dispatchEvent(pointerEvent("pointerdown", { screenX: 1400, screenY: 400 }));
    await vi.advanceTimersByTimeAsync(160);
    expect(peek).not.toHaveBeenCalled();

    // Drag >= 5px, then simulate lostpointercapture.
    window.dispatchEvent(pointerEvent("pointermove", { screenX: 1400, screenY: 425 }));
    await nextTick();
    expect(host.querySelector(".edge-notch-host")?.classList.contains("dragging")).toBe(true);
    handle.dispatchEvent(new Event("lostpointercapture"));
    await nextTick();
    expect(dragEnd).toHaveBeenCalledWith(0, 25);
    expect(host.querySelector(".edge-notch-host")?.classList.contains("dragging")).toBe(false);

    // Flipping collapsed mid-drag cleanly ends active drag.
    collapsed.value = false;
    await nextTick();
    const capsule = host.querySelector<HTMLElement>(".notch-capsule")!;
    capsule.dispatchEvent(pointerEvent("pointerdown", { screenX: 1400, screenY: 400 }));
    window.dispatchEvent(pointerEvent("pointermove", { screenX: 1400, screenY: 430 }));
    await nextTick();
    collapsed.value = true;
    await nextTick();
    expect(dragEnd).toHaveBeenLastCalledWith(0, 30);
    expect(host.querySelector(".edge-notch-host")?.classList.contains("dragging")).toBe(false);
  });
});
