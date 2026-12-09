<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from "vue";
import { Browser } from "@wailsio/runtime";
import { DriveService, type AISkillCatalogEntry, type AISkillCatalogPreview } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { N_, num, t } from "../i18n";
import { extensionRequestId } from "../extensionrequest";
import { notify } from "../store";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";

const recommendedQueries = [
  { query: "video-search", label: N_("影视搜索") },
  { query: "subtitle", label: N_("字幕处理") },
  { query: "media", label: N_("媒体整理") },
  { query: "pdf", label: N_("PDF 文档") },
  { query: "markdown", label: N_("Markdown 文档") },
  { query: "organize", label: N_("文件整理") },
] as const;

const emit = defineEmits<{ installed: []; installing: [value: boolean]; "inspect-local": [name: string] }>();
const query = ref("");
const source = ref("");
const results = ref<AISkillCatalogEntry[]>([]);
const sourceResults = ref(false);
const preview = ref<AISkillCatalogPreview | null>(null);
const searched = ref(false);
const searching = ref(false);
const loading = ref(false);
const installing = ref(false);
const installed = ref(false);
const installedEnabled = ref<boolean | null>(null);
const descriptionExpanded = ref(false);
const error = ref("");
const selectedFile = ref("");
const fileContent = ref("");
const fileLoading = ref(false);
const fileError = ref("");
let fileRequest = 0;
let searchId = "";
let previewId = "";
let active = true;

function cancel(id: string) {
  if (id) void DriveService.AICancel(id).catch(() => undefined);
}
function clearRequests() {
  cancel(searchId);
  cancel(previewId);
  searchId = "";
  previewId = "";
  searching.value = false;
  loading.value = false;
}
watch([query, source], () => {
  clearFile();
  clearRequests();
  results.value = [];
  preview.value = null;
  searched.value = false;
  installed.value = false;
  error.value = "";
}, { flush: "sync" });
onBeforeUnmount(() => { active = false; clearRequests(); });

function clearFile() {
  fileRequest++;
  selectedFile.value = "";
  fileContent.value = "";
  fileLoading.value = false;
  fileError.value = "";
}
function errorMessage(cause: unknown) {
  const message = String(cause);
  return /\b429\b|rate.limit|too many requests/i.test(message)
    ? `${t("搜索请求过多，请稍后重试。")} ${message}` : message;
}
async function search() {
  const term = query.value.trim();
  if (Array.from(term).length < 2 || installing.value) return;
  clearFile();
  clearRequests();
  results.value = [];
  preview.value = null;
  installed.value = false;
  searched.value = false;
  error.value = "";
  const id = extensionRequestId();
  searchId = id;
  searching.value = true;
  try {
    const entries = await DriveService.AISkillCatalogSearch(id, term);
    if (active && searchId === id) { results.value = entries || []; sourceResults.value = false; searched.value = true; }
  } catch (cause) {
    if (active && searchId === id) error.value = errorMessage(cause);
  } finally {
    if (searchId === id) { searchId = ""; searching.value = false; }
  }
}
function searchPreset(term: string) {
  if (installing.value) return;
  query.value = term;
  void search();
}
async function resolveSource() {
  const input = source.value.trim();
  if (!input || installing.value) return;
  clearFile();
  clearRequests();
  results.value = [];
  preview.value = null;
  installed.value = false;
  searched.value = false;
  error.value = "";
  const id = extensionRequestId();
  searchId = id;
  searching.value = true;
  try {
    const entries = await DriveService.AISkillCatalogSource(id, input);
    if (active && searchId === id) {
      results.value = entries || [];
      sourceResults.value = true;
      searched.value = true;
      if (results.value.length === 1) void select(results.value[0]);
    }
  } catch (cause) {
    if (active && searchId === id) error.value = errorMessage(cause);
  } finally {
    if (searchId === id) { searchId = ""; searching.value = false; }
  }
}
async function openSource(address: string) {
  try {
    const url = new URL(address);
    if (url.protocol !== "https:" || url.username || url.password) throw new Error("invalid source URL");
    await Browser.OpenURL(url.href);
  } catch (cause) { error.value = t("无法打开链接：{error}", { error: String(cause) }); }
}
async function select(entry: AISkillCatalogEntry) {
  clearFile();
  if (installing.value) return;
  cancel(previewId);
  preview.value = null;
  installed.value = false;
  descriptionExpanded.value = false;
  error.value = "";
  const id = extensionRequestId();
  previewId = id;
  loading.value = true;
  try {
    const detail = await DriveService.AISkillCatalogPreview(id, entry.source, entry.name, entry.origin);
    if (active && previewId === id) preview.value = detail;
  } catch (cause) {
    if (active && previewId === id) error.value = errorMessage(cause);
  } finally {
    if (previewId === id) { previewId = ""; loading.value = false; }
  }
}
async function viewFile(file: string) {
  if (!preview.value) return;
  const detail = preview.value;
  const request = ++fileRequest;
  selectedFile.value = file;
  fileContent.value = "";
  fileLoading.value = true;
  fileError.value = "";
  try {
    const content = installed.value
      ? await DriveService.AIReadSkill(detail.name, file)
      : await DriveService.AISkillCatalogReadFile(detail.token, file);
    if (active && request === fileRequest) fileContent.value = content;
  } catch (cause) {
    if (active && request === fileRequest) fileError.value = String(cause);
  } finally {
    if (active && request === fileRequest) fileLoading.value = false;
  }
}
async function install() {
  if (!preview.value || preview.value.targetStatus !== "available" || installing.value || installed.value) return;
  const targetName = preview.value.name;
  const token = preview.value.token;
  installing.value = true;
  emit("installing", true);
  error.value = "";
  try {
    const result = await DriveService.AISkillCatalogInstall(token);
    installedEnabled.value = result?.skills?.find((skill) => skill.name === targetName)?.enabled ?? null;
    notify(t("技能已安装。"), "success");
    if (active) {
      installed.value = true;
      if (selectedFile.value) void viewFile(selectedFile.value);
      emit("installed");
    }
  } catch (cause) {
    const message = t("安装未完成，请重新选择技能后重试：{error}", { error: String(cause) });
    if (active) { clearFile(); error.value = message; preview.value = null; emit("installed"); }
    else notify(message, "error");
  } finally { installing.value = false; if (active) emit("installing", false); }
}
</script>

