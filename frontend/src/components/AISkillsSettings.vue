<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from "vue";
import { Browser, System } from "@wailsio/runtime";
import { DriveService, type AISkillsConfig, type AISkillUpdateStatus, type AISkillUpgradePreview } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { pickLocalDirectory } from "../folderdialog";
import { extensionRequestId } from "../extensionrequest";
import { onMac, onWindows } from "../dom";
import { t } from "../i18n";
import { notify } from "../store";
import AISkillCatalog from "./AISkillCatalog.vue";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";
import ConfirmInline from "./ConfirmInline.vue";
import Toggle from "./Toggle.vue";

const emit = defineEmits<{ installing: [value: boolean] }>();

const config = ref<AISkillsConfig | null>(null);
const path = ref("");
const error = ref("");
const busy = ref(false);
const picking = ref(false);
const removing = ref(false);
const removal = ref<{ token: string; name: string; path: string; link: boolean; row: string } | null>(null);
const pathBusy = computed(() => busy.value || picking.value);
const viewing = ref("");
const content = ref("");
const resource = ref("");
const viewedFile = ref("");
const viewLoading = ref(false);
const viewError = ref("");
const discovering = ref(false);
const installing = ref(false);
const skillsList = ref<HTMLElement | null>(null);
const installedHeading = ref<HTMLElement | null>(null);
const expandedDescriptions = ref<Set<string>>(new Set());
const checkingUpdates = ref(false);
const checkSummary = ref("");
const updateStatuses = ref<Record<string, AISkillUpdateStatus>>({});
const preparingSkill = ref("");
const upgradePreview = ref<AISkillUpgradePreview | null>(null);
const upgrading = ref(false);
const upgradeError = ref("");
const upgradeErrorSkill = ref("");
const upgradeSelectedFile = ref("");
const upgradeFileContent = ref("");
const upgradeFileLoading = ref(false);
const upgradeFileError = ref("");
const hasCheckableSkills = computed(() => !!config.value?.skills?.some((skill) => !!skill.source));
function syncInstalling() { emit("installing", installing.value || upgrading.value); }
function setCatalogInstalling(value: boolean) { installing.value = value; syncInstalling(); }
function setUpgrading(value: boolean) { upgrading.value = value; syncInstalling(); }
function shortRev(rev: string) {
  if (!rev) return t("未知");
  const body = rev.startsWith("sha256:") ? rev.slice(7) : rev;
  return body.length > 12 ? (rev.startsWith("sha256:") ? `sha256:${body.slice(0, 12)}` : body.slice(0, 12)) : rev;
}
function descriptionPreview(text: string) {
  let end = 0;
  let count = 0;
  let lines = 1;
  for (const char of text) {
    if (count === 120 || (char === "\n" && lines === 3)) break;
    end += char.length;
    count++;
    if (char === "\n") lines++;
  }
  return end < text.length ? text.slice(0, end) + "…" : text;
}
function toggleDescription(name: string) {
  const expanded = new Set(expandedDescriptions.value);
  if (expanded.has(name)) expanded.delete(name); else expanded.add(name);
  expandedDescriptions.value = expanded;
}
let viewRequest = 0;
let configRequest = 0;
let pathDirty = false;
let refreshPending = false;
let unmounted = false;
let checkId = "";
let upgradePreviewId = "";
let upgradeFileRequest = 0;

function cancelRequest(id: string) {
  if (id) void DriveService.AICancel(id)?.catch?.(() => undefined);
}
function cancelUpgradeRequests() {
  cancelRequest(checkId);
  cancelRequest(upgradePreviewId);
  checkId = "";
  upgradePreviewId = "";
  checkingUpdates.value = false;
  preparingSkill.value = "";
}
function resetUpgradeUI() {
  upgradeFileRequest++;
  upgradePreview.value = null;
  upgradeError.value = "";
  upgradeErrorSkill.value = "";
  upgradeSelectedFile.value = "";
  upgradeFileContent.value = "";
  upgradeFileLoading.value = false;
  upgradeFileError.value = "";
}
function clearUpgradeAll() {
  cancelUpgradeRequests();
  resetUpgradeUI();
  updateStatuses.value = {};
  checkSummary.value = "";
}

