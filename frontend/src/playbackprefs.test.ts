import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, reactive, type App } from "vue";

vi.mock("./store", () => ({ player: reactive({ state: { speed: 1.5 } }) }));
import SeekSettings from "./components/SeekSettings.vue";
import { player } from "./store";
import { recordSpeed, rememberSpeed, resumePolicy, savedSpeed, setRememberSpeed, setResumePolicy } from "./playbackprefs";

let app: App | undefined;
let host: HTMLElement;
const keys = { policy: "pkp.resumePolicy", speed: "pkp.speedPreference" };

beforeEach(() => {
  localStorage.clear();
  window.dispatchEvent(new StorageEvent("storage", { key: null }));
  player.state.speed = 1.5;
});
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); localStorage.clear(); vi.restoreAllMocks(); });

describe("playback preferences", () => {
  it("defaults safely and persists choices across a fresh module", async () => {
    expect([resumePolicy.value, rememberSpeed.value, savedSpeed.value]).toEqual(["ask", false, 1]);
    recordSpeed(2);
    expect(savedSpeed.value).toBe(1);
    // A new module instance represents the next launch.
    setResumePolicy("auto");
    setRememberSpeed(true, 1.5);
    recordSpeed(2);
    expect(JSON.parse(localStorage.getItem(keys.speed)!)).toEqual({ remember: true, speed: 2 });
    recordSpeed(3);
    vi.resetModules();
    const fresh = await import("./playbackprefs");
    expect([fresh.resumePolicy.value, fresh.rememberSpeed.value, fresh.savedSpeed.value]).toEqual(["auto", true, 2]);
    fresh.setRememberSpeed(false, 2);
    fresh.recordSpeed(1.5);
    expect(fresh.savedSpeed.value).toBe(1);
    expect(JSON.parse(localStorage.getItem(keys.speed)!)).toEqual({ remember: false, speed: 1 });
  });

  it("synchronizes independent windows and rejects invalid stored values", async () => {
    const send = (key: string | null, newValue: string | null) => window.dispatchEvent(new StorageEvent("storage", { key, newValue }));
    send(keys.policy, "start"); send(keys.speed, JSON.stringify({ remember: true, speed: 0.75 }));
    expect([resumePolicy.value, rememberSpeed.value, savedSpeed.value]).toEqual(["start", true, 0.75]);
    send(keys.speed, JSON.stringify({ remember: true, speed: 3 }));
    expect([rememberSpeed.value, savedSpeed.value]).toEqual([true, 1]);
    send(keys.policy, "invalid"); send(keys.speed, JSON.stringify({ remember: false, speed: 3 }));
    expect([resumePolicy.value, rememberSpeed.value, savedSpeed.value]).toEqual(["ask", false, 1]);
    // Reload to exercise validation at module initialization.
    localStorage.setItem(keys.policy, "bad"); localStorage.setItem(keys.speed, "{invalid");
    vi.resetModules();
    const fresh = await import("./playbackprefs");
    expect([fresh.resumePolicy.value, fresh.savedSpeed.value]).toEqual(["ask", 1]);
    send(null, null);
    expect([fresh.resumePolicy.value, fresh.rememberSpeed.value, fresh.savedSpeed.value]).toEqual(["ask", false, 1]);
  });

  it("updates controls, follows external changes and keeps keyboard events in the panel", async () => {
    host = document.createElement("div"); document.body.append(host);
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 200, 40));
    app = createApp(SeekSettings); app.mount(host);
    const entry = host.querySelector<HTMLButtonElement>("button")!;
    entry.click(); await nextTick();
    expect(host.querySelector('input[type="number"]')).not.toBeNull();
    const toggle = host.querySelector<HTMLButtonElement>('[role="switch"]')!;
    const select = host.querySelector<HTMLElement>('[role="combobox"]')!;
    toggle.click();
    expect([rememberSpeed.value, savedSpeed.value]).toEqual([true, 1.5]);
    await nextTick();
    for (const [policy, label] of [["auto", "自动继续"], ["start", "从头播放"], ["ask", "每次询问"]] as const) {
      select.click();
      await nextTick(); await nextTick(); await nextTick();
      const option = Array.from(document.querySelectorAll<HTMLElement>('[role="option"]')).find((element) => element.textContent?.trim() === label)!;
      option.click();
      await nextTick();
      expect(resumePolicy.value).toBe(policy);
    }
    window.dispatchEvent(new StorageEvent("storage", { key: keys.policy, newValue: "auto" }));
    window.dispatchEvent(new StorageEvent("storage", { key: keys.speed, newValue: JSON.stringify({ remember: false, speed: 1 }) }));
    await nextTick();
    expect(select.textContent).toContain("自动继续"); expect(toggle.getAttribute("aria-checked")).toBe("false");
    const outsideKey = vi.fn(); document.addEventListener("keydown", outsideKey);
    toggle.dispatchEvent(new KeyboardEvent("keydown", { key: " ", bubbles: true }));
    expect(outsideKey).not.toHaveBeenCalled();
    toggle.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await nextTick(); await nextTick();
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    expect(document.activeElement).toBe(entry);
    document.removeEventListener("keydown", outsideKey);
  });
});
