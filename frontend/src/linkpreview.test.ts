import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, reactive, ref, type App } from "vue";

const mocked = vi.hoisted(() => ({
  previewLink: vi.fn(),
  previewLinkImage: vi.fn(),
  openCloudAddLink: vi.fn(),
  linkCloudStatus: vi.fn(() => null as LinkCloudStatus | null),
  openTransfers: vi.fn(),
  viewFile: vi.fn(),
}));

vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => {
  const actual = await original<Record<string, unknown>>();
  return {
    ...actual,
    DriveService: {
      PreviewLink: mocked.previewLink,
      PreviewLinkImage: mocked.previewLinkImage,
    },
  };
});

vi.mock("./store", () => ({
  accountKey: () => screenKey.value,
  openCloudAddLink: mocked.openCloudAddLink,
  linkCloudStatus: mocked.linkCloudStatus,
  useTaskHistory: vi.fn(),
  openTransfers: mocked.openTransfers,
  viewFile: mocked.viewFile,
}));

import type { TaskSummary } from "../bindings/github.com/tonyflux/pkp/internal/services";
import AssistantLinkPreviews from "./components/AssistantLinkPreviews.vue";
import {
  clearLinkPreviewCache,
  extractPreviewLinks,
  fetchLinkImage,
  fetchLinkPreview,
  formatShotTime,
  linkCanonicalKey,
  linkMagnetHash,
  resolveLinkCloudStatus,
  shortLinkHash,
  type LinkCloudStatus,
} from "./linkpreview";

const screenKey = ref("a");
const defer = (Promise as PromiseConstructor & {
  withResolvers(): { promise: Promise<unknown>; resolve: (value: unknown) => void };
}).withResolvers.bind(Promise);

let app: App | undefined;
let host: HTMLElement | undefined;

function mount(links: string[]) {
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(AssistantLinkPreviews, { links });
  app.mount(host);
  return host;
}

const flush = () => new Promise((r) => setTimeout(r, 0)).then(() => nextTick());

beforeEach(() => {
  screenKey.value = "a";
  clearLinkPreviewCache();
  mocked.previewLink.mockReset();
  mocked.previewLinkImage.mockReset();
  mocked.openCloudAddLink.mockReset();
  mocked.linkCloudStatus.mockReset().mockReturnValue(null);
  mocked.openTransfers.mockReset();
  mocked.viewFile.mockReset();
});

afterEach(() => {
  app?.unmount();
  app = undefined;
  host?.remove();
  host = undefined;
  document.querySelectorAll(".link-lightbox").forEach((el) => el.remove());
});

