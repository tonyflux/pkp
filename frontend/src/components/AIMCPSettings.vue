<script lang="ts">
type Tool = { tool: string; description: string };
// Session-only in-memory tool cache: shared across mounts and never persisted to localStorage or disk.
const sessionToolCache = new Map<string, Tool[]>();
function toolCacheKey(name: string, version?: string) {
  return version ? `${name}\0${version}` : "";
}
function clearCachedTools(name: string, version?: string) {
  const exact = toolCacheKey(name, version);
  if (exact) sessionToolCache.delete(exact);
  else {
    for (const key of sessionToolCache.keys()) {
      if (key.startsWith(`${name}\0`)) sessionToolCache.delete(key);
    }
  }
}
</script>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { DriveService, type MCPImportPreview, type MCPServerInfo as Server } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { t } from "../i18n";
import { extensionRequestId } from "../extensionrequest";
import { onWindows } from "../dom";
import { vSlide } from "../slide";
import AssistantSheet from "./AssistantSheet.vue";
import ConfirmInline from "./ConfirmInline.vue";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";
import SelectMenu, { type SelectOption } from "./SelectMenu.vue";
import Toggle from "./Toggle.vue";

const emit = defineEmits<{ busy: [value: boolean] }>();

type Result = { state: "testing" | "success" | "error"; tools?: Tool[]; error?: string; time?: number };
type StoredResult = { version: string; state: "success" | "error"; time: number };
type EnvRow = { key: string; value: string; shown: boolean };
const emptyEnvRow = (): EnvRow => ({ key: "", value: "", shown: false });
const serverNamePattern = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/;
const envKeyPattern = /^[A-Za-z_][A-Za-z0-9_]*$/;
const storageKey = "pkp.mcp.testResults";
function readStoredResults(): StoredResult[] {
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(storageKey) || "[]");
    if (!Array.isArray(raw)) return [];
    return raw.slice(-256).filter((item): item is StoredResult => item && typeof item.version === "string" && /^[a-f0-9]{64}$/.test(item.version) && (item.state === "success" || item.state === "error") && typeof item.time === "number" && Number.isFinite(item.time)).map(({ version, state, time }) => ({ version, state, time }));
  } catch { return []; }
}
function writeStoredResults(records: StoredResult[]) {
  try { localStorage.setItem(storageKey, JSON.stringify(records.slice(-256))); } catch { /* Storage may be unavailable or full. */ }
}
function parseArgs(raw: string): string[] | null {
  if (!raw.trim()) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) && parsed.every((arg) => typeof arg === "string") ? parsed : null;
  } catch {
    return null;
  }
}
function argsEqual(a: string[], b: string[] | null) {
  return b !== null && a.length === b.length && a.every((value, index) => value === b[index]);
}
function errorText(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}
const mcpErrorRules: [string, () => string][] = [
  ["MCP server name already exists", () => t("已存在同名 MCP 服务器，请编辑已有服务器或使用其他名称。")],
  ["invalid MCP import JSON", () => t("JSON 格式无效，请检查括号、引号或是否存在重复键。")],
  ["invalid MCP import object", () => t("JSON 格式无效，请检查括号、引号或是否存在重复键。")],
  ["invalid MCP import size", () => t("JSON 格式无效，请检查括号、引号或是否存在重复键。")],
  ["duplicate MCP import key", () => t("JSON 格式无效，请检查括号、引号或是否存在重复键。")],
  ["unsupported MCP import format", () => t("JSON 顶层格式不支持：请使用 {\"mcpServers\": {...}} 或直接传入名称到服务器配置的对象。")],
  ["unsupported MCP import field", () => t("包含暂不支持的字段。目前仅支持 type、command、args、env、url、headers。")],
  ["imported MCP servers must be disabled", () => t("导入的服务器默认必须为未启用状态，请移除 \"enabled\": true 或改为 false。")],
  ["unsupported MCP headers", () => t("headers 目前仅支持空对象或单个 Authorization: Bearer 请求头。")],
  ["unsupported MCP transport", () => t("连接方式暂不支持：仅支持 stdio、http 或 streamable-http。")],
  ["conflicting MCP transport fields", () => t("同一服务器配置中混用了 STDIO（command/args/env）和 HTTP（url/headers）字段。")],
  ["invalid MCP URL", () => t("请输入有效的 HTTP/HTTPS 地址，不支持用户名、查询参数（?）或锚点（#）。")],
  ["MCP bearer tokens require HTTPS outside localhost", () => t("除 localhost 外，带 Bearer 令牌的远程服务器必须使用 HTTPS。")],
  ["invalid MCP token", () => t("Bearer 令牌无效：不能包含换行或首尾空格。")],
  ["invalid MCP bearer token", () => t("Bearer 令牌无效：不能包含换行或首尾空格。")],
  ["invalid MCP environment", () => t("环境变量必须是有效的 JSON 对象，键名只能包含字母、数字和下划线。")],
  ["MCP vault unavailable", () => t("无法访问系统安全存储。请解锁并允许 PKP 访问后重试。")],
  ["MCP HTTP connection or initialization failed", () => t("无法连接远程 MCP 服务器或初始化失败，请检查地址和凭据。")],
  ["MCP local process could not start", () => t("无法启动本地 MCP 命令或初始化失败，请检查命令和参数。")],
  ["MCP tool discovery failed", () => t("连接已建立，但获取工具列表失败。")],
  ["MCP server transport changed", () => t("服务器连接方式已变更，请刷新设置后重试。")],
  ["MCP redirects are not allowed", () => t("出于安全限制，MCP 连接不支持 HTTP 重定向，请填写最终地址。")],
];
const oauthErrorRules: [string, () => string][] = [
  ["public client ID", () => t("请输入服务提供商分配的公共客户端 ID 后重试。")],
  ["proxy bypass", () => t("无法连接 OAuth 服务。请检查 HTTPS 地址、网络和代理设置。")],
  ["MCP vault unavailable", () => t("无法访问系统安全存储。请解锁并允许 PKP 访问后重试。")],
  ["authorization was denied", () => t("授权被拒绝或浏览器回调无效。如要连接，请重新授权并在浏览器中批准。")],
  ["did not request OAuth authorization", () => t("该服务器未要求 OAuth 授权，可能无需登录或仅支持手动 Bearer 令牌。")],
  ["protected resource metadata", () => t("未找到有效的 OAuth 资源元数据。请确认服务器地址完全正确，且服务器支持 MCP OAuth。")],
  ["matching issuer metadata", () => t("授权服务器的 OAuth 元数据不完整，或不支持公开客户端 PKCE（S256）。")],
  ["public client registration failed", () => t("动态客户端注册失败。请尝试填写服务提供商分配的公共客户端 ID 后重试。")],
  ["code exchange failed", () => t("OAuth 令牌交换失败。请检查公共客户端配置后重新授权。")],
  ["could not open the system browser", () => t("无法打开系统浏览器进行授权，请检查系统默认浏览器设置。")],
  ["MCP authorization is busy", () => t("该服务器正在进行授权，请稍候。")],
];
function formatMCPError(error: unknown) {
  const raw = errorText(error);
  for (const [pattern, message] of mcpErrorRules) {
    if (raw.includes(pattern)) return message();
  }
  return raw;
}
const transportOptions: SelectOption<string>[] = [{ value: "stdio", label: "STDIO" }, { value: "http", label: "HTTP" }];
const servers = ref<Server[]>([]);
const results = reactive(new Map<string, Result>());
const expandedTools = reactive(new Set<string>());
const toolFilters = reactive(new Map<string, string>());
const expandedToolItems = reactive(new Set<string>());
const expandedErrors = reactive(new Set<string>());
const showAllTools = reactive(new Set<string>());
const serverError = ref("");
const statusNotice = ref("");
const noticeAction = ref<{ label: string; serverName: string } | null>(null);
const loading = ref(true);
const busy = ref(false);
const inFlight = ref(false);
const editing = ref(false);
const importing = ref(false);
const confirmDelete = ref("");
const manageCredentials = ref(false);
const confirmOAuth = ref("");
const hasOpenModal = computed(() => editing.value || importing.value || manageCredentials.value);
const importTextarea = ref<HTMLTextAreaElement | null>(null);
const nameInput = ref<HTMLInputElement | null>(null);
const commandInput = ref<HTMLInputElement | null>(null);
const urlInput = ref<HTMLInputElement | null>(null);
const importJSON = ref("");
const importPreview = ref<MCPImportPreview[] | null>(null);
const previewJSON = ref("");
function clearPreview() { importPreview.value = null; previewJSON.value = ""; }
const oauthServers = computed(() => servers.value.filter(server => server.hasOAuth));
const previewConflicts = computed(() => new Set((importPreview.value ?? []).filter(item => servers.value.some(s => s.name === item.name)).map(item => item.name)));
const exampleType = ref<"stdio" | "http">("stdio");
const exampleJSON = computed(() => JSON.stringify({ mcpServers: exampleType.value === "stdio"
  ? { everything: { command: onWindows ? "cmd" : "npx", args: onWindows ? ["/c", "npx", "-y", "@modelcontextprotocol/server-everything@2.4.0"] : ["-y", "@modelcontextprotocol/server-everything@2.4.0"] } }
  : { "statsig-docs": { url: "https://docs.statsig.com/api/mcp" } } }, null, 2));
