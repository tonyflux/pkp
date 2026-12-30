import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { Account, DriveStatus, Entry, RecentPlay, SignInResult } from "../bindings/github.com/tonyflux/pkp/internal/services";

const device = vi.hoisted(() => ({ finish: vi.fn(), recover: vi.fn(), switch: vi.fn(), save: vi.fn(), status: vi.fn(), accounts: vi.fn(), quota: vi.fn() }));
const backend = vi.hoisted(() => ({ state: vi.fn(), sync: vi.fn(), position: vi.fn(), local: vi.fn(), play: vi.fn(), resume: vi.fn(), speed: vi.fn(), stop: vi.fn(), toggle: vi.fn(), track: vi.fn(), queue: vi.fn(), open: vi.fn(), close: vi.fn(), seek: vi.fn(), listeners: new Map<string, (event: { data: unknown }) => void>() }));
vi.mock("@wailsio/runtime", () => ({
  Events: { On: (name: string, handler: (event: { data: unknown }) => void) => { backend.listeners.set(name, handler); return () => {}; }, Emit: vi.fn(async () => false) },
  Window: { Get: () => ({}) }, Browser: {}, Clipboard: {}, Dialogs: {},
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => {
  const service = new Proxy({}, { get: () => vi.fn().mockResolvedValue(null) });
  return {
    DriveService: new Proxy({
      Status: device.status, Accounts: device.accounts, FinishQRSignIn: device.finish, RecoverSignIn: device.recover,
      SwitchAccount: device.switch, SavePlayback: device.save, Quota: device.quota,
      PlaybackPosition: backend.position, LocalPlaybackPosition: backend.local, SyncPlaybackHistory: backend.sync,
      MediaLibraryHistory: async (owner: string) => owner === "a" ? [record("one", 120)] : [],
      PlayFileAtSpeed: backend.play, ResumeFileAtSpeed: backend.resume,
      PlayShortcut: backend.track, ShortcutPlaylist: backend.queue,
    }, { get: (target, name) => Reflect.get(target, name) ?? vi.fn().mockResolvedValue(null) }),
    PlayerService: new Proxy({ State: backend.state, SetSpeed: backend.speed, StopPlayback: backend.stop, TogglePause: backend.toggle, OpenWindow: backend.open, CloseWindow: backend.close, SeekTo: backend.seek }, { get: (target, key) => Reflect.get(target, key) ?? vi.fn().mockResolvedValue(undefined) }),
    AppLockService: service, AppearanceService: service, EdgeDockService: service, ExternalOpenService: service, MenuBarService: service, NotifyService: service, TelemetryService: service,
  };
});

import PlaybackResumePrompt from "./components/PlaybackResumePrompt.vue";
import { dropAccountMediaLibrary, groupLibrary, mediaLibrary } from "./medialibrary";
import PlaybackResumeToast from "./components/PlaybackResumeToast.vue";
import { recordSpeed, setRememberSpeed, setResumePolicy } from "./playbackprefs";
import { usePlayerKeys } from "./transport";
import { accounts, answerResumePrompt, appLock, bootstrap, bootstrapPlayerWindow, clearPlayHistory, drive, finishDeviceSignIn, forgetPlay, loadAccounts, play, playAt, playbackRoaming, player, playerCommands, popOut, refreshRoamedPlays, resumePrompt, resumePromptInPlayer, resumeToast, returnToMain, stopPlayback, switchAccount, ui } from "./store";
const account = (id: string) => ({ id, label: id, login: `${id}@example.com`, needsPassword: false } as Account);
const file = (id: string, owner = "a") => ({ id, name: `${id}.mp4`, account: owner, category: "video", playable: true, folder: false, duration: 120 } as unknown as Entry);
const record = (id: string, position = 40, duration = 120) => ({ fileId: id, name: `${id}.mp4`, position, duration, thumbnail: "", playedAt: "2026-10-22T08:00:00Z", available: true, local: true } as RecentPlay);
let windowID = 0;
let app: App | undefined;
let host: HTMLElement | undefined;
const keys = usePlayerKeys({ fullscreen: () => {}, screenshot: () => {}, escape: () => false });
function gate<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}
async function bootEvents() {
  await bootstrap();
  accounts.list = [account("a"), account("b")];
  drive.status = { accountId: "a", configured: true } as DriveStatus;
}

beforeEach(() => {
  vi.resetAllMocks();
  device.status.mockResolvedValue({ configured: false, accountId: "a", needsPassword: false });
  device.accounts.mockResolvedValue(null);
  device.quota.mockResolvedValue(null);
  playbackRoaming.clear();
  backend.state.mockImplementation(async () => ({ ...player.state }));
  backend.position.mockResolvedValue(null);
  backend.track.mockImplementation(async (_owner, _file, _folder, _kind, position) => {
    player.state.position = position;
    return ++player.state.playId;
  });
  backend.local.mockResolvedValue(null);
  backend.play.mockResolvedValue("url");
  backend.resume.mockResolvedValue("url");
  backend.speed.mockResolvedValue(undefined);
  backend.stop.mockResolvedValue(undefined);
  backend.open.mockResolvedValue(++windowID);
  backend.close.mockResolvedValue(undefined);
  accounts.list = [account("a"), account("b")];
  accounts.switching = ""; accounts.keepPlaying = false;
  drive.status = { accountId: "a", configured: true } as DriveStatus;
  player.presentation = "off"; player.owner = ""; player.playlist = []; player.index = -1;
  player.stopOnClose = false;
  player.resumeNotice = null;
  player.state = { ...player.state, sequence: 0, playId: 0, loadId: 0, running: true, paused: false, loading: false, eof: false, error: "", seeking: false, speed: 1, position: 0, duration: 120 };
  ui.route = "files"; ui.fullscreen = false;
  player.mode = "sequential";
  setResumePolicy("ask"); setRememberSpeed(false, 1);
});

afterEach(() => {
  player.resumeNotice = null;
  appLock.state = null;
  vi.useRealTimers();
  answerResumePrompt("cancel");
  app?.unmount(); app = undefined; host?.remove(); host = undefined;
  setResumePolicy("ask"); setRememberSpeed(false, 1);
  accounts.keepPlaying = false;
});

it("does not mix a new track's clock with the previous track, even when a snapshot arrives late", async () => {
  await bootEvents();
  const state = backend.listeners.get("player:state")!;
  const progress = backend.listeners.get("player:progress")!;
  const read = gate<typeof player.state>();
  backend.state.mockReturnValueOnce(read.promise);
  state({ data: { ...player.state, source: "first", sequence: 3, eof: false } });
  const sample = { base: 5, sequence: 6, position: 15, cacheSeconds: 7, cacheSpeed: 35, bufferPercent: 50 };
  progress({ data: sample });
  progress({ data: { ...sample, sequence: 7, position: 20 } });
  expect(player.state.position).toBe(0);
  expect(backend.state).toHaveBeenCalledOnce();
  state({ data: { ...player.state, source: "second", sequence: 5, paused: true } });
  expect(player.state).toMatchObject({ source: "second", paused: true, position: 20, cacheSeconds: 7 });
  read.resolve({ ...player.state, sequence: 6, position: 15 });
  await read.promise;
  progress({ data: sample });
  expect(player.state.position).toBe(20);
  const quality = player.state.quality;
  progress({ data: { ...sample, sequence: 8, position: 0, cacheSpeed: 0 } });
  expect(player.state).toMatchObject({ position: 0, cacheSpeed: 0, paused: true });
  expect(player.state.quality).toBe(quality);
});

it("catches up on a missed close at reopen without replaying sign-in or older events", async () => {
  await bootEvents();
  const epoch = accounts.signInEpoch + 1;
  backend.listeners.get("menubar:open")!({ data: epoch });
  backend.listeners.get("menubar:open")!({ data: epoch - 1 });
  expect(accounts.signInEpoch).toBe(epoch);
  expect(device.finish).not.toHaveBeenCalled();
});

it("preserves an expired receipt instead of accepting the shortcut owner", async () => {
  await bootEvents();
  const shortcut = vi.fn();
  accounts.dialog = { kind: "signin", account: "b", shortcut };
  device.finish.mockRejectedValue(new Error("reply lost"));
  device.recover.mockResolvedValue({ failure: "credentials", message: "expired" });
  expect(await finishDeviceSignIn("grant", 2)).toMatchObject({ failure: "credentials", message: "expired" });
  expect(drive.status?.accountId).toBe("a");
  expect(accounts.dialog?.kind).toBe("signin");
  expect(shortcut).not.toHaveBeenCalled();
  accounts.dialog = null;
});

it("keeps the vault warning visible when recovering an otherwise successful login", async () => {
  await bootEvents();
  const status = { accountId: "b", configured: true } as DriveStatus;
  device.finish.mockRejectedValue(new Error("reply lost"));
  device.recover.mockResolvedValue({ account: account("b"), status, failure: "", message: "vault unavailable" });
  device.accounts.mockResolvedValue([account("a"), account("b")]);
  device.status.mockResolvedValue(status);
  await finishDeviceSignIn("grant", 1);
  expect(drive.status?.accountId).toBe("b");
  expect(ui.message).toBe("vault unavailable");
  expect(ui.messageTone).toBe("error");
});

it("replays an unrelated account change if device sign-in is refused", async () => {
  await bootEvents();
  const result = gate<SignInResult>();
  device.finish.mockReturnValue(result.promise);
  device.accounts.mockResolvedValue([account("a")]);
  const request = finishDeviceSignIn("device", 1);
  backend.listeners.get("drive:accounts")!({ data: null });
  result.resolve({ failure: "mismatch" } as SignInResult);
  await request;
  expect(accounts.list.map(a => a.id)).toEqual(["a"]);
});

it.each(["blocked", "failed"])("reconciles session expiry after a %s read during login", async phase => {
  await bootEvents();
  drive.entries = [file("private")];
  const result = gate<SignInResult>();
  device.finish.mockReturnValue(result.promise);
  device.accounts.mockResolvedValue([{ ...account("a"), needsPassword: true }]);
  device.status.mockResolvedValue({ accountId: "a", configured: false, needsPassword: true });
  const request = finishDeviceSignIn("device", 1);
  backend.listeners.get("drive:accounts")!({ data: null });
  if (phase === "failed") device.status.mockRejectedValueOnce(new Error("offline"));
  await loadAccounts();
  expect(drive.status?.configured).toBe(true);
  result.resolve({ failure: "mismatch" } as SignInResult);
  await request;
  expect(drive.status?.needsPassword).toBe(true);
  expect(drive.entries).toEqual([]);
});

it("does not let an older account read overwrite a newer expiry event", async () => {
  await bootEvents();
  const stale = gate<DriveStatus>();
  device.accounts.mockResolvedValueOnce([account("a")]).mockResolvedValue([{ ...account("a"), needsPassword: true }]);
  device.status.mockReturnValueOnce(stale.promise).mockResolvedValue({ accountId: "a", configured: false, needsPassword: true });
  const first = loadAccounts();
  backend.listeners.get("drive:accounts")!({ data: null });
  await vi.waitFor(() => expect(drive.status?.needsPassword).toBe(true));
  stale.resolve({ accountId: "a", configured: true } as DriveStatus);
  await first;
  expect(drive.status?.configured).toBe(false);
  expect(accounts.list[0].needsPassword).toBe(true);
});

it.each([false, true])("settles playback once when the account event beats the device receipt (keep=%s)", async keep => {
  await bootEvents();
  accounts.keepPlaying = keep;
  accounts.dialog = { kind: "signin", account: "" };
  Object.assign(player, { owner: "a", presentation: "bar", playlist: [file("one")], index: 0 });
  const result = gate<SignInResult>();
  const status = { accountId: "b", configured: true } as DriveStatus;
  device.finish.mockReturnValue(result.promise);
  device.status.mockResolvedValue(status);
  device.accounts.mockClear().mockResolvedValue([account("a"), account("b")]);
  device.save.mockResolvedValue(true);
  const signingIn = finishDeviceSignIn("device", 1);
  backend.listeners.get("drive:accounts")!({ data: null });
  await nextTick(); await nextTick();
  expect(drive.status?.accountId).toBe("a");
  result.resolve({ status, account: account("b"), failure: "", message: "", existed: false });
  await signingIn;
  expect(drive.status?.accountId).toBe("b");
  expect(accounts.dialog).toBeNull();
  expect(device.accounts).toHaveBeenCalledOnce();
  expect(device.quota).toHaveBeenCalledOnce();
  expect(device.save).toHaveBeenCalledTimes(keep ? 0 : 1);
  expect(backend.stop).toHaveBeenCalledTimes(keep ? 0 : 1);
  expect(player.presentation).toBe(keep ? "bar" : "off");
});

it.each(["commit", "playback"])("keeps C selected when it overtakes B during %s", async phase => {
  await bootEvents();
  accounts.dialog = { kind: "signin", account: "" };
  Object.assign(player, { owner: "a", presentation: "bar", playlist: [file("one")], index: 0 });
  const saved = gate<boolean>();
  const result = gate<SignInResult>();
  const receipt = { status: { accountId: "b", configured: true }, account: account("b"), existed: false, failure: "" } as SignInResult;
  const final = { accountId: "c", configured: true } as DriveStatus;
  device.finish.mockReturnValue(result.promise);
  device.save.mockReturnValue(saved.promise);
  device.switch.mockResolvedValue(final);
  device.status.mockResolvedValue(final);
  device.accounts.mockResolvedValue([account("a"), account("b"), account("c")]);
  const login = finishDeviceSignIn("grant", 2);
  if (phase === "playback") {
    result.resolve(receipt);
    await vi.waitFor(() => expect(device.save).toHaveBeenCalledOnce());
    expect(accounts.switching).toBe("b");
    expect(accounts.dialog).toBeNull();
  }
  const next = switchAccount("c");
  await vi.waitFor(() => expect(accounts.switching).toBe("c"));
  if (phase === "commit") {
    expect(device.switch).not.toHaveBeenCalled();
    result.resolve(receipt);
  }
  await vi.waitFor(() => expect(device.switch).toHaveBeenCalledWith("c"));
  saved.resolve(true);
  await login;
  expect(await next).toBe(true);
  expect(drive.status?.accountId).toBe("c");
  expect(device.save).toHaveBeenCalledOnce();
  expect(backend.stop).toHaveBeenCalledOnce();
  expect(accounts.switching).toBe("");
  expect(accounts.dialog).toBeNull();
});

it("settles playback on the committed account if a newer switch fails", async () => {
  await bootEvents();
  accounts.dialog = { kind: "signin", account: "" };
  Object.assign(player, { owner: "a", presentation: "bar", playlist: [file("one")], index: 0 });
  const result = gate<SignInResult>();
  const status = { accountId: "b", configured: true } as DriveStatus;
  device.finish.mockReturnValue(result.promise);
  device.switch.mockRejectedValue(new Error("missing C"));
  device.accounts.mockResolvedValue([account("a"), account("b")]);
  device.status.mockResolvedValue(status);
  const login = finishDeviceSignIn("grant", 3);
  const next = switchAccount("c");
  await vi.waitFor(() => expect(accounts.switching).toBe("c"));
  result.resolve({ status, account: account("b"), failure: "", message: "", existed: false });
  await login;
  expect(await next).toBe(false);
  expect(drive.status?.accountId).toBe("b");
  expect(device.save).toHaveBeenCalledOnce();
  expect(backend.stop).toHaveBeenCalledOnce();
});

it.each([false, true])("recovers the committed receipt without repeating sign-in (shortcut=%s)", async shortcut => {
  await bootEvents();
  const resume = vi.fn();
  accounts.dialog = { kind: "signin", account: shortcut ? "b" : "", shortcut: shortcut ? resume : undefined };
  Object.assign(player, { owner: "a", presentation: "bar", playlist: [file("one")], index: 0 });
  const status = { accountId: shortcut ? "a" : "b", configured: true } as DriveStatus;
  device.status.mockResolvedValue(status);
  device.accounts.mockResolvedValue([account("a"), account("b")]);
  device.finish.mockRejectedValue(new Error("lost IPC response"));
  device.recover.mockResolvedValue({ account: account("b"), status, failure: "", existed: shortcut });
  const request = finishDeviceSignIn("grant", 2);
  if (!shortcut) backend.listeners.get("drive:accounts")!({ data: null });
  expect((await request).failure).toBe("");
  expect(device.finish).toHaveBeenCalledExactlyOnceWith("grant");
  expect(device.recover).toHaveBeenCalledExactlyOnceWith(2);
  expect(drive.status?.accountId).toBe(status.accountId);
  expect(accounts.dialog).toBeNull();
  expect(device.save).toHaveBeenCalledTimes(shortcut ? 0 : 1);
  expect(backend.stop).toHaveBeenCalledTimes(shortcut ? 0 : 1);
  if (shortcut) expect(resume).toHaveBeenCalledExactlyOnceWith(true);
});

describe("manual playback resume policy", () => {
  it.each(["timeout", "failure", "no local position", "joined failure"])("marks a provisional shortcut after roaming %s", async reason => {
    vi.useFakeTimers();
    accounts.list[0].roaming = true;
    const late = gate<{ historyChanged: boolean }>();
    if (reason === "timeout") backend.sync.mockReturnValue(late.promise);
    else if (reason === "joined failure") playbackRoaming.set("a", { checked: 0, active: Promise.resolve(false) });
    else backend.sync.mockRejectedValue(new Error("unavailable"));
    if (reason !== "no local position") backend.position.mockResolvedValue(record("one"));
    backend.queue.mockResolvedValue([]);
    const opening = play({ ...file("one"), parentId: "folder", shortcut: true });
    await vi.advanceTimersByTimeAsync(2500);
    expect(await opening).toBe("opened");
    expect(backend.track).toHaveBeenCalledWith("a", "one", "folder", "video", reason === "no local position" ? 0 : 40, 1, true);
    expect(resumePrompt.value).toBeNull();
    late.resolve({ historyChanged: true });
    await vi.advanceTimersByTimeAsync(0);
    expect(backend.track).toHaveBeenCalledOnce();
  });

  it.each(["shortcut", "resume"])("checks for progress published right after a successful sync before %s", async kind => {
    accounts.list[0].roaming = true;
    playbackRoaming.set("a", { checked: Date.now() - 5000 });
    let position = 10;
    backend.sync.mockImplementation(async () => { position = 45; return { historyChanged: true }; });
    backend.position.mockImplementation(async () => record("one", position));
    backend.queue.mockResolvedValue([]);
    if (kind === "shortcut") {
      await play({ ...file("one"), parentId: "folder", shortcut: true });
      expect(backend.track).toHaveBeenCalledWith("a", "one", "folder", "video", 45, 1, false);
    } else {
      await play(file("one"), undefined, "resume");
      expect(backend.resume).toHaveBeenCalledWith("a", "one", 45, 1, false);
    }
  });

  it.each(["published", "stalled", "superseded", "expired"])("does not treat a sync begun before playback as confirmation: %s", async scenario => {
    vi.useFakeTimers();
    accounts.list[0].roaming = true;
    const earlier = gate<boolean>();
    const state = { checked: 0, active: undefined as Promise<boolean> | undefined };
    state.active = earlier.promise.finally(() => { state.active = undefined; });
    playbackRoaming.set("a", state);
    let position = 10;
    backend.position.mockImplementation(async () => record("one", position));
    backend.sync.mockImplementation(async () => {
      if (scenario === "stalled") return gate<{historyChanged: boolean}>().promise;
      position = 45;
      return {historyChanged: true};
    });
    const opening = play(file("one"), undefined, "resume");
    await vi.advanceTimersByTimeAsync(2000);
    expect(backend.sync).not.toHaveBeenCalled();
    if (scenario === "expired") {
      await vi.advanceTimersByTimeAsync(501);
      expect(await opening).toBe("opened");
      expect(backend.resume).toHaveBeenCalledExactlyOnceWith("a", "one", 10, 1, true);
      earlier.resolve(true);
      await vi.advanceTimersByTimeAsync(0);
      expect(backend.sync).not.toHaveBeenCalled();
      return;
    }
    if (scenario === "superseded") await stopPlayback();
    earlier.resolve(true);
    await vi.advanceTimersByTimeAsync(499);
    if (scenario === "stalled") expect(backend.resume).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    if (scenario === "superseded") {
      expect(await opening).toBe("cancelled");
      expect(backend.sync).not.toHaveBeenCalled();
    } else {
      expect(await opening).toBe("opened");
      expect(backend.sync).toHaveBeenCalledExactlyOnceWith("a");
      expect(backend.resume).toHaveBeenCalledExactlyOnceWith("a", "one", scenario === "stalled" ? 10 : 45, 1, scenario === "stalled");
    }
  });

  it.each(["roamed", "new sync", "restart"])("revalidates a pending resume answer without a second prompt: %s", async scenario => {
    accounts.list[0].roaming = true;
    backend.sync.mockResolvedValue({historyChanged: false});
    backend.position.mockResolvedValueOnce(record("one", 40)).mockResolvedValue(record("one", 12));
    const opening = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(40));
    if (scenario === "roamed") refreshRoamedPlays("a", {historyChanged: true});
    answerResumePrompt(scenario === "restart" ? "start" : "resume");
    expect(await opening).toBe("opened");
    expect(resumePrompt.value).toBeNull();
    if (scenario === "restart") {
      expect(backend.sync).toHaveBeenCalledOnce();
      expect(backend.play).toHaveBeenCalledExactlyOnceWith("a", "one", 1);
    } else {
      expect(backend.sync).toHaveBeenCalledTimes(2);
      expect(backend.resume).toHaveBeenCalledExactlyOnceWith("a", "one", 12, 1, false);
    }
  });

  it("uses the new local landing when a roaming update arrives during the offline prompt", async () => {
    backend.position.mockRejectedValue(new Error("offline"));
    backend.local.mockResolvedValueOnce(record("one", 40)).mockResolvedValue(record("one", 63));
    const opening = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(40));
    refreshRoamedPlays("a", {historyChanged: true});
    answerResumePrompt("resume");
    expect(await opening).toBe("opened");
    expect(backend.resume).toHaveBeenCalledExactlyOnceWith("a", "one", 63, 1, true);
  });

  it("protects an inferred zero on a roaming drive without making deliberate restarts provisional", async () => {
    accounts.list[0].roaming = true;
    backend.sync.mockResolvedValue({ historyChanged: false });
    await play(file("one"));
    expect(backend.resume).toHaveBeenCalledExactlyOnceWith("a", "one", 0, 1, true);
    await play(file("one"), undefined, "start");
    expect(backend.play).toHaveBeenCalledExactlyOnceWith("a", "one", 1);
  });

  it("does not promote a cached position when the fresh owner check fails", async () => {
    accounts.list[0].roaming = true;
    playbackRoaming.set("a", { checked: Date.now() });
    backend.sync.mockRejectedValue(new Error("offline"));
    backend.position.mockResolvedValue(record("one", 10));
    await play(file("one"), undefined, "resume");
    expect(backend.resume).toHaveBeenCalledWith("a", "one", 10, 1, true);
  });

  it("keeps both regular playback and automatic queue advances provisional on roaming errors", async () => {
    accounts.list[0].roaming = true;
    backend.sync.mockRejectedValue(new Error("offline"));
    setResumePolicy("auto");
    backend.position.mockResolvedValueOnce(record("one"));
    expect(await play(file("one"), [file("one"), file("two")])).toBe("opened");
    expect(backend.resume).toHaveBeenCalledWith("a", "one", 40, 1, true);
    await playAt(1, true);
    expect(backend.resume).toHaveBeenLastCalledWith("a", "two", 0, 1, true);
    expect(backend.play).not.toHaveBeenCalled();
  });

  it.each(["clear", "forget", "other file", "other account", "progress"])("invalidates only matching open prompts after a remote %s", async action => {
    backend.position.mockResolvedValue(record("one"));
    const opening = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(40));
    refreshRoamedPlays(action === "other account" ? "b" : "a", {
      historyChanged: true, clearedAt: action === "clear" ? "2026-10-22T08:00:00Z" : undefined, forgotten: action === "progress" ? [] : [action === "other file" ? "two" : "one"],
    });
    const revoked = action === "clear" || action === "forget";
    expect(!!resumePrompt.value).toBe(!revoked);
    answerResumePrompt("resume");
    expect(await opening).toBe(revoked ? "cancelled" : "opened");
    expect(backend.resume).toHaveBeenCalledTimes(revoked ? 0 : 1);
  });

  it.each(["prompt", "lookup"])("compares a delayed clear with the exact replay time during %s", async phase => {
    const pos = gate<RecentPlay>();
    backend.position.mockReturnValueOnce(pos.promise);
    const opening = play(file("one"));
    const replay = { ...record("one"), playedAt: "2026-10-22T08:00:00.100000001Z" };
    if (phase === "prompt") {
      pos.resolve(replay);
      await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(40));
    } else await vi.waitFor(() => expect(backend.position).toHaveBeenCalledOnce());
    refreshRoamedPlays("a", { historyChanged: true, clearedAt: "2026-10-22T08:00:00.1Z" });
    if (phase === "lookup") pos.resolve(replay);
    await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(40));
    refreshRoamedPlays("a", { historyChanged: true, clearedAt: replay.playedAt });
    expect(await opening).toBe("cancelled");
    expect(backend.resume).not.toHaveBeenCalled();
  });

  it("does not open a stale lookup when a newer clear arrives first", async () => {
    const pos = gate<RecentPlay>();
    backend.position.mockReturnValueOnce(pos.promise);
    const opening = play({ ...file("one"), shortcut: true });
    await vi.waitFor(() => expect(backend.position).toHaveBeenCalledOnce());
    refreshRoamedPlays("a", { historyChanged: true, clearedAt: "2026-10-22T08:00:01Z" });
    refreshRoamedPlays("a", { historyChanged: true, clearedAt: "2026-10-22T07:59:59Z" });
    pos.resolve(record("one"));
    expect(await opening).toBe("cancelled");
    expect(backend.track).not.toHaveBeenCalled();
  });

  it.each(["already pending", "while locked", "disabled"])('resumes a background owner save on unlock: %s', async state => {
    await bootEvents();
    vi.useFakeTimers();
    accounts.list[1].roaming = true;
    backend.sync.mockResolvedValue({ historyChanged: false });
    const emit = () => backend.listeners.get("personal:plays")!({ data: "b" });
    if (state === "already pending") emit();
    appLock.state = { locked: true } as NonNullable<typeof appLock.state>;
    if (state !== "already pending") emit();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(backend.sync).not.toHaveBeenCalled();
    if (state === "disabled") accounts.list[1].roaming = false;
    appLock.state.locked = false;
    await vi.advanceTimersByTimeAsync(0);
    expect(backend.sync.mock.calls).toEqual(state === "disabled" ? [] : [["b"]]);
  });

  it("discards a recent history-only success after an unsuccessful background refresh", async () => {
    await bootEvents();
    vi.useFakeTimers();
    accounts.list[1].roaming = true;
    backend.sync.mockResolvedValueOnce({ historyChanged: false }).mockRejectedValue(new Error("offline"));
    backend.queue.mockResolvedValue([]);
    const shortcut = { ...file("one", "b"), parentId: "folder", shortcut: true };
    await play(shortcut);
    await stopPlayback();
    await vi.advanceTimersByTimeAsync(500);
    await play(shortcut);
    expect(backend.track).toHaveBeenLastCalledWith("b", "one", "folder", "video", 0, 1, true);
    expect(backend.sync).toHaveBeenCalledTimes(3);
  });

  it("revokes a background queue's in-flight position read, not a different owner's", async () => {
    const pos = gate<RecentPlay>();
    backend.position.mockReturnValueOnce(pos.promise);
    player.playlist = [file("one"), file("two", "b")]; player.index = 0; player.owner = "a"; player.presentation = "window";
    const opening = playAt(1, true);
    await vi.waitFor(() => expect(backend.position).toHaveBeenCalledWith("b", "two"));
    refreshRoamedPlays("b", { historyChanged: true, forgotten: ["two"] });
    pos.resolve(record("two"));
    await opening;
    expect(player.index).toBe(0);
    expect(backend.resume).not.toHaveBeenCalled();
  });

  it("asks before replacing playback and resumes only when chosen", async () => {
    backend.position.mockResolvedValue(record("one"));
    const request = play(file("one"), [file("one")]);
    await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(40));
    expect(player.presentation).toBe("off");
    expect(backend.play).not.toHaveBeenCalled();
    host = document.createElement("div"); document.body.append(host);
    app = createApp(PlaybackResumePrompt); app.mount(host); await nextTick();
    expect(document.body.textContent).toContain("上次播放至 0:40");
    Array.from(document.querySelectorAll<HTMLButtonElement>("button")).find((button) => button.textContent?.trim() === "继续播放")!.click();
    expect(await request).toBe("opened");
    expect(backend.position).toHaveBeenCalledWith("a", "one");
    expect(backend.resume).toHaveBeenCalledWith("a", "one", 40, 1, false);
    expect(backend.speed).not.toHaveBeenCalled();
  });

  it("supports start, cancel, automatic, explicit continue and finished records", async () => {
    backend.position.mockResolvedValue(record("one"));
    let request = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value).not.toBeNull());
    answerResumePrompt("cancel");
    expect(await request).toBe("cancelled");
    expect(backend.play).not.toHaveBeenCalled();
    request = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value).not.toBeNull());
    answerResumePrompt("start");
    expect(await request).toBe("opened");
    expect(backend.play).toHaveBeenLastCalledWith("a", "one", 1);
    setResumePolicy("auto");
    expect(await play(file("one"))).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 40, 1, false);
    setResumePolicy("start");
    backend.position.mockClear();
    expect(await play(file("one"))).toBe("opened");
    expect(backend.position).not.toHaveBeenCalled();
    backend.position.mockResolvedValue(record("one", 118));
    setResumePolicy("auto");
    expect(await play(file("one"))).toBe("opened");
    expect(backend.play).toHaveBeenLastCalledWith("a", "one", 1);
    backend.position.mockClear();
    backend.resume.mockClear();
    backend.position.mockResolvedValue(record("one", 55));
    await play(file("one"), [file("one")], "resume");
    expect(backend.position).toHaveBeenCalledWith("a", "one");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 55, 1, false);
    backend.position.mockResolvedValue(record("one", 60, 0));
    expect(await play(file("one"))).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 60, 1, false);
  });

  it("does not silently discard progress on lookup failure and permits retry or local progress", async () => {
    backend.position.mockRejectedValueOnce(new Error("offline")).mockResolvedValue(record("one", 50));
    backend.local.mockResolvedValue(record("one", 30));
    const request = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    expect(resumePrompt.value?.position).toBe(30);
    expect(backend.play).not.toHaveBeenCalled();
    answerResumePrompt("retry");
    await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(50));
    answerResumePrompt("resume");
    expect(await request).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 50, 1, false);
    backend.position.mockRejectedValueOnce(new Error("offline"));
    player.presentation = "off"; player.owner = ""; player.playlist = []; player.index = -1;
    const localRequest = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    answerResumePrompt("resume");
    expect(await localRequest).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 30, 1, true);
    backend.position.mockRejectedValueOnce(new Error("offline"));
    player.state = { ...player.state, position: 65, duration: 120, loading: false, paused: true };
    backend.local.mockResolvedValue(record("one", 82));
    const currentRequest = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    expect(resumePrompt.value?.position).toBe(82);
    answerResumePrompt("resume");
    expect(await currentRequest).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 82, 1, true);
  });

  it("uses each queue item's owner and invalidates pending prompts when superseded", async () => {
    const a = file("one", "a"), b = file("two", "b");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "immersive";
    backend.position.mockResolvedValue(record("two"));
    const first = playAt(1, false, true);
    await vi.waitFor(() => expect(resumePrompt.value?.name).toBe("two.mp4"));
    expect(backend.position).toHaveBeenCalledWith("b", "two");
    expect(resumePromptInPlayer.value).toBe(false);
    const next = playAt(0, true);
    await Promise.all([first, next]);
    expect(resumePrompt.value).toBeNull();
    expect(backend.resume).not.toHaveBeenCalled();
    expect(backend.play).toHaveBeenLastCalledWith("a", "one", 1);
  });

  it.each([[40, 40], [118, 0], [0, 0]])("opens shortcut at %i as %i without a prompt", async (position, expected) => {
    await bootEvents();
    backend.position.mockResolvedValue(record("one", position));
    backend.queue.mockResolvedValue([]);
    expect(await play({ ...file("one"), parentId: "folder", shortcut: true })).toBe("opened");
    expect(resumePrompt.value).toBeNull();
    expect(backend.track).toHaveBeenCalledWith("a", "one", "folder", "video", expected, 1, false);
  });

  it.each(["video", "audio"])("resumes a %s shortcut without a modal, then seeks to zero without reopening", async category => {
    backend.position.mockResolvedValue(record("one"));
    backend.queue.mockResolvedValue([]);
    expect(await play({ ...file("one", "b"), category, parentId: "folder", shortcut: true })).toBe("opened");
    expect(backend.track).toHaveBeenCalledWith("b", "one", "folder", category, 40, 1, false);
    expect(resumePrompt.value).toBeNull();
    expect(player.presentation).toBe("window");
    expect(ui.route).toBe("files");
    host = document.createElement("div"); document.body.append(host);
    app = createApp(PlaybackResumeToast, { notice: resumeToast.value! }); app.mount(host);
    expect(host.textContent).toContain("已从 0:40 继续播放");
    const restart = host.querySelector("button")!;
    expect(restart.textContent).toBe("从头播放");
    restart.click();
    expect(backend.seek).toHaveBeenCalledWith(0);
    expect(resumeToast.value).toBeNull();
    expect(backend.track).toHaveBeenCalledTimes(1);
  });

  it("uses the owner's 48:15 local fallback without asking and gives six seconds after loading", async () => {
    vi.useFakeTimers();
    backend.position.mockRejectedValue(new Error("incomplete"));
    backend.local.mockResolvedValue(record("one", 2895, 6600));
    player.state.loading = true;
    await play({ ...file("one", "b"), parentId: "folder", shortcut: true });
    expect(backend.local).toHaveBeenCalledWith("b", "one");
    expect(backend.track).toHaveBeenCalledWith("b", "one", "folder", "video", 2895, 1, true);
    expect(resumePrompt.value).toBeNull();
    await vi.advanceTimersByTimeAsync(10000);
    expect(resumeToast.value).toBeNull();
    player.state.loading = false;
    await nextTick();
    expect(resumeToast.value?.position).toBe(2895);
    await vi.advanceTimersByTimeAsync(6000);
    expect(resumeToast.value).toBeNull();
  });

  it.each(["absent", "unavailable", "finished", "failed", "start", "confirmed none"])("starts a shortcut at zero without prompting for %s progress", async reason => {
    if (reason !== "confirmed none") backend.position.mockRejectedValue(new Error("incomplete"));
    if (reason === "failed") backend.local.mockRejectedValue(new Error("offline"));
    else if (reason === "unavailable") backend.local.mockResolvedValue({ ...record("one"), available: false });
    else if (reason === "finished") backend.local.mockResolvedValue(record("one", 119));
    else if (reason === "start") { setResumePolicy("start"); backend.position.mockResolvedValue(record("one")); }
    await play({ ...file("one"), parentId: "folder", shortcut: true });
    expect(backend.track).toHaveBeenCalledWith("a", "one", "folder", "video", 0, 1, reason !== "start" && reason !== "confirmed none");
    expect(resumePrompt.value).toBeNull();
    expect(resumeToast.value).toBeNull();
  });

  it("ignores a failed previous play even on same-file replay, but cancels on the new play's error", async () => {
    await bootEvents();
    vi.useFakeTimers();
    backend.position.mockResolvedValue(record("one"));
    backend.queue.mockResolvedValue([]);
    backend.track.mockResolvedValueOnce(73).mockResolvedValueOnce(81);
    const state = (playId: number, error = "", seeking = false) => backend.listeners.get("player:state")!({
      data: { ...player.state, playId, position: 40, error, seeking },
    });
    state(70, "playback failed");
    await play({ ...file("one"), shortcut: true });
    state(70);
    await vi.advanceTimersByTimeAsync(8000);
    expect(resumeToast.value).toBeNull();
    state(73, "", true);
    await nextTick();
    expect(resumeToast.value).toBeNull();
    state(73);
    await nextTick();
    expect(resumeToast.value?.id).toBe(73);
    state(70, "playback failed");
    await vi.advanceTimersByTimeAsync(5999);
    expect(resumeToast.value?.id).toBe(73);
    await vi.advanceTimersByTimeAsync(1);
    expect(resumeToast.value).toBeNull();
    await playAt(0);
    state(81, "playback failed");
    await nextTick();
    state(81);
    await nextTick();
    expect(player.resumeNotice).toBeNull();
  });

  it("does not cancel a pending shortcut when forgetting another file or clearing a different account", async () => {
    const lookup = gate<RecentPlay>();
    backend.position.mockReturnValueOnce(lookup.promise);
    backend.queue.mockResolvedValue([]);
    const pending = play({ ...file("one"), shortcut: true });
    await vi.waitFor(() => expect(backend.position).toHaveBeenCalledOnce());
    await forgetPlay(record("other"));
    lookup.resolve(record("one"));
    expect(await pending).toBe("opened");
    await stopPlayback();
    backend.position.mockResolvedValue(record("one"));
    await play({ ...file("one", "b"), shortcut: true });
    await clearPlayHistory();
    expect(resumeToast.value?.position).toBe(40);
  });

  it("drops stale restart clicks after moving to another shortcut track", async () => {
    await bootEvents();
    backend.position.mockResolvedValueOnce(record("one")).mockRejectedValueOnce(new Error("incomplete"));
    backend.local.mockResolvedValue(record("two", 60));
    backend.queue.mockResolvedValue([file("two")]);
    await play({ ...file("one"), parentId: "folder", shortcut: true });
    const previous = resumeToast.value!.id;
    await playAt(1, false, true);
    expect(resumePrompt.value).toBeNull();
    expect(resumeToast.value?.position).toBe(60);
    expect(backend.track).toHaveBeenLastCalledWith("a", "two", "folder", "video", 60, 1, true);
    const command = backend.listeners.get("player:command")!;
    command({ data: { name: "restart", promptId: previous } });
    expect(backend.seek).not.toHaveBeenCalled();
    command({ data: { name: "restart", promptId: resumeToast.value!.id } });
    expect(backend.seek).toHaveBeenCalledWith(0);
  });

  it("does not close the window inherited by a newer play while the first lookup is outstanding", async () => {
    const lookup = gate<RecentPlay>();
    backend.position.mockReturnValueOnce(lookup.promise);
    const first = play({ ...file("one"), shortcut: true });
    await vi.waitFor(() => expect(backend.position).toHaveBeenCalledOnce());
    const loading = gate<string>();
    backend.play.mockReturnValueOnce(loading.promise);
    const next = play(file("two"), [file("two")]);
    await vi.waitFor(() => expect(backend.play).toHaveBeenCalledOnce());
    lookup.resolve(record("one"));
    expect(await first).toBe("cancelled");
    expect(backend.close).not.toHaveBeenCalled();
    loading.resolve("url");
    expect(await next).toBe("opened");
    expect(player.presentation).toBe("window");
    expect(player.playlist[player.index].id).toBe("two");
  });

  it.each(["fail", "success"])("restores the old bar only for an uncommitted shortcut: %s", async action => {
    player.playlist = [file("old")]; player.owner = "a"; player.index = 0; player.presentation = "bar";
    backend.position.mockResolvedValue(record("one"));
    if (action === "fail") backend.track.mockRejectedValueOnce(new Error("offline"));
    const pending = play({ ...file("one"), shortcut: true });
    expect(await pending).toBe(action === "success" ? "opened" : "failed");
    expect(!!resumeToast.value).toBe(action === "success");
    expect(backend.open).toHaveBeenCalledTimes(1);
    expect(backend.close).toHaveBeenCalledTimes(action === "success" ? 0 : 1);
    expect(player.presentation).toBe(action === "success" ? "window" : "bar");
    expect(player.playlist[player.index].id).toBe(action === "success" ? "one" : "old");
  });

  it.each(["video", "audio"])("stops a shortcut %s on close and resumes only after the stop completes", async category => {
    await bootEvents();
    setResumePolicy("auto");
    const item = { ...file("one", "b"), category, parentId: "folder", shortcut: true };
    backend.queue.mockResolvedValue([]);
    expect(await play(item)).toBe("opened");
    const id = windowID;
    const stopped = gate<void>();
    backend.stop.mockReturnValueOnce(stopped.promise);
    backend.listeners.get("player:window-closed")!({ data: id });
    expect(backend.stop).toHaveBeenCalledOnce();
    backend.open.mockResolvedValue(++windowID);
    const reopen = play(item);
    expect(backend.position).toHaveBeenCalledOnce();
    backend.position.mockResolvedValue(record("one", 51));
    stopped.resolve();
    expect(await reopen).toBe("opened");
    expect(backend.position).toHaveBeenLastCalledWith("b", "one");
    expect(backend.track).toHaveBeenLastCalledWith("b", "one", "folder", category, 51, 1, false);
    backend.listeners.get("player:window-closed")!({ data: id });
    expect(player.presentation).toBe("window");
    expect(backend.stop).toHaveBeenCalledOnce();
    backend.listeners.get("player:window-closed")!({ data: windowID });
    await vi.waitFor(() => expect(player.presentation).toBe("off"));
    expect(player.playlist).toEqual([]);
    expect(player.owner).toBe("");
    expect(ui.route).toBe("files");
    expect(backend.close).not.toHaveBeenCalled();
  });

  it("keeps only the original restart time when returning from a shortcut window", async () => {
    await bootEvents();
    vi.useFakeTimers();
    backend.position.mockResolvedValue(record("one"));
    backend.queue.mockResolvedValue([]);
    await play({ ...file("one"), shortcut: true });
    await vi.advanceTimersByTimeAsync(4000);
    player.state.position = 44;
    await returnToMain();
    expect(player.presentation).toBe("immersive");
    expect(resumeToast.value?.position).toBe(40);
    await vi.advanceTimersByTimeAsync(2000);
    expect(resumeToast.value).toBeNull();
  });

  it("keeps a returned shortcut playing when a later manual popout closes", async () => {
    await bootEvents();
    backend.queue.mockResolvedValue([file("two")]);
    await play({ ...file("one"), shortcut: true });
    await playAt(1, true);
    expect(backend.track).toHaveBeenCalledTimes(2);
    backend.close.mockImplementationOnce(async () => backend.listeners.get("player:window-closed")!({ data: windowID }));
    await returnToMain();
    expect(player.presentation).toBe("immersive");
    expect(ui.route).toBe("player");
    backend.open.mockResolvedValue(++windowID);
    await popOut();
    backend.listeners.get("player:window-closed")!({ data: windowID });
    expect(player.presentation).toBe("bar");
    expect(player.playlist[player.index].id).toBe("two");
    expect(backend.stop).not.toHaveBeenCalled();
    expect(backend.track).toHaveBeenCalledTimes(2);
  });

  it("stops after advancing through a shortcut queue and cancels a pending local lookup", async () => {
    await bootEvents();
    backend.queue.mockResolvedValue([file("two"), file("z")]);
    await play({ ...file("one"), shortcut: true });
    await playAt(1, true);
    expect(player.playlist[player.index].id).toBe("two");
    const lookup = gate<RecentPlay>();
    backend.position.mockRejectedValueOnce(new Error("offline"));
    backend.local.mockReturnValueOnce(lookup.promise);
    const next = playAt(2, false, true);
    await vi.waitFor(() => expect(backend.local).toHaveBeenCalledOnce());
    backend.listeners.get("player:window-closed")!({ data: windowID });
    lookup.resolve(record("z"));
    await next;
    expect(resumeToast.value).toBeNull();
    await vi.waitFor(() => expect(player.presentation).toBe("off"));
    expect(resumePrompt.value).toBeNull();
    expect(backend.stop).toHaveBeenCalledOnce();
    expect(backend.track).toHaveBeenCalledTimes(2);
  });

  it("closes a shortcut during auto-next without restarting it or stopping the next explicit play", async () => {
    await bootEvents();
    backend.queue.mockResolvedValue([file("two")]);
    await play({ ...file("one"), shortcut: true });
    const next = gate<number>();
    backend.track.mockReturnValueOnce(next.promise);
    const advance = playAt(1, true);
    await vi.waitFor(() => expect(backend.track).toHaveBeenCalledTimes(2));
    backend.listeners.get("player:window-closed")!({ data: windowID });
    const fresh = play(file("three"), [file("three")]);
    next.resolve(2);
    await advance;
    expect(await fresh).toBe("opened");
    expect(backend.stop).toHaveBeenCalledOnce();
    expect(player.presentation).toBe("immersive");
    expect(player.playlist[player.index].id).toBe("three");
  });

  it("treats a close before window readiness as cancellation, not an opening error", async () => {
    await bootEvents();
    backend.open.mockResolvedValueOnce(0);
    expect(await play({ ...file("one"), shortcut: true })).toBe("cancelled");
    expect(player.presentation).toBe("off");
    expect(backend.track).not.toHaveBeenCalled();
    expect(backend.stop).not.toHaveBeenCalled();
  });

  it.each(["lookup", "reuse", "load"])("keeps the prior bar only if closing during %s hasn't replaced its track", async stage => {
    await bootEvents();
    player.playlist = [file("old")]; player.index = 0; player.owner = "a"; player.presentation = "bar";
    if (stage === "reuse") await popOut();
    const wait = gate<RecentPlay | number>();
    const call = stage === "load" ? backend.track : backend.position;
    call.mockReturnValueOnce(wait.promise);
    const pending = play({ ...file("one"), shortcut: true });
    await vi.waitFor(() => expect(call).toHaveBeenCalledOnce());
    backend.listeners.get("player:window-closed")!({ data: windowID });
    wait.resolve(stage === "load" ? 1 : record("one"));
    expect(await pending).toBe("cancelled");
    expect(resumePrompt.value).toBeNull();
    expect(player.presentation).toBe(stage === "load" ? "off" : "bar");
    expect(backend.stop).toHaveBeenCalledTimes(stage === "load" ? 1 : 0);
    if (stage !== "load") expect(player.playlist[player.index].id).toBe("old");
  });

  it("uses the last successful play, not the first opener, for a reused window", async () => {
    await bootEvents();
    backend.queue.mockResolvedValue([]);
    await play({ ...file("one"), shortcut: true });
    await play(file("two"), [file("two")]);
    backend.listeners.get("player:window-closed")!({ data: windowID });
    expect(player.presentation).toBe("bar");
    expect(player.playlist[player.index].id).toBe("two");
    expect(backend.stop).not.toHaveBeenCalled();
    backend.open.mockResolvedValue(++windowID);
    await popOut();
    await play({ ...file("three"), shortcut: true });
    backend.listeners.get("player:window-closed")!({ data: windowID });
    await vi.waitFor(() => expect(player.presentation).toBe("off"));
    expect(backend.stop).toHaveBeenCalledOnce();
  });

  it("stops an immersive replacement closed before the shortcut window becomes ready", async () => {
    await bootEvents();
    await play(file("old"));
    backend.open.mockResolvedValueOnce(0);
    expect(await play({ ...file("one"), shortcut: true })).toBe("cancelled");
    await vi.waitFor(() => expect(player.presentation).toBe("off"));
    expect(backend.stop).toHaveBeenCalledOnce();
    expect(ui.route).toBe("files");
  });

  it("cancels pending siblings on close and keeps the controls usable if stop fails", async () => {
    await bootEvents();
    const queue = gate<Entry[]>();
    const cancel = vi.fn();
    backend.queue.mockReturnValueOnce(Object.assign(queue.promise, { cancel }));
    await play({ ...file("one"), shortcut: true });
    backend.stop.mockRejectedValueOnce(new Error("无法停止播放"));
    backend.listeners.get("player:window-closed")!({ data: windowID });
    await vi.waitFor(() => expect(player.presentation).toBe("bar"));
    expect(player.playlist[player.index].id).toBe("one");
    expect(ui.message).toContain("无法停止播放");
    await stopPlayback();
    expect(cancel).toHaveBeenCalledOnce();
    queue.resolve([file("two")]);
    await nextTick();
    expect(player.presentation).toBe("off");
    expect(player.playlist).toEqual([]);
  });

  it("waits for an existing player to be restored before resuming and ignores a stale close", async () => {
    await bootEvents();
    player.playlist = [file("old")]; player.owner = "a"; player.index = 0; player.presentation = "window";
    const restored = gate<number>();
    backend.open.mockReturnValueOnce(restored.promise);
    backend.position.mockResolvedValue(record("one"));
    const pending = play({ ...file("one"), category: "audio", shortcut: true });
    await nextTick();
    expect(resumePrompt.value).toBeNull();
    expect(backend.open).toHaveBeenCalledWith(false);
    expect(backend.track).not.toHaveBeenCalled();
    restored.resolve(windowID);
    expect(await pending).toBe("opened");
    backend.listeners.get("player:window-closed")!({ data: windowID - 1 });
    expect(resumeToast.value?.position).toBe(40);
    expect(resumePrompt.value).toBeNull();
    expect(player.presentation).toBe("window");
    expect(player.playlist[0].id).toBe("one");
    expect(backend.close).not.toHaveBeenCalled();
  });

  it("does not stop a newer play when closing the first window races with PLAY", async () => {
    await bootEvents();
    const opening = gate<number>(), stopping = gate<void>();
    backend.track.mockReturnValueOnce(opening.promise);
    backend.stop.mockReturnValueOnce(stopping.promise);
    const first = play({ ...file("one"), shortcut: true });
    await vi.waitFor(() => expect(backend.track).toHaveBeenCalledOnce());
    backend.listeners.get("player:window-closed")!({ data: windowID });
    const second = play(file("two"), [file("two")]);
    opening.resolve(1);
    await vi.waitFor(() => expect(backend.stop).toHaveBeenCalledOnce());
    expect(backend.play).not.toHaveBeenCalled();
    stopping.resolve();
    expect(await first).toBe("cancelled");
    expect(await second).toBe("opened");
    expect(player.playlist[player.index].id).toBe("two");
    expect(backend.stop).toHaveBeenCalledOnce();
  });

  it("stops a late first load if the shortcut player closed during PLAY", async () => {
    await bootEvents();
    const opening = gate<number>();
    backend.track.mockReturnValue(opening.promise);
    const request = play({ ...file("one"), shortcut: true });
    await vi.waitFor(() => expect(backend.track).toHaveBeenCalledOnce());
    backend.listeners.get("player:window-closed")!({ data: windowID });
    opening.resolve(1);
    expect(await request).toBe("cancelled");
    expect(backend.stop).toHaveBeenCalledOnce();
    expect(player.presentation).toBe("off");
    expect(backend.queue).not.toHaveBeenCalled();
  });

  it("routes a detached player's queue question to that window", async () => {
    const a = file("one", "a"), b = file("two", "a");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "window";
    backend.position.mockResolvedValue(record("two"));
    const request = playAt(1, false, true);
    await vi.waitFor(() => expect(resumePrompt.value?.name).toBe("two.mp4"));
    expect(resumePromptInPlayer.value).toBe(true);
    answerResumePrompt("resume");
    await request;
    expect(backend.resume).toHaveBeenCalledWith("a", "two", 40, 1, false);
  });

  it("routes an automatic detached-player history error to the player and resumes local progress", async () => {
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "window";
    backend.position.mockRejectedValue(new Error("offline"));
    backend.local.mockResolvedValue(record("two", 30));
    const request = playAt(1, true);
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    expect(resumePromptInPlayer.value).toBe(true);
    answerResumePrompt("resume");
    await request;
    expect(backend.resume).toHaveBeenCalledWith("a", "two", 30, 1, true);
  });

  it("keeps an already dispatched load in sync while the next question is cancelled", async () => {
    const a = file("one"), b = file("two"), c = file("three");
    player.playlist = [a, b, c]; player.index = 0; player.owner = "a"; player.presentation = "immersive";
    backend.position.mockImplementation(async (_owner: string, id: string) => id === "three" ? record(id) : null);
    const opening = gate<string>();
    backend.play.mockReturnValueOnce(opening.promise);
    const first = playAt(1);
    await vi.waitFor(() => expect(backend.play).toHaveBeenCalledWith("a", "two", 1));
    const next = playAt(2);
    expect(resumePrompt.value).toBeNull();
    opening.resolve("url");
    await vi.waitFor(() => expect(resumePrompt.value?.name).toBe("three.mp4"));
    expect(player.index).toBe(1);
    answerResumePrompt("cancel");
    await Promise.all([first, next]);
    expect(player.playlist[player.index].id).toBe("two");
    expect(backend.resume).not.toHaveBeenCalled();
  });

  it("waits for a pending native open before stopping", async () => {
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "immersive";
    const opening = gate<string>();
    backend.play.mockReturnValueOnce(opening.promise);
    const first = playAt(1);
    await vi.waitFor(() => expect(backend.play).toHaveBeenCalled());
    const stopping = stopPlayback();
    expect(backend.stop).not.toHaveBeenCalled();
    opening.resolve("url");
    await Promise.all([first, stopping]);
    expect(backend.stop).toHaveBeenCalledOnce();
    expect(player.presentation).toBe("off");
  });

  it("lets Space activate the resume dialog without invoking player shortcuts", async () => {
    backend.position.mockResolvedValue(record("one"));
    const request = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value).not.toBeNull());
    host = document.createElement("div"); document.body.append(host);
    app = createApp(PlaybackResumePrompt); app.mount(host); await nextTick();
    window.addEventListener("keydown", keys);
    const button = Array.from(document.querySelectorAll<HTMLButtonElement>("button")).find((item) => item.textContent?.trim() === "取消")!;
    const event = new KeyboardEvent("keydown", { key: " ", bubbles: true, cancelable: true });
    button.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(false);
    expect(backend.toggle).not.toHaveBeenCalled();
    button.click(); // jsdom does not perform native Space activation.
    window.removeEventListener("keydown", keys);
    expect(await request).toBe("cancelled");
  });

  it("keeps a queue lookup alive while switching browsing accounts", async () => {
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "immersive";
    accounts.keepPlaying = true;
    const lookup = gate<RecentPlay>();
    backend.position.mockReturnValueOnce(lookup.promise);
    const request = playAt(1, true);
    await vi.waitFor(() => expect(backend.position).toHaveBeenCalled());
    accounts.switching = "b";
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    lookup.resolve(record("two"));
    await request;
    expect(backend.resume).toHaveBeenCalledWith("a", "two", 40, 1, false);
    expect(player.index).toBe(1);
    accounts.switching = "";
  });

  it("updates an already cached work at EOF without stopping the player", async () => {
    await bootEvents();
    const entry = file("one");
    const works = groupLibrary([{ entry, ancestors: [] }], [record("one", 30)]);
    Object.assign(mediaLibrary, { account: "a", loaded: true, works });
    Object.assign(player, { owner: "a", presentation: "bar", mode: "stop", playlist: [entry], index: 0 });
    const state = (eof: boolean) => backend.listeners.get("player:state")!({ data: { ...player.state, eof } });
    try {
      state(false);
      expect(mediaLibrary.works[0].progress).toBe(true);
      state(true);
      await nextTick();
      expect(mediaLibrary.works[0]).toMatchObject({ finished: true, progress: false });
    } finally {
      state(false);
      dropAccountMediaLibrary("a");
    }
  });

  it.each(["sequential", "shuffle", "stop", "seek"])("handles EOF before the shortcut playlist resolves: %s", async action => {
    await bootEvents();
    const queue = gate<Entry[]>();
    backend.queue.mockReturnValue(Object.assign(queue.promise, { cancel: vi.fn() }));
    player.mode = action === "shuffle" ? "shuffle" : "sequential";
    const state = (eof: boolean) => backend.listeners.get("player:state")!({ data: { ...player.state, eof } });
    state(false);
    await play({ ...file("one"), shortcut: true });
    state(true);
    state(true);
    if (action === "stop") await stopPlayback();
    if (action === "seek") state(false);
    queue.resolve([file("two")]);
    await queue.promise;
    await nextTick();
    if (action === "stop" || action === "seek") expect(backend.track).toHaveBeenCalledTimes(1);
    else {
      await vi.waitFor(() => expect(player.index).toBe(1));
      expect(backend.track).toHaveBeenCalledTimes(2);
      expect(player.playlist[1].id).toBe("two");
    }
    state(false);
  });

  it.each(["sequential", "shuffle"] as const)("automatically resumes the next item in %s mode", async (mode) => {
    await bootEvents();
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "window"; player.mode = mode;
    backend.position.mockResolvedValue(record("two"));
    backend.listeners.get("player:state")!({ data: { ...player.state, eof: false } });
    backend.listeners.get("player:state")!({ data: { ...player.state, eof: true } });
    await vi.waitFor(() => expect(backend.resume).toHaveBeenCalledWith("a", "two", 40, 1, false));
    expect(resumePrompt.value).toBeNull();
    expect(player.index).toBe(1);
  });

  it("starts over automatically when selected and always restarts repeat-one", async () => {
    await bootEvents();
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "immersive";
    backend.position.mockResolvedValue(record("two"));
    setResumePolicy("start");
    await playAt(1, true);
    expect(backend.play).toHaveBeenCalledWith("a", "two", 1);
    expect(backend.position).not.toHaveBeenCalled();
    setResumePolicy("ask");
    player.index = 0; player.mode = "one";
    backend.play.mockClear();
    backend.listeners.get("player:state")!({ data: { ...player.state, eof: false } });
    backend.listeners.get("player:state")!({ data: { ...player.state, eof: true } });
    await vi.waitFor(() => expect(backend.play).toHaveBeenCalledWith("a", "one", 1));
    expect(resumePrompt.value).toBeNull();
  });

  it("keeps a newer playback waiting for an in-flight stop", async () => {
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "immersive";
    const stopping = gate<void>();
    backend.stop.mockReturnValueOnce(stopping.promise);
    const stop = stopPlayback();
    const next = playAt(1);
    expect(backend.play).not.toHaveBeenCalled();
    stopping.resolve();
    await Promise.all([stop, next]);
    expect(backend.play).not.toHaveBeenCalled();
    expect(player.presentation).toBe("off");
  });

  it("drops a slow lookup after switching account or stopping playback", async () => {
    let resolve!: (value: RecentPlay) => void;
    backend.position.mockImplementation(() => new Promise((done) => { resolve = done; }));
    const request = play(file("one"));
    await vi.waitFor(() => expect(backend.position).toHaveBeenCalledTimes(1));
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    resolve(record("one"));
    expect(await request).toBe("cancelled");
    expect(resumePrompt.value).toBeNull();
    drive.status = { accountId: "a", configured: true } as DriveStatus;
    const pending = play(file("one"));
    await vi.waitFor(() => expect(backend.position).toHaveBeenCalledTimes(2));
    await stopPlayback();
    resolve(record("one"));
    expect(await pending).toBe("cancelled");
    expect(backend.play).not.toHaveBeenCalled();
  });
});