<template>
  <section class="catalog" aria-label="skills.sh">
    <form class="search-form" @submit.prevent="search">
      <label class="field"><span class="sr-only">{{ t("搜索技能") }}</span><input v-model="query" :disabled="installing" type="search" autocomplete="off" :placeholder="t('搜索技能')" /></label>
      <button type="submit" class="primary" :disabled="Array.from(query.trim()).length < 2 || searching || installing">{{ t("搜索") }}</button>
    </form>
    <p>{{ t("输入至少两个字符。") }} {{ t("搜索仅在点击时发送到 skills.sh。目录使用非公开搜索接口，可能随时失效。") }}</p>
    <div class="recommended-bar">
      <span class="recommended-label">{{ t("推荐搜索") }}</span>
      <button
        v-for="item in recommendedQueries"
        :key="item.query"
        type="button"
        class="chip"
        :disabled="installing"
        :title="item.query"
        :aria-pressed="query.trim() === item.query && (searching || (searched && !sourceResults))"
        @click="searchPreset(item.query)"
      >
        {{ t(item.label) }}
      </button>
      <button type="button" class="quiet browse-link" @click="openSource('https://skills.sh/')">{{ t("在浏览器中打开 skills.sh") }} ↗</button>
    </div>
    <details class="source-lookup">
      <summary>{{ t("通过来源链接查找") }}</summary>
      <form @submit.prevent="resolveSource">
        <label class="field"><span>{{ t("技能来源") }}</span><input v-model="source" :disabled="installing" type="text" autocomplete="off" spellcheck="false" /></label>
        <p>{{ t("支持 owner/repo、owner/repo@skill、GitHub 仓库链接、skills.sh 技能链接或 skills.sh/site/域名/技能链接。") }}</p>
        <p>{{ t("网站来源仅能直连公网；为保护内网，不支持通过代理加载。") }}</p>
        <button type="submit" :disabled="!source.trim() || searching || installing">{{ t("查找来源技能") }}</button>
      </form>
    </details>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="catalog-layout">
      <div class="results-panel">
        <h4>{{ t("搜索结果") }}<template v-if="searched"> ({{ results.length }})</template></h4>
        <div v-if="searching" class="loading-status"><p role="status"><Orbit :size="16" aria-hidden="true" />{{ t("正在查找技能…") }}</p><button type="button" class="quiet" @click="clearRequests">{{ t("取消") }}</button></div>
        <p v-else-if="searched && !results.length" role="status">{{ t("未找到匹配技能") }}</p>
        <ul v-if="results.length" class="results">
          <li v-for="entry in results" :key="`${entry.origin}:${entry.source}:${entry.name}`">
            <button type="button" :disabled="installing" :aria-pressed="preview?.source === entry.source && preview?.name === entry.name" @click="select(entry)">
              <strong>{{ entry.name }}</strong><span>{{ entry.source }}<template v-if="!sourceResults"> · {{ t("安装次数") }}：{{ num(entry.installs) }}</template></span>
            </button>
          </li>
        </ul>
      </div>
      <div class="preview-panel" :tabindex="preview ? 0 : undefined" :role="preview ? 'region' : undefined" :aria-label="preview?.name">
      <div v-if="loading" class="loading-status preview-loading"><p role="status"><Orbit :size="22" aria-hidden="true" />{{ t("正在加载技能详情…") }}</p><button type="button" class="quiet" @click="clearRequests">{{ t("取消") }}</button></div>
      <p v-else-if="!preview">{{ t("选择技能以查看详情。") }}</p>
      <article v-if="preview" class="detail">
      <header class="detail-header">
        <div class="detail-title"><h4>{{ preview.name }}</h4><button type="button" class="quiet source-link" :aria-label="t('打开来源链接')" @click="openSource(preview.sourceURL)">{{ preview.source }} ↗</button></div>
        <p v-if="preview.description" class="description">{{ !descriptionExpanded && (Array.from(preview.description).length > 180 || preview.description.includes('\n')) ? Array.from(preview.description.replace(/\s+/g, ' ')).slice(0, 180).join('') + '…' : preview.description }}</p>
        <button v-if="Array.from(preview.description).length > 180 || preview.description.includes('\n')" type="button" class="quiet description-toggle" :aria-expanded="descriptionExpanded" @click="descriptionExpanded = !descriptionExpanded">{{ descriptionExpanded ? t("收起描述") : t("展开完整描述") }}</button>
        <p v-if="preview.targetStatus === 'exists'" class="conflict" role="status">{{ t("已存在同名本地项目。仅凭名称无法确认来源，安装时不会覆盖。") }}</p>
        <p v-else-if="preview.targetStatus !== 'available' && !installed" class="conflict" role="status">{{ t("无法检查安装位置，请重新选择技能后重试。") }}</p>
        <p class="warning">{{ t("第三方技能的指令、引用文件和脚本可能发送给模型或经批准后运行（全自动模式下自动运行）。安装前请先审查，现有文件不会被覆盖。") }}</p>
        <div class="detail-actions">
          <button
            type="button"
            :class="['primary', { working: installing, installed }]"
            :disabled="installing || installed || preview.targetStatus !== 'available'"
            @click="install"
          >
            <Orbit v-if="installing" :size="14" aria-hidden="true" />
            <Icon v-else-if="installed" name="check" :size="15" />
            <span>{{ installing ? t("正在安装…") : installed ? t("已安装") : t("安装技能") }}</span>
          </button>
          <button v-if="installed" type="button" @click="emit('inspect-local', preview.name)">
            {{ t("查看已安装技能") }}
          </button>
          <button v-else-if="preview.targetStatus === 'exists' && preview.targetSkillName" type="button" :disabled="installing" @click="emit('inspect-local', preview.targetSkillName)">
            {{ t("查看同名本地技能") }}
          </button>
        </div>
        <p v-if="installed" class="installed-status" role="status">
          <Icon name="check" :size="15" />
          <span>{{ t("技能已安装。") }} {{ installedEnabled === null ? t("启用状态未知") : installedEnabled ? t("已启用") : t("未启用") }} {{ t("可在下方审查文件，或返回已安装技能查看。") }}</span>
        </p>
      </header>
      <details v-if="preview.license" class="license"><summary>{{ t("许可证") }}</summary><pre>{{ preview.license }}</pre></details>
      <p v-else>{{ t("未指定许可证，请在使用前核实。") }}</p>
      <details class="metadata"><summary>{{ t("安装详情") }}</summary><dl><dt>{{ t("来源") }}</dt><dd>{{ preview.sourceURL }}</dd><dt>{{ t("版本") }}</dt><dd>{{ preview.revision }}</dd><dt>{{ t("安装位置") }}</dt><dd>{{ preview.targetPath }}</dd></dl></details>
      <h5>SKILL.md</h5>
      <pre>{{ preview.instructions }}</pre>
      <p v-if="preview.instructions.length > 12000" class="warning">{{ t("技能内容超过 12000 个字符，发送给模型时将被截断。") }}</p>
      <h5>{{ t("包含的文件") }}</h5>
      <ul class="files"><li v-for="file in preview.files" :key="file"><button type="button" :aria-pressed="selectedFile === file" @click="viewFile(file)">{{ file }}</button></li></ul>
      <div v-if="selectedFile">
        <h5>{{ selectedFile }}</h5>
        <p v-if="fileLoading" class="loading-inline" role="status"><Orbit :size="14" aria-hidden="true" /> {{ t("正在读取…") }}</p>
        <p v-else-if="fileError" class="error" role="alert">{{ t("无法读取文件：{error}", { error: fileError }) }}</p>
        <template v-else>
          <p v-if="fileContent.length > 12000" class="warning">{{ t("技能内容超过 12000 个字符，发送给模型时将被截断。") }}</p>
          <pre>{{ fileContent }}</pre>
        </template>
      </div>
      </article>
      </div>
    </div>
  </section>