const importedNames = ref<string[]>([]);
const originalName = ref("");
const token = ref("");
const environment = ref("");
const envRows = ref<EnvRow[]>([emptyEnvRow()]);
const envJsonMode = ref(false);
const draft = reactive({ name: "", transport: "http", command: "", args: "[]", url: "", enabled: false });
const clientID = ref("");
const authorizing = ref("");
const oauthRequired = "MCP OAuth authorization required";
const cancelled = ref(false);
type ConfirmationSection = { heading: string; description?: string; items: string[] };
type ConfirmationDialog = {
  eyebrow?: string;
  title: string;
  message: string;
  sections?: ConfirmationSection[];
  footnote?: string;
  confirmLabel: string;
};
const confirmation = ref<ConfirmationDialog | null>(null);
let resolveConfirmation: ((accepted: boolean) => void) | undefined;
function confirmAction(options: ConfirmationDialog): Promise<boolean> {
  if (!active || resolveConfirmation) return Promise.resolve(false);
  confirmation.value = options;
  return new Promise(resolve => { resolveConfirmation = resolve; });
}
function answerConfirmation(accepted: boolean) {
  const resolve = resolveConfirmation;
  resolveConfirmation = undefined;
  confirmation.value = null;
  resolve?.(accepted);
}
function clearMessages() { serverError.value = ""; statusNotice.value = ""; noticeAction.value = null; }
function runNoticeTest() {
  const name = noticeAction.value?.serverName;
  if (!name) return;
  const target = servers.value.find(s => s.name === name);
  clearMessages();
  if (target && canTest(target)) void testServer(target);
}
function clearConfirmations() { confirmDelete.value = ""; confirmOAuth.value = ""; }
function resetCredentialDraft() { token.value = ""; environment.value = ""; envRows.value = [emptyEnvRow()]; envJsonMode.value = false; }
function setInFlight(value: boolean) {
  if (inFlight.value === value) return;
  inFlight.value = value;
  emit("busy", value);
}
const hasPendingEnv = computed(() => (envJsonMode.value ? !!environment.value.trim() : envRows.value.some(row => row.key.trim() !== "" || row.value !== "")));
const savedDraft = computed(() => {
  if (!editing.value) return undefined;
  const name = draft.name.trim();
  const url = draft.url.trim();
  const command = draft.command.trim();
  const args = draft.transport === "stdio" ? parseArgs(draft.args) : [];
  return servers.value.find(s => s.name === originalName.value && s.name === name && s.transport === draft.transport &&
    (s.transport === "http" ? s.url === url : s.command === command && argsEqual(s.args || [], args)));
});
function hasUnsavedEdit(server: Server) {
  return editing.value && originalName.value === server.name && savedDraft.value !== server;
}
function canTest(server: Server) {
  return !editing.value || server.name !== draft.name.trim() || (savedDraft.value === server && !token.value.trim() && !hasPendingEnv.value);
}
function canAuthorize(server?: Server) {
  return !!server?.oauthAvailable && server.transport === "http" && !!server.version && !server.hasSecret && canTest(server);
}
function addEnvRow() { envRows.value.push(emptyEnvRow()); }
function removeEnvRow(index: number) {
  envRows.value.splice(index, 1);
  if (!envRows.value.length) envRows.value.push(emptyEnvRow());
}
function toggleEnvMode() {
  if (!envJsonMode.value) {
    const filled = envRows.value.filter(row => row.key.trim() !== "" || row.value !== "");
    if (filled.length) {
      const obj: Record<string, string> = {};
      let valid = true;
      for (const row of filled) {
        const key = row.key.trim();
        if (!envKeyPattern.test(key) || Object.prototype.hasOwnProperty.call(obj, key)) { valid = false; break; }
        obj[key] = row.value;
      }
      if (valid) environment.value = JSON.stringify(obj, null, 2);
    }
  } else if (environment.value.trim()) {
    try {
      const parsed: unknown = JSON.parse(environment.value);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        const entries = Object.entries(parsed);
        if (entries.length && entries.every(([k, v]) => envKeyPattern.test(k) && typeof v === "string")) {
          envRows.value = entries.map(([key, value]) => ({ key, value: value as string, shown: false }));
        }
      }
    } catch { /* Keep existing key-value rows if JSON draft is incomplete. */ }
  }
  envJsonMode.value = !envJsonMode.value;
}
function toggleManageCredentials() {
  if (busy.value) return;
  if (manageCredentials.value) {
    closeManageCredentials();
    return;
  }
  editing.value = false; importing.value = false; importJSON.value = ""; clearPreview();
  clearConfirmations(); resetCredentialDraft(); clearMessages();
  manageCredentials.value = true;
}
function closeManageCredentials() {
  if (busy.value) return;
  manageCredentials.value = false;
  clearConfirmations();
  clearMessages();
}
let loadSeq = 0;
let testId = "";
let active = true;
onBeforeUnmount(() => {
  answerConfirmation(false);
  active = false;
  setInFlight(false);
  if (testId) void DriveService.AICancel(testId).catch(() => undefined);
});
function clearServerViewState(name: string) {
  results.delete(name);
  expandedTools.delete(name);
  toolFilters.delete(name);
  expandedErrors.delete(name);
  showAllTools.delete(name);
  for (const key of Array.from(expandedToolItems)) {
    if (key.startsWith(`${name}\0`)) expandedToolItems.delete(key);
  }
}
function isTestingServer(server: Server) {
  return authorizing.value === server.name || results.get(server.name)?.state === "testing";
}
function statusDotClass(server: Server) {
  if (isTestingServer(server)) return "testing";
  const state = results.get(server.name)?.state;
  if (state === "success") return "ok";
  if (state === "error") return "err";
  if (server.enabled) return "warn";
  return "idle";
}
function isLongText(text?: string) {
  return !!text && (text.length > 120 || text.includes("\n"));
}
function toggleError(name: string) {
  if (expandedErrors.has(name)) expandedErrors.delete(name);
  else expandedErrors.add(name);
}
function toggleToolItem(serverName: string, toolName: string) {
  const key = `${serverName}\0${toolName}`;
  if (expandedToolItems.has(key)) expandedToolItems.delete(key);
  else expandedToolItems.add(key);
}
function filteredTools(serverName: string) {
  const list = results.get(serverName)?.tools ?? [];
  const query = toolFilters.get(serverName)?.trim().toLowerCase();
  if (!query) return list;
  return list.filter(tool => tool.tool.toLowerCase().includes(query) || tool.description.toLowerCase().includes(query));
}
function setToolFilter(serverName: string, value: string) {
  if (value) toolFilters.set(serverName, value);
  else toolFilters.delete(serverName);
}
function visibleTools(serverName: string) {
  const list = filteredTools(serverName);
  if (toolFilters.get(serverName)?.trim() || showAllTools.has(serverName) || list.length <= 8) return list;
  return list.slice(0, 8);
}
function toggleShowAllTools(serverName: string) {
  if (showAllTools.has(serverName)) showAllTools.delete(serverName);
  else showAllTools.add(serverName);
}
function toggleTools(server: Server) {
  const current = results.get(server.name);
  if (current?.state === "success" && current.tools !== undefined) {
    if (expandedTools.has(server.name)) {
      expandedTools.delete(server.name);
      showAllTools.delete(server.name);
    } else expandedTools.add(server.name);
    return;
  }
  if (!busy.value && canTest(server)) void testServer(server);
}
async function loadServers() {
  const seq = ++loadSeq;
  try {
    const next: Server[] = (await DriveService.AIMCPServers()) || [];
    if (!active || seq !== loadSeq) return false;
    const records = readStoredResults();
    const versions = new Set(next.map(server => server.version));
    writeStoredResults(records.filter(record => versions.has(record.version)));
    const validCacheKeys = new Set(
      next
        .filter(server => server.version && records.some(r => r.version === server.version && r.state === "success"))
        .map(server => toolCacheKey(server.name, server.version)),
    );
    for (const key of sessionToolCache.keys()) {
      if (!validCacheKeys.has(key)) sessionToolCache.delete(key);
    }
    for (const previous of servers.value) {
      if (!next.some(server => server.name === previous.name && server.version === previous.version)) {
        clearServerViewState(previous.name);
      }
    }
    for (const server of next) {
      const stored = records.find(record => record.version === server.version);
      if (stored && !results.has(server.name)) {
        const cached = stored.state === "success" ? sessionToolCache.get(toolCacheKey(server.name, server.version)) : undefined;
        results.set(server.name, { state: stored.state, time: stored.time, ...(cached !== undefined ? { tools: cached } : {}) });
      }
    }
    servers.value = next; serverError.value = "";
    return true;
  }
  catch (error) { if (active && seq === loadSeq) serverError.value = formatMCPError(error); return false; }
  finally { if (active && seq === loadSeq) loading.value = false; }
}
onMounted(() => { void loadServers(); });
async function editServer(server?: Server) {
  if (busy.value) return;
  manageCredentials.value = false;
  importing.value = false; importJSON.value = ""; clearPreview(); importedNames.value = []; clearConfirmations();
  originalName.value = server?.name || "";
  Object.assign(draft, { name: server?.name || "", transport: server?.transport || "http", command: server?.command || "", args: JSON.stringify(server?.args || []), url: server?.url || "", enabled: server?.enabled || false });
  resetCredentialDraft(); clientID.value = ""; clearMessages(); editing.value = true;
  await nextTick();
  await nextTick();
  if (!editing.value) return;
  if (!server) nameInput.value?.focus?.();
  else if (draft.transport === "http") urlInput.value?.focus?.();
  else commandInput.value?.focus?.();
}
function cancelEdit() {
  if (busy.value) return;
  editing.value = false; clearConfirmations(); clearMessages();
}
async function openImport() {
  if (busy.value) return;
  manageCredentials.value = false;
  editing.value = false; clearConfirmations(); resetCredentialDraft();
  importJSON.value = ""; clearPreview(); importedNames.value = []; clearMessages(); importing.value = true;
  await nextTick();
  await nextTick();
  if (importing.value) importTextarea.value?.focus?.();
}
function cancelImport() {
  if (busy.value) return;
  importing.value = false; importJSON.value = ""; clearPreview(); clearMessages();
}
async function applyExample() {
  if (busy.value) return;
  const previous = importJSON.value;
  const example = exampleJSON.value;
  if (previous && !await confirmAction({ title: t("确认覆盖当前 JSON"), message: t("这将覆盖当前 JSON 输入。确定使用此示例吗？"), confirmLabel: t("使用此示例") })) return;
  if (!active || !importing.value || busy.value || importJSON.value !== previous || exampleJSON.value !== example) return;
  importJSON.value = example;
  clearPreview();
}
async function previewImport() {
  if (busy.value || !importJSON.value.trim()) return;
  const raw = importJSON.value;
  clearPreview(); busy.value = true; clearMessages();
  try {
    const preview = await DriveService.AIPreviewMCPServers(raw);
    if (raw === importJSON.value) { importPreview.value = preview; previewJSON.value = raw; }
  } catch (error) { serverError.value = formatMCPError(error); }
  finally { busy.value = false; }
}
async function importServers() {
  if (busy.value || !importPreview.value || previewJSON.value !== importJSON.value || previewConflicts.value.size > 0) return;
  busy.value = true; clearMessages(); importedNames.value = [];
  try {
    const names = await DriveService.AIImportMCPServers(importJSON.value);
    importJSON.value = ""; clearPreview(); importing.value = false;
    await loadServers();
    if (!active) return;
    importedNames.value = names ?? [];
  } catch (error) { serverError.value = formatMCPError(error); }
  finally { busy.value = false; }
}
async function saveServer() {
  if (busy.value) return;
  clearMessages();
  const name = draft.name.trim();
  const command = draft.command.trim();
  const url = draft.url.trim();
  if (!serverNamePattern.test(name)) {
    serverError.value = t("服务器名称仅支持字母、数字及 _ . -，须以字母或数字开头且不超过 64 个字符。");
    return;
  }
  if (!originalName.value && servers.value.some(server => server.name === name)) {
    serverError.value = t("已存在同名 MCP 服务器，请编辑已有服务器或使用其他名称。");
    return;
  }
  let args: string[] = [];
  if (draft.transport === "stdio") {
    if (!command) { serverError.value = t("请输入本地命令。"); return; }
    const parsedArgs = parseArgs(draft.args);
    if (parsedArgs === null) { serverError.value = t("参数必须是字符串组成的 JSON 数组。"); return; }
    args = parsedArgs;
  } else {
    const parsed = parseURL(url);
    if (!parsed || (parsed.protocol !== "http:" && parsed.protocol !== "https:") || !parsed.hostname || parsed.username || parsed.password || url.includes("?") || url.includes("#")) {
      serverError.value = t("请输入有效的 HTTP/HTTPS 地址，不支持用户名、查询参数（?）或锚点（#）。");
      return;
    }
  }
  const updated = { name, transport: draft.transport, command: draft.transport === "stdio" ? command : "", args, url: draft.transport === "http" ? url : "", enabled: draft.enabled, hasSecret: false, hasEnvironment: false };
  const wasCreate = !originalName.value;
  busy.value = true;
  try {
    if (originalName.value) await DriveService.AISetMCPServer(updated);
    else await DriveService.AICreateMCPServer(updated);
    clearCachedTools(name);
    clearServerViewState(name);
    const loaded = await loadServers();
    if (!active || !loaded) return;
    if (wasCreate) {
      const created = servers.value.find(server => server.name === name);
      if (created) {
        originalName.value = created.name;
        Object.assign(draft, { name: created.name, transport: created.transport, command: created.command, args: JSON.stringify(created.args || []), url: created.url, enabled: created.enabled });
        resetCredentialDraft(); clientID.value = "";
        statusNotice.value = t("服务器已添加，可继续配置凭据或直接测试连接。");
      } else {
        editing.value = false;
      }
    } else {
      editing.value = false;
    }
  } catch (error) { serverError.value = formatMCPError(error); }
  finally { busy.value = false; }
}
async function toggleServer(server: Server, enabled: boolean) {
  if (busy.value) return;
  busy.value = true;
  clearConfirmations();
  clearMessages();
  try {
    const { version: _version, hasOAuth: _hasOAuth, oauthAvailable: _oauthAvailable, ...config } = server;
    await DriveService.AISetMCPServer({ ...config, enabled });
    server.enabled = enabled;
    clearCachedTools(server.name, server.version);
    clearServerViewState(server.name);
    if (editing.value && originalName.value === server.name) draft.enabled = enabled;
    await loadServers();
    if (active && enabled) {
      statusNotice.value = t("已启用 {name}，建议先测试连接以确保对话时可用。", { name: server.name });
      noticeAction.value = { label: t("立即测试连接"), serverName: server.name };
    }
  } catch (error) { serverError.value = formatMCPError(error); }
  finally { busy.value = false; }
}
function askRemove(name: string) {
  if (busy.value) return;
  clearMessages();
  confirmOAuth.value = "";
  confirmDelete.value = confirmDelete.value === name ? "" : name;
}
async function confirmRemove(name: string) {
  if (busy.value) return;
  clearConfirmations();
  busy.value = true;
  clearMessages();
  try { await DriveService.AIRemoveMCPServer(name); clearCachedTools(name); clearServerViewState(name); if (originalName.value === name) editing.value = false; await loadServers(); }
  catch (error) { serverError.value = formatMCPError(error); }
  finally { busy.value = false; }
}
function buildEnvironmentPayload(): string | null {
  if (envJsonMode.value) {
    let parsed: unknown;
    try { parsed = JSON.parse(environment.value); } catch { serverError.value = t("环境变量必须是有效的 JSON 对象，键名只能包含字母、数字和下划线。"); return null; }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) { serverError.value = t("环境变量必须是有效的 JSON 对象，键名只能包含字母、数字和下划线。"); return null; }
    const entries = Object.entries(parsed);
    if (!entries.length) { serverError.value = t("请至少填写一个环境变量，或点击「清除凭据」。"); return null; }
    for (const [key, value] of entries) {
      if (!envKeyPattern.test(key) || typeof value !== "string") {
        serverError.value = t("环境变量必须是有效的 JSON 对象，键名只能包含字母、数字和下划线。");
        return null;
      }
      if (value.includes("\0")) {
        serverError.value = t("环境变量值不能包含空字符。");
        return null;
      }
    }
    return JSON.stringify(parsed);
  }
  const filled = envRows.value.filter(row => row.key.trim() !== "" || row.value !== "");
  if (!filled.length) return null;
  const obj: Record<string, string> = {};
  for (const row of filled) {
    const key = row.key.trim();
    if (!envKeyPattern.test(key)) {
      serverError.value = t("环境变量键名只能包含字母、数字和下划线，且不能以数字开头。");
      return null;
    }
    if (row.value.includes("\0")) {
      serverError.value = t("环境变量值不能包含空字符。");
      return null;
    }
    if (Object.prototype.hasOwnProperty.call(obj, key)) {
      serverError.value = t("存在重复的环境变量键名：{key}", { key });
      return null;
    }
    obj[key] = row.value;
  }
  return JSON.stringify(obj);
}
async function saveCredential(kind: "token" | "environment", clear: boolean) {
  const server = savedDraft.value;
  if (busy.value || !server || (kind === "token" ? server.transport !== "http" || server.hasOAuth : server.transport !== "stdio")) return;
  clearMessages();
  const trimmedToken = token.value.trim();
  if (kind === "token" && !clear && !trimmedToken) return;
  let envPayload = "";
  if (kind === "environment" && !clear) {
    const built = buildEnvironmentPayload();
    if (!built) return;
    envPayload = built;
  }
  busy.value = true;
  try {
    if (kind === "token") { await DriveService.AISetMCPSecret(server.name, clear ? "" : trimmedToken); token.value = ""; }
    else { await DriveService.AISetMCPEnvironment(server.name, clear ? "" : envPayload); environment.value = ""; envRows.value = [emptyEnvRow()]; }
    clearCachedTools(server.name, server.version);
    clearServerViewState(server.name); await loadServers();
  } catch (error) { serverError.value = formatMCPError(error); }
  finally { busy.value = false; }
}
async function disconnectOAuth(server: Server) {
  if (busy.value || !server.hasOAuth || server.transport !== "http" || !server.version || hasUnsavedEdit(server)) return;
  busy.value = true; clearMessages();
  try {
    await DriveService.AIClearMCPOAuth(server.name, server.version);
    confirmOAuth.value = ""; clearCachedTools(server.name, server.version); clearServerViewState(server.name);
    await loadServers();
    if (active) statusNotice.value = t("已断开本机 OAuth 凭据，并已停用该服务器。");
  } catch { serverError.value = t("无法移除本机 OAuth 凭据。请重新打开设置后再试。"); }
  finally { busy.value = false; }
}
function cancelRequest() {
  if (!testId || cancelled.value) return;
  cancelled.value = true;
  answerConfirmation(false);
  const id = testId;
  void DriveService.AICancel(id).catch(() => { if (testId === id) cancelled.value = false; });
}
const proxyApproval = "MCP OAuth proxy approval required: ";
const browserApproval = "MCP OAuth browser approval required: ";
const combinedApproval = "MCP OAuth approval required: ";
function parseURL(value: string) {
  try { return new URL(value); } catch { return undefined; }
}
function validateApprovalOrigin(raw: unknown, resource: string, requireDistinct: boolean) {
  if (typeof raw !== "string") return "";
  const target = parseURL(raw);
  const origin = target?.origin;
  // Compare the whole input: URL.origin alone discards credentials, paths, and controls.
  if (!origin || target?.protocol !== "https:" || (raw !== origin && raw !== origin + "/")) return "";
  if (requireDistinct && origin === resource) return "";
  return origin;
}
async function authorize(server: Server, id: string) {
  authorizing.value = server.name;
  const publicID = savedDraft.value === server ? clientID.value.trim() : "";
  let approved: string[] = [];
  let browserOrigin = "";
  try {
    while (active && !cancelled.value) {
      try { await DriveService.AIAuthorizeMCP(id, server.name, server.version, publicID, approved, browserOrigin); break; }
      catch (error) {
        if (!active || cancelled.value) break;
        const message = error instanceof Error ? error.message : typeof error === "string" ? error : "";
        const isRuntime = error instanceof Error && error.name === "RuntimeError";
        const resource = parseURL(server.url)?.origin;
        if (isRuntime && message.startsWith(proxyApproval)) {
          const origin = validateApprovalOrigin(message.slice(proxyApproval.length), resource || "", true);
          if (!origin || !resource || resource === "null" || approved.includes(origin) || approved.length >= 8) throw new Error(t("代理授权请求无效或超出限制，已停止连接。"));
          if (!await confirmAction({
            eyebrow: `${server.name} · ${resource}`,
            title: t("确认通过代理访问外部站点"),
            message: t("MCP 服务器 {name}（{resource}）请求通过你配置的代理访问另一个站点 {origin} 以完成 OAuth。仅在信任该站点和代理时允许。系统浏览器使用自己的网络设置，PKP 无法限制其跳转。是否继续？", { name: server.name, resource, origin }),
            sections: [{ heading: t("通过代理访问的外部站点"), description: t("仅限本次授权使用，不会持久化保存。"), items: [origin] }],
            confirmLabel: t("允许并继续"),
          })) {
            cancelled.value = true; break;
          }
          if (!active || cancelled.value) break;
          approved = [...approved, origin];
          continue;
        }
        if (isRuntime && message.startsWith(browserApproval)) {
          const origin = validateApprovalOrigin(message.slice(browserApproval.length), resource || "", false);
          if (!origin || !resource || resource === "null" || browserOrigin) throw new Error(t("浏览器授权请求无效，已停止连接。"));
          if (!await confirmAction({
            eyebrow: `${server.name} · ${resource}`,
            title: t("确认打开外部授权页面"),
            message: t("MCP 服务器 {name}（{resource}）的授权页面 {origin} 无法确认解析为公网地址，可能是代理分配的虚拟地址（如 Fake-IP），也可能指向内网。系统浏览器使用自己的网络设置，PKP 无法限制其跳转。仅在信任该地址和网络时继续。是否打开？", { name: server.name, resource, origin }),
            sections: [{ heading: t("在系统浏览器中打开"), description: t("无法确认解析为公网地址（可能是代理分配的虚拟地址如 Fake-IP，或内网地址）。"), items: [origin] }],
            confirmLabel: t("打开浏览器"),
          })) {
            cancelled.value = true; break;
          }
          if (!active || cancelled.value) break;
          browserOrigin = origin;
          continue;
        }
        if (isRuntime && message.startsWith(combinedApproval)) {
          let payload: unknown;
          try { payload = JSON.parse(message.slice(combinedApproval.length)); } catch { payload = null; }
          if (!payload || typeof payload !== "object" || Array.isArray(payload) || !Object.keys(payload).every(k => k === "proxyOrigins" || k === "browserOrigin")) {
            throw new Error(t("代理授权请求无效或超出限制，已停止连接。"));
          }
          const rawObj = payload as { proxyOrigins?: unknown; browserOrigin?: unknown };
          if (!resource || resource === "null") throw new Error(t("代理授权请求无效或超出限制，已停止连接。"));
          const nextProxy: string[] = [];
          if (rawObj.proxyOrigins !== undefined) {
            if (!Array.isArray(rawObj.proxyOrigins)) throw new Error(t("代理授权请求无效或超出限制，已停止连接。"));
            for (const item of rawObj.proxyOrigins) {
              const origin = validateApprovalOrigin(item, resource, true);
              if (!origin || approved.includes(origin) || nextProxy.includes(origin) || approved.length + nextProxy.length >= 8) {
                throw new Error(t("代理授权请求无效或超出限制，已停止连接。"));
              }
              nextProxy.push(origin);
            }
          }
          let nextBrowser = "";
          if (rawObj.browserOrigin !== undefined) {
            if (typeof rawObj.browserOrigin !== "string") throw new Error(t("浏览器授权请求无效，已停止连接。"));
            if (rawObj.browserOrigin !== "") {
              const origin = validateApprovalOrigin(rawObj.browserOrigin, resource, false);
              if (!origin || browserOrigin) throw new Error(t("浏览器授权请求无效，已停止连接。"));
              nextBrowser = origin;
            }
          }
          if (!nextProxy.length && !nextBrowser) throw new Error(t("代理授权请求无效或超出限制，已停止连接。"));
          const sections: ConfirmationSection[] = [];
          if (nextProxy.length) {
            sections.push({
              heading: t("通过代理访问的外部站点"),
              description: t("PKP 将通过你配置的代理访问这些站点以完成 OAuth，仅限本次授权。"),
              items: nextProxy,
            });
          }
          if (nextBrowser) {
            sections.push({
              heading: t("在系统浏览器中打开的授权页面"),
              description: t("无法确认解析为公网地址（可能是代理分配的虚拟地址如 Fake-IP，或内网地址）。系统浏览器使用自己的网络设置，PKP 无法限制其跳转。"),
              items: [nextBrowser],
            });
          }
          if (!await confirmAction({
            eyebrow: `${server.name} · ${resource}`,
            title: t("确认 OAuth 授权连接"),
            message: t("完成 {name}（{resource}）的 OAuth 授权需要你确认以下外部连接。仅在信任这些站点和当前网络/代理时继续。", { name: server.name, resource }),
            sections,
            footnote: nextBrowser ? undefined : t("系统浏览器使用自己的网络设置，PKP 无法限制其跳转。"),
            confirmLabel: nextBrowser ? t("批准并打开浏览器") : t("允许并继续"),
          })) {
            cancelled.value = true; break;
          }
          if (!active || cancelled.value) break;
          if (nextProxy.length) approved = [...approved, ...nextProxy];
          if (nextBrowser) browserOrigin = nextBrowser;
          continue;
        }
        if (message === "MCP server changed; reload settings and try again") {
          if (await loadServers() && active) serverError.value = t("服务器配置已更改。请检查设置后再试。");
          return;
        }
        const matched = oauthErrorRules.find(([pattern]) => message.includes(pattern));
        throw new Error(matched ? matched[1]() : t("浏览器授权未完成。请检查服务器地址和浏览器中的授权结果，再试一次。"));
      }
    }
  } finally { authorizing.value = ""; }
  if (!active || !await loadServers() || !active) return;
  if (cancelled.value) { statusNotice.value = t("已取消授权"); return; }
  const updated = servers.value.find(s => s.name === server.name && s.url === server.url && s.transport === "http" && s.hasOAuth && !s.hasSecret && s.version && s.version !== server.version);
  if (!updated) { serverError.value = t("服务器配置已更改。请检查设置后再试。"); return; }
  return updated;
}
async function testServer(server: Server, authorizeOnly = false) {
  if (busy.value || !canTest(server) || (authorizeOnly && !canAuthorize(server))) return;
  busy.value = true; setInFlight(true); cancelled.value = false; clearConfirmations(); clearMessages();
  if (server.transport === "stdio") {
    const accepted = await confirmAction({
      eyebrow: server.name,
      title: t("确认运行本地 MCP 命令"),
      message: t("测试将以当前用户权限运行本地命令，启动后即可读写数据或联网，且不受沙箱隔离。确定继续吗？"),
      confirmLabel: t("继续"),
    });
    if (!accepted || !active || cancelled.value) { setInFlight(false); busy.value = false; return; }
  }
  const id = testId = extensionRequestId();
  let outcome: { state: "success"; tools: Tool[] } | { state: "error"; error: string } | undefined;
  try {
    if (authorizeOnly) { await authorize(server, id); return; }
    results.set(server.name, { state: "testing" });
    let tools: Tool[] | null;
    try { tools = await DriveService.AIMCPServerTools(id, server.name, true, server.transport); }
    catch (error) {
      if (cancelled.value || !active || !canAuthorize(server) || !String(error).includes(oauthRequired)) throw error;
      const updated = await authorize(server, id);
      if (!active || !updated) return;
      server = updated;
      results.set(server.name, { state: "testing" });
      tools = await DriveService.AIMCPServerTools(id, server.name, true, server.transport);
    }
    if (cancelled.value) return;
    outcome = { state: "success", tools: tools || [] };
  } catch (error) {
    if (cancelled.value) return;
    if (authorizeOnly) serverError.value = formatMCPError(error);
    else outcome = { state: "error", error: String(error).includes(oauthRequired) ? t("需要 OAuth 授权。请在桌面应用中检查授权设置。") : formatMCPError(error) };
  } finally {
    if (active && outcome && await loadServers() && active && !cancelled.value && servers.value.some(s => s.name === server.name && s.version === server.version)) {
      const time = Date.now();
      results.set(server.name, { ...outcome, time });
      if (outcome.state === "success") {
        if (server.version) sessionToolCache.set(toolCacheKey(server.name, server.version), outcome.tools);
        expandedTools.add(server.name);
        expandedErrors.delete(server.name);
      } else {
        clearCachedTools(server.name, server.version);
        expandedTools.delete(server.name);
      }
      if (server.version) writeStoredResults([...readStoredResults().filter(r => r.version !== server.version), { version: server.version, state: outcome.state, time }]);
    }
    if (active && cancelled.value && !serverError.value && !statusNotice.value) statusNotice.value = t("已取消");
    if (results.get(server.name)?.state === "testing") results.delete(server.name);
    testId = ""; setInFlight(false); busy.value = false;
  }
}
</script>