onBeforeUnmount(() => { unmounted = true; configRequest++; viewRequest++; cancelUpgradeRequests(); upgradeFileRequest++; });

async function refresh(preserveError = false) {
  if (busy.value) { refreshPending = true; return false; }
  const request = ++configRequest;
  try {
    const result = await DriveService.AIInspectSkills();
    if (request !== configRequest) return false;
    config.value = result;
    if (!pathDirty) path.value = result.path;
    if (!preserveError) error.value = "";
    return true;
  } catch (cause) { if (request === configRequest && !preserveError) error.value = String(cause); return false; }
}
function finishWrite(failed: boolean) {
  busy.value = false;
  if ((refreshPending || failed) && !unmounted) { refreshPending = false; void refresh(failed); }
}
async function choosePath() {
  if (pathBusy.value) return;
  picking.value = true;
  try {
    const selected = await pickLocalDirectory({ Title: t("技能根目录"), Directory: path.value || undefined, ShowHiddenFiles: true });
    if (!selected) return;
    path.value = selected;
    pathDirty = true;
    error.value = "";
  } catch (cause) { error.value = String(cause); }
  finally { picking.value = false; }
}
async function savePath() {
  if (pathBusy.value) return;
  busy.value = true;
  configRequest++;
  const savedPath = path.value;
  let failed = false;
  try {
    config.value = await DriveService.SetAISkillsPath(savedPath);
    if (path.value === savedPath) { path.value = config.value.path; pathDirty = false; }
    viewing.value = "";
    viewRequest++;
    clearUpgradeAll();
    error.value = "";
  } catch (cause) { failed = true; error.value = String(cause); }
  finally { finishWrite(failed); }
}
async function useDefaultPath() {
  if (pathBusy.value) return;
  busy.value = true;
  configRequest++;
  const oldPath = path.value;
  let failed = false;
  try {
    config.value = await DriveService.SetAISkillsDefaultPath();
    if (path.value === oldPath) { path.value = config.value.path; pathDirty = false; }
    viewing.value = "";
    viewRequest++;
    clearUpgradeAll();
    error.value = "";
  } catch (cause) { failed = true; error.value = String(cause); }
  finally { finishWrite(failed); }
}
async function toggle(name: string, enabled: boolean) {
  if (busy.value) return;
  busy.value = true;
  configRequest++;
  let failed = false;
  try { config.value = await DriveService.SetAISkillEnabled(name, enabled); error.value = ""; }
  catch (cause) { failed = true; error.value = String(cause); }
  finally { finishWrite(failed); }
}
async function prepareRemoval(name: string) {
  if (pathBusy.value || removing.value || upgrading.value || !config.value?.path || !System.IsDesktop()) return;
  cancelUpgradeRequests();
  resetUpgradeUI();
  removing.value = true;
  busy.value = true;
  configRequest++;
  error.value = "";
  let failed = false;
  try {
    const preview = await DriveService.AIPrepareSkillRemoval(name, config.value.path);
    if (!unmounted) removal.value = { ...preview, row: name };
  } catch (cause) {
    failed = true;
    if (!unmounted) error.value = t("无法移除技能：{error}", { error: String(cause) });
  } finally {
    if (!removal.value) { removing.value = false; finishWrite(failed); }
  }
}
function cancelRemoval() {
  removal.value = null;
  removing.value = false;
  finishWrite(false);
}
async function trashSkill() {
  if (unmounted || !removal.value) return;
  const { token, row: removedRow } = removal.value;
  removal.value = null;
  let failed = false;
  try {
    const result = await DriveService.AITrashSkill(token);
    if (!unmounted) {
      config.value = result;
      viewing.value = "";
      resource.value = "";
      viewedFile.value = "";
      content.value = "";
      viewError.value = "";
      viewLoading.value = false;
      viewRequest++;
      if (expandedDescriptions.value.has(removedRow)) {
        const nextExpanded = new Set(expandedDescriptions.value);
        nextExpanded.delete(removedRow);
        expandedDescriptions.value = nextExpanded;
      }
      error.value = "";
    }
  } catch (cause) {
    failed = true;
    if (!unmounted) error.value = t("移除操作未完成：{error}", { error: String(cause) });
  } finally {
    removing.value = false;
    finishWrite(failed);
  }
}
async function openSource(address: string) {
  try {
    const url = new URL(address);
    if (url.protocol !== "https:" || url.username || url.password) throw new Error("invalid source URL");
    await Browser.OpenURL(url.href);
  } catch (cause) { upgradeError.value = t("无法打开链接：{error}", { error: String(cause) }); }
}
async function checkAllUpdates() {
  if (checkingUpdates.value || pathBusy.value || removing.value || upgrading.value || !!preparingSkill.value || !config.value?.path || !System.IsDesktop()) return;
  resetUpgradeUI();
  error.value = "";
  checkSummary.value = "";
  const id = extensionRequestId();
  checkId = id;
  checkingUpdates.value = true;
  try {
    const list = await DriveService.AICheckSkillUpdates(id, config.value.path);
    if (unmounted || checkId !== id) return;
    const next: Record<string, AISkillUpdateStatus> = {};
    let updates = 0;
    let errors = 0;
    for (const item of list ?? []) {
      next[item.name] = item;
      if (item.status === "update_available") updates++;
      else if (item.status === "error") errors++;
    }
    updateStatuses.value = next;
    if (updates > 0) checkSummary.value = t("发现 {n} 个技能有更新。", { n: updates });
    else if (errors > 0) checkSummary.value = t("更新检查完成，{n} 个技能检查失败。", { n: errors });
    else checkSummary.value = t("所有来源技能均为最新版本。");
  } catch (cause) {
    if (!unmounted && checkId === id) error.value = t("检查更新失败：{error}", { error: String(cause) });
  } finally {
    if (checkId === id) { checkId = ""; checkingUpdates.value = false; }
  }
}
async function prepareUpgrade(name: string) {
  if (pathBusy.value || removing.value || upgrading.value || checkingUpdates.value || !config.value?.path || !System.IsDesktop()) return;
  if (upgradePreview.value?.name === name && !preparingSkill.value) {
    resetUpgradeUI();
    return;
  }
  cancelUpgradeRequests();
  resetUpgradeUI();
  error.value = "";
  const id = extensionRequestId();
  upgradePreviewId = id;
  preparingSkill.value = name;
  try {
    const detail = await DriveService.AIPrepareSkillUpgrade(id, name, config.value.path);
    if (unmounted || upgradePreviewId !== id) return;
    upgradePreview.value = detail;
    if (detail.upToDate) {
      updateStatuses.value = {
        ...updateStatuses.value,
        [name]: { name, source: detail.source, currentRevision: detail.revision, latestRevision: detail.revision, status: "up_to_date" },
      };
      if (config.value?.skills && detail.revision) {
        config.value = {
          ...config.value,
          skills: config.value.skills.map((skill) => skill.name === name ? { ...skill, revision: detail.revision } : skill),
        };
      }
    }
  } catch (cause) {
    if (!unmounted && upgradePreviewId === id) {
      upgradeErrorSkill.value = name;
      upgradeError.value = t("获取更新信息失败：{error}", { error: String(cause) });
    }
  } finally {
    if (upgradePreviewId === id) { upgradePreviewId = ""; preparingSkill.value = ""; }
  }
}
async function viewUpgradeFile(file: string) {
  if (!upgradePreview.value?.token) return;
  const request = ++upgradeFileRequest;
  upgradeSelectedFile.value = file;
  upgradeFileContent.value = "";
  upgradeFileError.value = "";
  upgradeFileLoading.value = true;
  try {
    const text = await DriveService.AISkillUpgradeReadFile(upgradePreview.value.token, file);
    if (!unmounted && request === upgradeFileRequest) upgradeFileContent.value = text;
  } catch (cause) {
    if (!unmounted && request === upgradeFileRequest) upgradeFileError.value = String(cause);
  } finally {
    if (!unmounted && request === upgradeFileRequest) upgradeFileLoading.value = false;
  }
}
async function applyUpgrade() {
  if (unmounted || upgrading.value || !upgradePreview.value?.token) return;
  const { token, name } = upgradePreview.value;
  setUpgrading(true);
  busy.value = true;
  configRequest++;
  upgradeError.value = "";
  upgradeErrorSkill.value = name;
  let failed = false;
  try {
    const result = await DriveService.AIApplySkillUpgrade(token);
    if (!unmounted) {
      config.value = result;
      const nextStatuses = { ...updateStatuses.value };
      delete nextStatuses[name];
      updateStatuses.value = nextStatuses;
      checkSummary.value = "";
      if (viewing.value === name) {
        viewing.value = ""; resource.value = ""; viewedFile.value = ""; content.value = ""; viewError.value = ""; viewLoading.value = false;
        viewRequest++;
      }
      resetUpgradeUI();
      error.value = "";
      notify(t("技能已升级。"), "success");
    }
  } catch (cause) {
    failed = true;
    if (!unmounted) upgradeError.value = t("技能升级未完成：{error}", { error: String(cause) });
  } finally {
    setUpgrading(false);
    finishWrite(failed);
  }
}
function openDiscovery() {
  cancelUpgradeRequests();
  resetUpgradeUI();
  discovering.value = true;
}
function toggleView(name: string) {
  if (viewing.value !== name) { void view(name); return; }
  viewRequest++;
  viewing.value = ""; resource.value = ""; viewedFile.value = ""; content.value = ""; viewError.value = ""; viewLoading.value = false;
}
async function view(name: string, file = "") {
  const request = ++viewRequest;
  viewing.value = name;
  resource.value = file;
  viewedFile.value = file;
  content.value = "";
  viewError.value = "";
  viewLoading.value = true;
  try {
    const text = await DriveService.AIReadSkill(name, file);
    if (request === viewRequest) content.value = text;
  } catch (cause) { if (request === viewRequest) viewError.value = String(cause); }
  finally { if (request === viewRequest) viewLoading.value = false; }
}
async function inspectLocal(name: string) {
  if (installing.value) return;
  discovering.value = false;
  viewing.value = "";
  viewRequest++;
  const refreshed = await refresh();
  if (unmounted) return;
  if (!refreshed || !config.value?.skills?.some(skill => skill.name === name)) {
    error.value = t("无法找到或刷新本地技能 {name}，请在列表中检查。", { name });
    await nextTick();
    installedHeading.value?.focus();
    return;
  }
  await nextTick();
  const row = Array.from(skillsList.value?.children ?? []).find(el => (el as HTMLElement).dataset.skillName === name) as HTMLElement | undefined;
  row?.scrollIntoView?.({ block: "nearest" });
  row?.focus();
  void view(name);
}
onMounted(() => { void refresh(); });
</script>