</template>

<style scoped>
.catalog { min-width: 0; container-type: inline-size; }
h4, h5 { margin: 0 0 10px; }
p { color: var(--fg-dim); line-height: 1.5; font-size: 13px; }
.search-form { display: flex; align-items: center; gap: 10px; }
.search-form .field { flex: 1; margin: 0; }
.field { display: grid; gap: 6px; margin: 12px 0; font-size: 13px; font-weight: 600; min-width: 0; }
input { box-sizing: border-box; width: 100%; min-width: 0; padding: 10px 12px; border: 1px solid var(--line); border-radius: 10px; background: transparent; color: var(--fg); font: inherit; }
button { padding: 7px 12px; }
.recommended-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 8px; margin: 10px 0 6px; }
.recommended-label { color: var(--fg-dim); font-size: 12px; }
.chip { min-height: 28px; padding: 4px 10px; border-radius: 999px; font-size: 12px; color: var(--fg-dim); }
.chip:hover:not(:disabled) { color: var(--fg); }
.chip[aria-pressed="true"] { border-color: var(--accent); background: var(--accent-soft); color: var(--fg); }
.browse-link { margin-left: auto; min-height: 28px; padding: 4px 8px; font-size: 12px; color: var(--accent); }
summary { cursor: pointer; color: var(--fg-dim); font-size: 13px; }
.source-lookup { margin: 14px 0; }
.source-lookup form > button { margin: 0 8px 8px 0; }
.catalog-layout { display: grid; grid-template-columns: minmax(200px, 2fr) minmax(0, 3fr); grid-template-rows: minmax(0, 1fr); max-height: clamp(320px, 55vh, 720px); border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
.results-panel, .preview-panel { min-width: 0; min-height: 0; overflow: auto; padding: 16px; overflow-wrap: anywhere; }
.loading-status { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.loading-status p { display: flex; align-items: center; gap: 8px; margin: 0; }
.loading-status button { min-height: 34px; padding: 4px 10px; color: var(--accent); font-size: 12px; }
.loading-inline { display: flex; align-items: center; gap: 8px; }
.preview-loading { min-height: 100%; flex-direction: column; justify-content: center; gap: 6px; text-align: center; }
.preview-loading p { flex-direction: column; gap: 12px; }
.results-panel { border-right: 1px solid var(--line); }
.results { list-style: none; padding: 0; margin: 0; display: grid; gap: 8px; }
.results button { display: block; width: 100%; text-align: left; white-space: normal; padding: 12px; overflow-wrap: anywhere; }
.results button[aria-pressed="true"] { border-color: var(--accent); background: var(--accent-soft); }
.results span { display: block; color: var(--fg-dim); overflow-wrap: anywhere; margin-top: 6px; }
.detail { min-width: 0; }
.detail-header { padding-bottom: 12px; border-bottom: 1px solid var(--line); }
.detail-header .warning { margin: 0 0 10px; }
.detail-title, .detail-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.detail-actions button.installed:disabled { opacity: 1; cursor: default; background: var(--aui-ok-bg); border: 1px solid color-mix(in srgb, var(--success) 45%, transparent); color: var(--success); }
.installed-status { display: flex; align-items: flex-start; gap: 8px; margin: 12px 0 0; padding: 10px 12px; border-radius: 10px; background: var(--aui-ok-bg); border: 1px solid color-mix(in srgb, var(--success) 35%, transparent); color: var(--success); font-weight: 500; }
.installed-status svg { flex: none; margin-top: 2px; }
.detail-title h4 { margin: 0; }
.source-link, .description-toggle { min-height: 0; padding: 2px 0; color: var(--accent); font-size: 12px; white-space: normal; text-align: left; overflow-wrap: anywhere; }
.description { color: var(--fg); white-space: pre-wrap; }
.conflict { color: var(--warning); }
.metadata { margin: 12px 0; }
dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 12px; font-size: 13px; }
dt { font-weight: 600; }
dd { margin: 0; overflow-wrap: anywhere; }
pre { white-space: pre-wrap; overflow-wrap: anywhere; padding: 12px; border: 1px solid var(--line); border-radius: 10px; }
.license { margin: 12px 0; }
.files { display: flex; flex-wrap: wrap; gap: 8px; list-style: none; padding: 0; overflow-wrap: anywhere; }
.files li { min-width: 0; max-width: 100%; }
.files button { max-width: 100%; white-space: normal; overflow-wrap: anywhere; }
.preview-panel:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
.error { color: var(--danger, #c43d3d); overflow-wrap: anywhere; }
.warning { font-weight: 600; }
.sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0; }
@container (max-width: 600px) { .catalog-layout { grid-template-columns: minmax(0, 1fr); grid-template-rows: auto; max-height: none; } .results-panel, .preview-panel { max-height: clamp(240px, 45vh, 600px); } .results-panel { border-right: 0; border-bottom: 1px solid var(--line); } }
</style>
