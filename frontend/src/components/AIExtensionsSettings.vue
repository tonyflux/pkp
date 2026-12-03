<script setup lang="ts">
import { computed, nextTick, ref } from "vue";
import { t } from "../i18n";
import AISkillsSettings from "./AISkillsSettings.vue";
import AIMCPSettings from "./AIMCPSettings.vue";

const props = defineProps<{ modelValue: "skills" | "mcp" }>();
const emit = defineEmits<{ (e: "update:modelValue", value: "skills" | "mcp"): void; (e: "installing", value: boolean): void }>();
const skillsTab = ref<HTMLButtonElement>();
const mcpTab = ref<HTMLButtonElement>();
const skillsInstalling = ref(false);
const mcpBusy = ref(false);
const busy = computed(() => skillsInstalling.value || mcpBusy.value);
function setSkillsInstalling(value: boolean) { skillsInstalling.value = value; emit("installing", busy.value); }
function setMcpBusy(value: boolean) { mcpBusy.value = value; emit("installing", busy.value); }
async function onTabKey(event: KeyboardEvent) {
  if (busy.value || (event.key !== "ArrowLeft" && event.key !== "ArrowRight")) return;
  event.preventDefault();
  const next = props.modelValue === "skills" ? "mcp" : "skills";
  emit("update:modelValue", next);
  await nextTick();
  (next === "skills" ? skillsTab : mcpTab).value?.focus();
}
</script>

<template>
  <div class="extensions">
    <div class="tabs" role="tablist" :aria-label="t('AI 扩展')" @keydown="onTabKey">
      <button id="extensions-tab-skills" ref="skillsTab" type="button" role="tab" :aria-selected="modelValue === 'skills'" aria-controls="extensions-panel-skills" :tabindex="modelValue === 'skills' ? 0 : -1" :disabled="mcpBusy" @click="emit('update:modelValue', 'skills')">{{ t("技能") }}</button>
      <button id="extensions-tab-mcp" ref="mcpTab" type="button" role="tab" :aria-selected="modelValue === 'mcp'" aria-controls="extensions-panel-mcp" :tabindex="modelValue === 'mcp' ? 0 : -1" :disabled="skillsInstalling" @click="emit('update:modelValue', 'mcp')">{{ t("MCP 服务器") }}</button>
    </div>
    <div v-if="modelValue === 'skills'" id="extensions-panel-skills" role="tabpanel" aria-labelledby="extensions-tab-skills"><AISkillsSettings @installing="setSkillsInstalling" /></div>
    <div v-else id="extensions-panel-mcp" role="tabpanel" aria-labelledby="extensions-tab-mcp"><AIMCPSettings @busy="setMcpBusy" /></div>
  </div>
</template>

<style scoped>
.extensions { min-width: 0; }
.tabs { display: flex; gap: 4px; border-bottom: 1px solid var(--line); margin-bottom: 22px; }
.tabs button { border: 0; border-radius: 0; border-bottom: 2px solid transparent; background: transparent; color: var(--fg-dim); padding: 8px 16px; margin-bottom: -1px; }
.tabs button[aria-selected="true"] { color: var(--fg); border-bottom-color: var(--accent); font-weight: 600; }
.tabs button:hover:not(:disabled) { background: transparent; color: var(--fg); }
</style>