<template>
  <section class="skills-settings">
    <template v-if="!discovering">
      <div class="heading">
        <div><h3 ref="installedHeading" tabindex="-1">{{ t("已安装技能") }}</h3><p>{{ t("管理哪些技能可供 AI 助手使用") }}</p></div>
        <div class="heading-actions">
          <template v-if="System.IsDesktop() && hasCheckableSkills">
            <button v-if="checkingUpdates" type="button" class="quiet" @click="cancelUpgradeRequests">{{ t("取消") }}</button>
            <button type="button" :disabled="checkingUpdates || pathBusy || removing || upgrading || !!preparingSkill" @click="checkAllUpdates">
              <Orbit v-if="checkingUpdates" :size="14" aria-hidden="true" />
              <span>{{ checkingUpdates ? t("正在检查更新…") : t("检查更新") }}</span>
            </button>
          </template>
          <button type="button" class="primary" :disabled="!config?.path || removing || upgrading || checkingUpdates || !!preparingSkill" @click="openDiscovery">{{ t("发现技能") }}</button>
        </div>
      </div>
      <p v-if="checkSummary" class="check-summary" role="status">{{ checkSummary }}</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <p v-if="!config && !error" class="loading-row" role="status"><Orbit :size="15" aria-hidden="true" /> {{ t("正在加载技能…") }}</p>
      <p v-else-if="config && !config.skills?.length">{{ t("尚未安装技能。") }}</p>
      <ul v-if="config?.skills?.length" ref="skillsList" class="skills-list">
        <li v-for="skill in config.skills" :key="skill.name" :data-skill-name="skill.name" tabindex="-1">
          <div class="skill-row">
            <div class="skill-header">
              <strong>{{ skill.name }}</strong>
              <div class="skill-status"><span>{{ skill.enabled ? t("已启用") : t("未启用") }}</span><Toggle :model-value="skill.enabled" :disabled="busy" :label="t('启用技能 {name}', { name: skill.name })" @update:model-value="toggle(skill.name, $event)" /></div>
            </div>
            <div class="skill-info">
              <div v-if="skill.description" class="description">
                <p>{{ expandedDescriptions.has(skill.name) ? skill.description : descriptionPreview(skill.description) }}</p>
                <button v-if="descriptionPreview(skill.description) !== skill.description" type="button" class="quiet description-toggle" :aria-expanded="expandedDescriptions.has(skill.name)" :aria-label="expandedDescriptions.has(skill.name) ? t('收起技能 {name} 的描述', { name: skill.name }) : t('展开技能 {name} 的描述', { name: skill.name })" @click="toggleDescription(skill.name)">{{ expandedDescriptions.has(skill.name) ? t("收起描述") : t("展开完整描述") }}</button>
              </div>
              <p v-else class="error">{{ t("技能元数据无效或无法读取。") }}</p>
              <p v-if="skill.change === 'no_record' && !skill.source && !skill.revision">{{ t("手动添加（无安装记录）") }}</p>
              <p v-else>{{ t("安装来源") }}：{{ skill.source || t("未知来源") }} · {{ t("版本") }}：{{ skill.revision || t("未知") }}</p>
              <p v-if="skill.change !== 'no_record'" :class="{ warning: skill.change !== 'unchanged' }">{{ skill.change === 'unchanged' ? t("文件内容与安装时一致") : skill.change === 'changed' ? t("本地内容已变更，请重新检查。") : t("无法校验内容是否变更，请自行检查。") }}</p>
              <p v-if="updateStatuses[skill.name]" class="update-status" :class="{ available: updateStatuses[skill.name].status === 'update_available', error: updateStatuses[skill.name].status === 'error' }">
                <template v-if="updateStatuses[skill.name].status === 'update_available'">{{ t("发现新版本") }} · {{ shortRev(updateStatuses[skill.name].latestRevision) }}</template>
                <template v-else-if="updateStatuses[skill.name].status === 'up_to_date'">{{ t("已是最新版本") }}</template>
                <template v-else>{{ t("检查更新失败：{error}", { error: updateStatuses[skill.name].error || t("未知") }) }}</template>
              </p>
            </div>
            <div class="skill-actions">
              <button type="button" :aria-expanded="viewing === skill.name" @click="toggleView(skill.name)">{{ viewing === skill.name ? t("收起技能内容") : t("查看技能内容") }}</button>
              <template v-if="System.IsDesktop() && skill.source">
                <button
                  type="button"
                  :class="{ primary: updateStatuses[skill.name]?.status === 'update_available' }"
                  :disabled="pathBusy || removing || upgrading || checkingUpdates || (!!preparingSkill && preparingSkill !== skill.name)"
                  :aria-expanded="upgradePreview?.name === skill.name"
                  @click="prepareUpgrade(skill.name)"
                >
                  <Orbit v-if="preparingSkill === skill.name" :size="14" aria-hidden="true" />
                  <span>{{ preparingSkill === skill.name ? t("正在检查更新…") : updateStatuses[skill.name]?.status === 'update_available' ? t("查看更新") : t("检查更新") }}</span>
                </button>
                <button v-if="preparingSkill === skill.name" type="button" class="quiet" @click="cancelUpgradeRequests">{{ t("取消") }}</button>
              </template>
              <button v-if="System.IsDesktop()" type="button" class="quiet warn-hover" :disabled="pathBusy || removing || upgrading || checkingUpdates || !!preparingSkill" :aria-label="t('移除技能 {name}', { name: skill.name })" @click="prepareRemoval(skill.name)">{{ t("移除") }}</button>
            </div>
          </div>
          <div v-if="upgradeError && upgradeErrorSkill === skill.name && upgradePreview?.name !== skill.name" class="upgrade-panel">
            <p class="error" role="alert">{{ upgradeError }}</p>
          </div>
          <div v-if="upgradePreview?.name === skill.name" class="upgrade-panel" role="region" :aria-label="skill.name">
            <template v-if="upgradePreview.upToDate">
              <div class="upgrade-header">
                <p>{{ upgradePreview.filesUnchanged ? t("远端仓库有新提交，但该技能文件内容未变化，无需升级。") : t("当前已是最新版本。") }}</p>
                <button type="button" class="quiet" @click="resetUpgradeUI">{{ t("收起") }}</button>
              </div>
            </template>
            <template v-else>
              <div class="upgrade-header">
                <span class="upgrade-revisions">
                  <strong>{{ t("版本") }}：</strong>
                  <span :title="upgradePreview.currentRevision">{{ shortRev(upgradePreview.currentRevision) }}</span>
                  →
                  <span :title="upgradePreview.revision">{{ shortRev(upgradePreview.revision) }}</span>
                </span>
                <button v-if="upgradePreview.sourceURL" type="button" class="quiet source-link" :aria-label="t('打开来源链接')" @click="openSource(upgradePreview.sourceURL)">{{ upgradePreview.source }} ↗</button>
              </div>
              <p v-if="upgradeError" class="error" role="alert">{{ upgradeError }}</p>
              <p v-if="upgradePreview.localChange === 'changed'" class="warning">{{ t("本地内容曾有修改，升级会将当前文件夹移入系统回收站并替换为新版本。") }}</p>
              <p v-if="upgradePreview.localChange === 'changed' && (onMac || onWindows)" class="restore-hint">{{ t("恢复时请在系统回收站中找到 pkp-trash- 开头的文件夹，将其中的技能移回原目录。") }}</p>
              <p class="warning">{{ t("第三方技能的指令、引用文件和脚本可能发送给模型或经批准后运行（全自动模式下自动运行）。升级前请先审查。") }}</p>
              <div v-if="upgradePreview.addedFiles?.length || upgradePreview.changedFiles?.length || upgradePreview.removedFiles?.length" class="diff-groups">
                <p v-if="upgradePreview.addedFiles?.length"><strong>{{ t("新增文件") }}：</strong>{{ upgradePreview.addedFiles.join(", ") }}</p>
                <p v-if="upgradePreview.changedFiles?.length"><strong>{{ t("修改文件") }}：</strong>{{ upgradePreview.changedFiles.join(", ") }}</p>
                <p v-if="upgradePreview.removedFiles?.length"><strong>{{ t("移除文件") }}：</strong>{{ upgradePreview.removedFiles.join(", ") }}</p>
              </div>
              <details v-if="upgradePreview.license" class="license"><summary>{{ t("许可证") }}</summary><pre>{{ upgradePreview.license }}</pre></details>
              <p class="diff-heading"><strong>SKILL.md</strong></p>
              <pre>{{ upgradePreview.instructions }}</pre>
              <p v-if="upgradePreview.instructions.length > 12000" class="warning">{{ t("技能内容超过 12000 个字符，发送给模型时将被截断。") }}</p>
              <p class="diff-heading"><strong>{{ t("包含的文件") }}</strong></p>
              <ul class="upgrade-files"><li v-for="file in upgradePreview.files" :key="file"><button type="button" :aria-pressed="upgradeSelectedFile === file" @click="viewUpgradeFile(file)">{{ file }}</button></li></ul>
              <div v-if="upgradeSelectedFile" class="upgrade-file-preview">
                <p class="diff-heading"><strong>{{ upgradeSelectedFile }}</strong></p>
                <p v-if="upgradeFileLoading" class="loading-row" role="status"><Orbit :size="14" aria-hidden="true" /> {{ t("正在读取…") }}</p>
                <p v-else-if="upgradeFileError" class="error" role="alert">{{ t("无法读取文件：{error}", { error: upgradeFileError }) }}</p>
                <template v-else>
                  <p v-if="upgradeFileContent.length > 12000" class="warning">{{ t("技能内容超过 12000 个字符，发送给模型时将被截断。") }}</p>
                  <pre>{{ upgradeFileContent }}</pre>
                </template>
              </div>
              <div class="upgrade-actions">
                <button type="button" class="primary" :disabled="upgrading" @click="applyUpgrade">
                  <Orbit v-if="upgrading" :size="14" aria-hidden="true" />
                  <span>{{ upgrading ? t("正在升级…") : t("确认升级") }}</span>
                </button>
                <button type="button" class="quiet" :disabled="upgrading" @click="resetUpgradeUI">{{ t("取消") }}</button>
              </div>
            </template>
          </div>
          <div v-if="removal?.row === skill.name" class="removal-confirm">
            <ConfirmInline :message="removal.link ? t('移除技能 {name} 的链接 {path}？仅链接会移入系统回收站，目标不受影响；共享该目录的工具将无法通过此链接访问。', { name: removal.name, path: removal.path }) : t('将技能 {name} 的文件夹（{path}）移入系统回收站？其中修改会一并移入，共享该目录的其他工具也会受影响。', { name: removal.name, path: removal.path })" :confirm-label="t('移入系统回收站')" danger @confirm="trashSkill" @cancel="cancelRemoval" />
            <p v-if="onMac || onWindows" class="restore-hint">{{ t("恢复时请在系统回收站中找到 pkp-trash- 开头的文件夹，将其中的技能移回原目录。") }}</p>
          </div>
          <div v-if="viewing === skill.name" class="inspection">
            <div class="file-heading">
              <span class="file-name"><Icon name="document" :size="17" /><strong>{{ viewedFile || "SKILL.md" }}</strong></span>
              <button v-if="viewedFile" type="button" class="quiet back-to-skill" @click="view(skill.name)">{{ t("返回 SKILL.md") }}</button>
            </div>
            <details class="reference-lookup">
              <summary>{{ t("查看引用文件") }}</summary>
              <form @submit.prevent="view(skill.name, resource)">
                <label>{{ t("引用文件路径") }} <input v-model="resource" type="text" :placeholder="t('留空查看 SKILL.md')" /></label>
                <button type="submit">{{ t("查看文件") }}</button>
              </form>
            </details>
            <div class="file-content" :aria-busy="viewLoading">
              <p v-if="viewLoading" class="file-message loading-row" role="status"><Orbit :size="14" aria-hidden="true" /> {{ t("正在读取…") }}</p>
              <p v-else-if="viewError" class="file-message error" role="alert">{{ t("无法读取文件：{error}", { error: viewError }) }}</p>
              <template v-else><p v-if="content.length > 12000" class="file-message warning">{{ t("技能内容超过 12000 个字符，发送给模型时将被截断。") }}</p><pre tabindex="0" :aria-label="viewedFile || 'SKILL.md'">{{ content }}</pre></template>
            </div>
          </div>
        </li>
      </ul>
      <details class="path-settings">
        <summary>{{ t("技能根目录") }} · {{ config?.path || t("未设置") }}</summary>
        <form @submit.prevent="savePath">
          <label for="skills-root">{{ t("技能根目录") }}</label>
          <div class="path-row">
            <input id="skills-root" v-model="path" type="text" aria-describedby="skills-root-hint" :disabled="pathBusy" @input="pathDirty = true" />
            <button v-if="System.IsDesktop()" type="button" :disabled="pathBusy" @click="choosePath">{{ t("选择文件夹…") }}</button>
          </div>
          <div class="path-actions">
            <button type="submit" :disabled="pathBusy">{{ t("保存目录") }}</button>
            <button v-if="System.IsDesktop()" type="button" :disabled="pathBusy" @click="useDefaultPath">{{ t("使用默认目录") }}</button>
          </div>
          <p id="skills-root-hint">{{ t("手动输入时请使用绝对路径。留空后保存可恢复默认目录。") }}</p>
        </form>
      </details>
      <p class="security">{{ t("启用后，技能指令与引用文件可能发送给模型，脚本将在批准后运行（全自动模式下自动运行）。使用前请先审查。") }} {{ t("安装记录与内容一致不代表当前技能可信。") }}</p>
    </template>
    <template v-else>
      <div class="discovery-heading"><button type="button" :disabled="installing" @click="discovering = false">← {{ t("返回已安装技能") }}</button><h3>{{ t("发现技能") }}</h3></div>
      <AISkillCatalog @installed="refresh()" @installing="setCatalogInstalling" @inspect-local="inspectLocal" />
    </template>
  </section>
