import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import { DriveService } from "../bindings/github.com/tonyflux/pkp/internal/services";
import ExtractSheet from "./components/ExtractSheet.vue";
import SyncDraft from "./components/SyncDraft.vue";
import TokenForm from "./components/TokenForm.vue";
import { closeExtract, extract, extractTarget } from "./store";
import { closeSyncDraft, openSyncCreate, syncDraft } from "./syncstore";

let app: App | undefined;

afterEach(async () => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  closeExtract();
  await closeSyncDraft();
  vi.restoreAllMocks();
});

describe("single choice cards", () => {
  it("keeps sync mode selection and the mode-specific deletion rule", async () => {
    openSyncCreate("account");
    const host = document.createElement("div"); document.body.append(host);
    app = createApp(SyncDraft); app.mount(host); await nextTick();
    const backup = document.querySelector<HTMLInputElement>('input[name="sync-mode"][value="backup"]')!;
    expect(backup.labels?.[0].textContent).toContain("本地备份到云端");
    backup.labels![0].click(); await nextTick();
    expect(backup.checked).toBe(true);
    expect(syncDraft.config!.mode).toBe("backup");
    expect(syncDraft.config!.deletes.backup).toBe(false);
    expect(backup.labels![0].textContent).toContain("当前");
    expect(document.querySelector<HTMLInputElement>('input[name="sync-mode"][value="bidirectional"]')!.checked).toBe(false);
  });

  it("keeps folder selection and reflects the confirmed extraction destination", async () => {
    vi.spyOn(DriveService, "PickFolders").mockResolvedValue([]);
    Object.assign(extract, { open: true, stage: "select", account: "account", here: [], dest: "here", chosen: null, entry: { name: "archive.zip", size: 0 } });
    const host = document.createElement("div"); document.body.append(host);
    app = createApp(ExtractSheet); app.mount(host); await nextTick();
    const options = () => Array.from(document.querySelectorAll<HTMLButtonElement>('[aria-label="保存位置"] [role="radio"]'));
    expect(options()[0].getAttribute("aria-checked")).toBe("true");
    options()[1].click(); await nextTick(); await nextTick();
    const confirm = Array.from(document.querySelectorAll<HTMLButtonElement>("button")).find((button) => button.textContent?.trim() === "选择此文件夹")!;
    confirm.click(); await nextTick();
    expect(extractTarget.value).toEqual([]);
    expect(options()[1].getAttribute("aria-checked")).toBe("true");
    expect(options()[1].textContent).toContain("当前");
    options()[0].click(); await nextTick();
    expect(extract.dest).toBe("here");
    expect(options()[0].getAttribute("aria-checked")).toBe("true");
  });

  it("submits the selected file permission without changing optional scopes", async () => {
    const create = vi.spyOn(DriveService, "CreateAccessToken").mockResolvedValue(null as never);
    const host = document.createElement("div"); document.body.append(host);
    app = createApp(TokenForm, { activeCount: 0 }); app.mount(host); await nextTick();
    const input = host.querySelector<HTMLInputElement>('input[type="text"]')!;
    input.value = "backup"; input.dispatchEvent(new Event("input", { bubbles: true }));
    const choices = host.querySelectorAll<HTMLButtonElement>('[aria-label="文件权限"] [role="radio"]');
    choices[2].click(); await nextTick();
    expect(choices[2].getAttribute("aria-checked")).toBe("true");
    expect(choices[2].textContent).toContain("当前");
    expect(choices[0].getAttribute("aria-checked")).toBe("false");
    host.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    await vi.waitFor(() => expect(create).toHaveBeenCalledWith({ label: "backup", scopes: ["files:read", "files:write", "files:manage"], lifetime: 90 * 86400 }));
  });
});
