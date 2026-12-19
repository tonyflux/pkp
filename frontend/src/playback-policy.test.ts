import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { Account, DriveStatus, Entry, RecentPlay } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({ position: vi.fn(), local: vi.fn(), play: vi.fn(), resume: vi.fn(), speed: vi.fn(), stop: vi.fn(), toggle: vi.fn(), listeners: new Map<string, (event: { data: unknown }) => void>() }));
vi.mock("@wailsio/runtime", () => ({
  Events: { On: (name: string, handler: (event: { data: unknown }) => void) => { backend.listeners.set(name, handler); return () => {}; }, Emit: vi.fn(async () => false) },
  Window: { Get: () => ({}) }, Browser: {}, Clipboard: {}, Dialogs: {},
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => {
  const service = new Proxy({}, { get: () => vi.fn().mockResolvedValue(null) });
  return {
    DriveService: new Proxy({}, { get: (_target, name) => name === "Status" ? vi.fn().mockResolvedValue({ configured: false, accountId: "a", needsPassword: false }) : name === "PlaybackPosition" ? backend.position : name === "LocalPlayHistory" ? backend.local : name === "PlayFileAtSpeed" ? backend.play : name === "ResumeFileAtSpeed" ? backend.resume : vi.fn().mockResolvedValue(null) }),
    PlayerService: new Proxy({}, { get: (_target, name) => name === "SetSpeed" ? backend.speed : name === "StopPlayback" ? backend.stop : name === "TogglePause" ? backend.toggle : vi.fn().mockResolvedValue(undefined) }),
    AppLockService: service, AppearanceService: service, EdgeDockService: service, ExternalOpenService: service, MenuBarService: service, NotifyService: service, TelemetryService: service,
  };
});

import PlaybackResumePrompt from "./components/PlaybackResumePrompt.vue";
import { recordSpeed, setRememberSpeed, setResumePolicy } from "./playbackprefs";
import { usePlayerKeys } from "./transport";
import { accounts, answerResumePrompt, bootstrap, drive, play, playAt, player, playerCommands, resumePrompt, resumePromptInPlayer, stopPlayback, ui } from "./store";
const account = (id: string) => ({ id, label: id, login: `${id}@example.com`, needsPassword: false } as Account);
const file = (id: string, owner = "a") => ({ id, name: `${id}.mp4`, account: owner, category: "video", playable: true, folder: false, duration: 120 } as unknown as Entry);
const record = (id: string, position = 40, duration = 120) => ({ fileId: id, name: `${id}.mp4`, position, duration, thumbnail: "", playedAt: "2026-10-22T08:00:00Z", available: true, local: true } as RecentPlay);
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
  backend.position.mockResolvedValue(null);
  backend.local.mockResolvedValue([]);
  backend.play.mockResolvedValue("url");
  backend.resume.mockResolvedValue("url");
  backend.speed.mockResolvedValue(undefined);
  backend.stop.mockResolvedValue(undefined);
  accounts.list = [account("a"), account("b")];
  accounts.switching = ""; accounts.keepPlaying = false;
  drive.status = { accountId: "a", configured: true } as DriveStatus;
  player.presentation = "off"; player.owner = ""; player.playlist = []; player.index = -1;
  player.state = { ...player.state, speed: 1, position: 0, duration: 120 };
  ui.route = "files"; ui.fullscreen = false;
  player.mode = "sequential";
  setResumePolicy("ask"); setRememberSpeed(false, 1);
});

afterEach(() => {
  answerResumePrompt("cancel");
  app?.unmount(); app = undefined; host?.remove(); host = undefined;
  setResumePolicy("ask"); setRememberSpeed(false, 1);
  accounts.keepPlaying = false;
});

describe("manual playback resume policy", () => {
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
    expect(backend.resume).toHaveBeenCalledWith("a", "one", 40, 1);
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
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 40, 1);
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
    await play(file("one"), [file("one")], 40);
    expect(backend.position).toHaveBeenCalledWith("a", "one");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 55, 1);
    backend.position.mockResolvedValue(record("one", 60, 0));
    expect(await play(file("one"))).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 60, 1);
  });

  it("does not silently discard progress on lookup failure and permits retry or local progress", async () => {
    backend.position.mockRejectedValueOnce(new Error("offline")).mockResolvedValue(record("one", 50));
    backend.local.mockResolvedValue([record("one", 30)]);
    const request = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    expect(resumePrompt.value?.position).toBe(30);
    expect(backend.play).not.toHaveBeenCalled();
    answerResumePrompt("retry");
    await vi.waitFor(() => expect(resumePrompt.value?.position).toBe(50));
    answerResumePrompt("resume");
    expect(await request).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 50, 1);
    backend.position.mockRejectedValueOnce(new Error("offline"));
    player.presentation = "off"; player.owner = ""; player.playlist = []; player.index = -1;
    const localRequest = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    answerResumePrompt("resume");
    expect(await localRequest).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 30, 1);
    backend.position.mockRejectedValueOnce(new Error("offline"));
    player.state = { ...player.state, position: 65, duration: 120, loading: false };
    const currentRequest = play(file("one"));
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    expect(resumePrompt.value?.position).toBe(65);
    answerResumePrompt("resume");
    expect(await currentRequest).toBe("opened");
    expect(backend.resume).toHaveBeenLastCalledWith("a", "one", 65, 1);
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

  it("routes a detached player's queue question to that window", async () => {
    const a = file("one", "a"), b = file("two", "a");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "window";
    backend.position.mockResolvedValue(record("two"));
    const request = playAt(1, false, true);
    await vi.waitFor(() => expect(resumePrompt.value?.name).toBe("two.mp4"));
    expect(resumePromptInPlayer.value).toBe(true);
    answerResumePrompt("resume");
    await request;
    expect(backend.resume).toHaveBeenCalledWith("a", "two", 40, 1);
  });

  it("routes an automatic detached-player history error to the player and resumes local progress", async () => {
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "window";
    backend.position.mockRejectedValue(new Error("offline"));
    backend.local.mockResolvedValue([record("two", 30)]);
    const request = playAt(1, true);
    await vi.waitFor(() => expect(resumePrompt.value?.error).toBe(true));
    expect(resumePromptInPlayer.value).toBe(true);
    answerResumePrompt("resume");
    await request;
    expect(backend.resume).toHaveBeenCalledWith("a", "two", 30, 1);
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
    expect(backend.resume).toHaveBeenCalledWith("a", "two", 40, 1);
    expect(player.index).toBe(1);
    accounts.switching = "";
  });

  it.each(["sequential", "shuffle"] as const)("automatically resumes the next item in %s mode", async (mode) => {
    await bootEvents();
    const a = file("one"), b = file("two");
    player.playlist = [a, b]; player.index = 0; player.owner = "a"; player.presentation = "window"; player.mode = mode;
    backend.position.mockResolvedValue(record("two"));
    backend.listeners.get("player:state")!({ data: { ...player.state, eof: false } });
    backend.listeners.get("player:state")!({ data: { ...player.state, eof: true } });
    await vi.waitFor(() => expect(backend.resume).toHaveBeenCalledWith("a", "two", 40, 1));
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
