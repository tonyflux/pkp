import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, reactive, type App } from "vue";
import BootSplash from "./components/BootSplash.vue";

const { boot } = vi.hoisted(() => ({ boot: { retry: vi.fn() } }));
vi.mock("./store", () => ({ ui: reactive({ bootError: "" }), bootstrap: boot.retry }));
import { ui } from "./store";

let app: App | undefined;
let host: HTMLDivElement;
let ready: { value: boolean; content: boolean };
let done: () => void;
let handoff: (active: boolean) => void;
let reduced = false;

beforeEach(() => {
  vi.useFakeTimers();
  reduced = false;
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => window.setTimeout(() => callback(performance.now()), 16));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => window.clearTimeout(id));
  vi.stubGlobal("matchMedia", () => ({ matches: reduced, addEventListener() {}, removeEventListener() {} }));
  ui.bootError = "";
  boot.retry.mockClear();
  host = document.createElement("div");
  const shell = document.createElement("div");
  shell.className = "shell";
  document.body.append(shell, host);
  ready = reactive({ value: false, content: true });
  done = vi.fn();
  handoff = vi.fn();
});

afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

function mount() {
  app = createApp({ render: () => h(BootSplash, { ready: ready.value, contentReady: ready.content, onDone: done, onHandoff: handoff }) });
  app.mount(host);
}

describe("startup cover", () => {
  it("keeps the cover until the workspace is ready, then completes the landing", async () => {
    mount();
    await vi.advanceTimersByTimeAsync(2000);
    expect(done).not.toHaveBeenCalled();
    ready.value = true;
    await nextTick();
    await vi.advanceTimersByTimeAsync(950);
    expect(done).toHaveBeenCalledOnce();
  });

  it("finishes unfolding before landing even when the backend answers immediately", async () => {
    mount();
    ready.value = true;
    await nextTick();
    await vi.advanceTimersByTimeAsync(1000);
    expect(host.querySelector(".boot-cover")?.classList.contains("landing")).toBe(false);
    await vi.advanceTimersByTimeAsync(100);
    expect(host.querySelector(".boot-cover")?.classList.contains("landing")).toBe(true);
    expect(handoff).toHaveBeenCalledWith(true);
    await vi.advanceTimersByTimeAsync(850);
    expect(done).toHaveBeenCalledOnce();
    expect(handoff).toHaveBeenLastCalledWith(false);
  });

  it("waits for the file list, but never blocks it longer than the content limit", async () => {
    mount();
    ready.content = false;
    ready.value = true;
    await nextTick();
    await vi.advanceTimersByTimeAsync(1300);
    expect(host.querySelector(".boot-cover")?.classList.contains("landing")).toBe(false);
    ready.content = true;
    await nextTick();
    await vi.advanceTimersByTimeAsync(50);
    expect(host.querySelector(".boot-cover")?.classList.contains("landing")).toBe(true);
    ready.content = false;
    await nextTick();
    await vi.advanceTimersByTimeAsync(900);
    expect(done).toHaveBeenCalledOnce();
  });

  it("continues to the workspace when the file list stays slow", async () => {
    mount();
    ready.content = false;
    ready.value = true;
    await nextTick();
    await vi.advanceTimersByTimeAsync(1450);
    expect(host.querySelector(".boot-cover")?.classList.contains("landing")).toBe(false);
    await vi.advanceTimersByTimeAsync(100);
    expect(host.querySelector(".boot-cover")?.classList.contains("landing")).toBe(true);
    await vi.advanceTimersByTimeAsync(900);
    expect(done).toHaveBeenCalledOnce();
  });

  it("exposes the connection error and retry instead of hiding them", async () => {
    mount();
    ui.bootError = "backend unavailable";
    await nextTick();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("backend unavailable");
    host.querySelector<HTMLButtonElement>(".boot-error button")!.click();
    expect(boot.retry).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(2000);
    expect(done).not.toHaveBeenCalled();
  });

  it("does not delay a ready workspace under reduced motion", async () => {
    reduced = true;
    mount();
    ready.value = true;
    await nextTick();
    expect(done).toHaveBeenCalledOnce();
    expect(handoff).not.toHaveBeenCalledWith(true);
  });
});
