import { expect, it, vi } from "vitest";
import { createApp, nextTick } from "vue";
import PlayerWindow from "../PlayerWindow.vue";
import type * as Dom from "../dom";

const controls = vi.hoisted(() => ({ close: vi.fn(), minimise: vi.fn(), ready: vi.fn() }));
vi.mock("@wailsio/runtime", () => ({
  Window: { SetTitle: async () => {}, Close: controls.close, Minimise: controls.minimise },
  Events: { On: () => {}, Emit: async () => false }, Browser: {}, Clipboard: {}, Dialogs: {},
}));
vi.mock("../dom", async importOriginal => ({ ...await importOriginal<typeof Dom>(), onWindows: true, onMac: false }));
vi.mock("../../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  DriveService: { ContentReady: controls.ready }, PlayerService: { State: async () => { throw Error("offline"); } },
  AppLockService: { State: async () => null }, TelemetryService: {}, AppearanceService: {},
}));

it("keeps the frameless player minimisable and closable before sync and after a failed start", async () => {
  const host = document.createElement("div");
  const app = createApp(PlayerWindow);
  app.mount(host);
  try {
    host.querySelector<HTMLButtonElement>('[aria-label="最小化"]')!.click();
    expect(controls.minimise).toHaveBeenCalledOnce();
    expect(host.querySelector('[aria-label="关闭"]')).not.toBeNull();
    await vi.waitFor(() => expect(controls.ready).toHaveBeenCalledWith(false));
    await nextTick();
    expect(host.textContent).toContain("offline");
    host.querySelector<HTMLButtonElement>('[aria-label="关闭"]')!.click();
    expect(controls.close).toHaveBeenCalledOnce();
  } finally { app.unmount(); }
});
