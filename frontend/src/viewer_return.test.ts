import { beforeEach, describe, expect, it, vi } from "vitest";
import { nextTick } from "vue";
import type { Account, DriveStatus, Entry, ViewerReturnRequest } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => {
  const answers = new Map<string, (...args: unknown[]) => unknown>();
  const acknowledgements: { id: unknown; accepted: unknown; account: string; file: string; route: string }[] = [];
  const state = { account: "a" };
  const service = new Proxy({}, { get: (_target, name: string) => (...args: unknown[]) => Promise.resolve(answers.get(name)?.(...args) ?? null) });
  return { answers, acknowledgements, state, service };
});
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  DriveService: backend.service, PlayerService: backend.service, AppearanceService: backend.service,
  AppLockService: backend.service, MenuBarService: backend.service, NotifyService: backend.service, TelemetryService: backend.service,
}));

import { accounts, cloudAdd, closeViewer, drive, openSavedSearch, openViewer, player, popOutViewer, resolveSavedHistoryLeave, restoreViewer, savedHistory, savedHistoryDirty, syncDraft, ui, viewer } from "./store";
import { dropAccountSavedSearches, loadSavedSearches, saveSearch } from "./savedsearches";

const status = (id: string): DriveStatus => ({
  accountId: id, configured: true, account: `${id}@example.com`, clientId: "", deviceId: id, userId: id,
  apiBaseUrl: "", tokenExpiry: "", configDir: "", needsPassword: false,
});
const account = (id: string): Account => ({
  id, login: `${id}@example.com`, label: id, nickname: "", avatar: "", current: backend.state.account === id,
  needsPassword: false, usedAt: "", aiConsent: false, aiContentConsent: false,
});
const image = (id: string): Entry => ({
  id, name: `${id}.png`, parentId: "folder", preview: "image", category: "image", folder: false,
  size: 10, modifiedTime: "2026-10-21",
} as Entry);
const request = (id = 21): ViewerReturnRequest => ({
  account: "a", state: { windowId: id, entry: image("stepped"), siblings: [image("original"), image("stepped")], source: "original folder", sort: "name", asc: true, comic: false },
});

beforeEach(() => {
  closeViewer();
  backend.answers.clear();
  backend.acknowledgements.length = 0;
  backend.state.account = "a";
  accounts.switching = "";
  accounts.dialog = null;
  cloudAdd.draft = "";
  ui.route = "files";
  drive.status = status("a");
  drive.entries = [];
  player.presentation = "off";
  backend.answers.set("Status", () => status(backend.state.account));
  backend.answers.set("Accounts", () => [account("a"), account("b")]);
  backend.answers.set("SwitchViewerAccount", () => { backend.state.account = "a"; return status("a"); });
  backend.answers.set("List", () => ({ entries: [], total: 0, offset: 0, live: false, nextPageToken: "" }));
  backend.answers.set("ViewerList", () => ({ entries: request().state.siblings, total: 2, offset: 0, live: false, nextPageToken: "" }));
  backend.answers.set("Quota", () => ({ limit: 100, usage: 10, usageInTrash: 0, isUnlimited: false, breakdown: null }));
  backend.answers.set("PreviewFile", (id) => `http://preview/${id}`);
  backend.answers.set("OpenPending", () => true);
  backend.answers.set("FinishOpen", (id, accepted) => {
    backend.acknowledgements.push({ id, accepted, account: drive.status?.accountId ?? "", file: viewer.entry?.id ?? "", route: ui.route });
  });
});

