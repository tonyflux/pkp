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
  player.resumeNotice = { id: 14, position: 42 };
  emit.mockClear();
  restartResumedTrack(13);
  restartResumedTrack(14);
  restartResumedTrack(14);
  expect(emit).toHaveBeenCalledTimes(1);
  expect(emit).toHaveBeenCalledWith("player:command", { name: "restart", index: 0, promptId: 14 });
});