<template>
  <section class="mcp-settings" aria-labelledby="mcp-title">
    <div class="section-header">
      <div><h3 id="mcp-title">{{ t("MCP 服务器") }} <span class="count">{{ servers.length }}</span></h3><p>{{ t("管理 AI 助手可以使用的第三方工具") }}</p></div>
      <div class="actions">
        <button type="button" :disabled="busy" :aria-expanded="manageCredentials" aria-controls="mcp-credentials" @click="toggleManageCredentials">
          <span>{{ t("管理 OAuth 凭据") }}</span>
          <span v-if="oauthServers.length" class="btn-count">{{ oauthServers.length }}</span>
        </button>
        <button type="button" :disabled="busy" @click="openImport">{{ t("从 JSON 导入") }}</button>
        <button type="button" class="primary" :disabled="busy" @click="editServer()"><Icon name="plus" :size="14" /><span>{{ t("添加 MCP 服务器") }}</span></button>
      </div>
    </div>
    <div v-if="!hasOpenModal && serverError" class="alert-banner" role="alert"><span class="error">{{ serverError }}</span><button type="button" class="dismiss" :aria-label="t('关闭')" @click="serverError = ''">&times;</button></div>
    <div v-if="!hasOpenModal && statusNotice" class="notice" role="status">
      <span class="notice-text">{{ statusNotice }}</span>
      <div class="notice-controls">
        <button v-if="noticeAction" type="button" class="notice-action" :disabled="busy" @click="runNoticeTest">{{ noticeAction.label }}</button>
        <button type="button" class="dismiss" :aria-label="t('关闭')" @click="clearMessages">&times;</button>
      </div>
    </div>
    <p v-if="importedNames.length" class="notice" role="status">{{ t("服务器已导入，默认未启用。") }} {{ importedNames.join(", ") }}</p>
    <div v-if="loading" class="skeleton-list" aria-busy="true">
      <span class="sr-only" role="status">{{ t("正在读取") }}</span>
      <div v-for="i in 2" :key="i" class="server-skeleton">
        <div class="skel-row">
          <div class="skel skel-title" :style="{ '--i': i }" />
          <div class="skel skel-actions" :style="{ '--i': i + 1 }" />
        </div>
        <div class="skel skel-endpoint" :style="{ '--i': i + 1 }" />
        <div class="skel skel-meta" :style="{ '--i': i + 2 }" />
      </div>
    </div>
    <div v-else-if="!serverError && !servers.length" class="empty-state">
      <div class="empty-icon" aria-hidden="true"><Icon name="chip" :size="22" /></div>
      <strong>{{ t("尚未添加 MCP 服务器。") }}</strong>
      <p class="hint">{{ t("连接外部 MCP 服务器后，AI 助手可按需调用其提供的工具。") }}</p>
      <div class="actions">
        <button type="button" class="primary" :disabled="busy" @click="editServer()">+ {{ t("添加 MCP 服务器") }}</button>
        <button type="button" :disabled="busy" @click="openImport">{{ t("从 JSON 导入") }}</button>
      </div>
    </div>
    <ul v-if="!loading && servers.length" class="items">
      <li v-for="server in servers" :key="server.name" class="server" :class="{ active: editing && originalName === server.name, testing: isTestingServer(server) }">
        <div v-if="isTestingServer(server)" class="hairline card-progress" aria-hidden="true" />
        <div class="server-row">
          <div class="server-info">
            <div class="server-name">
              <span class="status-dot" :class="statusDotClass(server)" aria-hidden="true" />
              <strong>{{ server.name }}</strong>
              <span class="badge">{{ server.transport === 'stdio' ? t("本地 STDIO") : t("远程 HTTP") }}</span>
              <span v-if="server.hasOAuth" class="badge accent">OAuth</span>
              <span v-if="server.hasSecret" class="badge">{{ t("已配置令牌") }}</span>
              <span v-if="server.hasEnvironment" class="badge">{{ t("已配置环境变量") }}</span>
            </div>
            <p class="server-endpoint">{{ server.transport === 'http' ? server.url : server.command }}</p>
            <p v-if="server.hasOAuth" class="auth-meta" :title="t('已保存 OAuth 凭据；连接状态以测试结果为准。PKP 会在需要时尝试刷新授权。')">
              <Icon name="lock" :size="12" /><span>{{ t("已保存 OAuth 凭据") }}</span>
            </p>
            <p v-else-if="canAuthorize(server)" class="auth-meta">
              <Icon name="globe" :size="12" /><span>{{ t("测试此服务器时，如需授权，将打开系统浏览器。") }}</span>
            </p>
          </div>
          <div class="actions">
            <button type="button" :disabled="busy || !canTest(server)" @click="testServer(server)">
              <Orbit v-if="isTestingServer(server)" :size="13" aria-hidden="true" />
              <Icon v-else name="refresh" :size="13" />
              <span>{{ t("测试连接") }}</span>
            </button>
            <button type="button" :disabled="busy" @click="editServer(server)">{{ t("编辑") }}</button>
            <button type="button" :disabled="busy" @click="askRemove(server.name)">{{ t("删除") }}</button>
            <label class="switch-wrap">
              <span class="switch-state" :class="{ enabled: server.enabled }">{{ server.enabled ? t("已启用") : t("未启用") }}</span>
              <Toggle :model-value="server.enabled" :label="`${t('启用此服务器')}：${server.name}`" :disabled="busy" @update:model-value="toggleServer(server, $event)" />
            </label>
          </div>
        </div>
        <div class="server-status">
          <div class="test-state" role="status" aria-live="polite">
            <template v-if="!results.has(server.name)">
              <span v-if="server.enabled" class="state-warn">{{ t("尚未测试 · 已启用但未验证连接，对话时可能失败") }}</span>
              <span v-else>{{ t("尚未测试") }}</span>
            </template>
            <span v-else-if="results.get(server.name)?.state === 'testing'" class="testing-inline"><Orbit :size="13" aria-hidden="true" /><span>{{ t("正在测试连接…") }}</span></span>
            <span v-else-if="results.get(server.name)?.state === 'success'" class="state-ok">{{ t("最近一次测试成功") }}</span>
            <span v-else class="error">{{ t("最近一次测试失败") }}</span>
            <span v-if="results.get(server.name)?.time" class="time-meta" :title="t('测试时间仅保存在本机')"> · {{ new Date(results.get(server.name)!.time!).toLocaleString() }}</span>
            <span v-if="authorizing === server.name" class="authorization-status"><Orbit :size="12" aria-hidden="true" /><span>{{ t("请在浏览器中完成授权（离开此页面将取消）。") }}</span></span>
          </div>
          <button v-if="isTestingServer(server)" type="button" class="quiet" :disabled="cancelled" @click="cancelRequest">{{ authorizing === server.name ? t("取消授权") : t("取消测试") }}</button>
          <div v-else-if="results.get(server.name)?.state === 'success' && results.get(server.name)?.tools !== undefined" class="tool-trigger-group">
            <button type="button" class="tool-toggle" :aria-expanded="expandedTools.has(server.name)" @click="toggleTools(server)">
              <span>{{ t("可用工具") }} ({{ results.get(server.name)!.tools!.length }})</span>
              <Icon class="tool-chevron" :class="{ open: expandedTools.has(server.name) }" name="chevronDown" :size="14" />
            </button>
            <button v-if="expandedTools.has(server.name)" type="button" class="quiet icon-btn" :disabled="busy || !canTest(server)" :aria-label="t('刷新工具')" :title="t('刷新工具')" @click="testServer(server)">
              <Icon name="refresh" :size="13" />
            </button>
          </div>
          <button v-else-if="canTest(server)" type="button" class="tool-toggle subtle" :disabled="busy" @click="toggleTools(server)">
            <span>{{ t("查看可用工具") }}</span>
            <Icon name="chevronRight" :size="13" />
          </button>
        </div>
        <div v-if="results.get(server.name)?.state === 'error' && results.get(server.name)?.error" class="test-error" role="alert" :class="{ expandable: isLongText(results.get(server.name)?.error) }">
          <Icon name="alert" :size="14" />
          <p class="test-error-text" :class="{ clamped: isLongText(results.get(server.name)?.error) && !expandedErrors.has(server.name) }">{{ results.get(server.name)?.error }}</p>
          <button v-if="isLongText(results.get(server.name)?.error)" type="button" class="quiet error-more" @click="toggleError(server.name)">{{ expandedErrors.has(server.name) ? t("收起") : t("展开") }}</button>
        </div>
        <div v-if="results.get(server.name)?.state === 'testing'" class="tool-skeleton" aria-hidden="true">
          <div v-for="i in 3" :key="i" class="skel tool-skel-bar" :style="{ '--i': i }" />
        </div>
        <ConfirmInline v-if="confirmDelete === server.name" class="delete-confirm" :message="t('确定删除此 MCP 服务器及其凭据吗？')" :confirm-label="t('删除')" danger @confirm="confirmRemove(server.name)" @cancel="confirmDelete = ''" />
        <div v-if="results.get(server.name)?.state === 'success' && results.get(server.name)?.tools && expandedTools.has(server.name)" class="tool-drawer">
          <p v-if="!results.get(server.name)?.tools?.length" class="tool-empty">{{ t("没有可用工具。") }}</p>
          <template v-else>
            <label v-if="results.get(server.name)!.tools!.length >= 6" class="tool-search">
              <Icon name="search" :size="13" />
              <input :value="toolFilters.get(server.name) ?? ''" type="search" :placeholder="t('筛选工具…')" :aria-label="t('筛选工具…')" @input="setToolFilter(server.name, ($event.target as HTMLInputElement).value)" />
            </label>
            <p v-if="!filteredTools(server.name).length" class="tool-empty">{{ t("没有匹配的工具。") }}</p>
            <template v-else>
              <ul class="tool-list">
                <li
                  v-for="tool in visibleTools(server.name)"
                  :key="tool.tool"
                  class="tool-card"
                  :class="{ expandable: isLongText(tool.description) }"
                  @click="isLongText(tool.description) && toggleToolItem(server.name, tool.tool)"
                >
                  <div class="tool-card-head">
                    <code>{{ tool.tool }}</code>
                  </div>
                  <p v-if="tool.description" class="tool-desc" :class="{ clamped: isLongText(tool.description) && !expandedToolItems.has(`${server.name}\0${tool.tool}`) }">{{ tool.description }}</p>
                </li>
              </ul>
              <button
                v-if="!toolFilters.get(server.name)?.trim() && filteredTools(server.name).length > 8"
                type="button"
                class="quiet tool-more"
                @click="toggleShowAllTools(server.name)"
              >{{ showAllTools.has(server.name) ? t("仅显示前 8 个") : t("展开全部 {n} 个工具", { n: filteredTools(server.name).length }) }}</button>
            </template>
          </template>
        </div>
      </li>
    </ul>
    <details class="safety">
      <summary><Icon name="shield" :size="14" /><span>{{ t("权限与安全提示") }}</span><Icon class="safety-caret" name="chevronDown" :size="14" /></summary>
      <div class="safety-body">
        <p>{{ t("本地 STDIO 命令以当前用户权限在无沙箱环境中运行。MCP 工具可能读取、更改数据或发送到外部；每次工具调用都需要你批准。") }}</p>
        <p>{{ t("测试成功只表示当时连接成功，不代表服务器可信。启用后，对话可能在工具调用审批前连接服务器或启动命令；每次工具调用仍需另行批准。") }}</p>
      </div>
    </details>
    <p class="hint scope-footnote">{{ t("此处配置 AI 助手使用的外部 MCP 服务器，与连接与集成中的 PKP MCP 服务不同。") }}</p>
    <AssistantSheet v-if="manageCredentials" labelledby="mcp-credentials-title" :dismissable="!busy" @close="closeManageCredentials">
      <div id="mcp-credentials" class="sheet-body">
        <h2 id="mcp-credentials-title">{{ t("管理 OAuth 凭据") }}</h2>
        <p class="sheet-lede">{{ t("断开会移除本机凭据并停用该服务器；如需彻底撤销授权，请前往服务提供商。") }}</p>
        <div v-if="serverError" class="alert-banner" role="alert"><span class="error">{{ serverError }}</span><button type="button" class="dismiss" :aria-label="t('关闭')" @click="serverError = ''">&times;</button></div>
        <div v-if="statusNotice" class="notice" role="status"><span>{{ statusNotice }}</span><button type="button" class="dismiss" :aria-label="t('关闭')" @click="statusNotice = ''">&times;</button></div>
        <div v-if="loading" class="cred-loading"><Orbit :size="15" aria-hidden="true" /><span>{{ t("正在读取") }}</span></div>
        <p v-else-if="!serverError && !oauthServers.length" class="hint">{{ t("没有已保存的 MCP OAuth 凭据。") }}</p>
        <ul v-else-if="!loading && !serverError" class="credential-list">
          <li v-for="server in oauthServers" :key="server.name" class="credential-item">
            <div class="credential-row"><div><strong>{{ server.name }}</strong><p class="server-endpoint">{{ server.url }}</p></div><button type="button" :disabled="busy || hasUnsavedEdit(server)" @click="confirmOAuth = confirmOAuth === server.name ? '' : server.name">{{ t("断开 OAuth") }}</button></div>
            <ConfirmInline v-if="confirmOAuth === server.name && !busy && !hasUnsavedEdit(server)" :message="t('断开会移除本机凭据并停用该服务器；如需彻底撤销授权，请前往服务提供商。')" :confirm-label="t('断开 OAuth')" danger @confirm="disconnectOAuth(server)" @cancel="confirmOAuth = ''" />
          </li>
        </ul>
        <div class="sheet-actions">
          <button type="button" class="sheet-btn" :disabled="busy" @click="closeManageCredentials">{{ t("关闭") }}</button>
        </div>
      </div>
    </AssistantSheet>
    <AssistantSheet v-if="importing" wide labelledby="mcp-import-title" :dismissable="!busy" @close="cancelImport">
      <div class="sheet-body server-form">
        <h2 id="mcp-import-title">{{ t("从 JSON 导入") }}</h2>
        <div v-if="serverError" class="alert-banner" role="alert"><span class="error">{{ serverError }}</span><button type="button" class="dismiss" :aria-label="t('关闭')" @click="serverError = ''">&times;</button></div>
        <div v-if="statusNotice" class="notice" role="status"><span>{{ statusNotice }}</span><button type="button" class="dismiss" :aria-label="t('关闭')" @click="statusNotice = ''">&times;</button></div>
        <p id="mcp-json-help" class="hint">{{ t("粘贴完整的 MCP JSON 对象：使用 mcpServers 包装或直接使用名称到服务器的映射，可包含多个服务器。") }}</p>
        <p class="hint">{{ t("导入的服务器默认禁用，不会覆盖已有名称，也不会连接或启动。环境变量和 Bearer 令牌存入系统安全存储；不支持的格式会被拒绝。") }}</p>
        <p class="hint">{{ t("支持 command、args、env 或 url、Authorization Bearer 请求头；不支持其他字段。") }}</p>
        <fieldset class="example-choice" :disabled="busy">
          <legend>{{ t("选择示例") }}</legend>
          <div v-slide class="example-segment glass-well">
            <label :class="{ on: exampleType === 'stdio' }"><input v-model="exampleType" type="radio" value="stdio" name="mcp-example">{{ t("本地 STDIO") }}</label>
            <label :class="{ on: exampleType === 'http' }"><input v-model="exampleType" type="radio" value="http" name="mcp-example">{{ t("远程 HTTP") }}</label>
          </div>
          <p v-if="exampleType === 'stdio'" class="hint">{{ t("官方 MCP Everything 示例需要 Node.js 24 或更高版本。运行时会下载并执行第三方代码，继承当前环境变量，且不受沙箱隔离。") }}</p>
          <p v-else class="hint">{{ t("Statsig 文档 MCP 是第三方只读服务，连接时无需 API 密钥。") }}</p>
          <p class="hint">{{ t("选择或使用示例不会连接服务器或发送数据；只有主动测试或启用服务器后才会连接或启动。") }}</p>
          <pre class="json-example">{{ exampleJSON }}</pre>
          <button type="button" :disabled="busy" @click="applyExample">{{ t("使用此示例") }}</button>
        </fieldset>
        <label class="field"><span>{{ t("MCP JSON") }}</span><textarea ref="importTextarea" v-model="importJSON" rows="8" :disabled="busy" aria-describedby="mcp-json-help" autocomplete="off" spellcheck="false" @input="clearPreview" /></label>
        <div v-if="importPreview" class="import-preview">
          <strong>{{ t("导入前摘要（尚未导入）") }}</strong>
          <p class="hint">{{ t("格式已检查；导入时仍会检查现有配置和凭据。为保护隐私，摘要不显示地址路径或参数值。") }}</p>
          <p v-if="previewConflicts.size" class="error">{{ t("以下服务器名称已存在，导入前请先重命名或删除已有服务器。") }}</p>
          <ul><li v-for="item in importPreview" :key="item.name"><strong>{{ item.name }}</strong> <span v-if="previewConflicts.has(item.name)" class="badge conflict">{{ t("已存在同名服务器") }}</span><p v-if="item.transport === 'http'">HTTP: {{ item.origin }}</p><p v-else>{{ t("可执行文件") }}：{{ item.executable }}<br>{{ t("参数个数") }}：{{ item.argumentCount }}</p><p>{{ item.hasCredential ? t("包含凭据（值不显示）") : t("未发现凭据") }}</p></li></ul>
        </div>
        <div class="sheet-actions">
          <button type="button" class="sheet-btn" :disabled="busy" @click="cancelImport">{{ t("取消") }}</button>
          <button type="button" class="sheet-btn" :disabled="busy || !importJSON.trim()" @click="previewImport">{{ t("预览导入") }}</button>
          <button type="button" class="sheet-btn primary" :disabled="busy || !importPreview || previewJSON !== importJSON || previewConflicts.size > 0" @click="importServers">{{ t("导入") }}</button>
        </div>
      </div>
    </AssistantSheet>
    <AssistantSheet v-if="editing" wide labelledby="mcp-edit-title" :dismissable="!busy" @close="cancelEdit">
      <form class="sheet-body server-form" @submit.prevent="saveServer">
        <h2 id="mcp-edit-title">{{ originalName ? t("编辑 MCP 服务器") : t("添加 MCP 服务器") }}</h2>
        <div v-if="serverError" class="alert-banner" role="alert"><span class="error">{{ serverError }}</span><button type="button" class="dismiss" :aria-label="t('关闭')" @click="serverError = ''">&times;</button></div>
        <div v-if="statusNotice" class="notice" role="status"><span>{{ statusNotice }}</span><button type="button" class="dismiss" :aria-label="t('关闭')" @click="statusNotice = ''">&times;</button></div>
        <label class="field">
          <span>{{ t("服务器名称") }}</span>
          <input ref="nameInput" v-model="draft.name" :disabled="!!originalName || busy" placeholder="my-mcp-server" required autocomplete="off" />
          <small v-if="!originalName" class="hint">{{ t("服务器名称仅支持字母、数字及 _ . -，须以字母或数字开头且不超过 64 个字符。") }}</small>
        </label>
        <div class="field"><span>{{ t("连接方式") }}</span><div class="select glass-well"><SelectMenu v-model="draft.transport" class="face" :options="transportOptions" :label="t('连接方式')" :disabled="busy" /><Icon name="chevronDown" :size="16" /></div></div>
        <template v-if="draft.transport === 'stdio'">
          <label class="field"><span>{{ t("命令") }}</span><input ref="commandInput" v-model="draft.command" :disabled="busy" placeholder="npx" required autocomplete="off" spellcheck="false" /></label>
          <label class="field">
            <span>{{ t("参数（JSON 字符串数组）") }}</span>
            <textarea v-model="draft.args" :disabled="busy" rows="2" placeholder='["-y", "@modelcontextprotocol/server-everything"]' spellcheck="false" />
            <small class="hint">{{ t("留空默认无参数；例如 [\"-y\", \"@scope/package\"]。") }}</small>
          </label>
        </template>
        <label v-else class="field">
          <span>HTTP URL</span>
          <input ref="urlInput" v-model="draft.url" type="url" :disabled="busy" placeholder="https://example.com/mcp" required autocomplete="off" spellcheck="false" />
          <small class="hint">{{ t("需以 http:// 或 https:// 开头，不支持 URL 查询参数（?）或锚点（#）。") }}</small>
        </label>
        <label class="check"><input v-model="draft.enabled" type="checkbox" :disabled="busy" />{{ t("启用此服务器") }}</label>
        <div class="actions"><button type="submit" class="primary" :disabled="busy">{{ t("保存") }}</button><button v-if="originalName" type="button" :disabled="busy || !savedDraft || !canTest(savedDraft)" @click="savedDraft && testServer(savedDraft)">{{ t("测试连接") }}</button><button type="button" :disabled="busy" @click="cancelEdit">{{ t("取消") }}</button></div>
        <div v-if="savedDraft && (authorizing === savedDraft.name || results.get(savedDraft.name)?.state === 'testing')" class="server-status">
          <div class="test-state" role="status" aria-live="polite">
            <span v-if="results.get(savedDraft.name)?.state === 'testing'">{{ t("正在测试连接…") }}</span>
            <span v-if="authorizing === savedDraft.name" class="authorization-status">{{ t("请在浏览器中完成授权（离开此页面将取消）。") }}</span>
          </div>
          <button type="button" :disabled="cancelled" @click="cancelRequest">{{ authorizing === savedDraft.name ? t("取消授权") : t("取消测试") }}</button>
        </div>
        <div v-if="draft.transport === 'http' && (savedDraft?.oauthAvailable || savedDraft?.hasOAuth)" class="credential">
          <template v-if="savedDraft.oauthAvailable">
            <label class="field"><span>{{ t("公共 OAuth 客户端 ID（可选，非密钥）") }}</span><input v-model="clientID" :disabled="busy || !canAuthorize(savedDraft)" autocomplete="off" spellcheck="false" /></label>
            <button type="button" :disabled="busy || !canAuthorize(savedDraft)" @click="savedDraft && testServer(savedDraft, true)">{{ savedDraft?.hasOAuth ? t("重新通过浏览器授权") : t("通过浏览器授权") }}</button>
            <p v-if="savedDraft?.hasSecret" class="hint">{{ t("请先清除手动 Bearer 令牌，再使用 OAuth。") }}</p>
          </template>
          <div v-if="savedDraft?.hasOAuth" class="credential-note">
            <p class="hint">{{ t("已保存 OAuth 凭据；连接状态以测试结果为准。PKP 会在需要时尝试刷新授权。") }}</p>
            <p class="hint">{{ t("如需断开，请关闭此窗口后在顶部「管理 OAuth 凭据」中操作。") }}</p>
          </div>
        </div>
        <template v-if="originalName"><div v-if="draft.transport === 'http'" class="credential"><label class="field"><span>{{ t("HTTP Bearer 令牌") }}</span><input v-model="token" :disabled="busy || !savedDraft || savedDraft.hasOAuth" type="password" autocomplete="new-password" spellcheck="false" /></label><p class="hint">{{ savedDraft?.hasSecret ? t("已保存凭据；不会显示其内容。") : t("尚未保存凭据。") }}</p><div class="actions"><button type="button" :disabled="busy || !savedDraft || savedDraft.hasOAuth || !token.trim()" @click="saveCredential('token', false)">{{ t("保存凭据") }}</button><button type="button" :disabled="busy || !savedDraft?.hasSecret || savedDraft.hasOAuth" @click="saveCredential('token', true)">{{ t("清除凭据") }}</button></div></div>
        <div v-else class="credential">
          <div class="credential-head">
            <span class="field-title">{{ t("环境变量") }}</span>
            <button type="button" class="quiet" :disabled="busy || !savedDraft" @click="toggleEnvMode">{{ envJsonMode ? t("使用键值对编辑") : t("使用 JSON 编辑") }}</button>
          </div>
          <div v-if="!envJsonMode" class="env-rows">
            <div v-for="(row, index) in envRows" :key="index" class="env-row">
              <input v-model="row.key" :disabled="busy || !savedDraft" :aria-label="t('环境变量名称')" placeholder="API_KEY" autocomplete="off" spellcheck="false" />
              <input v-model="row.value" :disabled="busy || !savedDraft" :type="row.shown ? 'text' : 'password'" :aria-label="t('环境变量值')" :placeholder="t('值')" autocomplete="new-password" spellcheck="false" />
              <button type="button" :disabled="busy || !savedDraft" @click="row.shown = !row.shown">{{ row.shown ? t("隐藏") : t("显示") }}</button>
              <button type="button" :disabled="busy || !savedDraft" @click="removeEnvRow(index)">{{ t("移除") }}</button>
            </div>
            <button type="button" class="quiet" :disabled="busy || !savedDraft" @click="addEnvRow">+ {{ t("添加环境变量") }}</button>
          </div>
          <label v-else class="field"><span>{{ t("环境变量（JSON 对象）") }}</span><textarea v-model="environment" :disabled="busy || !savedDraft" rows="3" placeholder='{"API_KEY": "..."}' autocomplete="off" spellcheck="false" /></label>
          <p class="hint">{{ savedDraft?.hasEnvironment ? t("已保存凭据；不会显示其内容。") : t("尚未保存凭据。") }}</p>
          <div class="actions"><button type="button" :disabled="busy || !savedDraft || !hasPendingEnv" @click="saveCredential('environment', false)">{{ t("保存凭据") }}</button><button type="button" :disabled="busy || !savedDraft?.hasEnvironment" @click="saveCredential('environment', true)">{{ t("清除凭据") }}</button></div>
        </div><p class="hint">{{ t("凭据保存在系统安全存储中。") }}</p></template>
        <p v-if="!savedDraft" class="hint">{{ t("保存服务器后可设置凭据。") }}</p>
      </form>
    </AssistantSheet>
    <AssistantSheet v-if="confirmation" labelledby="mcp-confirm-title" @close="answerConfirmation(false)">
      <span v-if="confirmation.eyebrow" class="sheet-eyebrow">{{ confirmation.eyebrow }}</span>
      <h2 id="mcp-confirm-title">{{ confirmation.title }}</h2>
      <p class="sheet-lede">{{ confirmation.message }}</p>
      <div v-if="confirmation.sections?.length" class="confirm-sections">
        <div v-for="(section, index) in confirmation.sections" :key="index" class="confirm-section">
          <strong>{{ section.heading }}</strong>
          <p v-if="section.description" class="confirm-desc">{{ section.description }}</p>
          <ul class="confirm-origins">
            <li v-for="item in section.items" :key="item"><code>{{ item }}</code></li>
          </ul>
        </div>
      </div>
      <p v-if="confirmation.footnote" class="sheet-small">{{ confirmation.footnote }}</p>
      <div class="sheet-actions">
        <button type="button" class="sheet-btn" data-autofocus @click="answerConfirmation(false)">{{ t("取消") }}</button>
        <button type="button" class="sheet-btn primary" @click="answerConfirmation(true)">{{ confirmation.confirmLabel }}</button>
      </div>
    </AssistantSheet>
  </section>
