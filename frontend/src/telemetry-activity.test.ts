import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { AppLockState } from "../bindings/github.com/tonyflux/pkp/internal/services";

const bridge = vi.hoisted(() => ({ record: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  TelemetryService: { RecordActivity: bridge.record },
  DriveService: {}, PlayerService: {}, AppearanceService: {}, ExternalOpenService: {},
  AppLockService: {}, MenuBarService: {}, NotifyService: {},
}));

import { appLock, useTelemetryActivity } from "./store";

const locked = { locked: true } as AppLockState;
let app: App | undefined;

afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  appLock.state = null;
  bridge.record.mockReset();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("foreground activity after unlocking", () => {
  it("suspends when blurred and resumes day changes once per date after focus", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 10, 23, 58));
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(true);
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    bridge.record.mockResolvedValue(undefined);
    app = createApp({ setup: useTelemetryActivity, template: "<div />" });
    app.mount(document.createElement("div"));
    await nextTick();
    focus.mockReturnValue(false);
    window.dispatchEvent(new Event("blur"));
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(60_000);
    focus.mockReturnValue(true);
    window.dispatchEvent(new Event("focus"));
    document.dispatchEvent(new Event("visibilitychange"));
    expect(bridge.record).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(bridge.record).toHaveBeenCalledTimes(2);
    appLock.state = locked;
    await nextTick();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("records the new day immediately after unlock, but not while locked or unfocused", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 9, 23, 59));
    vi.spyOn(document, "hasFocus").mockReturnValue(true);
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    bridge.record.mockResolvedValue(undefined);
    appLock.state = { ...locked, locked: false };
    const host = document.createElement("div");
    document.body.append(host);
    app = createApp({ setup: useTelemetryActivity, template: "<div />" });
    app.mount(host);
    await nextTick();
    expect(bridge.record).toHaveBeenCalledTimes(1);

    appLock.state = locked;
    await nextTick();
    vi.setSystemTime(new Date(2026, 11, 10, 0, 1));
    window.dispatchEvent(new Event("focus"));
    await nextTick();
    expect(bridge.record).toHaveBeenCalledTimes(1);

    appLock.state = { ...locked, locked: false };
    await nextTick();
    expect(bridge.record).toHaveBeenCalledTimes(2);
    window.dispatchEvent(new Event("focus"));
    await nextTick();
    expect(bridge.record).toHaveBeenCalledTimes(2);

    appLock.state = locked;
    await nextTick();
    vi.setSystemTime(new Date(2026, 11, 11, 0, 1));
    vi.mocked(document.hasFocus).mockReturnValue(false);
    appLock.state = { ...locked, locked: false };
    await nextTick();
    expect(bridge.record).toHaveBeenCalledTimes(2);
    vi.mocked(document.hasFocus).mockReturnValue(true);
    window.dispatchEvent(new Event("focus"));
    await nextTick();
    expect(bridge.record).toHaveBeenCalledTimes(3);
  });
});
