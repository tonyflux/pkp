import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { AudioDetails, Entry } from "../bindings/github.com/tonyflux/pkp/internal/services";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({ details: vi.fn(), seek: vi.fn(), seekTo: vi.fn(), speed: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (importOriginal) => {
  const services = await importOriginal<typeof Services>();
  return { ...services, PlayerService: { ...services.PlayerService, AudioDetails: backend.details, Seek: backend.seek, SeekTo: backend.seekTo, SetSpeed: backend.speed } };
});

import MusicPlayer from "./components/MusicPlayer.vue";
import { player, ui } from "./store";
import { setSeekInterval } from "./seek";
import { setRememberSpeed } from "./playbackprefs";

let app: App;
let host: HTMLElement;

beforeEach(() => {
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  setSeekInterval(15);
  backend.details.mockResolvedValue(null);
  backend.seek.mockResolvedValue(undefined);
  backend.seekTo.mockResolvedValue(undefined);
  backend.speed.mockResolvedValue(undefined);
  player.playlist = [{ id: "music", name: "原始文件名.mp3", category: "audio", thumbnail: "", duration: 0, size: 1 } as Entry];
  player.index = 0;
  player.presentation = "window";
  player.state = { ...player.state, duration: 180, loading: false, error: "", paused: false };
  ui.route = "player";
  host = document.createElement("div");
  document.body.append(host);
});

afterEach(() => {
  app.unmount();
  vi.unstubAllGlobals();
  host.remove();
  player.playlist = [];
  player.presentation = "off";
  vi.clearAllMocks();
  setRememberSpeed(false, 1);
  setSeekInterval(15);
});

describe("music window metadata", () => {
  it("renders a bounded window at the current track when a large queue arrives", async () => {
    app = createApp(MusicPlayer, { windowed: true });
    app.mount(host);
    // jsdom doesn't move the list's bounding box as its parent scrolls.
    const list = host.querySelector<HTMLElement>('[data-list="tracks"]')!;
    list.getBoundingClientRect = () => new DOMRect(0, -list.parentElement!.scrollTop, 320, 720000);
    player.playlist = Array.from({ length: 10000 }, (_, i) => ({ id: String(i), name: `Track ${i}.mp3`, category: "audio" } as Entry));
    player.index = 9730;
    await nextTick(); await nextTick();
    expect(host.querySelectorAll(".queue-track").length).toBeLessThan(50);
    expect(host.querySelector(".queue-track.active")?.getAttribute("title")).toBe("Track 9730.mp3");
  });
  it("ignores late tags for the same file ID after switching playback owners", async () => {
    // @ts-expect-error TypeScript 4.9 lacks ES2024 Promise declarations; tests run on Node 24.
    const old = Promise.withResolvers<AudioDetails>();
    const current: AudioDetails = { fileId: "music", title: "Current", date: "", artist: "", album: "", cover: "" };
    backend.details.mockReturnValueOnce(old.promise).mockResolvedValue(current);
    player.owner = "a";
    player.playlist = [{ ...player.playlist[0], account: "a" }];
    app = createApp(MusicPlayer);
    app.mount(host);
    try {
      player.owner = "b";
      player.playlist = [{ ...player.playlist[0], account: "b" }];
      player.state.playId++;
      await vi.waitFor(() => expect(host.querySelector("h1")?.textContent).toBe("Current"));
      old.resolve({ ...current, title: "Previous" });
      await old.promise;
      await nextTick(); await nextTick();
      expect(host.querySelector("h1")?.textContent).toBe("Current");
    } finally {
      player.owner = "";
      player.state.playId--;
    }
  });

  it("retains complete embedded title and artist text while displaying a cover", async () => {
    const details: AudioDetails = { fileId: "music", title: "很长的歌曲标题", artist: "很长的艺术家名称", album: "专辑名称", date: "2024", cover: "data:image/png;base64,AA==" };
    backend.details.mockResolvedValue(details);
    app = createApp(MusicPlayer, { windowed: true });
    app.mount(host);
    await vi.waitFor(() => expect(host.querySelector("h1")?.textContent).toBe(details.title));
    await nextTick();
    const heading = host.querySelector<HTMLHeadingElement>("h1")!;
    const byline = host.querySelector<HTMLElement>(".byline")!;
    expect(heading.title).toBe(details.title);
    expect(byline.title).toBe(byline.textContent);
    expect(byline.title).toContain(details.artist);
    expect(byline.title).toContain(details.album);
    expect(host.querySelector(".listening")?.classList.contains("art")).toBe(true);
  });

  it.each([false, true])("sets the interval in the music player windowed=%s", async (windowed) => {
    player.state = { ...player.state, position: 20 };
    app = createApp(MusicPlayer, { windowed });
    app.mount(host);
    await nextTick();
    host.querySelector<HTMLButtonElement>('button[aria-label="播放设置"]')!.click();
    await nextTick();
    const input = host.querySelector<HTMLInputElement>('input[aria-label="快进 / 后退间隔"]')!;
    input.value = "5";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    await nextTick();
    expect(localStorage.getItem("pkp.seekInterval")).toBe("5");
    input.value = "";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    expect(input.value).toBe("");
    expect(localStorage.getItem("pkp.seekInterval")).toBe("5");
    input.dispatchEvent(new Event("change", { bubbles: true }));
    expect(input.value).toBe("5");
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
    await nextTick();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true, cancelable: true }));
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true }));
    expect(backend.seek.mock.calls).toEqual([[-5], [5]]);
    host.querySelector('[aria-label="播放进度"]')!.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true }));
    expect(backend.seekTo).toHaveBeenCalledWith(25);
    expect(backend.seek).toHaveBeenCalledTimes(2);
  });

  it.each([[false, false], [false, true], [true, false], [true, true]])("changes playback speed windowed=%s remember=%s", async (windowed, remember) => {
    setRememberSpeed(remember, 1.25);
    player.state = { ...player.state, speed: 1.25 };
    app = createApp(MusicPlayer, { windowed });
    app.mount(host);
    await nextTick();

    const button = host.querySelector<HTMLButtonElement>('button[aria-label="倍速：1.25×"]')!;
    button.click();
    await nextTick();
    expect(document.activeElement?.textContent).toContain("1.25×");
    document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
    await nextTick();
    expect(document.activeElement).toBe(button);
    expect(host.querySelector('[role="listbox"]')).toBeNull();
    button.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
    await nextTick();
    const two = Array.from(host.querySelectorAll<HTMLElement>('[role="option"]')).find((option) => option.textContent?.trim() === "2×")!;
    two.click();
    expect(backend.speed).toHaveBeenCalledWith(2);
    await nextTick();
    expect(document.activeElement).toBe(button);

    // The backend reports the new speed independently of the command response.
    player.state = { ...player.state, speed: 2 };
    await nextTick();
    button.click();
    await nextTick();
    const normal = Array.from(host.querySelectorAll<HTMLElement>('[role="option"]')).find((option) => option.textContent?.includes("1×"))!;
    normal.click();
    expect(backend.speed.mock.calls).toEqual([[2], [1]]);
    await nextTick();
    expect(document.activeElement).toBe(button);
  });
});