</template>
<style scoped>
.mcp-settings { min-width: 0; }
.sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; }
.section-header { display: flex; align-items: center; justify-content: space-between; gap: 16px; flex-wrap: wrap; margin-bottom: 18px; }
h3, h4 { margin: 0; } h4 { margin-top: 18px; }
p { margin: 6px 0; color: var(--fg-dim); line-height: 1.5; overflow-wrap: anywhere; }
.hint, .test-state { font-size: 13px; color: var(--fg-dim); font-weight: 400; } .error { color: var(--danger, #c43d3d); }
.alert-banner, .notice { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 14px; padding: 8px 12px; border: 1px solid var(--line); border-radius: 10px; background: color-mix(in srgb, var(--fg) 4%, transparent); font-size: 13px; line-height: 1.45; }
.alert-banner { border-color: color-mix(in srgb, var(--danger, #c43d3d) 40%, var(--line)); background: color-mix(in srgb, var(--danger, #c43d3d) 8%, transparent); }
.notice { border-color: color-mix(in srgb, var(--accent) 30%, var(--line)); background: color-mix(in srgb, var(--accent) 8%, transparent); color: var(--fg); }
.notice-text { flex: 1; min-width: 0; }
.notice-controls { display: inline-flex; align-items: center; gap: 6px; flex: none; }
.notice-action { min-height: 26px; padding: 3px 10px !important; font-size: 12px; font-weight: 550; border-radius: 7px; color: var(--accent); border-color: color-mix(in srgb, var(--accent) 35%, var(--line)); background: var(--accent-soft); }
.dismiss { min-height: 24px; width: 24px; height: 24px; padding: 0 !important; line-height: 1; flex: none; border: 0; border-radius: 6px; background: transparent; color: var(--fg-dim); font-size: 16px; }
.count, .badge { display: inline-block; padding: 2px 7px; border-radius: 6px; background: color-mix(in srgb, var(--fg) 7%, transparent); font-size: 11px; font-weight: 550; }
.badge.accent { color: var(--accent); background: var(--accent-soft); }
.badge.conflict { color: var(--danger, #c43d3d); background: color-mix(in srgb, var(--danger, #c43d3d) 12%, transparent); }
.btn-count { display: inline-flex; align-items: center; justify-content: center; min-width: 18px; height: 18px; padding: 0 5px; border-radius: 999px; background: var(--accent-soft); color: var(--accent); font-size: 11px; font-weight: 650; }
.skeleton-list { display: grid; gap: 12px; margin-bottom: 18px; }
.server-skeleton { padding: 16px; border: 1px solid var(--line); border-radius: 14px; background: color-mix(in srgb, var(--fg) 3%, transparent); display: grid; gap: 10px; }
.skel-row { display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.skel-title { width: 180px; height: 18px; }
.skel-actions { width: 210px; height: 28px; }
.skel-endpoint { width: 55%; height: 13px; }
.skel-meta { width: 40%; height: 13px; }
.empty-state { display: grid; justify-items: center; gap: 8px; text-align: center; padding: 28px 20px; margin-bottom: 18px; border: 1px dashed var(--line); border-radius: 14px; background: color-mix(in srgb, var(--fg) 2%, transparent); }
.empty-state strong { font-size: 14px; }
.empty-state .hint { max-width: 380px; margin: 0 0 6px; }
.empty-icon { width: 44px; height: 44px; display: grid; place-items: center; border-radius: 12px; background: var(--accent-soft); color: var(--accent); margin-bottom: 2px; }
.cred-loading { display: flex; align-items: center; gap: 8px; margin: 12px 0; font-size: 13px; color: var(--fg-dim); }
.items { list-style: none; margin: 0 0 16px; padding: 0; border: 1px solid var(--line); border-radius: 14px; background: color-mix(in srgb, var(--fg) 3%, transparent); overflow: hidden; }
.server { position: relative; padding: 16px; min-width: 0; } .server + .server { border-top: 1px solid var(--line); }
.server.active { background: color-mix(in srgb, var(--accent) 6%, transparent); }
.card-progress { position: absolute; top: 0; left: 0; right: 0; border-radius: 0; }
.server-row, .server-name, .actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.server-row { justify-content: space-between; align-items: flex-start; gap: 12px 16px; }
.server-info { flex: 1 1 220px; min-width: 0; overflow-wrap: anywhere; }
.server-row > .actions { flex: 0 1 auto; }
.server-row > .actions button { display: inline-flex; align-items: center; gap: 5px; }
.server-name strong { overflow-wrap: anywhere; font-size: 14px; }
.status-dot { width: 8px; height: 8px; border-radius: 999px; flex: none; background: color-mix(in srgb, var(--fg) 26%, transparent); }
.status-dot.ok { background: #2da44e; box-shadow: 0 0 0 3px color-mix(in srgb, #2da44e 18%, transparent); }
.status-dot.err { background: var(--danger, #c43d3d); box-shadow: 0 0 0 3px color-mix(in srgb, var(--danger, #c43d3d) 18%, transparent); }
.status-dot.testing { background: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.status-dot.warn { background: #d29922; box-shadow: 0 0 0 3px color-mix(in srgb, #d29922 20%, transparent); }
.status-dot.idle { background: color-mix(in srgb, var(--fg) 26%, transparent); }
.server-endpoint { margin: 5px 0 0; font-size: 12px; color: var(--fg-dim); font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
.auth-meta { display: inline-flex; align-items: center; gap: 5px; margin: 5px 0 0; font-size: 12px; color: var(--fg-dim); }
.switch-wrap { display: inline-flex; align-items: center; gap: 6px; margin-left: 2px; }
.switch-state { font-size: 12px; color: var(--fg-dim); }
.switch-state.enabled { color: var(--accent); font-weight: 550; }
.server-status { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px 12px; margin-top: 10px; padding-top: 10px; border-top: 1px solid color-mix(in srgb, var(--line) 65%, transparent); }
.test-state { flex: 1 1 200px; min-width: 0; line-height: 1.5; font-size: 12px; overflow-wrap: anywhere; }
.testing-inline { display: inline-flex; align-items: center; gap: 6px; color: var(--accent); font-weight: 550; }
.state-ok { color: #2da44e; font-weight: 550; }
.state-warn { color: #d29922; font-weight: 550; }
.time-meta { color: var(--fg-dim); }
.authorization-status { display: inline-flex; align-items: center; gap: 6px; margin-top: 4px; color: var(--accent); }
.delete-confirm { margin-top: 12px; }
.tool-trigger-group { display: inline-flex; align-items: center; gap: 4px; }
.tool-toggle { display: inline-flex; align-items: center; gap: 5px; padding: 4px 10px !important; font-size: 12px; font-weight: 550; border-radius: 999px; background: color-mix(in srgb, var(--fg) 6%, transparent); color: var(--fg); }
.tool-toggle.subtle { background: transparent; color: var(--fg-dim); border: 1px solid var(--line); }
.tool-toggle.subtle:hover:not(:disabled) { color: var(--fg); background: color-mix(in srgb, var(--fg) 5%, transparent); }
.tool-chevron { transition: transform var(--dur, 0.16s) var(--ease, ease); }
.tool-chevron.open { transform: rotate(180deg); }
.icon-btn { width: 28px; height: 28px; min-height: 28px; padding: 0 !important; display: inline-grid; place-items: center; border-radius: 999px; color: var(--fg-dim); }
.test-error { display: flex; align-items: flex-start; gap: 8px; margin-top: 10px; padding: 8px 10px; border: 1px solid color-mix(in srgb, var(--danger, #c43d3d) 30%, var(--line)); border-radius: 10px; background: color-mix(in srgb, var(--danger, #c43d3d) 7%, transparent); color: var(--danger, #c43d3d); font-size: 12px; line-height: 1.5; }
.test-error > svg { flex: none; margin-top: 2px; }
.test-error-text { flex: 1; min-width: 0; margin: 0; color: inherit; }
.test-error-text.clamped { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.error-more { flex: none; padding: 0 4px !important; font-size: 12px; color: var(--danger, #c43d3d); }
.tool-skeleton { display: grid; gap: 8px; margin-top: 10px; padding: 10px; border: 1px solid var(--line); border-radius: 12px; background: var(--glass-inset); }
.tool-skel-bar { height: 28px; }
.tool-drawer { margin-top: 10px; padding: 10px; border: 1px solid var(--line); border-radius: 12px; background: var(--glass-inset); }
.tool-search { display: flex; align-items: center; gap: 8px; padding: 0 10px; margin-bottom: 8px; border: 1px solid var(--line); border-radius: 9px; background: color-mix(in srgb, var(--fg) 3%, transparent); color: var(--fg-dim); }
.tool-search input { flex: 1; min-width: 0; height: 32px; border: 0; background: transparent; color: var(--fg); font: inherit; font-size: 12px; outline: none; }
.tool-list { list-style: none; margin: 0; padding: 0; display: grid; gap: 6px; }
.tool-more { width: 100%; margin-top: 8px; min-height: 30px; font-size: 12px; color: var(--accent); }
.tool-card { padding: 9px 11px; border: 1px solid color-mix(in srgb, var(--line) 80%, transparent); border-radius: 9px; background: color-mix(in srgb, var(--fg) 2.5%, transparent); }
.tool-card.expandable { cursor: pointer; }
.tool-card.expandable:hover { background: color-mix(in srgb, var(--fg) 5%, transparent); }
.tool-card-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.tool-card-head code { display: inline-block; padding: 2px 7px; border-radius: 6px; background: var(--accent-soft); color: var(--accent); font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12px; font-weight: 600; }
.tool-desc { margin: 5px 0 0; font-size: 12px; line-height: 1.5; color: var(--fg-dim); }
.tool-desc.clamped { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.tool-empty { margin: 4px 2px; font-size: 12px; color: var(--fg-dim); }
.safety { border: 1px solid var(--line); border-radius: 12px; background: color-mix(in srgb, var(--fg) 2%, transparent); font-size: 12px; }
.safety summary { display: flex; align-items: center; gap: 8px; padding: 11px 14px; cursor: pointer; list-style: none; font-weight: 600; color: var(--fg-dim); }
.safety summary::-webkit-details-marker { display: none; }
.safety-caret { margin-left: auto; transition: transform var(--dur, 0.16s) var(--ease, ease); }
.safety[open] .safety-caret { transform: rotate(180deg); }
.safety-body { padding: 0 14px 12px; }
.safety-body p { margin: 4px 0; font-size: 12px; }
.scope-footnote { margin-top: 10px; font-size: 12px; }
.import-preview { margin: 12px 0; padding: 12px; border: 1px solid var(--line); border-radius: 10px; overflow-wrap: anywhere; } .import-preview ul { padding-left: 20px; }
.field { display: grid; gap: 6px; margin: 12px 0; font-size: 13px; font-weight: 600; }
.credential-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin: 12px 0 8px; }
.credential-list { list-style: none; padding: 0; margin: 12px 0 0; }
.credential-item + .credential-item { border-top: 1px solid var(--line); margin-top: 12px; padding-top: 12px; }
.credential-row { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px 12px; }
.credential-row > div { min-width: 0; overflow-wrap: anywhere; }
.field-title { font-size: 13px; font-weight: 600; }
.env-rows { display: grid; gap: 8px; margin-bottom: 8px; }
.env-row { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1.3fr) auto auto; gap: 8px; align-items: center; }
.env-row input { box-sizing: border-box; width: 100%; min-width: 0; padding: 8px 10px; border: 1px solid var(--line); border-radius: 10px; background: transparent; color: var(--fg); font: inherit; font-size: 13px; }
.example-choice { min-width: 0; margin: 18px 0 0; padding: 14px; border: 1px solid var(--line); border-radius: 14px; background: color-mix(in srgb, var(--fg) 3%, transparent); }
.example-choice legend { padding: 0 6px; font-size: 13px; font-weight: 600; }
.example-choice .hint { margin: 8px 0 0; }
.example-segment { display: inline-flex; max-width: 100%; padding: 4px; border-radius: 10px; }
.example-segment::before { background: var(--primary); }
.example-segment label { position: relative; display: inline-flex; align-items: center; justify-content: center; min-height: 36px; min-width: 0; padding: 0 15px; border-radius: 7px; color: var(--fg-dim); font-size: 13px; font-weight: 500; text-align: center; cursor: pointer; }
.example-segment label.on { color: var(--on-primary); font-weight: 600; }
.example-segment input { position: absolute; inset: 0; width: 100%; height: 100%; margin: 0; opacity: 0; cursor: inherit; }
.example-segment label:has(input:focus-visible) { outline: 2px solid color-mix(in srgb, var(--accent) 70%, transparent); outline-offset: 2px; }
.example-choice:disabled .example-segment { opacity: 0.6; }
.example-choice:disabled .example-segment label { cursor: not-allowed; }
.json-example { box-sizing: border-box; max-width: 100%; margin: 10px 0; padding: 10px 12px; border: 1px solid var(--line); border-radius: 10px; background: var(--glass-inset); color: var(--fg); font-size: 12px; line-height: 1.5; white-space: pre-wrap; overflow-wrap: anywhere; }
.field input, .field textarea { box-sizing: border-box; width: 100%; min-width: 0; padding: 10px 12px; border: 1px solid var(--line); border-radius: 10px; background: transparent; color: var(--fg); font: inherit; }
.select { position: relative; display: flex; align-items: center; border-radius: 10px; }
.face { flex: 1; min-width: 0; min-height: 40px; padding: 0 36px 0 13px; line-height: 40px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; color: var(--fg); font-size: 14px; font-weight: 500; }
.face[aria-disabled="true"] { cursor: default; opacity: 0.6; }
.select > svg { position: absolute; right: 12px; pointer-events: none; color: var(--fg-dim); }
.server-form { border: 1px solid var(--line); border-radius: 14px; background: color-mix(in srgb, var(--fg) 3%, transparent); margin: 0 0 18px; padding: 16px; }
.sheet-body.server-form { border: 0; border-radius: 0; background: transparent; margin: 0; padding: 0; }
.sheet-body .alert-banner, .sheet-body .notice { margin: 12px 0; }
.server-form h4 { margin-top: 0; }
.credential { border-top: 1px solid var(--line); margin-top: 16px; padding-top: 4px; }
.check { display: flex; align-items: center; gap: 8px; margin: 14px 0; } button:not([role="switch"]):not(.sheet-btn) { padding: 7px 12px; }
.confirm-sections { display: grid; gap: 10px; margin-top: 16px; }
.confirm-section { padding: 12px 14px; border: 1px solid var(--line); border-radius: 12px; background: color-mix(in srgb, var(--fg) 3%, transparent); }
.confirm-section strong { display: block; font-size: 12px; font-weight: 650; color: var(--fg); }
.confirm-desc { margin: 4px 0 0; font-size: 11px; line-height: 1.55; color: var(--fg-dim); }
.confirm-origins { list-style: none; margin: 8px 0 0; padding: 0; display: grid; gap: 6px; }
.confirm-origins code { display: block; padding: 6px 9px; border: 1px solid var(--line); border-radius: 8px; background: var(--glass-inset); color: var(--fg); font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12px; overflow-wrap: anywhere; }
</style>
