<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { DriveService, type AISkillsConfig, type MCPServerConfig } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { t } from "../i18n";
import { assistant, openSettings } from "../store";
import AssistantSheet from "./AssistantSheet.vue";
import Orbit from "./Orbit.vue";

const props = defineProps<{ disabled: boolean }>();
const open = ref(false);
const loading = ref(false);
const error = ref("");
const skills = ref<AISkillsConfig | null>(null);
const servers = ref<MCPServerConfig[]>([]);
const pickedSkills = ref<string[]>([]);
const pickedServers = ref<string[]>([]);
const enabledTotal = ref<number | null>(null);
const availableSkillNames = ref<string[] | null>(null);
const availableServerNames = ref<string[] | null>(null);
const unavailable = computed(() => skills.value?.problems ?? []);
const isCustom = computed(() => assistant.extensionSelection !== null);
const selectedCount = computed(() => {
  const sel = assistant.extensionSelection;
  if (!sel) return enabledTotal.value;
  const skillCount = availableSkillNames.value
    ? sel.skills.filter((name) => availableSkillNames.value!.includes(name)).length
    : sel.skills.length;
  const serverCount = availableServerNames.value
    ? sel.servers.filter((name) => availableServerNames.value!.includes(name)).length
    : sel.servers.length;
  return skillCount + serverCount;
});
const isActive = computed(() => (selectedCount.value ?? 0) > 0);
const badge = computed(() => {
  if (selectedCount.value === null) return "";
  if (isCustom.value && enabledTotal.value !== null && enabledTotal.value > 0 && selectedCount.value < enabledTotal.value) {
    return `· ${selectedCount.value}/${enabledTotal.value}`;
  }
  if (selectedCount.value > 0 || isCustom.value) {
    return `· ${selectedCount.value}`;
  }
  return "";
});
const buttonTitle = computed(() => {
  if (isCustom.value) return t("当前对话已自定义扩展，点击调整或恢复默认");
  if (isActive.value) return t("已默认启用全部 {n} 项扩展，点击可按当前对话调整", { n: selectedCount.value ?? 0 });
  return t("配置当前对话使用的技能与 MCP 扩展");
});
let request = 0;
let summaryRequest = 0;

function availableFrom(config: AISkillsConfig | null, list: MCPServerConfig[] | null) {
  const enabledServers = (list ?? []).filter((server) => server.enabled);
  const availableSkills = Array.from(
    new Set([...(config?.skills ?? []).filter((skill) => skill.enabled).map((skill) => skill.name), ...(config?.problems ?? [])]),
  );
  const availableServers = enabledServers.map((server) => server.name);
  return {
    enabledServers,
    availableSkills,
    availableServers,
    total: availableSkills.length + availableServers.length,
  };
}

async function refreshSummary() {
  const current = ++summaryRequest;
  try {
    const [config, list] = await Promise.all([DriveService.AISkillsSettings(), DriveService.AIMCPServers()]);
    if (current !== summaryRequest) return;
    const { availableSkills, availableServers, total } = availableFrom(config, list);
    availableSkillNames.value = availableSkills;
    availableServerNames.value = availableServers;
    enabledTotal.value = total;
  } catch {
    // Keep silent on background summary refresh; show() surfaces errors on demand.
  }
}

function onFocus() {
  if (!open.value) void refreshSummary();
}

function close() {
  request++;
  open.value = false;
}

onMounted(() => {
  void refreshSummary();
  window.addEventListener("focus", onFocus);
});

onBeforeUnmount(() => {
  summaryRequest++;
  window.removeEventListener("focus", onFocus);
  close();
});

async function show() {
  const current = ++request;
  open.value = true;
  loading.value = true;
  error.value = "";
  try {
    const [config, list] = await Promise.all([DriveService.AISkillsSettings(), DriveService.AIMCPServers()]);
    if (current !== request) return;
    const { enabledServers, availableSkills, availableServers, total } = availableFrom(config, list);
    skills.value = config;
    servers.value = enabledServers;
    availableSkillNames.value = availableSkills;
    availableServerNames.value = availableServers;
    enabledTotal.value = total;
    pickedSkills.value = assistant.extensionSelection ? assistant.extensionSelection.skills.filter((name) => availableSkills.includes(name)) : availableSkills;
    pickedServers.value = assistant.extensionSelection ? assistant.extensionSelection.servers.filter((name) => availableServers.includes(name)) : availableServers;
  } catch (cause) {
    if (current === request) error.value = String(cause);
  } finally {
    if (current === request) loading.value = false;
  }
}

function accept() {
  const { availableSkills, availableServers } = availableFrom(skills.value, servers.value);
  const allSkillsSelected = availableSkills.every((name) => pickedSkills.value.includes(name));
  const allServersSelected = availableServers.every((name) => pickedServers.value.includes(name));
  if (allSkillsSelected && allServersSelected) {
    assistant.extensionSelection = null;
  } else {
    assistant.extensionSelection = { skills: pickedSkills.value.slice(), servers: pickedServers.value.slice() };
  }
  close();
}

