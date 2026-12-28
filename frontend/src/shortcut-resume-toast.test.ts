import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, reactive, ref, type App } from "vue";

const state = vi.hoisted(() => ({ handler: undefined as ((event: { data: { id: string; position: number } }) => void) | undefined, seek: vi.fn() }));
vi.mock("@wailsio/runtime", () => ({ Events: { On: (_: string, handler: typeof state.handler) => { state.handler = handler; return () => { state.handler = undefined; }; } } }));
vi.mock("./store", () => {
  return { nowPlaying: ref({ id: "one" }), player: reactive({ state: { loading: true, seeking: false, error: "", position: 0 } }), playerCommands: { seekTo: state.seek } };
});
import { nowPlaying, player } from "./store";
import ShortcutResumeToast from "./components/ShortcutResumeToast.vue";

let app: App | undefined;
let host: HTMLElement | undefined;
afterEach(() => { app?.unmount(); host?.remove(); vi.useRealTimers(); state.seek.mockReset(); });

describe("shortcut resume toast", () => {
  it("waits for a successful resume, restarts on click and hides for finished playback", async () => {
    vi.useFakeTimers();
    host = document.createElement("div"); document.body.append(host);
    app = createApp(ShortcutResumeToast); app.mount(host);
    state.handler!({ data: { id: "one", position: 40 } });
    await nextTick();
    expect(host.textContent).not.toContain("继续播放");
    Object.assign(player.state, { loading: false, position: 40 });
    await nextTick();
    expect(host.textContent).toContain("0:40");
    host.querySelector("button")!.click();
    expect(state.seek).toHaveBeenCalledWith(0);
    await nextTick();
    expect(host.textContent).not.toContain("继续播放");
    state.handler!({ data: { id: "one", position: 0 } });
    await nextTick();
    expect(host.textContent).not.toContain("继续播放");
    state.handler!({ data: { id: "one", position: 40 } });
    await nextTick();
    expect(host.textContent).toContain("0:40");
    vi.advanceTimersByTime(6000);
    await nextTick();
    expect(host.textContent).not.toContain("继续播放");
  });
});
