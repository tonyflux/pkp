import { afterEach, expect, it, vi } from "vitest";
import { createApp, h, nextTick, type App } from "vue";
import { player, playerCommands, resumeToast } from "./store";
import PlaybackResumeToast from "./components/PlaybackResumeToast.vue";

let app: App;
afterEach(() => {
  app.unmount();
  player.resumeNotice = null;
  vi.restoreAllMocks();
  vi.useRealTimers();
});

it("waits for the actual seek, restarts once, and expires six seconds after playback resumes", async () => {
  vi.useFakeTimers();
  const seek = vi.spyOn(playerCommands, "seekTo").mockResolvedValue(undefined);
  const host = document.createElement("div");
  app = createApp({ render: () => resumeToast.value ? h(PlaybackResumeToast, { notice: resumeToast.value }) : null });
  app.mount(host);
  Object.assign(player.state, { running: true, loading: true, position: 0 });
  player.resumeNotice = { id: 1, position: 40 };
  await nextTick();
  expect(host.textContent).not.toContain("继续播放");
  player.state.loading = false;
  await vi.advanceTimersByTimeAsync(7000);
  expect(host.textContent).not.toContain("继续播放");
  Object.assign(player.state, { seeking: true, position: 40 });
  await nextTick();
  expect(host.textContent).not.toContain("继续播放");
  player.state.seeking = false;
  await nextTick();
  expect(host.textContent).toContain("0:40");
  player.state.position = 44;
  await nextTick();
  host.querySelector("button")!.click();
  expect(seek).toHaveBeenCalledExactlyOnceWith(0);
  await nextTick();
  expect(host.textContent).not.toContain("继续播放");
  player.state.position = 0;
  player.resumeNotice = { id: 2, position: 0 };
  await nextTick();
  expect(host.textContent).not.toContain("继续播放");
  player.state.position = 40;
  player.resumeNotice = { id: 3, position: 40 };
  await nextTick();
  expect(host.textContent).toContain("0:40");
  await vi.advanceTimersByTimeAsync(6000);
  expect(host.textContent).not.toContain("继续播放");
});
