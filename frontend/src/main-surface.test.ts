import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { h, nextTick } from "vue";
import html from "../index.html?raw";
import { mountMain } from "./startup";
import type * as Store from "./store";

const fixture = vi.hoisted(() => ({ load: vi.fn(), lock: vi.fn() }));
vi.mock("./personal", () => ({ usePersonalLogin() {} }));
vi.mock("./shortcuts", () => ({ installShortcuts() {} }));
vi.mock("./components/LockScreen.vue", () => ({ default: { render: () => h("section", { "data-lock-screen": "" }, "Locked") } }));
const phases: string[] = [];
const reports: string[] = [];
let store: typeof Store;
const loaded = () => ({ default: { render: () => h("div", { class: "boot-cover" }, "Loading") } });

beforeEach(async () => {
  vi.resetModules();
  vi.useFakeTimers();
  fixture.lock.mockResolvedValue({ locked: false });
  fixture.load.mockImplementation(loaded);
  vi.doMock("./App.vue", async () => fixture.load());
  vi.doMock("./store", async () => {
    const { ref, reactive, computed } = await import("vue");
    const appLock = reactive({ state: null as null | { locked: boolean } });
    return {
      appLock, appLocked: computed(() => !!appLock.state?.locked), mainPage: 42,
      workspaceActive: ref(false), workspaceRendered: ref(false),
      watchAppLock: async () => { appLock.state = await fixture.lock(); },
      bootstrap: (promise: Promise<void>) => promise,
    };
  });
  store = await import("./store");
  document.documentElement.dataset.pkpPage = "42";
  document.body.innerHTML = '<div id="app"></div>';
  vi.stubGlobal("chrome", { webview: { postMessage() {} } });
  vi.stubGlobal("fetch", async (_url: string, options: { headers: Record<string, string> }) => {
    reports.push(options.headers["X-PKP-Startup"]);
    return { status: 204 };
  });
  new Function(new DOMParser().parseFromString(html, "text/html").querySelector("script:not([src])")!.textContent!)();
  window.pkpStartup!.runtime(vi.fn());
});

afterEach(() => {
  window.pkpStartup?.finish();
  delete window.pkpStartup;
  document.body.replaceChildren();
  delete document.documentElement.dataset.pkpPage;
  phases.length = reports.length = 0;
  vi.doUnmock("./App.vue");
  vi.doUnmock("./store");
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.resetAllMocks();
});

async function mount(active = true) {
  store.workspaceActive.value = active;
  await mountMain(() => import("./MainWindow.vue"), 42, msg => phases.push(msg.slice(msg.lastIndexOf(":") + 1)), window.pkpStartup);
  await nextTick();
}

it("will not publish an empty workspace while the lock service is stalled", async () => {
  fixture.lock.mockReturnValue(new Promise(() => {}));
  await mount();
  await vi.advanceTimersByTimeAsync(30_000);
  expect(phases).toEqual(["shell"]);
  expect(fixture.load).not.toHaveBeenCalled();
});

it.each(["hidden", "locked"])("protects the lazy workspace after a %s launch", async mode => {
  fixture.lock.mockResolvedValue({ locked: mode === "locked" });
  await mount(mode === "locked");
  await vi.advanceTimersByTimeAsync(10);
  expect(phases).toEqual(["shell", mode === "locked" ? "locked" : "dormant"]);
  expect(fixture.load).not.toHaveBeenCalled();
  store.workspaceActive.value = true;
  store.appLock.state!.locked = false;
  await nextTick();
  await vi.dynamicImportSettled();
  await nextTick();
  expect(document.querySelector(".boot-cover")?.textContent).toBe("Loading");
  expect(phases.at(-1)).toBe("visible");
  expect(store.workspaceRendered.value).toBe(true);
});

it.each(["import", "render", "blank"])("does not accept a failed workspace %s", async failure => {
  const fail = () => { throw new TypeError("private@example.com"); };
  fixture.load.mockImplementation(failure === "import" ? fail : () => ({ default: { render: failure === "render" ? fail : () => null } }));
  await mount();
  await vi.dynamicImportSettled();
  await nextTick();
  expect(reports.some(item => item.startsWith(failure === "import" ? "42:import:" : "42:mount:"))).toBe(true);
  expect(reports.join()).not.toContain("private");
  expect(phases).toEqual(["shell"]);
  expect(store.workspaceRendered.value).toBe(false);
});

it("keeps the guard active until a pending workspace chunk actually resolves", async () => {
  let complete!: (value: ReturnType<typeof loaded>) => void;
  fixture.load.mockReturnValue(new Promise<ReturnType<typeof loaded>>(resolve => { complete = resolve; }));
  await mount();
  await vi.advanceTimersByTimeAsync(15_000);
  expect(phases).toEqual(["shell"]);
  expect(store.workspaceRendered.value).toBe(false);
  complete(loaded());
  await vi.dynamicImportSettled();
  await nextTick();
  expect(phases).toEqual(["shell", "visible"]);
});
