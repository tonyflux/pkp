import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { h, onMounted } from "vue";
import html from "../index.html?raw";
import { mountMain } from "./startup";

const requests: string[] = [];
let accepted = false;
const load = async () => ({ default: {
  emits: ["surface"],
  setup(_: unknown, { emit }) {
    onMounted(() => emit("surface", "visible"));
    return () => h("main", "Workspace");
  },
} });
function bootstrap() {
  const script = new DOMParser().parseFromString(html, "text/html").querySelector("script:not([src])")!;
  new Function(script.textContent!)();
  return window.pkpStartup;
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("chrome", { webview: { postMessage: vi.fn() } });
  accepted = false;
  requests.length = 0;
  vi.stubGlobal("fetch", async (url: string, options: RequestInit) => {
    if (url !== "/pkp/startup") throw Error("not local");
    requests.push((options.headers as Record<string, string>)["X-PKP-Startup"]);
    return { status: accepted ? 204 : 202 };
  });
  document.documentElement.dataset.pkpPage = "41";
  document.body.innerHTML = '<div id="app"></div>';
});
afterEach(() => {
  window.pkpStartup?.finish();
  delete window.pkpStartup;
  delete document.documentElement.dataset.pkpPage;
  document.body.replaceChildren();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("captures entry and resource errors before imports, without retaining any user text", () => {
  const boot = bootstrap()!;
  const module = document.createElement("script");
  module.type = "module";
  const style = document.createElement("link");
  style.rel = "stylesheet";
  document.head.append(module, style);
  module.dispatchEvent(new Event("error"));
  style.dispatchEvent(new Event("error"));
  module.remove(); style.remove();
  window.dispatchEvent(new ErrorEvent("error", { error: new SyntaxError("secret"), filename: "private.file", lineno: 4, colno: 17 }));
  const reject = Object.assign(new Event("unhandledrejection"), { reason: { name: "user@example.com", stack: "at https://private.host/file.js:3:99" } });
  window.dispatchEvent(reject);
  boot.finish();
  window.dispatchEvent(reject);
  expect(requests).toEqual(["41:js", "41:script:ResourceError:0:0", "41:style:ResourceError:0:0", "41:entry:SyntaxError:4:17", "41:promise:Error:3:99"]);
});

it("does not let the mount acknowledgement overtake a stylesheet failure during import", async () => {
  const startup = bootstrap()!, invoke = vi.fn();
  await mountMain(async () => {
    const link = document.createElement("link");
    link.rel = "stylesheet";
    document.head.append(link);
    link.dispatchEvent(new Event("error"));
    link.remove();
    return load();
  }, 41, invoke, startup);
  await vi.advanceTimersByTimeAsync(2500);
  expect(requests).toContain("41:style:ResourceError:0:0");
  expect(invoke).not.toHaveBeenCalledWith("pkp:startup:41:visible");
});

it.each(["import", "mount", "root"])('does not publish a blank shell on a failed %s', async cause => {
  const startup = bootstrap()!, invoke = vi.fn();
  if (cause === "root") document.body.replaceChildren();
  const fail = () => { throw new TypeError("private filename"); };
  await mountMain(async () => cause === "import" ? fail() : { default: { render: fail } }, 41, invoke, startup);
  expect(invoke).not.toHaveBeenCalledWith("pkp:startup:41:visible");
  expect(requests.some(s => s.startsWith(`41:${cause === "root" ? "mount:Error" : cause + ":TypeError"}:`))).toBe(true);
  expect(requests.join()).not.toContain("private");
});

it("resends a dropped mount without mounting twice, then stops after native acceptance", async () => {
  let calls = 0;
  const startup = bootstrap()!;
  const bridge = vi.fn();
  startup.runtime(bridge);
  startup.progress("entry");
  await mountMain(load, 41, event => {
    if (event === "pkp:startup:41:visible") accepted = ++calls === 2;
  }, startup);
  const original = document.querySelector("main");
  await vi.advanceTimersByTimeAsync(10_000);
  expect(original?.textContent).toBe("Workspace");
  expect(document.querySelector("main")).toBe(original);
  expect(calls).toBe(2);
  expect(requests).toEqual(["41:js", "41:probe:visible", "41:probe:visible"]);
  expect(bridge.mock.calls.map(([signal]) => signal)).toEqual(["pkp:startup:41:runtime", "pkp:startup:41:entry", "pkp:startup:41:component", "pkp:startup:41:mount"]);
});

it("bounds bridge failures even if native calls throw", async () => {
  const invoke = vi.fn((_signal: string) => { throw new TypeError("private url"); });
  const start = bootstrap()!;
  start.runtime(invoke);
  await mountMain(load, 41, invoke, start);
  await vi.advanceTimersByTimeAsync(60_000);
  expect(invoke.mock.calls.filter(([signal]) => signal === "pkp:startup:41:visible")).toHaveLength(4);
  expect(requests).toContain("41:bridge-wait");
  expect(requests.at(-1)).toMatch(/^41:bridge:TypeError:\d+:\d+$/);
});

it("continues to publish a mount with no response from the local diagnostics endpoint", async () => {
  vi.stubGlobal("fetch", () => new Promise(() => {}));
  const invoke = vi.fn();
  const start = bootstrap()!;
  start.runtime(invoke);
  await mountMain(load, 41, invoke, start);
  await vi.advanceTimersByTimeAsync(60_000);
  expect(invoke.mock.calls.filter(([event]) => event === "pkp:startup:41:visible")).toHaveLength(4);
});

it("distinguishes a silent missing native transport from an ignored message", async () => {
  vi.stubGlobal("chrome", undefined);
  const start = bootstrap()!, invoke = vi.fn();
  start.runtime(invoke);
  await mountMain(load, 41, invoke, start);
  await vi.advanceTimersByTimeAsync(60_000);
  expect(requests).toContain("41:bridge-missing");
  expect(requests.some(e => e.includes(":probe:"))).toBe(false);
  expect(invoke).not.toHaveBeenCalled();
});

it("reports a throwing Wails runtime initializer even before entry executes", () => {
  bootstrap();
  vi.stubGlobal("_wails", { invoke: vi.fn() });
  window.dispatchEvent(new ErrorEvent("error", { error: new TypeError("private"), lineno: 7, colno: 12 }));
  expect(requests).toContain("41:bridge:TypeError:7:12");
});

it("does not classify a lost native message as a missing bridge", async () => {
  const start = bootstrap()!, invoke = vi.fn();
  start.runtime(invoke);
  await mountMain(load, 41, invoke, start);
  await vi.advanceTimersByTimeAsync(60_000);
  expect(requests.filter(e => e === "41:probe:visible")).toHaveLength(4);
  expect(requests).not.toContain("41:bridge-missing");
});

it("does not install startup listeners for browser or detached player documents", () => {
  document.documentElement.dataset.pkpPage = "0";
  expect(bootstrap()).toBeUndefined();
  const saved = location.href;
  try {
    history.replaceState(null, "", "/?window=player");
    document.documentElement.dataset.pkpPage = "1";
    expect(bootstrap()).toBeUndefined();
    expect(requests).toEqual([]);
  } finally { history.replaceState(null, "", saved); }
});