function resetToAll() {
  assistant.extensionSelection = null;
  close();
}
</script>

<template>
  <button
    class="extension-button"
    :class="{ active: isActive, custom: isCustom }"
    type="button"
    :disabled="props.disabled"
    :title="buttonTitle"
    @click="show"
  >
    ✦ {{ t("扩展") }}<span v-if="badge"> {{ badge }}</span>
  </button>
  <AssistantSheet v-if="open" labelledby="turn-extensions" @close="close">
    <span class="sheet-eyebrow">{{ t("AI 扩展") }}</span>
    <h2 id="turn-extensions">{{ t("当前对话扩展") }}</h2>
    <p class="sheet-lede">{{ t("默认自动启用所有已开启的技能与 MCP；取消勾选仅在当前对话生效，不会停用全局扩展。") }}</p>
    <p v-if="loading" class="loading-row" role="status"><Orbit :size="15" aria-hidden="true" /> {{ t("正在读取") }}</p>
    <template v-else-if="error">
      <p class="error" role="alert">{{ error }}</p>
      <p class="sheet-small">{{ t("无法读取扩展配置；发送时可以重试或明确跳过。") }}</p>
    </template>
    <template v-else>
      <h3>{{ t("技能") }}</h3>
      <p v-if="!skills?.skills?.some(skill => skill.enabled) && !unavailable.length" class="sheet-small">{{ t("没有启用的技能。") }}</p>
      <label v-for="skill in skills?.skills?.filter(skill => skill.enabled && !unavailable.includes(skill.name))" :key="skill.name" class="choice">
        <input v-model="pickedSkills" type="checkbox" :value="skill.name" />
        <span><strong>{{ skill.name }}</strong><small>{{ skill.description }}</small></span>
      </label>
      <label v-for="name in unavailable" :key="name" class="choice">
        <input v-model="pickedSkills" type="checkbox" :value="name" />
        <span><strong>{{ name }}</strong><small>{{ t("技能说明无效或无法读取。") }}</small></span>
      </label>
      <h3>{{ t("MCP 服务器") }}</h3>
      <p v-if="!servers.length" class="sheet-small">{{ t("没有启用的 MCP 服务器。") }}</p>
      <p v-else class="sheet-small">{{ t("发现工具时，助手可能先连接所选服务器或启动本地命令。之后每次调用工具仍需批准。") }}</p>
      <label v-for="server in servers" :key="server.name" class="choice">
        <input v-model="pickedServers" type="checkbox" :value="server.name" />
        <span><strong>{{ server.name }}</strong><small>{{ server.transport === "stdio" ? t("本地 STDIO") : t("远程 HTTP") }}</small></span>
      </label>
      <p class="sheet-small">{{ t("技能资料和第三方工具结果可能发送给模型。") }}</p>
    </template>
    <div class="sheet-actions">
      <button class="sheet-btn" type="button" @click="close(); openSettings('ai-extensions')">{{ t("管理扩展") }}</button>
      <button v-if="error" class="sheet-btn" type="button" @click="show">{{ t("重试") }}</button>
      <button v-if="isCustom && !loading && !error" class="sheet-btn" type="button" @click="resetToAll">{{ t("恢复全部启用") }}</button>
      <button class="sheet-btn primary" type="button" :disabled="loading || !!error" @click="accept">{{ t("完成") }}</button>
    </div>
  </AssistantSheet>
</template>

<style scoped>
.extension-button { flex: none; min-height: 0; height: 26px; padding: 0 9px; border: 0; border-radius: var(--aui-r-sm); background: transparent; color: var(--fg-dim); font-size: 11.5px; white-space: nowrap; transition: background 120ms ease, color 120ms ease; }
.extension-button:hover:not(:disabled) { background: var(--aui-subtle-hover); color: var(--fg); }
.extension-button.active { color: var(--aui-info); background: var(--aui-info-bg); }
.extension-button.active:hover:not(:disabled) { background: color-mix(in srgb, var(--aui-info) 20%, transparent); color: var(--aui-info); }
h3 { margin: 18px 0 8px; font-size: 12px; color: var(--fg-dim); }
.choice { display: flex; align-items: flex-start; gap: 10px; padding: 9px 0; border-top: 1px solid var(--line); font-size: 13px; }
.choice input { flex: none; margin-top: 3px; }
.choice input:focus-visible { outline: 2px solid color-mix(in srgb, var(--accent) 70%, transparent); outline-offset: 2px; }
.choice span { min-width: 0; overflow-wrap: anywhere; }
.choice small { display: block; margin-top: 3px; color: var(--fg-dim); }
.error { overflow-wrap: anywhere; color: var(--danger); }
.loading-row { display: flex; align-items: center; gap: 8px; color: var(--fg-dim); font-size: 13px; }
.sheet-actions { flex-wrap: wrap; }
</style>
