import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type * as Runtime from "@wailsio/runtime";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";
import Desktop from "./App.vue";
import { appLock, bootstrap, drive, telemetry, ui } from "./store";

const api = vi.hoisted(() => ({ status: vi.fn(), crash: vi.fn() }));
vi.mock("./components/FileViewer.vue", () => ({ default: {} }));
vi.mock("@wailsio/runtime", async original => {
  const runtime = await original<typeof Runtime>();
  return { ...runtime, Call: { ...runtime.Call, ByName: api.crash } };
});
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async original => {
  const services = await original<typeof Services>();
  return {
    ...services,
    DriveService: {
      ...services.DriveService, Status: api.status,
      Accounts: async () => [], IncompleteUploads: async () => ({ revision: 0, tasks: [] }),
      IncompleteDownloads: async () => ({ revision: 0, tasks: [] }), ProxySettings: async () => ({ mode: "system" }),
    },
    MenuBarService: { ...services.MenuBarService, NextOpen: async () => null },
  };
});

let app: App;
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  appLock.state = { locked: false } as Services.AppLockState;
  telemetry.state = { needsNotice: false } as Services.TelemetryState;
  api.status.mockResolvedValue({ accountId: "", configured: false });
  api.crash.mockResolvedValue(null);
  app = createApp(Desktop);
});
afterEach(() => {
  app.unmount();
  document.body.replaceChildren();
  appLock.state = null;
  telemetry.state = null;
  drive.status = null;
  ui.bootError = "";
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.resetAllMocks();
});

it.each(["backend offline", ""])('keeps Status failure "%s" and retry available after unlock', async message => {
  appLock.state!.locked = true;
  app.mount(document.body.appendChild(document.createElement("div")));
  expect(document.querySelector(".boot-cover")).toBeNull();
  appLock.state!.locked = false;
  await nextTick();
  expect(document.querySelector(".boot-stage")).toBeNull();
  api.status.mockRejectedValueOnce(new Error(message));
  await bootstrap();
  await nextTick();
  const error = document.querySelector('[role="alert"]');
  expect(error?.textContent).toContain(message || "发生了意外错误");
  error!.querySelector("button")!.click();
  await vi.advanceTimersByTimeAsync(0);
  expect(api.status).toHaveBeenCalledTimes(2);
  expect(document.querySelector(".boot-cover")).toBeNull();
  expect(document.querySelector(".login-wrap")).not.toBeNull();
});

it("waits for the last splash frame before loading and focusing a crash report", async () => {
  api.crash.mockResolvedValue({ id: "report", text: "preview" });
  app.mount(document.body.appendChild(document.createElement("div")));
  await bootstrap();
  await vi.advanceTimersByTimeAsync(1100);
  expect(document.querySelector(".boot-cover.fading")).not.toBeNull();
  expect(api.crash).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(250);
  expect(document.querySelector(".boot-cover")).toBeNull();
  expect(document.querySelector('[aria-labelledby="crash-feedback-title"]')?.contains(document.activeElement)).toBe(true);
});
