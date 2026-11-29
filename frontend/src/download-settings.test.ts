import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const native = vi.hoisted(() => ({
  open: vi.fn<(options: { Directory?: string; CanChooseDirectories?: boolean; CanChooseFiles?: boolean }) => Promise<string>>(),
  save: vi.fn<(path: string) => Promise<void>>(),
  stored: "D:\\unplugged\\downloads",
}));

vi.mock("@wailsio/runtime", async (original) => ({
  ...await original<Record<string, unknown>>(),
  Dialogs: { OpenFile: native.open },
}));
vi.mock("./dom", async (original) => ({
  ...await original<Record<string, unknown>>(),
  onWindows: true,
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => {
  const real = await original<typeof Services>();
  return {
    ...real,
    DriveService: new Proxy({}, {
      get: (_target, name: string) => {
        if (name === "LocalSettings") return async () => ({ downloadDir: native.stored, parallelDownloads: 2, downloadThreads: 8, parallelUploads: 2 });
        if (name === "SetDownloadDir") return native.save;
        return async () => null;
      },
    }),
  };
});

import SettingsView from "./components/SettingsView.vue";
import { connections, ui } from "./store";

let app: App | undefined;
let host: HTMLElement;
const settle = async () => { for (let i = 0; i < 30; i++) await Promise.resolve(); await nextTick(); };
function button(label: string): HTMLButtonElement {
  const found = Array.from(host.querySelectorAll<HTMLButtonElement>("button"))
    .find((item) => item.textContent?.trim() === label);
  expect(found, `button ${label}`).toBeDefined();
  return found!;
}
async function mountTransferSettings() {
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(SettingsView);
  app.mount(host);
  button("传输").click();
  await settle();
}

beforeEach(() => {
  native.stored = "D:\\unplugged\\downloads";
  native.open.mockReset();
  native.save.mockReset().mockImplementation(async (path) => { native.stored = path; });
  connections.local = null;
  ui.message = "";
});
afterEach(() => { app?.unmount(); app = undefined; document.body.replaceChildren(); });

describe("Windows download settings", () => {
  it("lets the user replace a missing download folder and retains it on reopening settings", async () => {
    native.open.mockImplementation(async (options) => {
      if (options.Directory === "D:\\unplugged\\downloads") throw new Error("directory unavailable");
      return "C:\\Users\\me\\Downloads";
    });
    await mountTransferSettings();
    expect(host.textContent).toContain("D:\\unplugged\\downloads");
    button("更改…").click();
    await settle();
    expect(native.save).toHaveBeenCalledWith("C:\\Users\\me\\Downloads");
    expect(host.textContent).toContain("C:\\Users\\me\\Downloads");
    expect(ui.message).toContain("下载位置已改为");
    button("基本").click();
    button("传输").click();
    await settle();
    expect(host.textContent).toContain("C:\\Users\\me\\Downloads");
  });

  it("leaves the old location unchanged if the dialog is cancelled or saving fails", async () => {
    await mountTransferSettings();
    native.open.mockResolvedValueOnce("");
    button("更改…").click();
    await settle();
    expect(native.save).not.toHaveBeenCalled();
    expect(host.textContent).toContain("D:\\unplugged\\downloads");

    native.open.mockRejectedValueOnce(new Error("Invalid dialog call: Dialog.OpenFile failed, error getting selection: cancelled by user"));
    button("更改…").click();
    await settle();
    expect(ui.message).toBe("");
    expect(native.save).not.toHaveBeenCalled();

    native.open.mockResolvedValueOnce("C:\\protected");
    native.save.mockRejectedValueOnce(new Error("无法写入指定文件夹"));
    button("更改…").click();
    await settle();
    expect(ui.message).toContain("无法写入指定文件夹");
    expect(host.textContent).toContain("D:\\unplugged\\downloads");
  });

  it("reports a picker failure instead of silently ignoring it", async () => {
    native.open.mockRejectedValueOnce(new Error("无法打开文件夹选择器"));
    await mountTransferSettings();
    button("更改…").click();
    await settle();
    expect(ui.message).toContain("无法打开文件夹选择器");
    expect(native.save).not.toHaveBeenCalled();
    expect(host.textContent).toContain("D:\\unplugged\\downloads");
  });
});
