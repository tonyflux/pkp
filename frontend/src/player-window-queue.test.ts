import { afterEach, expect, it, vi } from "vitest";
import { Events } from "@wailsio/runtime";
import type { Entry } from "../bindings/github.com/tonyflux/pkp/internal/services";

const originalURL = location.href;
afterEach(() => { history.replaceState(null, "", originalURL); vi.restoreAllMocks(); });

it("sends a queue selection to the main player window without calling the drive", async () => {
  history.replaceState(null, "", "/?window=player");
  vi.resetModules();
  // Resetting modules creates a fresh runtime stub alongside the window-specific store.
  const runtime = await import("@wailsio/runtime");
  const events: typeof Events = Reflect.get(runtime, "Events");
  // The store reads location at module load, so simulate a separate window before importing it.
  const { player, playAt, playNextTrack, playPreviousTrack, resumePrompt, answerResumePrompt, restartResumedTrack } = await import("./store");
  // Count user commands, not the startup preference handshake.
  const emit = vi.spyOn(events, "Emit");
  player.playlist = [{ id: "second", name: "second.mp4", category: "video" } as Entry];
  player.index = 0;
  await playAt(0);
  expect(emit).toHaveBeenCalledWith("player:command", { name: "playAt", index: 0 });
  expect(emit).toHaveBeenCalledTimes(1);
  playNextTrack();
  playPreviousTrack();
  expect(emit).toHaveBeenCalledWith("player:command", { name: "next", index: 0 });
  expect(emit).toHaveBeenCalledWith("player:command", { name: "previous", index: 0 });
  resumePrompt.value = { id: 12, name: "second.mp4", position: 42, error: false };
  answerResumePrompt("resume");
  expect(emit).toHaveBeenCalledWith("player:command", { name: "resume:resume", index: 0, promptId: 12 });
  resumePrompt.value = null;
  Object.assign(player.state, { playId: 14, running: true });
  player.resumeNotice = { id: 14, position: 42, expiresAt: Date.now() + 6000 };
  emit.mockClear();
  restartResumedTrack(13);
  restartResumedTrack(14);
  restartResumedTrack(14);
  expect(emit).toHaveBeenCalledTimes(1);
  expect(emit).toHaveBeenCalledWith("player:command", { name: "restart", index: 0, promptId: 14 });
});

it("expires late popout snapshots on the owner's deadline, not on a new landing", async () => {
  history.replaceState(null, "", "/?window=player");
  vi.resetModules();
  // Import after setting the URL: the module captures its window role once.
  const { player, resumeToast } = await import("./store");
  vi.useFakeTimers();
  try {
    Object.assign(player.state, { playId: 17, error: "playback failed", running: true, position: 47, buffering: true });
    const notice = { id: 18, position: 42, expiresAt: Date.now() + 1200 };
    player.resumeNotice = notice;
    await vi.advanceTimersByTimeAsync(800);
    expect(resumeToast.value?.expiresAt).toBe(notice.expiresAt);
    expect(resumeToast.value?.position).toBe(42);
    player.resumeNotice = { ...notice };
    Object.assign(player.state, { playId: 18, error: "", buffering: false });
    await vi.advanceTimersByTimeAsync(400);
    expect(player.resumeNotice).toBeNull();
    player.state.position = 42;
    player.resumeNotice = { ...notice };
    expect(resumeToast.value).toBeNull();
    player.resumeNotice = { id: 19, position: 42, expiresAt: Date.now() + 6000 };
    Object.assign(player.state, { playId: 19, error: "playback failed" });
    await vi.advanceTimersByTimeAsync(0);
    player.state.error = "";
    expect(resumeToast.value).toBeNull();
  } finally {
    vi.useRealTimers();
  }
});