</template>

<style scoped>
.skills-settings { min-width: 0; container-type: inline-size; }
.heading, .discovery-heading { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 12px; margin-bottom: 20px; }
.heading > div { display: flex; align-items: baseline; flex-wrap: wrap; gap: 12px; }
.heading-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.check-summary { margin: -8px 0 14px; }
.update-status.available { color: var(--accent); font-weight: 600; }
.upgrade-panel { margin-top: 14px; padding: 14px; border: 1px solid var(--line); border-radius: 10px; background: var(--glass-inset); display: grid; gap: 10px; }
.upgrade-header { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; }
.upgrade-revisions { font-size: 13px; color: var(--fg); overflow-wrap: anywhere; }
.source-link { min-height: 0; padding: 2px 0; color: var(--accent); font-size: 12px; }
.diff-groups p, .diff-heading { margin: 0; font-size: 13px; overflow-wrap: anywhere; }
.upgrade-files { display: flex; flex-wrap: wrap; gap: 8px; list-style: none; padding: 0; margin: 0; }
.upgrade-files button { max-width: 100%; white-space: normal; overflow-wrap: anywhere; }
.upgrade-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.discovery-heading { justify-content: flex-start; border-bottom: 1px solid var(--line); padding-bottom: 16px; }
h3 { margin: 0; font-size: 16px; }
p { color: var(--fg-dim); line-height: 1.5; font-size: 13px; }
.heading p, .skill-info p { margin: 4px 0 0; }
form { display: grid; gap: 8px; margin: 12px 0; }
input[type="text"] { box-sizing: border-box; width: 100%; min-width: 0; padding: 10px; border: 1px solid var(--line); border-radius: 10px; background: transparent; color: var(--fg); font: inherit; }
button:not([role="switch"]) { padding: 7px 12px; justify-self: start; }
.skills-list { list-style: none; padding: 0; margin: 0; border: 1px solid var(--line); border-radius: 12px; overflow: hidden; }
.skills-list > li { padding: 16px; background: color-mix(in srgb, var(--glass-control) 45%, transparent); }
.skills-list > li + li { border-top: 1px solid var(--line); }
.skill-row { display: grid; gap: 10px; }
.skill-header { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.skill-header strong { min-width: 0; overflow-wrap: anywhere; }
.skill-status { display: flex; align-items: center; gap: 8px; color: var(--fg-dim); font-size: 13px; white-space: nowrap; }
.skill-info { min-width: 0; overflow-wrap: anywhere; }
.skill-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.description .description-toggle { min-height: 30px; padding: 2px 0; color: var(--accent); font-size: 12px; }
.description p { white-space: pre-wrap; }
.restore-hint { overflow-wrap: anywhere; }
.inspection { margin-top: 16px; border: 1px solid var(--line); border-radius: 10px; overflow: hidden; background: var(--glass-inset); }
.file-heading { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; padding: 10px 14px; }
.file-name { display: flex; align-items: center; gap: 8px; min-width: 0; font-size: 13px; overflow-wrap: anywhere; }
.file-name strong { min-width: 0; overflow-wrap: anywhere; }
.file-name svg { color: var(--fg-dim); }
.back-to-skill { min-height: 30px; font-size: 12px; }
.reference-lookup { padding: 0 14px; border-top: 1px solid var(--line); }
.reference-lookup summary { padding: 10px 0; color: var(--fg-dim); font-size: 13px; }
.reference-lookup form { grid-template-columns: minmax(0, 1fr) auto; align-items: end; margin: 0 0 12px; }
.reference-lookup label { display: grid; gap: 6px; min-width: 0; color: var(--fg-dim); font-size: 13px; }
.reference-lookup button { min-height: 40px; }
.file-content { border-top: 1px solid var(--line); }
.file-message { margin: 0; padding: 12px 14px; }
.loading-row { display: flex; align-items: center; gap: 8px; }
pre { margin: 0; max-height: 360px; overflow: auto; padding: 16px; color: var(--fg); font: 12px/1.65 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; white-space: pre-wrap; overflow-wrap: anywhere; }
.error { color: var(--danger, #c43d3d); overflow-wrap: anywhere; }
.warning { color: var(--warning); font-weight: 600; }
summary { cursor: pointer; overflow-wrap: anywhere; }
.path-settings { margin: 24px 0; padding: 14px; border: 1px solid var(--line); border-radius: 10px; }
.path-row { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.path-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.path-row input { flex: 1 1 14rem; }
@container (max-width: 600px) { .reference-lookup form { grid-template-columns: minmax(0, 1fr); } }
.security { padding: 14px; border: 1px solid var(--line); border-radius: 10px; }
</style>
