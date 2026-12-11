import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import AssistantAutonomy from "./components/AssistantAutonomy.vue";
import { assistant } from "./store";

let app: App | undefined;
let host: HTMLElement;
const originalMode = assistant.autonomy;
const originalSavedMode = localStorage.getItem("pkp.ai.autonomy");

afterEach(() => {
  app?.unmount();
  app = undefined;
  host?.remove();
  assistant.autonomy = originalMode;
  if (originalSavedMode === null) localStorage.removeItem("pkp.ai.autonomy");
  else localStorage.setItem("pkp.ai.autonomy", originalSavedMode);
  vi.restoreAllMocks();
});

function mount(compact = false) {
  host = document.createElement("div");
  host.style.overflow = "hidden";
  document.body.append(host);
  app = createApp(AssistantAutonomy, { compact });
  app.mount(host);
  const trigger = host.querySelector<HTMLButtonElement>("button")!;
  let top = compact ? 650 : 20;
  vi.spyOn(trigger, "getBoundingClientRect").mockImplementation(() => ({
    x: 500, y: top, left: 500, right: 600, top, bottom: top + 28, width: 100, height: 28, toJSON() {},
  }));
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(300);
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(296);
  return { trigger, move: (value: number) => { top = value; } };
}

async function open(trigger: HTMLButtonElement) {
  trigger.click();
  await nextTick();
  await nextTick();
  return document.querySelector<HTMLElement>('[role="dialog"][aria-label="执行模式与数据边界"]')!;
}

describe("Assistant autonomy popup", () => {
  it.each([false, true])("opens outside clipping ancestors and follows the trigger (compact=%s)", async (compact) => {
    const { trigger, move } = mount(compact);
    const popup = await open(trigger);
    expect(popup).not.toBeNull();
    expect(host.contains(popup)).toBe(false);
    expect(popup.style.visibility).toBe("visible");
    expect(Number.parseFloat(popup.style.top)).toBe(compact ? 342 : 54);
    expect(Number.parseFloat(popup.style.left) + 296).toBeLessThanOrEqual(window.innerWidth - 8);
    move(compact ? 600 : 60);
    window.dispatchEvent(new Event("resize"));
    await nextTick();
    expect(Number.parseFloat(popup.style.top)).toBe(compact ? 292 : 94);

    const local = Array.from(popup.querySelectorAll<HTMLButtonElement>('[role="radio"]')).find((button) => button.textContent?.includes("仅本地"))!;
    local.dispatchEvent(new Event("pointerdown", { bubbles: true }));
    expect(document.body.contains(popup)).toBe(true);
    local.click();
    await nextTick();
    expect(assistant.autonomy).toBe("local");
    expect(document.body.contains(popup)).toBe(false);
    expect(trigger.textContent).toContain("仅本地");
    const reopened = await open(trigger);
    const selected = reopened.querySelector<HTMLElement>('[role="radio"][aria-checked="true"]')!;
    expect(selected.textContent).toContain("仅本地");
    expect(selected.textContent).toContain("当前");
    expect(reopened.querySelectorAll('[role="radio"][aria-checked="false"]')).toHaveLength(3);
  });

  it("requires explicit inline confirmation before enabling Full Auto mode", async () => {
    const { trigger } = mount();
    const popup = await open(trigger);
    const autoRow = Array.from(popup.querySelectorAll<HTMLButtonElement>('[role="radio"]')).find((b) => b.textContent?.includes("全自动"))!;
    autoRow.click();
    await nextTick();
    // Mode must not change yet; confirmation alertdialog appears.
    expect(assistant.autonomy).toBe(originalMode);
    expect(popup.querySelector('[role="alertdialog"]')).not.toBeNull();
    popup.querySelector<HTMLButtonElement>(".auto-go")!.click();
    await nextTick();
    expect(assistant.autonomy).toBe("auto");
    expect(localStorage.getItem("pkp.ai.autonomy")).toBe("auto");
    expect(document.body.contains(popup)).toBe(false);
  });

  it("closes on outside press and Escape", async () => {
    const { trigger } = mount();
    let popup = await open(trigger);
    document.body.dispatchEvent(new Event("pointerdown", { bubbles: true }));
    await nextTick();
    expect(document.body.contains(popup)).toBe(false);
    popup = await open(trigger);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await nextTick();
    expect(document.body.contains(popup)).toBe(false);
  });
});
