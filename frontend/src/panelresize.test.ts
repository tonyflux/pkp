import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createApp, defineComponent, h, nextTick, ref, type App } from "vue";
import {
  clampPanelWidth,
  PANEL_DEFAULT_WIDTH,
  PANEL_WIDTH_MAX,
  PANEL_WIDTH_MIN,
  PANEL_WIDTH_STORAGE_KEY,
  resetSavedPanelWidthForTests,
  useRightPanelResize,
} from "./panelresize";

let app: App | undefined;
let parent: HTMLDivElement | undefined;

function pointerEvent(type: string, clientX: number, button = 0) {
  const Ctor = (window.PointerEvent ?? MouseEvent) as typeof MouseEvent;
  return new Ctor(type, { bubbles: true, cancelable: true, button, clientX });
}

beforeEach(() => {
  localStorage.removeItem(PANEL_WIDTH_STORAGE_KEY);
  resetSavedPanelWidthForTests();
});

afterEach(() => {
  app?.unmount();
  app = undefined;
  parent?.remove();
  parent = undefined;
  localStorage.removeItem(PANEL_WIDTH_STORAGE_KEY);
  resetSavedPanelWidthForTests();
});

describe("clampPanelWidth", () => {
  it("clamps to global bounds when container width is omitted", () => {
    expect(clampPanelWidth(100)).toBe(PANEL_WIDTH_MIN);
    expect(clampPanelWidth(800)).toBe(PANEL_WIDTH_MAX);
    expect(clampPanelWidth(380.4)).toBe(380);
  });

  it("caps width to preserve workspace canvas space", () => {
    // 1000px container -> min(500, 1000 - 420 = 580) = 500
    expect(clampPanelWidth(560, 1000)).toBe(500);
    // 800px container -> min(400, 800 - 420 = 380) = 380
    expect(clampPanelWidth(500, 800)).toBe(380);
    // Very small container never drops below PANEL_WIDTH_MIN
    expect(clampPanelWidth(400, 500)).toBe(PANEL_WIDTH_MIN);
  });
});

describe("useRightPanelResize", () => {
  function mountPanel(containerWidth = 1200, enabled = true) {
    parent = document.createElement("div");
    Object.defineProperty(parent, "clientWidth", { configurable: true, value: containerWidth });
    document.body.append(parent);
    let currentContainerWidth = containerWidth;

    const Host = defineComponent({
      setup() {
        const panelEl = ref<HTMLElement>();
        const api = useRightPanelResize(panelEl, {
          enabled: () => enabled,
          defaultWidth: () => PANEL_DEFAULT_WIDTH,
        });
        return () =>
          h("aside", { ref: panelEl, style: { width: `${api.width.value}px` }, "data-width": String(api.width.value) }, [
            h("div", {
              class: "resize-handle",
              tabindex: 0,
              onPointerdown: api.onPointerDown,
              onDblclick: api.resetWidth,
              onKeydown: api.onHandleKey,
            }),
          ]);
      },
    });

    app = createApp(Host);
    app.mount(parent);
    const aside = parent.querySelector<HTMLElement>("aside")!;
    const handle = parent.querySelector<HTMLElement>(".resize-handle")!;
    return {
      aside,
      handle,
      setContainerWidth(next: number) {
        currentContainerWidth = next;
        Object.defineProperty(parent!, "clientWidth", { configurable: true, value: currentContainerWidth });
        window.dispatchEvent(new Event("resize"));
      },
    };
  }

  it("drags to resize, persists to localStorage, and double-clicks to reset", async () => {
    const { aside, handle } = mountPanel(1200);
    await nextTick();
    expect(aside.dataset.width).toBe(String(PANEL_DEFAULT_WIDTH));

    // Drag left by 100px -> widens by 100px
    handle.dispatchEvent(pointerEvent("pointerdown", 900));
    window.dispatchEvent(pointerEvent("pointermove", 800));
    await nextTick();
    expect(aside.dataset.width).toBe(String(PANEL_DEFAULT_WIDTH + 100));

    // Drag right by 40px -> narrows by 40px
    window.dispatchEvent(pointerEvent("pointermove", 840));
    window.dispatchEvent(pointerEvent("pointerup", 840));
    await nextTick();
    expect(aside.dataset.width).toBe(String(PANEL_DEFAULT_WIDTH + 60));
    expect(localStorage.getItem(PANEL_WIDTH_STORAGE_KEY)).toBe(String(PANEL_DEFAULT_WIDTH + 60));

    // Double click resets to default and clears localStorage
    handle.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    await nextTick();
    expect(aside.dataset.width).toBe(String(PANEL_DEFAULT_WIDTH));
    expect(localStorage.getItem(PANEL_WIDTH_STORAGE_KEY)).toBeNull();
  });

  it("supports keyboard resizing and clamps on window resize without overwriting saved width", async () => {
    const { aside, handle, setContainerWidth } = mountPanel(1200);
    await nextTick();

    for (let i = 0; i < 10; i++) {
      handle.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
    }
    await nextTick();
    const widened = PANEL_DEFAULT_WIDTH + 160;
    expect(aside.dataset.width).toBe(String(widened));
    expect(localStorage.getItem(PANEL_WIDTH_STORAGE_KEY)).toBe(String(widened));

    // Narrow container clamps displayed width dynamically while preserving saved preference
    setContainerWidth(800);
    await nextTick();
    expect(aside.dataset.width).toBe("380");
    expect(localStorage.getItem(PANEL_WIDTH_STORAGE_KEY)).toBe(String(widened));

    // Expanding window restores saved preference
    setContainerWidth(1200);
    await nextTick();
    expect(aside.dataset.width).toBe(String(widened));

    // Home resets to default
    handle.dispatchEvent(new KeyboardEvent("keydown", { key: "Home", bubbles: true }));
    await nextTick();
    expect(aside.dataset.width).toBe(String(PANEL_DEFAULT_WIDTH));
    expect(localStorage.getItem(PANEL_WIDTH_STORAGE_KEY)).toBeNull();
  });
});
