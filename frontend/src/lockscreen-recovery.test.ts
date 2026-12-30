import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick } from "vue";

const actions = vi.hoisted(() => ({ state: vi.fn(), unlock: vi.fn(), forget: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  AppLockService: { State: actions.state, Unlock: actions.unlock, ForgetAndSignOut: actions.forget },
  DriveService: {}, PlayerService: {}, AppearanceService: {}, ExternalOpenService: {},
  MenuBarService: {}, NotifyService: {}, TelemetryService: {},
}));
import LockScreen from "./components/LockScreen.vue";
import { appLock } from "./store";
import type { AppLockState } from "../bindings/github.com/tonyflux/pkp/internal/services";

const base = { locked: true, method: "system", hasPassword: false, authenticating: false, unavailable: "no agent", available: false } as AppLockState;
let unmount: (() => void) | undefined;
afterEach(() => {
  unmount?.();
  unmount = undefined;
  appLock.state = null;
  appLock.note = "";
  vi.resetAllMocks();
  vi.useRealTimers();
});

async function screen() {
  appLock.state = { ...base };
  const host = document.createElement("div");
  document.body.append(host);
  const app = createApp(LockScreen);
  app.mount(host);
  unmount = () => { app.unmount(); host.remove(); };
  await nextTick();
  return host;
}

function button(host: HTMLElement, text: string): HTMLButtonElement {
  const found = Array.from(host.querySelectorAll("button")).find((item) => item.textContent?.trim() === text);
  expect(found).toBeDefined();
  return found!;
}

it("follows a replaced lock deadline across minute and second boundaries without an idle clock", async () => {
  vi.useFakeTimers();
  const host = await screen();
  // jsdom posts selectionchange as a task after moving focus.
  await vi.advanceTimersByTimeAsync(1);
  expect(vi.getTimerCount()).toBe(0);
  appLock.state = { ...base, method: "password", hasPassword: true, cooldownUntil: Date.now() + 121_300 };
  await nextTick();
  const password = host.querySelector("input")!;
  expect(password.disabled).toBe(true);
  expect(host.textContent).toContain("3 分钟");
  await vi.advanceTimersByTimeAsync(1_300);
  expect(host.textContent).toContain("2 分钟");
  await vi.advanceTimersByTimeAsync(60_000);
  expect(host.textContent).toContain("60 秒");
  appLock.state.cooldownUntil = Date.now() + 1_500;
  await nextTick();
  await vi.advanceTimersByTimeAsync(500);
  expect(host.textContent).toContain("1 秒");
  await vi.advanceTimersByTimeAsync(1_000);
  expect(password.disabled).toBe(false);
  expect(document.activeElement).toBe(password);
  await vi.advanceTimersByTimeAsync(1);
  expect(vi.getTimerCount()).toBe(0);
});

describe("unavailable system authentication", () => {
  it("allows retrying after the system recovers without clearing data", async () => {
    actions.unlock.mockResolvedValue({ result: "ok", message: "", state: { ...base, locked: false, available: true } });
    const host = await screen();
    button(host, "解锁 PKP").click();
    await vi.waitFor(() => expect(appLock.state?.locked).toBe(false));
    expect(actions.unlock).toHaveBeenCalledOnce();
    expect(actions.forget).not.toHaveBeenCalled();
  });

  it("offers a settings retry, not a data reset, until the original password policy is readable", async () => {
    const host = await screen();
    appLock.state = { ...base, settingsUnreadable: true, unavailable: "Repair settings.json" };
    await nextTick();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("Repair settings.json");
    expect(host.textContent).not.toContain("清除");
    expect(host.querySelector(".ways")).toBeNull();
    actions.unlock.mockResolvedValue({ result: "unavailable", state: { ...base, method: "password", hasPassword: true } });
    button(host, "重试").click();
    await vi.waitFor(() => expect(host.querySelector('input[type="password"]')).not.toBeNull());
    expect(appLock.state?.locked).toBe(true);
    expect(actions.forget).not.toHaveBeenCalled();
  });

  it("explains the destructive recovery before confirmation", async () => {
    const host = await screen();
    button(host, "无法使用系统验证？").click();
    await nextTick();
    const dialog = host.querySelector('[role="alertdialog"]');
    expect(dialog?.textContent).toContain("退出所有账号");
    expect(dialog?.textContent).toContain("未完成的本地传输");
    expect(actions.forget).not.toHaveBeenCalled();
    button(host, "返回锁屏").click();
    await nextTick();
    expect(host.querySelector('[role="alertdialog"]')).toBeNull();
    expect(actions.forget).not.toHaveBeenCalled();
  });
});
