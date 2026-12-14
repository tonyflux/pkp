import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, type App } from "vue";

const backend = vi.hoisted(() => ({ servers: vi.fn(), tools: vi.fn(), create: vi.fn(), set: vi.fn(), remove: vi.fn(), setSecret: vi.fn(), setEnv: vi.fn(), authorize: vi.fn(), disconnect: vi.fn(), cancel: vi.fn(), importServers: vi.fn(), preview: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({ DriveService: { AIMCPServers: backend.servers, AIMCPServerTools: backend.tools, AICreateMCPServer: backend.create, AISetMCPServer: backend.set, AIRemoveMCPServer: backend.remove, AISetMCPSecret: backend.setSecret, AISetMCPEnvironment: backend.setEnv, AIAuthorizeMCP: backend.authorize, AIClearMCPOAuth: backend.disconnect, AICancel: backend.cancel, AIImportMCPServers: backend.importServers, AIPreviewMCPServers: backend.preview } }));
import AIMCPSettings from "./components/AIMCPSettings.vue";
import AIExtensionsSettings from "./components/AIExtensionsSettings.vue";
import { onWindows } from "./dom";
let app: App | undefined;
let host: HTMLDivElement;
const settle = async () => { for (let i = 0; i < 8; i++) { await Promise.resolve(); await nextTick(); } };
function deferred<T>() {
  return (Promise as PromiseConstructor & { withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason?: unknown) => void } }).withResolvers<T>();
}
function activeModal() {
  return Array.from(document.querySelectorAll<HTMLElement>('[role="dialog"]')).at(-1);
}
function modal(labelledby: string) {
  const element = document.querySelector<HTMLElement>(`[role="dialog"][aria-labelledby="${labelledby}"]`);
  if (!element) throw new Error(`missing dialog ${labelledby}`);
  return element;
}
function button(text: string, root?: ParentNode) {
  const roots = root ? [root] : [...(activeModal() ? [activeModal()!] : []), host];
  for (const scope of roots) {
    const buttons = Array.from(scope.querySelectorAll("button"));
    const found = buttons.find(el => el.textContent?.trim() === text) ?? buttons.find(el => el.textContent?.includes(text));
    if (found) return found;
  }
  throw new Error(`missing button ${text}`);
}
function dialog() {
  return modal("mcp-confirm-title");
}
async function answer(accept: boolean) {
  const buttons = dialog().querySelectorAll<HTMLButtonElement>(".sheet-actions button");
  buttons[accept ? 1 : 0].click();
  await settle();
}
const remote = { name: "remote", transport: "http", command: "", args: [], url: "https://example.com/mcp", enabled: false, hasSecret: false, hasEnvironment: false, hasOAuth: false, oauthAvailable: true, version: "a".repeat(64) };
const connected = { ...remote, hasOAuth: true, version: "b".repeat(64) };
const challenge = new Error('MCP server "remote": MCP OAuth authorization required');
// Wails Call.RuntimeError extends Error and preserves the Go error text in .message.
const proxyRequest = (origin: string) => Object.assign(new Error(`MCP OAuth proxy approval required: ${origin}`), { name: "RuntimeError" });
const browserRequest = (origin: string) => Object.assign(new Error(`MCP OAuth browser approval required: ${origin}`), { name: "RuntimeError" });
const combinedRequest = (payload: unknown) => Object.assign(new Error(`MCP OAuth approval required: ${typeof payload === "string" ? payload : JSON.stringify(payload)}`), { name: "RuntimeError" });
async function mountSettings() {
  host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
}
async function changeInput(input: HTMLInputElement | HTMLTextAreaElement, value: string) {
  input.value = value; input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
}
afterEach(() => { app?.unmount(); app = undefined; document.body.replaceChildren(); localStorage.removeItem("pkp.mcp.testResults"); vi.restoreAllMocks(); vi.resetAllMocks(); });
describe("MCP settings", () => {
  it("previews and applies real examples without importing or overwriting without consent", async () => {
    backend.servers.mockResolvedValue([]);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("从 JSON 导入").click(); await settle();
    const sheet = modal("mcp-import-title");
    const input = sheet.querySelector<HTMLTextAreaElement>("textarea")!;
    const preview = () => JSON.parse(sheet.querySelector(".json-example")!.textContent!);
    const stdio = { mcpServers: { everything: { command: onWindows ? "cmd" : "npx", args: onWindows ? ["/c", "npx", "-y", "@modelcontextprotocol/server-everything@2.4.0"] : ["-y", "@modelcontextprotocol/server-everything@2.4.0"] } } };
    const http = { mcpServers: { "statsig-docs": { url: "https://docs.statsig.com/api/mcp" } } };
    expect(preview()).toEqual(stdio);
    expect(sheet.textContent).toContain("Node.js 24");
    const stdioRadio = sheet.querySelector<HTMLInputElement>('input[name="mcp-example"][value="stdio"]')!;
    const httpRadio = sheet.querySelector<HTMLInputElement>('input[name="mcp-example"][value="http"]')!;
    expect(stdioRadio.checked).toBe(true);
    expect(httpRadio.checked).toBe(false);
    button("使用此示例").click(); await settle();
    expect(JSON.parse(input.value)).toEqual(stdio);
    input.value = "pasted data"; input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    httpRadio.click(); await settle();
    expect(httpRadio.checked).toBe(true);
    expect(preview()).toEqual(http);
    expect(input.value).toBe("pasted data");
    expect(sheet.textContent).toContain("无需 API 密钥");
    button("使用此示例").click(); await settle();
    expect(dialog().textContent).toContain("使用此示例将覆盖当前 JSON 内容");
    await answer(false);
    expect(input.value).toBe("pasted data");
    button("使用此示例").click(); await settle(); await answer(true);
    expect(JSON.parse(input.value)).toEqual(http);
    stdioRadio.click(); await settle();
    expect(stdioRadio.checked).toBe(true);
    expect(preview()).toEqual(stdio);
    expect(JSON.parse(input.value)).toEqual(http);
    expect(backend.importServers).not.toHaveBeenCalled();
    expect(backend.set).not.toHaveBeenCalled();
    expect(backend.tools).not.toHaveBeenCalled();
  });
  it("summarizes imports without exposing credentials or claiming validation", async () => {
    backend.servers.mockResolvedValue([]); backend.preview.mockResolvedValue([{ name: "local", transport: "stdio", executable: "npx", origin: "", argumentCount: 3, hasCredential: true }, { name: "remote", transport: "http", executable: "", origin: "https://example.com", argumentCount: 0, hasCredential: true }]);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("从 JSON 导入").click(); await settle();
    const sheet = modal("mcp-import-title");
    const input = sheet.querySelector<HTMLTextAreaElement>("textarea")!;
    input.value = JSON.stringify({ mcpServers: {
      local: { command: "npx", args: ["server", "--token", "sensitive"], env: { KEY: "sensitive" } },
      remote: { url: "https://user:pass@example.com/mcp?token=hidden#fragment", headers: { Authorization: "Bearer remote-secret" } },
    } });
    input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    expect(sheet.querySelector(".import-preview")).toBeNull(); expect(button("导入").disabled).toBe(true);
    button("预览导入").click(); await settle();
    expect(backend.preview).toHaveBeenCalledWith(input.value);
    const summary = sheet.querySelector(".import-preview")!.textContent!;
    expect(summary).toContain("尚未导入");
    expect(summary).toContain("local"); expect(summary).toContain("npx"); expect(summary).toContain("参数个数：3");
    expect(summary).toContain("https://example.com"); expect(summary).toContain("包含凭据");
    for (const secret of ["sensitive", "remote-secret", "user", "pass", "hidden", "fragment", "/mcp"]) expect(summary).not.toContain(secret);
    expect(backend.importServers).not.toHaveBeenCalled();
    input.value += " "; input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    expect(sheet.querySelector(".import-preview")).toBeNull(); expect(button("导入").disabled).toBe(true);
  });
  it("keeps invalid drafts after preview rejection", async () => {
    backend.servers.mockResolvedValue([]); backend.preview.mockRejectedValue(new Error("invalid MCP import JSON"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("从 JSON 导入").click(); await settle();
    const sheet = modal("mcp-import-title");
    const input = sheet.querySelector<HTMLTextAreaElement>("textarea")!;
    input.value = "{secret"; input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    button("预览导入").click(); await settle();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("JSON 格式无效");
    expect(input.value).toBe("{secret"); expect(button("导入").disabled).toBe(true);
    expect(backend.importServers).not.toHaveBeenCalled();
  });
  it("imports multiple servers only on click, refreshes and clears the input", async () => {
    backend.servers.mockResolvedValueOnce([]).mockResolvedValue([
      { name: "local", transport: "stdio", command: "npx", args: [], url: "", enabled: false, hasSecret: false, hasEnvironment: true },
      { name: "remote", transport: "http", command: "", args: [], url: "https://example.com/mcp", enabled: false, hasSecret: false, hasEnvironment: false },
    ]); backend.preview.mockResolvedValue([{ name: "local", transport: "stdio", executable: "npx", origin: "", argumentCount: 0, hasCredential: true }, { name: "remote", transport: "http", executable: "", origin: "https://example.com", argumentCount: 0, hasCredential: false }]);
    const pending = deferred<string[]>(); backend.importServers.mockReturnValue(pending.promise);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("从 JSON 导入").click(); await settle();
    const sheet = modal("mcp-import-title");
    const input = sheet.querySelector<HTMLTextAreaElement>("textarea")!;
    const json = JSON.stringify({ mcpServers: { local: { command: "npx", env: { KEY: "secret" } }, remote: { url: "https://example.com/mcp" } } });
    input.value = json; input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    button("预览导入").click(); await settle();
    expect(backend.importServers).not.toHaveBeenCalled();
    button("导入").click(); await settle();
    expect(backend.importServers).toHaveBeenCalledWith(json);
    expect(button("取消").disabled).toBe(true);
    expect(button("添加 MCP 服务器").disabled).toBe(true);
    expect(sheet.querySelector<HTMLInputElement>('input[name="mcp-example"][value="http"]')!.matches(":disabled")).toBe(true);
    pending.resolve(["local", "remote"]); await settle();
    expect(host.querySelectorAll(".server")).toHaveLength(2);
    expect(host.textContent).toContain("服务器已导入，默认未启用。");
    expect(host.textContent).toContain("local, remote");
    expect(backend.tools).not.toHaveBeenCalled();
    expect(backend.authorize).not.toHaveBeenCalled();
    button("从 JSON 导入").click(); await settle();
    expect(modal("mcp-import-title").querySelector<HTMLTextAreaElement>("textarea")!.value).toBe("");
  });
  it("retains input on import error and clears it on cancel or switching modes", async () => {
    backend.servers.mockResolvedValue([]); backend.preview.mockResolvedValue([]); backend.importServers.mockRejectedValue(new Error("unsupported format"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("从 JSON 导入").click(); await settle();
    let sheet = modal("mcp-import-title");
    const input = sheet.querySelector<HTMLTextAreaElement>("textarea")!;
    input.value = '{"secret":"value"}'; input.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    button("预览导入").click(); await settle();
    button("导入").click(); await settle();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("unsupported format");
    expect(input.value).toBe('{"secret":"value"}');
    button("取消").click(); await settle();
    button("从 JSON 导入").click(); await settle();
    sheet = modal("mcp-import-title");
    const next = sheet.querySelector<HTMLTextAreaElement>("textarea")!; expect(next.value).toBe("");
    next.value = "secret"; next.dispatchEvent(new Event("input", { bubbles: true })); await settle();
    button("添加 MCP 服务器").click(); await settle();
    expect(modal("mcp-edit-title").querySelector("form")).not.toBeNull();
    button("从 JSON 导入").click(); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-edit-title"]')).toBeNull();
    expect(modal("mcp-import-title").querySelector<HTMLTextAreaElement>("textarea")!.value).toBe("");
  });
  it("switches transport with the app menu and saves the selected server type", async () => {
    backend.servers.mockResolvedValue([]);
    const saving = deferred<void>();
    backend.create.mockReturnValue(saving.promise);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("添加 MCP 服务器").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const face = sheet.querySelector<HTMLElement>('[role="combobox"][aria-label="连接方式"]')!;
    vi.spyOn(face, "getBoundingClientRect").mockReturnValue(new DOMRect(20, 200, 300, 40));
    expect(face.textContent).toContain("HTTP");
    expect(sheet.querySelector('input[type="url"]')).not.toBeNull();
    expect(sheet.textContent).not.toContain("通过浏览器授权");
    const key = (target: Element, value: string) => target.dispatchEvent(new KeyboardEvent("keydown", { key: value, bubbles: true, cancelable: true }));
    key(face, "Enter");
    await vi.waitFor(() => expect(document.activeElement?.getAttribute("role")).toBe("option"));
    key(document.activeElement!, "ArrowUp");
    key(document.activeElement!, "Enter"); await settle();
    expect(face.textContent).toContain("STDIO");
    expect(sheet.textContent).toContain("参数（JSON 字符串数组）");
    await changeInput(sheet.querySelector<HTMLTextAreaElement>(".server-form textarea")!, "[");
    key(face, "Enter");
    await vi.waitFor(() => expect(document.activeElement?.getAttribute("role")).toBe("option"));
    key(document.activeElement!, "ArrowDown");
    key(document.activeElement!, "Enter"); await settle();
    expect(face.textContent).toContain("HTTP");
    expect(sheet.textContent).not.toContain("参数（JSON 字符串数组）");
    const name = sheet.querySelector<HTMLInputElement>(".server-form input")!;
    const url = sheet.querySelector<HTMLInputElement>('input[type="url"]')!;
    name.value = "remote"; name.dispatchEvent(new Event("input", { bubbles: true }));
    url.value = "https://example.com/mcp"; url.dispatchEvent(new Event("input", { bubbles: true }));
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.create).toHaveBeenCalledWith({ name: "remote", transport: "http", command: "", args: [], url: "https://example.com/mcp", enabled: false, hasSecret: false, hasEnvironment: false });
    expect(face.getAttribute("aria-disabled")).toBe("true");
    face.click(); await settle();
    expect(document.querySelector('[role="listbox"]')).toBeNull();
    saving.resolve(); await settle();
  });
  it("keeps the saved transport when editing and resets new forms to HTTP", async () => {
    backend.servers.mockResolvedValue([{ name: "local", transport: "stdio", command: "server", args: ["--flag"], url: "", enabled: false, hasSecret: false, hasEnvironment: false }]);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("编辑").click(); await settle();
    let sheet = modal("mcp-edit-title");
    expect(sheet.querySelector('[role="combobox"][aria-label="连接方式"]')?.textContent).toContain("STDIO");
    expect(Array.from(sheet.querySelectorAll<HTMLInputElement>('.server-form input[required]')).map(input => input.value)).toContain("server");
    button("取消").click(); await settle();
    button("添加 MCP 服务器").click(); await settle();
    sheet = modal("mcp-edit-title");
    expect(sheet.querySelector('[role="combobox"][aria-label="连接方式"]')?.textContent).toContain("HTTP");
    expect(sheet.querySelector('input[type="url"]')).not.toBeNull();
  });
  it("does not overwrite a saved server when adding a duplicate name", async () => {
    backend.servers.mockResolvedValue([remote]); await mountSettings();
    button("添加 MCP 服务器").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const name = sheet.querySelector<HTMLInputElement>(".server-form input")!;
    const url = sheet.querySelector<HTMLInputElement>('input[type="url"]')!;
    await changeInput(name, remote.name); await changeInput(url, "https://other.example/mcp");
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.set).not.toHaveBeenCalled();
    expect(backend.create).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("已存在同名 MCP 服务器");
    expect(url.value).toBe("https://other.example/mcp");
  });
  it("keeps a new draft if the name was created elsewhere before saving", async () => {
    backend.servers.mockResolvedValue([]); backend.create.mockRejectedValue(new Error("MCP server name already exists")); await mountSettings();
    button("添加 MCP 服务器").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const name = sheet.querySelector<HTMLInputElement>(".server-form input")!;
    const url = sheet.querySelector<HTMLInputElement>('input[type="url"]')!;
    await changeInput(name, "remote"); await changeInput(url, "https://other.example/mcp");
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.create).toHaveBeenCalledOnce(); expect(backend.set).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("已存在同名 MCP 服务器");
    expect(url.value).toBe("https://other.example/mcp");
  });
  it("tests connections without crypto.randomUUID", async () => {
    vi.stubGlobal("crypto", undefined);
    try {
      backend.servers.mockResolvedValue([{ name: "remote", transport: "http", command: "", args: [], url: "https://example.com", enabled: true, hasSecret: false, hasEnvironment: false }]);
      backend.tools.mockResolvedValue([]);
      host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
      button("测试连接").click(); await settle();
      expect(backend.tools).toHaveBeenCalledWith(expect.any(String), "remote", true, "http");
      expect(host.textContent).toContain("最近一次测试成功");
      expect(host.querySelector(".time-meta")?.getAttribute("title")).toBe("测试时间仅保存在本机");
      expect(host.textContent).toContain("不代表服务器可信");
      expect(button("测试连接").disabled).toBe(false);
    } finally { vi.unstubAllGlobals(); }
  });
  it("requires confirmation before testing a disabled local server and lists tools", async () => {
    backend.servers.mockResolvedValue([{ name: "local", transport: "stdio", command: "server", args: [], url: "", enabled: false, hasSecret: false, hasEnvironment: false }]);
    backend.tools.mockResolvedValue([{ tool: "read", description: "Reads data" }]);
    host = document.createElement("div"); document.body.append(host); app = createApp({ render: () => h(AIMCPSettings) }); app.mount(host); await settle();
    button("测试连接").click(); await settle();
    expect(dialog().textContent).toContain("无沙箱隔离"); expect(dialog().querySelector("#mcp-confirm-title")?.textContent).toContain("确认运行本地 MCP 命令"); expect(backend.tools).not.toHaveBeenCalled();
    await answer(false); expect(backend.tools).not.toHaveBeenCalled();
    button("测试连接").click(); await settle(); await answer(true);
    expect(backend.tools).toHaveBeenCalledWith(expect.any(String), "local", true, "stdio");
    expect(host.textContent).toContain("read"); expect(host.textContent).toContain("Reads data");
  });
  it("tests a remote server only when requested", async () => {
    backend.servers.mockResolvedValue([{ name: "remote", transport: "http", command: "", args: [], url: "https://example.com", enabled: true, hasSecret: false, hasEnvironment: false }]);
    backend.tools.mockResolvedValue([]);
    host = document.createElement("div"); document.body.append(host); app = createApp({ render: () => h(AIMCPSettings) }); app.mount(host); await settle();
    expect(backend.tools).not.toHaveBeenCalled(); button("测试连接").click(); await settle();
    expect(backend.tools).toHaveBeenCalledWith(expect.any(String), "remote", true, "http");
    expect(host.textContent).toContain("没有可用工具。");
  });
  it("displays a transport mismatch instead of retrying a stale remote test", async () => {
    backend.servers.mockResolvedValue([{ name: "remote", transport: "http", command: "", args: [], url: "https://example.com", enabled: true, hasSecret: false, hasEnvironment: false }]);
    backend.tools.mockRejectedValue(new Error("MCP server transport changed; reload settings and try again"));
    host = document.createElement("div"); document.body.append(host); app = createApp({ render: () => h(AIMCPSettings) }); app.mount(host); await settle();
    button("测试连接").click(); await settle();
    expect(backend.tools).toHaveBeenCalledOnce();
    expect(backend.tools).toHaveBeenCalledWith(expect.any(String), "remote", true, "http");
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("服务器连接方式已变更");
    expect(host.textContent).toContain("最近一次测试失败");
    expect(host.querySelector(".time-meta")?.getAttribute("title")).toBe("测试时间仅保存在本机");
  });
  it("restores only status and time for the same version without retesting", async () => {
    const version = "a".repeat(64);
    const server = { name: "remote", transport: "http", command: "", args: [], url: "https://example.com/private", enabled: true, hasSecret: true, hasEnvironment: false, version };
    backend.servers.mockResolvedValue([server]); backend.tools.mockResolvedValue([{ tool: "private-tool", description: "private-description" }]);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("测试连接").click(); await settle();
    const saved = localStorage.getItem("pkp.mcp.testResults")!;
    expect(JSON.parse(saved)).toEqual([{ version, state: "success", time: expect.any(Number) }]);
    expect(saved).not.toContain("private");
    app.unmount(); app = createApp(AIMCPSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("最近一次测试成功"); expect(host.querySelector(".time-meta")?.getAttribute("title")).toBe("测试时间仅保存在本机");
    expect(host.textContent).not.toContain("没有可用工具"); expect(host.textContent).not.toContain("private-tool");
    expect(backend.tools).toHaveBeenCalledOnce();
    app.unmount(); backend.servers.mockResolvedValue([{ ...server, version: "b".repeat(64) }]); app = createApp(AIMCPSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("尚未测试"); expect(JSON.parse(localStorage.getItem("pkp.mcp.testResults")!)).toEqual([]);
  });
  it("restores failure without storing the error", async () => {
    const version = "c".repeat(64);
    backend.servers.mockResolvedValue([{ name: "remote", transport: "http", command: "", args: [], url: "https://example.com", enabled: true, hasSecret: false, hasEnvironment: false, version }]);
    backend.tools.mockRejectedValue(new Error("private error"));
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("测试连接").click(); await settle();
    expect(host.textContent).toContain("private error");
    const saved = localStorage.getItem("pkp.mcp.testResults")!;
    expect(JSON.parse(saved)).toEqual([{ version, state: "error", time: expect.any(Number) }]); expect(saved).not.toContain("private error");
    app.unmount(); app = createApp(AIMCPSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("最近一次测试失败"); expect(host.textContent).not.toContain("private error");
    expect(backend.tools).toHaveBeenCalledOnce();
  });
  it("enables a server without changing its properties or testing it", async () => {
    const server = { name: "remote", transport: "http", command: "", args: null, url: "https://example.com", enabled: false, hasSecret: true, hasEnvironment: false };
    backend.servers.mockResolvedValue([{ ...server, hasOAuth: false, oauthAvailable: true, version: remote.version }]); backend.set.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp({ render: () => h(AIMCPSettings) }); app.mount(host); await settle();
    const toggle = host.querySelector<HTMLButtonElement>('[role="switch"]')!;
    toggle.click(); await settle();
    expect(backend.set).toHaveBeenCalledWith({ ...server, enabled: true });
    expect(toggle.getAttribute("aria-checked")).toBe("true"); expect(host.textContent).toContain("已启用");
    expect(backend.tools).not.toHaveBeenCalled();
  });
  it("clears the previous test result after changing enabled state", async () => {
    backend.servers.mockResolvedValue([{ name: "remote", transport: "http", command: "", args: [], url: "https://example.com", enabled: false, hasSecret: false, hasEnvironment: false }]);
    backend.tools.mockResolvedValue([{ tool: "read", description: "Reads data" }]); backend.set.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp({ render: () => h(AIMCPSettings) }); app.mount(host); await settle();
    button("测试连接").click(); await settle();
    expect(host.textContent).toContain("最近一次测试成功");
    host.querySelector<HTMLButtonElement>('[role="switch"]')!.click(); await settle();
    expect(host.textContent).toContain("尚未测试"); expect(host.textContent).not.toContain("Reads data");
    expect(backend.tools).toHaveBeenCalledOnce();
  });
  it("restores the toggle and shows a backend error if enabling fails", async () => {
    backend.servers.mockResolvedValue([{ name: "local", transport: "stdio", command: "server", args: ["--flag"], url: "", enabled: false, hasSecret: false, hasEnvironment: true }]);
    backend.set.mockRejectedValue(new Error("save failed"));
    host = document.createElement("div"); document.body.append(host); app = createApp({ render: () => h(AIMCPSettings) }); app.mount(host); await settle();
    const toggle = host.querySelector<HTMLButtonElement>('[role="switch"]')!;
    toggle.click(); await settle();
    expect(toggle.getAttribute("aria-checked")).toBe("false"); expect(host.textContent).toContain("未启用");
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("save failed");
    expect(backend.tools).not.toHaveBeenCalled();
  });
  it.each([false, true])("authorizes once after an explicit test and retries against the new version (retry fails: %s)", async (retryFails) => {
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValue([connected]);
    backend.tools.mockRejectedValueOnce(challenge);
    if (retryFails) backend.tools.mockRejectedValue(challenge); else backend.tools.mockResolvedValue([{ tool: "search", description: "Search files" }]);
    const grant = deferred<void>(); backend.authorize.mockReturnValue(grant.promise);
    await mountSettings();
    expect(host.textContent).toContain("将打开系统浏览器"); expect(backend.authorize).not.toHaveBeenCalled();
    button("测试连接").click(); await settle();
    expect(backend.authorize).toHaveBeenCalledWith(expect.any(String), remote.name, remote.version, "", [], "");
    expect(host.textContent).toContain("请在浏览器中完成授权（离开此页面将取消）。"); expect(backend.tools).toHaveBeenCalledOnce();
    grant.resolve(); await settle();
    expect(backend.authorize).toHaveBeenCalledOnce(); expect(backend.tools).toHaveBeenCalledTimes(2);
    expect(backend.tools).toHaveBeenLastCalledWith(expect.any(String), remote.name, true, "http");
    expect(host.textContent).toContain("已保存 OAuth 凭据"); expect(host.textContent).toContain(retryFails ? "最近一次测试失败" : "search");
    expect(JSON.parse(localStorage.getItem("pkp.mcp.testResults")!)).toEqual([{ version: connected.version, state: retryFails ? "error" : "success", time: expect.any(Number) }]);
  });
  it.each([
    ["MCP authorization was denied or the callback was invalid", "授权被拒绝"],
    ["cannot reach MCP OAuth server; check HTTPS, network and proxy bypass settings", "请检查 HTTPS 地址、网络和代理设置"],
    ["MCP vault unavailable", "请解锁并允许 PKP 访问"],
    ["MCP authorization server requires a pre-registered public client ID", "服务提供商分配的公共客户端 ID"],
    ["unexpected response", "浏览器授权未完成"],
  ])("gives safe guidance without retrying after %s", async (reason, guidance) => {
    backend.servers.mockResolvedValue([remote]); backend.tools.mockRejectedValue(challenge);
    backend.authorize.mockRejectedValue(new Error(`${reason}: private-response`));
    await mountSettings(); button("测试连接").click(); await settle();
    expect(host.textContent).toContain(guidance); expect(host.textContent).not.toContain("private-response");
    expect(localStorage.getItem("pkp.mcp.testResults")).not.toContain("private-response");
    expect(backend.authorize).toHaveBeenCalledOnce(); expect(backend.tools).toHaveBeenCalledOnce(); expect(button("测试连接").disabled).toBe(false);
  });
  it("confirms each additional proxy origin for the selected saved server, only for this attempt", async () => {
    const issuer = "https://login.example:8443", tokenHost = "https://token.example";
    const confirm = vi.spyOn(window, "confirm");
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValue([connected]);
    backend.tools.mockRejectedValueOnce(challenge).mockResolvedValue([]);
    backend.authorize.mockRejectedValueOnce(proxyRequest(issuer + "/")).mockRejectedValueOnce(proxyRequest(tokenHost));
    await mountSettings(); button("编辑").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const client = Array.from(sheet.querySelectorAll("label")).find(label => label.textContent?.includes("客户端 ID"))!.querySelector("input")!;
    await changeInput(client, "public-client"); button("测试连接").click(); await settle();
    for (const [i, target] of [issuer, tokenHost].entries()) {
      const sheet = dialog();
      const message = sheet.textContent!;
      expect(sheet.querySelector("#mcp-confirm-title")?.textContent).toContain("确认通过代理访问外部站点");
      for (const part of [remote.name, new URL(remote.url).origin, target, "通过代理访问"]) expect(message).toContain(part);
      expect(message).not.toContain(remote.url);
      expect(message).toContain("系统浏览器不受 PKP 跳转限制");
      expect(backend.authorize).toHaveBeenCalledTimes(i + 1);
      await answer(true);
    }
    const id = backend.tools.mock.calls[0][0];
    expect(backend.authorize.mock.calls).toEqual([[], [issuer], [issuer, tokenHost]].map(origins => [id, remote.name, remote.version, "public-client", origins, ""]));
    expect(backend.tools).toHaveBeenCalledTimes(2); expect(localStorage.getItem("pkp.mcp.testResults")).not.toContain(issuer);
    backend.authorize.mockRejectedValueOnce(proxyRequest(issuer));
    button("重新通过浏览器授权").click(); await settle();
    expect(backend.authorize).toHaveBeenCalledTimes(4);
    expect(backend.authorize).toHaveBeenLastCalledWith(expect.any(String), remote.name, connected.version, "public-client", [], "");
    await answer(false);
    expect(confirm).not.toHaveBeenCalled(); expect(modal("mcp-edit-title").textContent).toContain("已取消授权");
  });
  it.each([false, true])("asks before opening a browser with unverified DNS (approved: %s)", async approved => {
    const origin = "https://login.example";
    const confirm = vi.spyOn(window, "confirm");
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValue([connected]);
    backend.tools.mockRejectedValueOnce(challenge).mockResolvedValue([]);
    backend.authorize.mockRejectedValueOnce(browserRequest(origin)).mockResolvedValue(undefined);
    await mountSettings(); button("测试连接").click(); await settle();
    const sheet = dialog();
    const message = sheet.textContent!;
    expect(sheet.querySelector("#mcp-confirm-title")?.textContent).toContain("确认打开外部授权页面");
    for (const part of [remote.name, new URL(remote.url).origin, origin, "Fake-IP", "内网", "系统浏览器"]) expect(message).toContain(part);
    expect(backend.authorize).toHaveBeenCalledOnce();
    await answer(approved);
    expect(confirm).not.toHaveBeenCalled(); expect(backend.authorize).toHaveBeenCalledTimes(approved ? 2 : 1);
    if (approved) {
      expect(backend.authorize).toHaveBeenLastCalledWith(expect.any(String), remote.name, remote.version, "", [], origin);
      expect(backend.tools).toHaveBeenCalledTimes(2);
    } else {
      expect(backend.tools).toHaveBeenCalledOnce(); expect(host.textContent).toContain("已取消授权");
    }
  });
  it.each([false, true])("consolidates multiple OAuth approvals into one dialog (approved: %s)", async approved => {
    const tokenOrigin = "https://token.example", regOrigin = "https://reg.example:8443", browserOrigin = "https://login.example";
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValue([connected]);
    backend.tools.mockRejectedValueOnce(challenge).mockResolvedValue([]);
    backend.authorize.mockRejectedValueOnce(combinedRequest({ proxyOrigins: [tokenOrigin + "/", regOrigin], browserOrigin })).mockResolvedValue(undefined);
    await mountSettings(); button("测试连接").click(); await settle();
    const sheet = dialog();
    expect(sheet.querySelector("#mcp-confirm-title")?.textContent).toContain("确认 OAuth 授权连接");
    const sections = Array.from(sheet.querySelectorAll(".confirm-section"));
    expect(sections).toHaveLength(2);
    expect(sections[0].textContent).toContain("通过代理访问的外部站点");
    expect(sections[0].textContent).toContain(tokenOrigin);
    expect(sections[0].textContent).toContain(regOrigin);
    expect(sections[1].textContent).toContain("在系统浏览器中打开的授权页面");
    expect(sections[1].textContent).toContain(browserOrigin);
    expect(sheet.textContent).not.toContain(remote.url);
    expect(backend.authorize).toHaveBeenCalledOnce();
    await answer(approved);
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-confirm-title"]')).toBeNull();
    expect(backend.authorize).toHaveBeenCalledTimes(approved ? 2 : 1);
    if (approved) {
      expect(backend.authorize).toHaveBeenLastCalledWith(expect.any(String), remote.name, remote.version, "", [tokenOrigin, regOrigin], browserOrigin);
      expect(backend.tools).toHaveBeenCalledTimes(2);
    } else {
      expect(backend.tools).toHaveBeenCalledOnce(); expect(host.textContent).toContain("已取消授权");
    }
  });
  it.each([
    ["not-json", "代理授权请求无效"],
    [{}, "代理授权请求无效"],
    [{ proxyOrigins: ["https://token.example"], extra: true }, "代理授权请求无效"],
    [{ proxyOrigins: ["http://token.example"] }, "代理授权请求无效"],
    [{ proxyOrigins: ["https://example.com"] }, "代理授权请求无效"],
    [{ proxyOrigins: ["https://token.example", "https://token.example"] }, "代理授权请求无效"],
    [{ proxyOrigins: Array.from({ length: 9 }, (_, i) => `https://h${i}.example`) }, "代理授权请求无效"],
    [{ proxyOrigins: ["https://token.example"], browserOrigin: "https://login.example/path" }, "浏览器授权请求无效"],
    [{ proxyOrigins: ["https://token.example"], browserOrigin: 123 }, "浏览器授权请求无效"],
  ])("rejects invalid combined OAuth approval payloads without prompting: %j", async (payload, expectedError) => {
    backend.servers.mockResolvedValue([remote]); backend.authorize.mockRejectedValue(combinedRequest(payload));
    await mountSettings(); button("编辑").click(); await settle(); button("通过浏览器授权").click(); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-confirm-title"]')).toBeNull();
    expect(backend.authorize).toHaveBeenCalledOnce();
    expect(modal("mcp-edit-title").textContent).toContain(expectedError);
  });
  it("rejects non-RuntimeError or second browser origin in combined OAuth approval", async () => {
    backend.servers.mockResolvedValue([remote]);
    const nonRuntime = new Error('MCP OAuth approval required: {"proxyOrigins":["https://token.example"],"browserOrigin":"https://login.example"}');
    backend.authorize
      .mockRejectedValueOnce(nonRuntime)
      .mockRejectedValueOnce(combinedRequest({ proxyOrigins: ["https://token.example"], browserOrigin: "https://login.example" }))
      .mockRejectedValueOnce(combinedRequest({ proxyOrigins: ["https://reg.example"], browserOrigin: "https://other.example" }));
    await mountSettings(); button("编辑").click(); await settle(); button("通过浏览器授权").click(); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-confirm-title"]')).toBeNull();
    expect(document.body.textContent).not.toContain("token.example");
    button("通过浏览器授权").click(); await settle();
    expect(dialog().textContent).toContain("https://login.example");
    await answer(true);
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-confirm-title"]')).toBeNull();
    expect(backend.authorize).toHaveBeenCalledTimes(3);
    expect(modal("mcp-edit-title").textContent).toContain("浏览器授权请求无效");
  });
  it.each(["http://login.example", "https://user:secret@login.example", "https://login.example/path", "https://login.example?token=secret", "https://login.example#secret", "https://login.example\n", "https://login.example\\path"])("rejects invalid browser approval origins: %j", async raw => {
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    backend.servers.mockResolvedValue([remote]); backend.authorize.mockRejectedValue(browserRequest(raw));
    await mountSettings(); button("编辑").click(); await settle(); button("通过浏览器授权").click(); await settle();
    expect(confirm).not.toHaveBeenCalled(); expect(backend.authorize).toHaveBeenCalledOnce();
    expect(modal("mcp-edit-title").textContent).toContain("浏览器授权请求无效");
  });
  it("does not repeatedly prompt for changed browser destinations", async () => {
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    backend.servers.mockResolvedValue([remote]); backend.authorize.mockRejectedValueOnce(browserRequest("https://login.example")).mockRejectedValueOnce(browserRequest("https://other.example"));
    await mountSettings(); button("编辑").click(); await settle(); button("通过浏览器授权").click(); await settle();
    expect(dialog().textContent).toContain("https://login.example"); await answer(true);
    expect(confirm).not.toHaveBeenCalled(); expect(backend.authorize).toHaveBeenCalledTimes(2); expect(modal("mcp-edit-title").textContent).toContain("浏览器授权请求无效");
  });
  it.each(["http://login.example", "https://example.com", "https://user:secret@login.example", "https://login.example/path", "https://login.example?token=secret", "https://login.example#secret", "https://login.example\n", "https://login.example\\path"])('never asks for proxy access to an invalid or non-additional origin: %j', async raw => {
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true); backend.servers.mockResolvedValue([remote]);
    backend.authorize.mockRejectedValue(proxyRequest(raw)); await mountSettings();
    button("编辑").click(); await settle(); button("通过浏览器授权").click(); await settle();
    expect(confirm).not.toHaveBeenCalled(); expect(backend.authorize).toHaveBeenCalledOnce();
    expect(modal("mcp-edit-title").textContent).toContain("代理授权请求无效"); expect(document.body.textContent).not.toContain("login.example");
  });
  it("ignores text resembling proxy approval outside the native error prefix", async () => {
    const native = proxyRequest("https://login.example");
    backend.servers.mockResolvedValue([remote]);
    backend.authorize.mockRejectedValueOnce(new Error(native.message)).mockRejectedValueOnce(Object.assign(new Error("response: " + native.message), { name: native.name }));
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    await mountSettings(); button("编辑").click(); await settle();
    for (let i = 0; i < 2; i++) { button("通过浏览器授权").click(); await settle(); }
    expect(confirm).not.toHaveBeenCalled(); expect(backend.authorize).toHaveBeenCalledTimes(2); expect(document.body.textContent).not.toContain("login.example");
  });
  it("reports a stale version on the proxy retry without testing the replacement", async () => {
    const replacement = { ...remote, version: "c".repeat(64), url: "https://changed.example" };
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValue([replacement]); backend.tools.mockRejectedValue(challenge);
    const confirm = vi.spyOn(window, "confirm");
    backend.authorize.mockRejectedValueOnce(proxyRequest("https://login.example")).mockRejectedValueOnce(new Error("MCP server changed; reload settings and try again"));
    await mountSettings(); button("测试连接").click(); await settle();
    expect(dialog().textContent).toContain("https://login.example"); await answer(true); expect(confirm).not.toHaveBeenCalled();
    expect(backend.authorize).toHaveBeenLastCalledWith(expect.any(String), remote.name, remote.version, "", ["https://login.example"], "");
    expect(backend.tools).toHaveBeenCalledOnce(); expect(host.querySelector('[role="alert"]')?.textContent).toContain("服务器配置已更改");
  });
  it.each(["repeated", "ninth"])("stops without prompting for a %s proxy origin", async kind => {
    const confirm = vi.spyOn(window, "confirm"); backend.servers.mockResolvedValue([remote]);
    backend.authorize.mockImplementation((_id, _name, _version, _clientID, origins: string[]) => Promise.reject(proxyRequest(`https://h${kind === "repeated" ? 0 : origins.length}.example`)));
    await mountSettings(); button("编辑").click(); await settle(); button("通过浏览器授权").click();
    const limit = kind === "repeated" ? 1 : 8;
    for (let i = 0; i < limit; i++) { await vi.waitFor(() => expect(dialog().textContent).toContain(`https://h${i}.example`)); await answer(true); }
    await vi.waitFor(() => expect(modal("mcp-edit-title").textContent).toContain("代理授权请求无效"));
    expect(confirm).not.toHaveBeenCalled(); expect(backend.authorize).toHaveBeenCalledTimes(limit + 1);
  });
  it.each(["cancel", "escape", "unmount"])("does not retry authorization when the approval is dismissed by %s", async action => {
    backend.servers.mockResolvedValue([remote]); backend.tools.mockRejectedValue(challenge);
    backend.authorize.mockRejectedValue(proxyRequest("https://login.example")); backend.cancel.mockResolvedValue(undefined);
    await mountSettings(); button("测试连接").click(); await settle();
    expect(dialog().textContent).toContain("https://login.example");
    expect(backend.authorize).toHaveBeenCalledOnce();
    if (action === "cancel") await answer(false);
    else if (action === "escape") { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); await settle(); }
    else { app!.unmount(); app = undefined; await settle(); }
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-confirm-title"]')).toBeNull();
    expect(backend.authorize).toHaveBeenCalledOnce(); expect(backend.tools).toHaveBeenCalledOnce();
    if (action !== "unmount") expect(host.textContent).toContain("已取消授权");
  });
  it("never opens authorization if the user cancels the HTTP test before login", async () => {
    const pending = deferred<never>(); backend.tools.mockReturnValue(pending.promise);
    backend.servers.mockResolvedValue([remote]); backend.cancel.mockResolvedValue(undefined);
    await mountSettings(); button("测试连接").click(); await settle(); button("取消测试").click();
    expect(backend.cancel).toHaveBeenCalledWith(backend.tools.mock.calls[0][0]);
    pending.reject(challenge); await settle();
    expect(backend.authorize).not.toHaveBeenCalled(); expect(host.textContent).toContain("已取消"); expect(button("测试连接").disabled).toBe(false);
  });
  it.each(["cancel", "unmount"])("cancels a browser grant on %s without retesting", async (action) => {
    backend.servers.mockResolvedValue([remote]); backend.tools.mockRejectedValue(challenge); backend.cancel.mockResolvedValue(undefined);
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    const grant = deferred<void>(); backend.authorize.mockReturnValue(grant.promise);
    await mountSettings(); button("测试连接").click(); await settle();
    if (action === "cancel") button("取消授权").click(); else { app!.unmount(); app = undefined; }
    expect(backend.cancel).toHaveBeenCalledWith(backend.authorize.mock.calls[0][0]);
    grant.reject(proxyRequest("https://login.example")); await settle();
    expect(confirm).not.toHaveBeenCalled(); expect(backend.authorize).toHaveBeenCalledOnce();
    if (action === "cancel") { expect(host.textContent).toContain("已取消授权"); expect(button("测试连接").disabled).toBe(false); }
    else expect(backend.servers).toHaveBeenCalledOnce();
    expect(backend.tools).toHaveBeenCalledOnce(); expect(host.textContent).not.toContain("private-response");
  });
  it.each([false, undefined, true])("requires explicit native capability and no manual Bearer (capability: %s)", async oauthAvailable => {
    const hasSecret = oauthAvailable === true;
    backend.servers.mockResolvedValue([{ ...remote, oauthAvailable, hasSecret }]); backend.tools.mockRejectedValue(challenge);
    await mountSettings(); button("编辑").click(); await settle();
    const sheet = modal("mcp-edit-title");
    expect(sheet.textContent).not.toContain("将打开系统浏览器");
    if (hasSecret) { expect(button("通过浏览器授权").disabled).toBe(true); expect(button("清除凭据").disabled).toBe(false); }
    else expect(sheet.textContent).not.toContain("通过浏览器授权");
    button("测试连接").click(); await settle();
    expect(backend.tools).toHaveBeenCalledOnce(); expect(backend.authorize).not.toHaveBeenCalled();
  });
  it("authorizes a saved server with its optional client ID and disconnects only the current local grant", async () => {
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValueOnce([connected]).mockResolvedValue([remote]);
    await mountSettings(); button("编辑").click(); await settle();
    const editSheet = modal("mcp-edit-title");
    const id = Array.from(editSheet.querySelectorAll("label")).find(label => label.textContent?.includes("客户端 ID"))!.querySelector("input")!;
    await changeInput(id, "public-client"); button("通过浏览器授权").click(); await settle();
    expect(backend.authorize).toHaveBeenCalledWith(expect.any(String), remote.name, remote.version, "public-client", [], "");
    expect(button("重新通过浏览器授权").disabled).toBe(false); expect(editSheet.querySelector<HTMLInputElement>('input[type="password"]')!.disabled).toBe(true);
    expect(editSheet.textContent).toContain("如需断开，请关闭此窗口后在顶部「管理 OAuth 凭据」中操作。");
    button("管理 OAuth 凭据").click(); await settle();
    const credSheet = modal("mcp-credentials-title");
    button("断开 OAuth").click(); await settle();
    expect(backend.disconnect).not.toHaveBeenCalled();
    credSheet.querySelector<HTMLButtonElement>("#mcp-credentials .confirm-go")!.click(); await settle();
    expect(backend.disconnect).toHaveBeenCalledWith(remote.name, connected.version); expect(credSheet.textContent).toContain("没有已保存的 MCP OAuth 凭据");
    expect(credSheet.textContent).toContain("已断开本机 OAuth 凭据，并已停用该服务器。");
    expect(backend.tools).not.toHaveBeenCalled();
  });
  it("manages saved OAuth grants individually without changing other servers", async () => {
    const second = { ...connected, name: "second", url: "https://second.example/mcp", version: "c".repeat(64) };
    const noGrant = { ...connected, hasOAuth: false, version: "d".repeat(64) };
    backend.servers.mockResolvedValueOnce([connected, second]).mockResolvedValue([noGrant, second]);
    backend.disconnect.mockResolvedValue(undefined);
    await mountSettings(); button("管理 OAuth 凭据").click(); await settle();
    const list = () => modal("mcp-credentials-title").querySelector<HTMLElement>("#mcp-credentials")!;
    expect(list().textContent).toContain(remote.name); expect(list().textContent).toContain(second.name);
    list().querySelector<HTMLButtonElement>(".credential-item button")!.click(); await settle();
    list().querySelector<HTMLButtonElement>(".confirm .quiet")!.click(); await settle();
    expect(backend.disconnect).not.toHaveBeenCalled();
    list().querySelector<HTMLButtonElement>(".credential-item button")!.click(); await settle();
    list().querySelector<HTMLButtonElement>(".confirm-go")!.click(); await settle();
    expect(backend.disconnect).toHaveBeenCalledOnce(); expect(backend.disconnect).toHaveBeenCalledWith(remote.name, connected.version);
    expect(list().textContent).not.toContain(remote.name); expect(list().textContent).toContain(second.name);
  });
  it("closes an unsaved edit dialog cleanly when opening Manage OAuth Credentials", async () => {
    backend.servers.mockResolvedValue([connected]);
    await mountSettings(); button("编辑").click(); await settle();
    await changeInput(modal("mcp-edit-title").querySelector<HTMLInputElement>('input[type="url"]')!, "https://changed.example/mcp");
    button("管理 OAuth 凭据").click(); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-edit-title"]')).toBeNull();
    const disconnect = modal("mcp-credentials-title").querySelector<HTMLButtonElement>("#mcp-credentials .credential-row button")!;
    expect(disconnect.disabled).toBe(false);
    expect(backend.disconnect).not.toHaveBeenCalled();
  });
  it("never sends credentials or authorizes against an unsaved URL", async () => {
    backend.servers.mockResolvedValue([remote]); await mountSettings(); button("编辑").click(); await settle();
    const editSheet = modal("mcp-edit-title");
    await changeInput(editSheet.querySelector<HTMLInputElement>('input[type="password"]')!, "manual-secret");
    await changeInput(editSheet.querySelector<HTMLInputElement>('input[type="url"]')!, "https://new.example");
    expect(editSheet.textContent).not.toContain("通过浏览器授权");
    for (const label of ["保存凭据", "清除凭据", "测试连接"]) { expect(button(label).disabled).toBe(true); button(label).click(); }
    expect(backend.setSecret).not.toHaveBeenCalled(); expect(backend.authorize).not.toHaveBeenCalled(); expect(backend.tools).not.toHaveBeenCalled();
  });
  it("does not reuse another server's client ID", async () => {
    const other = { ...remote, name: "other", url: "https://other.example" };
    backend.servers.mockResolvedValue([remote, other]); backend.tools.mockRejectedValue(challenge); backend.authorize.mockRejectedValue(new Error());
    await mountSettings(); button("编辑").click(); await settle();
    const id = Array.from(modal("mcp-edit-title").querySelectorAll("label")).find(label => label.textContent?.includes("客户端 ID"))!.querySelector("input")!;
    await changeInput(id, "wrong-client"); button("取消").click(); await settle();
    host.querySelectorAll<HTMLButtonElement>(".server .actions button:first-child")[1].click(); await settle();
    expect(backend.authorize).toHaveBeenCalledWith(expect.any(String), other.name, other.version, "", [], "");
  });
  it("does not test a replacement endpoint after the authorization round trip", async () => {
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValue([{ ...connected, url: "https://other.example" }]); backend.tools.mockRejectedValue(challenge);
    await mountSettings(); button("测试连接").click(); await settle();
    expect(host.textContent).toContain("服务器配置已更改"); expect(backend.tools).toHaveBeenCalledOnce();
  });
  it("cancels an in-flight connection test when the panel closes", async () => {
    backend.servers.mockResolvedValue([{ name: "remote", transport: "http", command: "", args: [], url: "https://example.com", enabled: true, hasSecret: false, hasEnvironment: false }]);
    const { promise, reject } = deferred<unknown>();
    backend.tools.mockReturnValue(promise);
    backend.cancel.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("测试连接").click(); await settle();
    const id = backend.tools.mock.calls[0][0];
    app.unmount(); app = undefined;
    expect(backend.cancel).toHaveBeenCalledWith(id);
    reject(new Error("cancelled")); await settle();
    expect(backend.servers).toHaveBeenCalledOnce();
  });
  it("shows test progress and tools for a server named hasOwnProperty", async () => {
    backend.servers.mockResolvedValue([{ name: "hasOwnProperty", transport: "http", command: "", args: [], url: "https://example.com", enabled: false, hasSecret: false, hasEnvironment: false }]);
    const { promise, resolve } = deferred<{ tool: string; description: string }[]>();
    backend.tools.mockReturnValue(promise); backend.set.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("尚未测试");
    button("测试连接").click(); await settle();
    expect(host.textContent).toContain("正在测试连接");
    resolve([{ tool: "read", description: "Reads data" }]); await settle();
    expect(host.textContent).toContain("最近一次测试成功"); expect(host.textContent).toContain("Reads data");
    host.querySelector<HTMLButtonElement>('[role="switch"]')!.click(); await settle();
    expect(host.textContent).toContain("尚未测试"); expect(host.textContent).not.toContain("Reads data");
  });
  it.each(["constructor", "toString"])("shows %s as untested without inherited result keys", async (name) => {
    backend.servers.mockResolvedValue([{ name, transport: "http", command: "", args: [], url: "https://example.com", enabled: false, hasSecret: false, hasEnvironment: false }]);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("尚未测试");
    expect(host.textContent).not.toContain("最近一次测试失败");
  });
  it("trims inputs on creation and keeps the form open for immediate credential setup", async () => {
    backend.servers.mockResolvedValueOnce([]).mockResolvedValue([remote]);
    backend.create.mockResolvedValue(undefined);
    await mountSettings();
    button("添加 MCP 服务器").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const name = sheet.querySelector<HTMLInputElement>(".server-form input")!;
    const url = sheet.querySelector<HTMLInputElement>('input[type="url"]')!;
    await changeInput(name, `  ${remote.name}  `);
    await changeInput(url, `  ${remote.url}  `);
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.create).toHaveBeenCalledWith({ name: remote.name, transport: "http", command: "", args: [], url: remote.url, enabled: false, hasSecret: false, hasEnvironment: false });
    expect(sheet.querySelector("form")).not.toBeNull();
    expect(sheet.textContent).toContain("编辑 MCP 服务器");
    expect(sheet.textContent).toContain("服务器已添加，可继续配置凭据或直接测试连接。");
    expect(sheet.textContent).toContain("HTTP Bearer 令牌");
  });
  it("rejects invalid server names and HTTP URLs with query strings client-side", async () => {
    backend.servers.mockResolvedValue([]);
    await mountSettings();
    button("添加 MCP 服务器").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const name = sheet.querySelector<HTMLInputElement>(".server-form input")!;
    const url = sheet.querySelector<HTMLInputElement>('input[type="url"]')!;
    await changeInput(name, "bad name!");
    await changeInput(url, "https://example.com/mcp");
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.create).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("服务器名称仅支持");
    await changeInput(name, "valid-name");
    await changeInput(url, "https://example.com/mcp?token=1");
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.create).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("不支持用户名、查询参数");
  });
  it("treats formatted JSON whitespace in STDIO args as unchanged", async () => {
    const local = { name: "local", transport: "stdio", command: "npx", args: ["-y", "pkg"], url: "", enabled: false, hasSecret: false, hasEnvironment: false, version: "d".repeat(64) };
    backend.servers.mockResolvedValue([local]);
    await mountSettings();
    button("编辑").click(); await settle();
    const argsBox = modal("mcp-edit-title").querySelector<HTMLTextAreaElement>(".server-form textarea")!;
    await changeInput(argsBox, '[\n  "-y",\n  "pkg"\n]');
    expect(button("测试连接").disabled).toBe(false);
    expect(button("添加环境变量").disabled).toBe(false);
  });
  it("edits STDIO environment variables via key-value rows and validates keys", async () => {
    const local = { name: "local", transport: "stdio", command: "npx", args: [], url: "", enabled: false, hasSecret: false, hasEnvironment: false, version: "e".repeat(64) };
    backend.servers.mockResolvedValue([local]);
    backend.setEnv.mockResolvedValue(undefined);
    await mountSettings();
    button("编辑").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const keyInput = sheet.querySelector<HTMLInputElement>('input[aria-label="环境变量名称"]')!;
    const valInput = sheet.querySelector<HTMLInputElement>('input[aria-label="环境变量值"]')!;
    await changeInput(keyInput, "BAD-KEY");
    await changeInput(valInput, "secret");
    button("保存凭据").click(); await settle();
    expect(backend.setEnv).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("环境变量键名");
    await changeInput(keyInput, "API_KEY");
    button("添加环境变量").click(); await settle();
    const keys = sheet.querySelectorAll<HTMLInputElement>('input[aria-label="环境变量名称"]');
    const vals = sheet.querySelectorAll<HTMLInputElement>('input[aria-label="环境变量值"]');
    await changeInput(keys[1], "API_KEY");
    await changeInput(vals[1], "other");
    button("保存凭据").click(); await settle();
    expect(backend.setEnv).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("存在重复的环境变量键名");
    await changeInput(keys[1], "OTHER_VAR");
    await changeInput(vals[1], "value2");
    button("保存凭据").click(); await settle();
    expect(backend.setEnv).toHaveBeenCalledWith("local", JSON.stringify({ API_KEY: "secret", OTHER_VAR: "value2" }));
  });
  it("uses inline confirmation before removing a server", async () => {
    backend.servers.mockResolvedValueOnce([remote]).mockResolvedValue([]);
    backend.remove.mockResolvedValue(undefined);
    await mountSettings();
    button("删除").click(); await settle();
    expect(host.querySelector(".delete-confirm")).not.toBeNull();
    expect(backend.remove).not.toHaveBeenCalled();
    host.querySelector<HTMLButtonElement>(".delete-confirm .quiet")!.click(); await settle();
    expect(host.querySelector(".delete-confirm")).toBeNull();
    expect(backend.remove).not.toHaveBeenCalled();
    button("删除").click(); await settle();
    host.querySelector<HTMLButtonElement>(".delete-confirm .confirm-go")!.click(); await settle();
    expect(backend.remove).toHaveBeenCalledWith(remote.name);
  });
  it("flags duplicate server names in JSON preview and blocks import", async () => {
    backend.servers.mockResolvedValue([remote]);
    backend.preview.mockResolvedValue([{ name: remote.name, transport: "http", executable: "", origin: "https://example.com", argumentCount: 0, hasCredential: false }]);
    await mountSettings();
    button("从 JSON 导入").click(); await settle();
    const sheet = modal("mcp-import-title");
    const input = sheet.querySelector<HTMLTextAreaElement>("textarea")!;
    await changeInput(input, JSON.stringify({ mcpServers: { [remote.name]: { url: remote.url } } }));
    button("预览导入").click(); await settle();
    expect(sheet.textContent).toContain("已存在同名服务器");
    expect(button("导入").disabled).toBe(true);
    expect(backend.importServers).not.toHaveBeenCalled();
  });
  it.each([
    ["MCP server did not request OAuth authorization", "未要求 OAuth 授权"],
    ["invalid or unavailable MCP OAuth protected resource metadata", "未找到有效的 OAuth 资源元数据"],
    ["MCP authorization server must advertise matching issuer metadata", "OAuth 元数据不完整"],
    ["MCP public client registration failed", "动态客户端注册失败"],
    ["MCP OAuth code exchange failed", "OAuth 令牌交换失败"],
    ["could not open the system browser for MCP authorization", "无法打开系统浏览器"],
    ["MCP authorization is busy; try again", "正在进行授权"],
  ])("maps OAuth error %s safely without leaking private-response", async (reason, guidance) => {
    backend.servers.mockResolvedValue([remote]);
    backend.tools.mockRejectedValue(challenge);
    backend.authorize.mockRejectedValue(new Error(`${reason}: private-response`));
    await mountSettings();
    button("测试连接").click(); await settle();
    expect(host.textContent).toContain(guidance);
    expect(host.textContent).not.toContain("private-response");
  });
  it("shows a dismissible status notice instead of an alert when OAuth is cancelled", async () => {
    backend.servers.mockResolvedValue([remote]);
    backend.tools.mockRejectedValue(challenge);
    backend.cancel.mockResolvedValue(undefined);
    const grant = deferred<void>();
    backend.authorize.mockReturnValue(grant.promise);
    await mountSettings();
    button("测试连接").click(); await settle();
    button("取消授权").click();
    grant.reject(proxyRequest("https://login.example")); await settle();
    expect(host.querySelector('[role="alert"]')).toBeNull();
    const notice = host.querySelector('.notice[role="status"]');
    expect(notice?.textContent).toContain("已取消授权");
    notice!.querySelector<HTMLButtonElement>("button.dismiss")!.click(); await settle();
    expect(host.querySelector('.notice[role="status"]')).toBeNull();
  });
  it("locks extension tab switching while an MCP connection test is in flight", async () => {
    backend.servers.mockResolvedValue([remote]);
    const pending = deferred<unknown[]>();
    backend.tools.mockReturnValue(pending.promise);
    const change = vi.fn();
    const installing = vi.fn();
    host = document.createElement("div");
    document.body.append(host);
    app = createApp({ render: () => h(AIExtensionsSettings, { modelValue: "mcp", "onUpdate:modelValue": change, onInstalling: installing }) });
    app.mount(host); await settle();
    const skillsTab = host.querySelector<HTMLButtonElement>("#extensions-tab-skills")!;
    expect(skillsTab.disabled).toBe(false);
    button("测试连接").click(); await settle();
    expect(skillsTab.disabled).toBe(true);
    expect(installing).toHaveBeenLastCalledWith(true);
    skillsTab.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true, cancelable: true })); await settle();
    expect(change).not.toHaveBeenCalled();
    pending.resolve([]); await settle();
    expect(skillsTab.disabled).toBe(false);
    expect(installing).toHaveBeenLastCalledWith(false);
  });
  it.each(["https://example.com/mcp?", "https://example.com/mcp#"])("rejects HTTP URL with trailing separator %s client-side", async (badUrl) => {
    backend.servers.mockResolvedValue([]);
    await mountSettings();
    button("添加 MCP 服务器").click(); await settle();
    const sheet = modal("mcp-edit-title");
    const name = sheet.querySelector<HTMLInputElement>(".server-form input")!;
    const url = sheet.querySelector<HTMLInputElement>('input[type="url"]')!;
    await changeInput(name, "remote");
    await changeInput(url, badUrl);
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    expect(backend.create).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("不支持用户名、查询参数");
  });
  it("trims HTTP Bearer token before saving and rejects whitespace-only input", async () => {
    backend.servers.mockResolvedValue([remote]);
    backend.setSecret.mockResolvedValue(undefined);
    await mountSettings();
    button("编辑").click(); await settle();
    const tokenInput = modal("mcp-edit-title").querySelector<HTMLInputElement>('input[type="password"]')!;
    await changeInput(tokenInput, "   ");
    expect(button("保存凭据").disabled).toBe(true);
    await changeInput(tokenInput, "  secret-token  ");
    expect(button("保存凭据").disabled).toBe(false);
    button("保存凭据").click(); await settle();
    expect(backend.setSecret).toHaveBeenCalledWith(remote.name, "secret-token");
  });
  it("rejects empty JSON env object and preserves entries across KV/JSON mode toggle", async () => {
    const local = { name: "local", transport: "stdio", command: "npx", args: [], url: "", enabled: false, hasSecret: false, hasEnvironment: false, version: "f".repeat(64) };
    backend.servers.mockResolvedValue([local]);
    await mountSettings();
    button("编辑").click(); await settle();
    const sheet = modal("mcp-edit-title");
    await changeInput(sheet.querySelector<HTMLInputElement>('input[aria-label="环境变量名称"]')!, "API_KEY");
    await changeInput(sheet.querySelector<HTMLInputElement>('input[aria-label="环境变量值"]')!, "secret");
    button("使用 JSON 编辑").click(); await settle();
    const jsonArea = sheet.querySelector<HTMLTextAreaElement>('textarea[placeholder*="API_KEY"]')!;
    expect(JSON.parse(jsonArea.value)).toEqual({ API_KEY: "secret" });
    await changeInput(jsonArea, "{}");
    button("保存凭据").click(); await settle();
    expect(backend.setEnv).not.toHaveBeenCalled();
    expect(sheet.querySelector('[role="alert"]')?.textContent).toContain("请至少填写一个环境变量");
    await changeInput(jsonArea, '{"NEW_KEY":"val2"}');
    button("使用键值对编辑").click(); await settle();
    expect(sheet.querySelector<HTMLInputElement>('input[aria-label="环境变量名称"]')!.value).toBe("NEW_KEY");
    expect(sheet.querySelector<HTMLInputElement>('input[aria-label="环境变量值"]')!.value).toBe("val2");
  });
  it("ignores stale AIMCPServers responses from earlier loads", async () => {
    const first = deferred<unknown[]>();
    const second = deferred<unknown[]>();
    backend.servers.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
    backend.create.mockResolvedValue(undefined);
    host = document.createElement("div"); document.body.append(host); app = createApp(AIMCPSettings); app.mount(host); await settle();
    button("添加 MCP 服务器").click(); await settle();
    const sheet = modal("mcp-edit-title");
    await changeInput(sheet.querySelector<HTMLInputElement>(".server-form input")!, remote.name);
    await changeInput(sheet.querySelector<HTMLInputElement>('input[type="url"]')!, remote.url);
    sheet.querySelector<HTMLFormElement>("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); await settle();
    second.resolve([remote]); await settle();
    expect(host.querySelectorAll(".server")).toHaveLength(1);
    first.resolve([]); await settle();
    expect(host.querySelectorAll(".server")).toHaveLength(1);
  });
  it("ignores toggleServer and applyExample while another request is busy", async () => {
    backend.servers.mockResolvedValue([remote]);
    const pending = deferred<unknown[]>();
    backend.tools.mockReturnValue(pending.promise);
    await mountSettings();
    button("测试连接").click(); await settle();
    host.querySelector<HTMLButtonElement>('[role="switch"]')!.click(); await settle();
    expect(backend.set).not.toHaveBeenCalled();
    pending.resolve([]); await settle();
    button("从 JSON 导入").click(); await settle();
    const input = modal("mcp-import-title").querySelector<HTMLTextAreaElement>("textarea")!;
    await changeInput(input, '{"existing":true}');
    const previewPending = deferred<unknown[]>();
    backend.preview.mockReturnValue(previewPending.promise);
    button("预览导入").click(); await settle();
    button("使用此示例").click(); await settle();
    expect(document.querySelector("#mcp-confirm-title")).toBeNull();
    previewPending.resolve([]); await settle();
  });
  it("closes Add/Edit/Import/Credentials dialogs cleanly and handles stacked Escape without closing the parent form", async () => {
    backend.servers.mockResolvedValue([connected]);
    await mountSettings();

    button("管理 OAuth 凭据").click(); await settle();
    expect(modal("mcp-credentials-title")).toBeTruthy();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-credentials-title"]')).toBeNull();

    button("从 JSON 导入").click(); await settle();
    const importSheet = modal("mcp-import-title");
    await changeInput(importSheet.querySelector<HTMLTextAreaElement>("textarea")!, "custom-draft");
    button("使用此示例").click(); await settle();
    expect(dialog().textContent).toContain("确认覆盖当前 JSON");
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-confirm-title"]')).toBeNull();
    expect(modal("mcp-import-title").querySelector<HTMLTextAreaElement>("textarea")!.value).toBe("custom-draft");
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-import-title"]')).toBeNull();

    button("编辑").click(); await settle();
    expect(modal("mcp-edit-title")).toBeTruthy();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); await settle();
    expect(document.querySelector('[role="dialog"][aria-labelledby="mcp-edit-title"]')).toBeNull();
  });
  it("reuses the in-memory session tool cache across remounts when expanded without storing tools in localStorage", async () => {
    const version = "e".repeat(64);
    const server = { ...remote, version };
    backend.servers.mockResolvedValue([server]);
    backend.tools.mockResolvedValue([{ tool: "private-tool", description: "Reads cloud items" }]);
    await mountSettings();
    button("测试连接").click(); await settle();
    expect(host.textContent).toContain("private-tool");
    expect(localStorage.getItem("pkp.mcp.testResults")).not.toContain("private-tool");
    app!.unmount(); app = createApp(AIMCPSettings); app.mount(host); await settle();
    expect(host.textContent).toContain("可用工具 (1)");
    expect(host.textContent).not.toContain("private-tool");
    button("可用工具 (1)").click(); await settle();
    expect(host.textContent).toContain("private-tool");
    expect(backend.tools).toHaveBeenCalledOnce();
  });
  it("filters tools when a server returns 6 or more tools and toggles long descriptions", async () => {
    const many = Array.from({ length: 6 }, (_, i) => ({
      tool: `tool_${i}`,
      description: i === 0 ? "L".repeat(150) : `Desc ${i}`,
    }));
    backend.servers.mockResolvedValue([remote]);
    backend.tools.mockResolvedValue(many);
    await mountSettings();
    button("查看可用工具").click(); await settle();
    expect(backend.tools).toHaveBeenCalledOnce();
    const firstDesc = host.querySelector(".tool-card .tool-desc")!;
    expect(firstDesc.classList.contains("clamped")).toBe(true);
    host.querySelector<HTMLElement>(".tool-card")!.click(); await settle();
    expect(firstDesc.classList.contains("clamped")).toBe(false);
    const filter = host.querySelector<HTMLInputElement>('input[aria-label="筛选工具…"]')!;
    await changeInput(filter, "tool_4");
    expect(host.querySelectorAll(".tool-card")).toHaveLength(1);
    expect(host.textContent).toContain("tool_4");
    await changeInput(filter, "no-such-tool");
    expect(host.textContent).toContain("没有匹配的工具。");
  });
  it("renders skeleton cards on initial load and Orbit progress while testing", async () => {
    const listPending = deferred<unknown[]>();
    backend.servers.mockReturnValueOnce(listPending.promise);
    await mountSettings();
    expect(host.querySelectorAll(".server-skeleton .skel").length).toBeGreaterThan(0);
    const toolPending = deferred<unknown[]>();
    backend.tools.mockReturnValue(toolPending.promise);
    listPending.resolve([remote]); await settle();
    button("测试连接").click(); await settle();
    expect(host.querySelector(".card-progress.hairline")).not.toBeNull();
    expect(host.querySelector(".orbit")).not.toBeNull();
    toolPending.resolve([]); await settle();
  });
  it("highlights enabled-but-untested servers with amber warning and offers quick test action", async () => {
    const base = { ...remote, enabled: false, version: "" };
    backend.servers.mockResolvedValue([base]);
    backend.set.mockResolvedValue(undefined);
    backend.tools.mockResolvedValue([]);
    await mountSettings();
    expect(host.querySelector(".status-dot.idle")).not.toBeNull();
    host.querySelector<HTMLButtonElement>('[role="switch"]')!.click(); await settle();
    expect(host.querySelector(".status-dot.warn")).not.toBeNull();
    expect(host.textContent).toContain("已启用但未验证连接");
    expect(host.textContent).toContain("已启用 remote");
    button("立即测试连接").click(); await settle();
    expect(backend.tools).toHaveBeenCalledWith(expect.any(String), remote.name, true, "http");
  });
  it("caps expanded tool cards at 8 by default and toggles showing all tools without nested scroll", async () => {
    const ten = Array.from({ length: 10 }, (_, i) => ({ tool: `tool_${i}`, description: `Desc ${i}` }));
    backend.servers.mockResolvedValue([remote]);
    backend.tools.mockResolvedValue(ten);
    await mountSettings();
    button("查看可用工具").click(); await settle();
    expect(host.querySelectorAll(".tool-card")).toHaveLength(8);
    expect(host.textContent).not.toContain("tool_9");
    button("展开全部 10 个工具").click(); await settle();
    expect(host.querySelectorAll(".tool-card")).toHaveLength(10);
    expect(host.textContent).toContain("tool_9");
    button("仅显示前 8 个").click(); await settle();
    expect(host.querySelectorAll(".tool-card")).toHaveLength(8);
    const filter = host.querySelector<HTMLInputElement>('input[aria-label="筛选工具…"]')!;
    await changeInput(filter, "tool_9");
    expect(host.querySelectorAll(".tool-card")).toHaveLength(1);
    expect(host.textContent).toContain("tool_9");
  });
});
