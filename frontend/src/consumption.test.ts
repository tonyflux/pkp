import { beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick } from "vue";
import type { DriveStatus, Entry, ListPage } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { dropAccountMediaLibrary, mediaLibrary } from "./medialibrary";

const backend = vi.hoisted(() => {
  const answers = new Map<string, (...args: unknown[]) => unknown>();
  const closed: string[] = [];
  const service = () => new Proxy({}, {
    get: (_target, name: string) => (...args: unknown[]) => {
      if (name === "ClosePreview") closed.push(args[0] as string);
      return Promise.resolve(answers.get(name)?.(...args) ?? null);
    },
  });
  return { answers, closed, service };
});
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  DriveService: backend.service(), PlayerService: backend.service(),
  AppearanceService: backend.service(), AppLockService: backend.service(),
  MenuBarService: backend.service(), NotifyService: backend.service(), TelemetryService: backend.service(),
}));

import { bootstrapViewerWindow, closeViewer, drive, loadViewer, openViewer, player, popOut, rememberViewerImage, resolveMarkdownImage, stepViewer, ui, useBackgroundCleanup, viewer, viewerIndex } from "./store";

const entry = (id: string, preview = "image"): Entry => ({
  id, name: `${id}.${preview === "image" ? "png" : "txt"}`, parentId: "folder", preview,
  category: preview === "image" ? "image" : "document", folder: false,
  size: 1, modifiedTime: "2026-01-01T00:00:00Z",
} as Entry);
const page = (entries: Entry[], offset: number, total: number): ListPage => ({ entries, offset, total, live: false, nextPageToken: "" });

beforeEach(() => {
  closeViewer();
  backend.answers.clear();
  backend.answers.set("OpenWindow", () => 42);
  backend.closed.length = 0;
  ui.route = "files";
  ui.sortKey = "name";
  ui.sortAsc = true;
  drive.entries = [];
  player.presentation = "off";
  backend.answers.set("PreviewFile", (id: unknown) => `http://preview/${id}`);
  backend.answers.set("ViewerList", () => page([], 0, 0));
});