describe("linkpreview helpers", () => {
  it("extracts deduplicated magnet and ed2k links, strips punctuation, and ignores HTTP URLs", () => {
    const hashA = "4798D10745906F3C71E100FC2C49FFC39FDD655B";
    const text = `
      1. [Sample](https://example.com/item)
      magnet:?xt=urn:btih:${hashA}.
      duplicate lowercase: magnet:?xt=urn:btih:${hashA.toLowerCase()}&dn=Copy,
      second: ed2k://|file|demo.mkv|1024|0123456789ABCDEF0123456789ABCDEF|/!
    `;
    const got = extractPreviewLinks(text);
    expect(got).toEqual([
      `magnet:?xt=urn:btih:${hashA}`,
      "ed2k://|file|demo.mkv|1024|0123456789ABCDEF0123456789ABCDEF|/",
    ]);
    expect(shortLinkHash(`magnet:?xt=urn:btih:${hashA}`)).toBe("4798D1…655B");
    expect(formatShotTime(0)).toBe("");
    expect(formatShotTime(125)).toBe("2:05");
    expect(linkCanonicalKey(`magnet:?xt=urn:btih:${hashA}&dn=Copy`)).toBe(`bt:${hashA.toLowerCase()}`);
    expect(linkMagnetHash(`magnet:?xt=urn:btih:${hashA.toLowerCase()}&dn=Copy`)).toBe(hashA);
    expect(linkMagnetHash("ed2k://|file|demo.mkv|1024|0123456789ABCDEF0123456789ABCDEF|/")).toBe("");
    expect(extractPreviewLinks(`magnet:?dn=Demo&xt=urn:btih:${hashA}`)).toEqual([
      `magnet:?dn=Demo&xt=urn:btih:${hashA}`,
    ]);
    // Base32 BTIH (32 chars) decodes to uppercase 40-hex for cloud task matching.
    expect(linkMagnetHash("magnet:?xt=urn:btih:I6MNCB2FSBXTY4PBAD6CYSP7YOP52ZK3")).toBe(hashA);
    // resolveLinkCloudStatus rejects records belonging to another account.
    expect(
      resolveLinkCloudStatus(`magnet:?xt=urn:btih:${hashA}`, "acc-a", [], {
        account: "acc-b",
        key: `bt:${hashA.toLowerCase()}`,
        taskId: "t-other",
        ok: false,
        error: "other account error",
        at: Date.now(),
      }),
    ).toBeNull();
  });

  it("caps concurrent metadata requests and prevents stale failures from clearing newer retries", async () => {
    const urls = [1, 2, 3, 4].map((i) => `magnet:?xt=urn:btih:${String(i).repeat(40)}`);
    let active = 0;
    let maxActive = 0;
    const pending: Array<() => void> = [];
    mocked.previewLink.mockImplementation(
      (url: string) =>
        new Promise((resolve) => {
          active += 1;
          maxActive = Math.max(maxActive, active);
          pending.push(() => {
            active -= 1;
            resolve({ url, type: "FILE", fileType: "video", name: url, size: 1, count: 1, screenshots: [] });
          });
        }),
    );

    const calls = urls.map((u) => fetchLinkPreview(u));
    await Promise.resolve();
    expect(mocked.previewLink).toHaveBeenCalledTimes(2);
    expect(maxActive).toBe(2);
    while (pending.length) {
      pending.shift()!();
      await Promise.resolve();
    }
    await Promise.all(calls);

    clearLinkPreviewCache();
    mocked.previewLink.mockClear();
    let rejectFirst!: (err: Error) => void;
    let resolveRetry!: (val: unknown) => void;
    mocked.previewLink
      .mockImplementationOnce(() => new Promise((_res, rej) => { rejectFirst = rej; }))
      .mockImplementationOnce(() => new Promise((res) => { resolveRetry = res; }));

    const target = `magnet:?xt=urn:btih:${"a".repeat(40)}`;
    const first = fetchLinkPreview(target).catch((e: Error) => e);
    const second = fetchLinkPreview(target, true);
    rejectFirst(new Error("old failure"));
    await first;
    // Cached promise must still point to `second` so another non-forced call reuses `second`.
    const reused = fetchLinkPreview(target);
    expect(mocked.previewLink).toHaveBeenCalledTimes(2);
    resolveRetry({ url: target, type: "FILE", fileType: "video", name: "fresh", size: 1, count: 1, screenshots: [] });
    await expect(Promise.all([second, reused])).resolves.toHaveLength(2);
  });

  it("shares queued and active images but keeps no data URL or failure after delivery", async () => {
    const pending = defer();
    mocked.previewLinkImage.mockReturnValueOnce(pending.promise).mockResolvedValue("fresh");
    const urls = Array.from({ length: 42 }, (_, i) => `https://whatslink.link/image/${i}`);
    const requests = urls.map((url) => fetchLinkImage(url));
    const same = fetchLinkImage(urls[0]);
    const queued = fetchLinkImage(urls[41]);
    expect(mocked.previewLinkImage).toHaveBeenCalledTimes(3);
    pending.resolve("original");
    await expect(same).resolves.toBe("original");
    await Promise.all([...requests, queued]);
    expect(mocked.previewLinkImage).toHaveBeenCalledTimes(urls.length);
    mocked.previewLinkImage.mockRejectedValueOnce(new Error("offline"));
    await expect(fetchLinkImage(urls[41])).rejects.toThrow("offline");
    await expect(fetchLinkImage(urls[41])).resolves.toBe("fresh");
  });

  it("delivers outstanding screenshots across a cache clear without disturbing newer readers", async () => {
    const old = defer();
    const current = defer();
    mocked.previewLinkImage.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise);
    const prior = fetchLinkImage("frame");
    clearLinkPreviewCache();
    const next = fetchLinkImage("frame");
    old.resolve("first");
    await expect(prior).resolves.toBe("first");
    const joined = fetchLinkImage("frame");
    current.resolve("second");
    await expect(Promise.all([next, joined])).resolves.toEqual(["second", "second"]);
    expect(mocked.previewLinkImage).toHaveBeenCalledTimes(2);
  });

  it("resolves live cloud task status by taskId or hash and respects grace window", () => {
    const hash = "4798D10745906F3C71E100FC2C49FFC39FDD655B";
    const url = `magnet:?xt=urn:btih:${hash.toLowerCase()}`;
    const taskOf = (over: Partial<TaskSummary>): TaskSummary => ({
      id: "t0",
      name: "Movie.mp4",
      phase: "PHASE_TYPE_PENDING",
      progress: 0,
      fileId: "",
      fileSize: 0,
      message: "",
      errorDetail: "",
      category: "video",
      createdTime: "2026-01-01T00:00:00Z",
      updatedTime: "2026-01-01T00:00:00Z",
      savedTo: "",
      account: "acc",
      hash,
      ...over,
    });

    // Matches directly by TaskSummary.hash even without a local submission record.
    expect(resolveLinkCloudStatus(url, "acc", [taskOf({ id: "t-run", phase: "PHASE_TYPE_RUNNING", progress: 63.6 })])).toEqual({
      state: "running",
      progress: 64,
      taskId: "t-run",
      fileId: "",
      account: "acc",
      error: "",
    });
    expect(resolveLinkCloudStatus(url, "acc", [taskOf({ id: "t-done", phase: "PHASE_TYPE_COMPLETE", fileId: "file-1" })])).toEqual({
      state: "done",
      progress: 100,
      taskId: "t-done",
      fileId: "file-1",
      account: "acc",
      error: "",
    });

    // Newly retried taskId stays pending within 60s instead of falling back to older failed hash match.
    const oldFailed = taskOf({ id: "t-old-fail", phase: "PHASE_TYPE_ERROR", message: "timeout" });
    const freshRetry = { account: "acc", key: `bt:${hash.toLowerCase()}`, taskId: "t-new", ok: true, error: "", at: 100_000 };
    expect(resolveLinkCloudStatus(url, "acc", [oldFailed], freshRetry, 120_000)).toEqual({
      state: "pending",
      progress: null,
      taskId: "t-new",
      fileId: "",
      account: "acc",
      error: "",
    });

    // Once grace window expires and the task is gone from tasks, returns null (or failed hash match if still present).
    expect(resolveLinkCloudStatus(url, "acc", [], freshRetry, 200_000)).toBeNull();
    expect(resolveLinkCloudStatus(url, "acc", [oldFailed], freshRetry, 200_000)).toEqual({
      state: "failed",
      progress: null,
      taskId: "t-old-fail",
      fileId: "",
      account: "acc",
      error: "timeout",
    });
  });
});