describe("detached document handoff", () => {
  it("leaves the original browsing page only after the detached window opens, and keeps it on failure", async () => {
    let finish!: () => void;
    backend.answers.set("OpenViewerWindow", () => new Promise<void>((resolve) => { finish = resolve; }));
    await openViewer(image("original"));
    const opening = popOutViewer();
    expect(viewer.entry?.id).toBe("original");
    expect(viewer.detaching).toBe(true);
    finish();
    await opening;
    expect(viewer.entry).toBeNull();
    expect(ui.route).toBe("files");
    expect(viewer.detaching).toBe(false);
    await openViewer(image("original"));
    backend.answers.set("OpenViewerWindow", () => Promise.reject(new Error("window failed")));
    await popOutViewer();
    expect(viewer.entry?.id).toBe("original");
    expect(ui.route).toBe("viewer");
  });

  it("does not close a new document when an earlier popout reply arrives late", async () => {
    let finish!: () => void;
    backend.answers.set("OpenViewerWindow", () => new Promise<void>((resolve) => { finish = resolve; }));
    await openViewer(image("original"));
    const opening = popOutViewer();
    await openViewer(image("newer"));
    finish();
    await opening;
    expect(viewer.entry?.id).toBe("newer");
    expect(ui.route).toBe("viewer");
  });

  it("returns the file selected in the detached window even after the main page changes", async () => {
    ui.route = "settings";
    await restoreViewer(request(), 101);
    expect(viewer.entry?.id).toBe("stepped");
    expect(viewer.source).toBe("original folder");
    expect(ui.route).toBe("viewer");
    expect(backend.acknowledgements).toEqual([{ id: 101, accepted: true, account: "a", file: "stepped", route: "viewer" }]);
    closeViewer();
    expect(ui.route).toBe("settings");
  });

  it("switches back to the opening account before accepting its document", async () => {
    backend.state.account = "b";
    drive.status = status("b");
    ui.route = "transfers";
    await restoreViewer(request(22), 22);
    expect(drive.status?.accountId).toBe("a");
    expect(viewer.entry?.id).toBe("stepped");
    expect(backend.acknowledgements).toEqual([{ id: 22, accepted: true, account: "a", file: "stepped", route: "viewer" }]);
  });

  it("acknowledges the selected file without waiting for the target account's quota", async () => {
    backend.state.account = "b";
    drive.status = status("b");
    const { promise, resolve: release } = (Promise as PromiseConstructor & {
      withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void };
    }).withResolvers<void>();
    const quota = vi.fn(() => promise);
    backend.answers.set("Quota", quota);
    const returning = restoreViewer(request(), 26);
    try {
      await vi.waitFor(() => expect(backend.acknowledgements).toEqual([{ id: 26, accepted: true, account: "a", file: "stepped", route: "viewer" }]));
      expect(quota).toHaveBeenCalledOnce();
    } finally {
      release();
      await returning;
    }
  });

  it("leaves a dirty search intact when Go refuses the switch after discard approval", async () => {
    backend.state.account = "b";
    drive.status = status("b");
    await nextTick(); // Let account-change watchers detach the previous search first.
    loadSavedSearches("b");
    openSavedSearch(saveSearch("b", "Ocean", "ocean", null, "all").id);
    ui.query = "changed";
    expect(savedHistoryDirty.value).toBe(true);
    backend.answers.set("SwitchViewerAccount", () => null);
    try {
      const returning = restoreViewer(request(), 27);
      await vi.waitFor(() => expect(savedHistory.dialog?.kind).toBe("leave"));
      await resolveSavedHistoryLeave("discard");
      await returning;
      expect(ui.query).toBe("changed");
      expect(savedHistoryDirty.value).toBe(true);
      expect(backend.acknowledgements).toMatchObject([{ id: 27, account: "b", accepted: false }]);
    } finally {
      dropAccountSavedSearches("b");
      ui.query = "";
    }
  });

  it("keeps the detached window when the user cancels the account switch", async () => {
    backend.state.account = "b";
    drive.status = status("b");
    cloudAdd.draft = "unsubmitted link";
    const returning = restoreViewer(request(23), 23);
    await vi.waitFor(() => expect(accounts.dialog?.kind).toBe("leave"));
    const dialog = accounts.dialog;
    if (dialog?.kind !== "leave") throw new Error("account-switch question was not shown");
    dialog.resolve(false);
    await returning;
    expect(drive.status?.accountId).toBe("b");
    expect(viewer.entry).toBeNull();
    expect(cloudAdd.draft).toBe("unsubmitted link");
    expect(backend.acknowledgements).toEqual([{ id: 23, accepted: false, account: "b", file: "", route: "files" }]);
  });

  it.each(["prompt", "commit"])("preserves the account, drafts and playback when withdrawn at %s", async (stage) => {
    backend.state.account = "b";
    drive.status = status("b");
    cloudAdd.draft = "keep this link";
    player.presentation = "bar";
    player.owner = "b";
    const discard = vi.fn(async () => {});
    syncDraft.pending = true;
    syncDraft.discard = discard;
    const stop = vi.fn();
    backend.answers.set("StopPlayback", stop);
    const commit = vi.fn(() => null);
    backend.answers.set("SwitchViewerAccount", commit);
    try {
      const returning = restoreViewer(request(), 25);
      await vi.waitFor(() => expect(accounts.dialog?.kind).toBe("leave"));
      const dialog = accounts.dialog;
      if (dialog?.kind !== "leave") throw new Error("expected discard confirmation");
      if (stage === "prompt") backend.answers.set("OpenPending", () => false);
      dialog.resolve(true);
      await returning;
      expect(commit).toHaveBeenCalledTimes(stage === "prompt" ? 0 : 1);
      expect(backend.state.account).toBe("b");
      expect(drive.status?.accountId).toBe("b");
      expect(accounts.switching).toBe("");
      expect(cloudAdd.draft).toBe("keep this link");
      expect(discard).not.toHaveBeenCalled();
      expect(stop).not.toHaveBeenCalled();
      expect(player.presentation).toBe("bar");
      expect(viewer.entry).toBeNull();
      expect(backend.acknowledgements).toMatchObject([{ id: 25, accepted: false }]);
    } finally {
      syncDraft.pending = false;
      syncDraft.discard = null;
      player.owner = "";
      player.presentation = "off";
    }
  });

  it("does not accept the file when switching to its account fails", async () => {
    backend.state.account = "b";
    drive.status = status("b");
    backend.answers.set("SwitchViewerAccount", () => Promise.reject(new Error("account unavailable")));
    await restoreViewer(request(24), 24);
    expect(drive.status?.accountId).toBe("b");
    expect(viewer.entry).toBeNull();
    expect(backend.acknowledgements).toEqual([{ id: 24, accepted: false, account: "b", file: "", route: "files" }]);
  });
});