describe("file consumption", () => {
  it("lists a shortcut folder only once when a visible markdown image needs it", async () => {
    const document = { ...entry("doc", "text"), name: "doc.md" };
    const list = vi.fn(() => page([document, entry("a%20b"), entry("other")], 0, 3));
    backend.answers.set("ViewerList", list);
    backend.answers.set("ViewerWindow", () => ({ entry: document, siblings: null, sort: "name", asc: true }));
    viewer.navigation = false;
    await bootstrapViewerWindow();
    expect(list).not.toHaveBeenCalled();
    expect(await Promise.all([resolveMarkdownImage("a%20b.png"), resolveMarkdownImage("other.png")]))
      .toEqual(["http://preview/a%20b", "http://preview/other"]);
    expect(list).toHaveBeenCalledOnce();
  });

  it("opens the viewer shell before a slow preview completes, then displays the returned preview", async () => {
    let finish!: (url: string) => void;
    backend.answers.set("ViewerWindow", () => ({
      entry: entry("a"), siblings: [entry("a"), entry("b")], source: "folder", sort: "name", asc: true,
    }));
    backend.answers.set("PreviewFile", () => new Promise<string>((resolve) => { finish = resolve; }));
    await bootstrapViewerWindow();
    expect(ui.route).toBe("viewer");
    expect(viewer.entry?.id).toBe("a");
    expect(viewer.loading).toBe(true);
    expect(viewer.url).toBe("");
    finish("http://preview/a");
    await vi.waitFor(() => expect(viewer.url).toBe("http://preview/a"));
    expect(viewer.loading).toBe(false);
  });

  it("makes files beyond the file-page filter and first page selectable without changing browsing or playback", async () => {
    const a = entry("a"), b = entry("b", "text"), c = entry("c");
    drive.entries = [a];
    player.state.position = 37;
    player.playlist = [entry("song", "")];
    backend.answers.set("ViewerList", (req: unknown) => typeof req === "object" && req !== null && "offset" in req && req.offset === 0 ? page([a, b], 0, 3) : page([c], 2, 3));
    await openViewer(a);
    await vi.waitFor(() => expect(viewer.folderLoading).toBe(false));
    expect(viewer.siblings.map(e => e.id)).toEqual(["a", "b", "c"]);
    await openViewer(c);
    expect(viewer.entry?.id).toBe("c");
    expect(drive.entries.map(e => e.id)).toEqual(["a"]);
    expect(player.state.position).toBe(37);
    expect(player.playlist[0].id).toBe("song");
  });

  it("revokes a late preview without replacing or revoking the current file", async () => {
    let finish!: (url: string) => void;
    backend.answers.set("PreviewFile", () => new Promise<string>(resolve => { finish = resolve; }));
    viewer.entry = entry("old");
    viewer.kind = "image";
    const old = loadViewer();
    backend.answers.set("PreviewFile", () => "http://preview/new");
    viewer.entry = entry("new");
    await loadViewer();
    finish("http://preview/old");
    await old;
    expect(viewer.url).toBe("http://preview/new");
    expect(backend.closed).toContain("http://preview/old");
    expect(backend.closed).not.toContain("http://preview/new");
    expect(viewer.loading).toBe(false);
  });

  it("reuses loaded images across navigation, but refreshes on retry and releases on close", async () => {
    let requests = 0;
    backend.answers.set("PreviewFile", (id) => `http://preview/${id}/${++requests}`);
    await openViewer(entry("a"));
    rememberViewerImage(viewer.url, 640, 480);
    const first = viewer.url;
    await openViewer(entry("b"));
    rememberViewerImage(viewer.url, 800, 600);
    await openViewer(entry("a"));
    expect(viewer.url).toBe(first);
    expect(viewer.natural).toEqual({ w: 640, h: 480 });
    expect(requests).toBe(2);
    expect(backend.closed).not.toContain(first);
    await loadViewer();
    expect(viewer.url).not.toBe(first);
    expect(requests).toBe(3);
    expect(backend.closed).toContain(first);
    rememberViewerImage(viewer.url, 640, 480);
    const last = viewer.url;
    closeViewer();
    expect(viewer.images).toEqual([]);
    expect(backend.closed).toContain(last);
    expect(backend.closed).toContain("http://preview/b/2");
  });

  it("evicts least recently viewed images and invalidates changed file versions", async () => {
    for (let i = 0; i < 8; i++) {
      await openViewer(entry(String(i)));
      rememberViewerImage(viewer.url, 100, 100);
    }
    await openViewer(entry("0"));
    await openViewer(entry("8"));
    rememberViewerImage(viewer.url, 100, 100);
    expect(viewer.images.map((image) => image.id)).toEqual(["2", "3", "4", "5", "6", "7", "0", "8"]);
    expect(backend.closed).toContain("http://preview/1");
    expect(backend.closed).not.toContain("http://preview/0");
    await openViewer({ ...entry("0"), modifiedTime: "2026-10-21T00:00:00Z" });
    expect(backend.closed).toContain("http://preview/0");
    expect(viewer.natural).toBeNull();
    expect(viewer.images.some((image) => image.id === "0")).toBe(false);
  });

  it("bounds retained pixel memory and ignores late load events after closing", async () => {
    await openViewer(entry("a"));
    rememberViewerImage(viewer.url, 5000, 5000);
    await openViewer(entry("b"));
    rememberViewerImage(viewer.url, 5000, 5000);
    expect(viewer.images.map((image) => image.id)).toEqual(["b"]);
    expect(backend.closed).toContain("http://preview/a");
    const late = viewer.url;
    closeViewer();
    rememberViewerImage(late, 5000, 5000);
    expect(viewer.images).toEqual([]);
    expect(viewer.natural).toBeNull();
  });

  it("steps relative to the current file when a later page changes the sort order", async () => {
    // @ts-expect-error TypeScript 4.9 lacks ES2024 Promise declarations; tests run on Node 24.
    const { promise, resolve: finish } = Promise.withResolvers<ListPage>();
    backend.answers.set("ViewerList", () => promise);
    await openViewer(entry("c"), [entry("c"), entry("d")]);
    expect(viewerIndex.value).toBe(0);
    finish(page([entry("d"), entry("a"), entry("b"), entry("c")], 0, 4));
    await nextTick();
    stepViewer(-1);
    expect(viewer.entry?.id).toBe("b");
    stepViewer(1);
    stepViewer(1);
    expect(viewer.entry?.id).toBe("d");
    stepViewer(1);
    expect(viewer.entry?.id).toBe("d");
  });

  it("trims old photos after a long hide without closing the displayed file or its playback session", async () => {
    vi.useFakeTimers();
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    const app = createApp({ setup: useBackgroundCleanup, render: () => null });
    app.mount(document.createElement("div"));
    function change(state: DocumentVisibilityState) {
      visibility.mockReturnValue(state);
      document.dispatchEvent(new Event("visibilitychange"));
    }
    try {
      for (const id of ["a", "b", "c", "d", "e"]) {
        await openViewer(entry(id));
        rememberViewerImage(viewer.url, 2400, 1600);
      }
      expect(backend.closed).toEqual(["http://preview/a"]);
      await openViewer(entry("d"));
      const shown = viewer.url;
      player.state.position = 83;
      change("hidden");
      await vi.advanceTimersByTimeAsync(10_000);
      change("visible");
      await vi.advanceTimersByTimeAsync(60_000);
      expect(backend.closed).toEqual(["http://preview/a"]);
      change("hidden");
      await vi.advanceTimersByTimeAsync(60_000);
      expect(viewer.images.map(image => image.url)).toEqual([shown]);
      expect(viewer.natural).toEqual({ w: 2400, h: 1600 });
      expect(player.state.position).toBe(83);
      expect(backend.closed).not.toContain(shown);
      closeViewer();
      expect(backend.closed.sort()).toEqual(["a", "b", "c", "d", "e"].map(id => `http://preview/${id}`));
    } finally {
      app.unmount();
      visibility.mockRestore();
      vi.useRealTimers();
    }
  });

  it("keeps the media view parked beneath playback but releases an unused library on hide", async () => {
    vi.useFakeTimers();
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    const app = createApp({ setup: useBackgroundCleanup, render: () => null });
    const status = drive.status;
    const previous = { category: ui.category, videoLayout: ui.videoLayout, route: ui.route };
    const route = player.returnRoute;
    try {
      drive.status = { accountId: "a", configured: false } as DriveStatus;
      const photo = entry("track");
      Object.assign(mediaLibrary, { account: "a", files: [{ entry: photo, ancestors: [] }], ready: true, loaded: true });
      Object.assign(ui, { category: "video", videoLayout: "works", route: "player" });
      player.returnRoute = "files";
      app.mount(document.createElement("div"));
      await vi.advanceTimersByTimeAsync(61_000);
      expect(mediaLibrary.files[0].entry.id).toBe(photo.id);
      visibility.mockReturnValue("visible");
      document.dispatchEvent(new Event("visibilitychange"));
      ui.route = "settings";
      visibility.mockReturnValue("hidden");
      document.dispatchEvent(new Event("visibilitychange"));
      await vi.advanceTimersByTimeAsync(61_000);
      expect(mediaLibrary.files).toEqual([]);
      expect(mediaLibrary.loaded).toBe(false);
    } finally {
      app.unmount();
      dropAccountMediaLibrary("a");
      drive.status = status;
      player.returnRoute = route;
      Object.assign(ui, previous);
      visibility.mockRestore();
      vi.useRealTimers();
    }
  });
  it("does not resurrect the folder navigation after the viewer closes", async () => {
    let finish!: (page: ListPage) => void;
    backend.answers.set("ViewerList", () => new Promise<ListPage>(resolve => { finish = resolve; }));
    await openViewer(entry("a"));
    closeViewer();
    finish(page([entry("late")], 0, 1));
    await Promise.resolve();
    await Promise.resolve();
    expect(viewer.entry).toBeNull();
    expect(viewer.siblings).toEqual([]);
    expect(ui.route).toBe("files");
  });

  it("keeps the audio session and position when detached, and restores presentation after an open failure", async () => {
    player.playlist = [{ ...entry("song", ""), category: "audio" }];
    player.index = 0;
    player.state.position = 91;
    player.returnRoute = "files";
    player.presentation = "immersive";
    ui.route = "player";
    await popOut();
    expect(player.presentation).toBe("window");
    expect(ui.route).toBe("files");
    expect(player.state.position).toBe(91);
    expect(player.playlist[0].id).toBe("song");
    player.presentation = "immersive";
    ui.route = "player";
    backend.answers.set("OpenWindow", () => Promise.reject(new Error("window failed")));
    await popOut();
    expect(player.presentation).toBe("immersive");
    expect(ui.route).toBe("player");
    expect(player.state.position).toBe(91);
  });
});