describe("AssistantLinkPreviews", () => {
  it("renders metadata, loads screenshots lazily, switches frames, opens lightbox, and triggers offline download", async () => {
    const url = "magnet:?xt=urn:btih:4798D10745906F3C71E100FC2C49FFC39FDD655B";
    mocked.previewLink.mockResolvedValue({
      url,
      type: "FOLDER",
      fileType: "folder",
      name: "Sample Movie 1080p",
      size: 7_135_851_048,
      count: 3,
      screenshots: [
        { time: 65, screenshot: "https://whatslink.link/image/shot1" },
        { time: 190, screenshot: "https://whatslink.link/image/shot2" },
      ],
    });
    mocked.previewLinkImage.mockImplementation(async (shotUrl: string) => `data:image/jpeg;base64,${shotUrl.slice(-5)}`);

    const el = mount([url]);
    await flush();
    await flush();

    expect(el.textContent).toContain("Sample Movie 1080p");
    expect(el.textContent).toContain("1 / 2 · 1:05");
    const heroImg = () => el.querySelector<HTMLImageElement>(".hero-btn img");
    expect(heroImg()?.getAttribute("src")).toContain("shot1");

    const thumbs = el.querySelectorAll<HTMLButtonElement>(".thumb-btn");
    expect(thumbs).toHaveLength(2);
    thumbs[1].click();
    await nextTick();
    expect(el.textContent).toContain("2 / 2 · 3:10");
    expect(heroImg()?.getAttribute("src")).toContain("shot2");

    // Open and close lightbox.
    el.querySelector<HTMLButtonElement>(".hero-btn")!.click();
    await nextTick();
    expect(document.querySelector(".link-lightbox")?.textContent).toContain("Sample Movie 1080p");
    clearLinkPreviewCache();
    await flush();
    expect(document.querySelector(".lb-stage img")?.getAttribute("src")).toContain("shot2");
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight" }));
    await nextTick();
    expect(document.querySelector(".lb-stage img")?.getAttribute("src")).toContain("shot1");
    expect(heroImg()?.getAttribute("src")).toContain("shot1");
    expect(mocked.previewLinkImage).toHaveBeenCalledTimes(2);
    document.querySelector<HTMLButtonElement>(".lb-close")!.click();
    await nextTick();
    expect(document.querySelector(".link-lightbox")).toBeNull();

    // Offline download action.
    el.querySelector<HTMLButtonElement>(".act-btn.pri")!.click();
    expect(mocked.openCloudAddLink).toHaveBeenCalledWith(url);
  });

  it("drops removed links and their lightbox without accepting late metadata or images after re-adding", async () => {
    const url = "magnet:?xt=urn:btih:1111";
    const links = reactive([url]);
    const oldMetadata = defer();
    const oldImage = defer();
    const screenshots = [{ screenshot: "shot1" }, { screenshot: "shot2" }];
    mocked.previewLink.mockReturnValueOnce(oldMetadata.promise).mockResolvedValue({ name: "current", screenshots });
    mocked.previewLinkImage.mockResolvedValueOnce("hero").mockReturnValueOnce(oldImage.promise).mockResolvedValue("new");
    const el = mount(links);
    links.pop();
    await nextTick();
    links.push(url);
    await flush();
    oldMetadata.resolve({ name: "old", screenshots: [{ screenshot: "unwanted" }] });
    await flush();
    expect(el.textContent).toContain("current");
    expect(mocked.previewLinkImage).not.toHaveBeenCalledWith("unwanted");
    el.querySelector<HTMLButtonElement>(".hero-btn")!.click();
    await nextTick();
    expect(document.querySelector(".link-lightbox")).not.toBeNull();
    links.pop();
    await nextTick();
    expect(document.querySelector(".link-lightbox")).toBeNull();
    links.push(url);
    await flush();
    oldImage.resolve("old");
    await flush();
    expect(document.querySelector(".link-lightbox")).toBeNull();
    const thumbs = el.querySelectorAll<HTMLButtonElement>(".thumb-btn");
    thumbs[1].dispatchEvent(new MouseEvent("mouseenter"));
    await nextTick();
    expect(el.querySelector(".hero-btn img")?.getAttribute("src")).toBe("new");
  });

  it("keeps shared queued shots for a remaining card, drops orphan shots, and isolates account switches", async () => {
    const links = reactive(["magnet:?xt=urn:btih:1111", "magnet:?xt=urn:btih:2222"]);
    const delayed = defer();
    const shared = defer();
    mocked.previewLink.mockImplementation(async (url: string) => ({
      name: screenKey.value,
      screenshots: (url.endsWith("1111") ? ["1", "2", "3", "removed", "shared"] : ["shared"]).map(screenshot => ({ screenshot })),
    }));
    mocked.previewLinkImage.mockImplementation((shot: string) => shot === "shared" ? shared.promise : delayed.promise);
    const el = mount(links);
    await flush();
    links.shift();
    await nextTick();
    delayed.resolve("first");
    await flush();
    expect(mocked.previewLinkImage.mock.calls.flat()).toEqual(["1", "2", "3", "shared"]);
    clearLinkPreviewCache();
    mocked.previewLinkImage.mockResolvedValue("new account");
    screenKey.value = "b";
    await flush();
    shared.resolve("old account");
    await flush();
    expect(el.querySelector(".link-title")?.textContent).toBe("b");
    expect(el.querySelector(".hero-btn img")?.getAttribute("src")).toBe("new account");
  });

  it("does not start queued metadata or follow late replies with image requests after unmount", async () => {
    const delayed = defer();
    mocked.previewLink.mockReturnValue(delayed.promise);
    mount([1, 2, 3].map(i => `magnet:?xt=urn:btih:${i}`));
    app!.unmount();
    app = undefined;
    delayed.resolve({ screenshots: [{ screenshot: "old" }] });
    await flush();
    expect(mocked.previewLink).toHaveBeenCalledTimes(2);
    expect(mocked.previewLinkImage).not.toHaveBeenCalled();
  });

  it("shows error state and retries on demand", async () => {
    const url = "magnet:?xt=urn:btih:06D3BAE122A29311DB6E1AE798FBEDE07803366C";
    mocked.previewLink.mockRejectedValueOnce(new Error("network timeout")).mockResolvedValueOnce({
      url,
      type: "FILE",
      fileType: "video",
      name: "Recovered.mp4",
      size: 1024,
      count: 1,
      screenshots: [],
    });

    const el = mount([url]);
    await flush();
    expect(el.textContent).toContain("无法获取链接预览");

    const retryBtn = Array.from(el.querySelectorAll<HTMLButtonElement>(".act-btn")).find((b) => b.textContent?.includes("重试"))!;
    retryBtn.click();
    await flush();
    expect(el.textContent).toContain("Recovered.mp4");
  });

  it("renders linked cloud task states and routes clicks to transfers, file viewer, or retry", async () => {
    const u1 = "magnet:?xt=urn:btih:1111111111111111111111111111111111111111";
    const u2 = "magnet:?xt=urn:btih:2222222222222222222222222222222222222222";
    const u3 = "magnet:?xt=urn:btih:3333333333333333333333333333333333333333";
    const u4 = "magnet:?xt=urn:btih:4444444444444444444444444444444444444444";
    mocked.previewLink.mockResolvedValue({
      url: u1,
      type: "FILE",
      fileType: "video",
      name: "Item.mp4",
      size: 1024,
      count: 1,
      screenshots: [],
    });
    const states: Record<string, LinkCloudStatus> = {
      [u1]: { state: "pending", progress: null, taskId: "t1", fileId: "", account: "acc", error: "" },
      [u2]: { state: "running", progress: 64, taskId: "t2", fileId: "", account: "acc", error: "" },
      [u3]: { state: "done", progress: 100, taskId: "t3", fileId: "f1", account: "acc", error: "" },
      [u4]: { state: "failed", progress: null, taskId: "t4", fileId: "", account: "acc", error: "boom" },
    };
    mocked.linkCloudStatus.mockImplementation((url?: string) => (url ? states[url] ?? null : null));

    const el = mount([u1, u2, u3, u4]);
    await flush();

    const cards = Array.from(el.querySelectorAll<HTMLElement>(".link-card"));
    const actionOf = (card: HTMLElement) => card.querySelectorAll<HTMLButtonElement>(".link-actions .act-btn")[1];

    expect(actionOf(cards[0]).textContent).toContain("已添加");
    actionOf(cards[0]).click();
    expect(mocked.openTransfers).toHaveBeenCalledWith("cloud", "", "cloud:acc:t1");

    expect(actionOf(cards[1]).textContent).toContain("添加中 64%");
    actionOf(cards[1]).click();
    expect(mocked.openTransfers).toHaveBeenCalledWith("cloud", "", "cloud:acc:t2");

    expect(actionOf(cards[2]).textContent).toContain("已保存到云盘");
    actionOf(cards[2]).click();
    expect(mocked.viewFile).toHaveBeenCalledWith({ account: "acc", fileId: "f1" });

    expect(actionOf(cards[3]).textContent).toContain("云添加失败");
    actionOf(cards[3]).click();
    expect(mocked.openCloudAddLink).toHaveBeenCalledWith(u4);
  });
});
