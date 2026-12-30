import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const bridge = vi.hoisted(() => ({ state: vi.fn(), setEnabled: vi.fn(), acknowledge: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => ({
  ...await original<typeof Services>(),
  TelemetryService: { State: bridge.state, SetEnabled: bridge.setEnabled, AcknowledgeNotice: bridge.acknowledge },
}));

import PrivacySettings from "./components/PrivacySettings.vue";
import { acknowledgeTelemetryNotice, appLock, loadTelemetry, setTelemetryEnabled, telemetry } from "./store";

let app: App | undefined;
let host: HTMLElement;
const settle = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); await nextTick(); };
const state = (extra: Record<string, unknown> = {}) => ({ enabled: true, available: true, lastSent: "", sendFailed: false, ...extra });
function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason?: unknown) => void };
  }).withResolvers<T>();
}
function mount() {
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(PrivacySettings);
  app.mount(host);
}

afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  telemetry.state = null;
  telemetry.saving = false;
  telemetry.error = "";
  appLock.state = null;
  vi.restoreAllMocks();
  vi.resetAllMocks();
  vi.useRealTimers();
});

describe("telemetry settings status", () => {
  it("refreshes waiting, success, failure and recovery, and stops on unmount", async () => {
    vi.useFakeTimers();
    const sent = "2026-12-10T10:00:00Z";
    bridge.state.mockResolvedValueOnce(state())
      .mockResolvedValueOnce(state({ lastSent: sent }))
      .mockResolvedValueOnce(state({ lastSent: sent, sendFailed: true }))
      .mockResolvedValueOnce(state({ lastSent: sent }))
      .mockResolvedValueOnce(state({ available: false }))
      .mockResolvedValueOnce(state({ enabled: false, sendFailed: true }));
    mount();
    await settle();
    expect(host.textContent).toContain("等待本次运行首次发送");
    await vi.advanceTimersByTimeAsync(5000);
    await settle();
    expect(host.textContent).toContain(new Date(sent).toLocaleString());
    await vi.advanceTimersByTimeAsync(5000);
    await settle();
    expect(host.textContent).toContain("发送失败，正在重试");
    await vi.advanceTimersByTimeAsync(5000);
    await settle();
    expect(host.textContent).toContain("本次运行最近一次成功发送");
    await vi.advanceTimersByTimeAsync(5000);
    await settle();
    expect(host.textContent).toContain("上报不可用");
    await vi.advanceTimersByTimeAsync(5000);
    await settle();
    expect(host.textContent).toContain("统计已关闭");
    expect(host.textContent).not.toContain("发送失败，正在重试");
    app!.unmount();
    app = undefined;
    await vi.advanceTimersByTimeAsync(10000);
    expect(bridge.state).toHaveBeenCalledTimes(6);
  });

  it("stops status reads behind the lock or a hidden window and refreshes on return", async () => {
    vi.useFakeTimers();
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(false);
    bridge.state.mockResolvedValue(state());
    mount();
    await settle();
    appLock.state = { locked: true } as Services.AppLockState;
    await settle();
    await vi.advanceTimersByTimeAsync(15_000);
    expect(bridge.state).toHaveBeenCalledTimes(1);
    hidden.mockReturnValue(true);
    document.dispatchEvent(new Event("visibilitychange"));
    appLock.state = null;
    await settle();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(bridge.state).toHaveBeenCalledTimes(1);
    bridge.state.mockResolvedValue(state({ sendFailed: true }));
    hidden.mockReturnValue(false);
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    expect(host.textContent).toContain("发送失败，正在重试");
    expect(bridge.state).toHaveBeenCalledTimes(2);
  });

  it("does not let stale refreshes overwrite a saved choice or acknowledgement", async () => {
    const stale = deferred<Record<string, unknown>>();
    bridge.state.mockReturnValueOnce(stale.promise);
    bridge.setEnabled.mockResolvedValue(state({ enabled: false }));
    const loading = loadTelemetry();
    await setTelemetryEnabled(false);
    stale.resolve(state());
    await loading;
    expect(telemetry.state?.enabled).toBe(false);

    const staleNotice = deferred<Record<string, unknown>>();
    bridge.state.mockReturnValueOnce(staleNotice.promise);
    bridge.acknowledge.mockResolvedValue(state({ enabled: false, noticeAcknowledged: true }));
    const loadingNotice = loadTelemetry();
    await acknowledgeTelemetryNotice();
    staleNotice.resolve(state({ noticeAcknowledged: false }));
    await loadingNotice;
    expect(telemetry.state).toMatchObject({ enabled: false, noticeAcknowledged: true });
  });
});