it("keeps a live progress update received before the initial player session snapshot", async () => {
  const opening = bootstrapPlayerWindow();
  backend.listeners.get("player:state")!({ data: { ...player.state, sequence: 2, playId: 1, position: 42 } });
  backend.listeners.get("player:session")!({ data: {
    playlist: [file("one")], index: 0, owner: account("a"), mode: "sequential", source: "", stopOnClose: true,
    resumePrompt: null, resumePromptInPlayer: false, resumeNotice: { id: 1, position: 42, expiresAt: Date.now() + 6000 },
  } });
  await opening;
  expect(player.state.position).toBe(42);
  expect(resumeToast.value?.position).toBe(42);
});

describe("remembered playback speed", () => {
  it("applies saved speed before each file and does not persist failed changes", async () => {
    setResumePolicy("start");
    setRememberSpeed(true, 1.5);
    recordSpeed(2);
    expect(await play(file("one"))).toBe("opened");
    expect(backend.play).toHaveBeenLastCalledWith("a", "one", 2);
    expect(backend.speed).not.toHaveBeenCalled();
    backend.speed.mockRejectedValueOnce(new Error("speed failed"));
    await playerCommands.speed(0.75);
    expect(JSON.parse(localStorage.getItem("pkp.speedPreference")!).speed).toBe(2);
    backend.speed.mockResolvedValue(undefined);
    await playerCommands.speed(1.25);
    expect(JSON.parse(localStorage.getItem("pkp.speedPreference")!).speed).toBe(1.25);
    setRememberSpeed(false, 1.25);
    expect(await play(file("two"))).toBe("opened");
    expect(backend.play).toHaveBeenLastCalledWith("a", "two", 1);
  });
});
