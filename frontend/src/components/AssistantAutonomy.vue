<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId } from "vue";
import Icon from "./Icon.vue";
import { formatTokens } from "../aiprompt";
import type { AutonomyMode } from "../assistantux";
import { useAnchoredList, useOutsideClick } from "../dom";
import { N_, t } from "../i18n";
import { aiReady, aiSettings, assistant, openAISettings, setAssistantAutonomy } from "../store";

const props = withDefaults(defineProps<{ compact?: boolean }>(), { compact: false });

const id = useId();
const trigger = ref<HTMLButtonElement>();
const popover = ref<HTMLElement>();
const open = ref(false);
const confirmAuto = ref(false);
const { spot, place } = useAnchoredList(() => trigger.value, popover, popover, open, () => {
  open.value = false;
  confirmAuto.value = false;
});

async function toggle() {
  if (open.value) {
    open.value = false;
    confirmAuto.value = false;
    return;
  }
  confirmAuto.value = false;
  spot.placed = false;
  open.value = true;
  await nextTick();
  if (open.value) place();
}

const MODES: { id: AutonomyMode; label: string; desc: string; tone: "local" | "careful" | "smooth" | "auto" }[] = [
  { id: "local", label: N_("仅本地"), desc: N_("绝不发送给模型；只用本地索引、规则清洗与统计"), tone: "local" },
  { id: "careful", label: N_("谨慎审批"), desc: N_("默认：仅发送文件名与脱敏编号，所有变更需确认"), tone: "careful" },
  { id: "smooth", label: N_("低风险自动"), desc: N_("低风险可逆操作倒计时自动执行（悬停可暂停），其余仍需确认"), tone: "smooth" },
  { id: "auto", label: N_("全自动"), desc: N_("免逐步确认：自动运行技能脚本、MCP 与整理操作（仍禁止永久删除）"), tone: "auto" },
];

const current = computed(() => MODES.find((m) => m.id === assistant.autonomy) ?? MODES[1]);
const usage = computed(() => assistant.conversation?.usage ?? null);
const usageRatio = computed(() => {
  if (!usage.value || !usage.value.limit) return 0;
  return Math.min(100, Math.round((usage.value.used / usage.value.limit) * 100));
});

function pick(mode: AutonomyMode) {
  if (mode === "auto" && assistant.autonomy !== "auto") {
    confirmAuto.value = true;
    void nextTick(() => {
      if (open.value) place();
    });
    return;
  }
  confirmAuto.value = false;
  setAssistantAutonomy(mode);
  open.value = false;
}

function enableAuto() {
  confirmAuto.value = false;
  setAssistantAutonomy("auto");
  open.value = false;
}

function onKey(e: KeyboardEvent) {
  if (e.key !== "Escape" || !open.value) return;
  e.preventDefault();
  e.stopImmediatePropagation();
  if (confirmAuto.value) {
    confirmAuto.value = false;
    void nextTick(() => {
      if (open.value) place();
    });
    return;
  }
  open.value = false;
  trigger.value?.focus();
}

useOutsideClick(`[data-autonomy="${id}"]`, () => open.value, () => {
  open.value = false;
  confirmAuto.value = false;
});
onMounted(() => window.addEventListener("keydown", onKey, true));
onBeforeUnmount(() => window.removeEventListener("keydown", onKey, true));
</script>

<template>
  <div class="autonomy-wrap" :class="{ compact: props.compact }" :data-autonomy="id">
    <button
      ref="trigger"
      type="button"
      class="autonomy-pill"
      :class="`tone-${current.tone}`"
      :aria-expanded="open"
      aria-haspopup="dialog"
      :title="t('切换执行模式与数据边界')"
      @click="toggle"
    >
      <Icon :name="current.id === 'local' ? 'lock' : current.id === 'auto' ? 'gauge' : current.id === 'smooth' ? 'spark' : 'shield'" :size="13" />
      <span>{{ t(current.label) }}</span>
      <Icon name="chevronDown" :size="12" />
    </button>

    <Teleport to="body">
    <div
      v-if="open"
      ref="popover"
      class="autonomy-popover glass-sheet"
      role="dialog"
      :aria-label="t('执行模式与数据边界')"
      :data-autonomy="id"
      :style="{ top: `${spot.top}px`, left: `${spot.left}px`, maxHeight: `${spot.maxHeight}px`, visibility: spot.placed ? 'visible' : 'hidden' }"
    >
      <header class="pop-head">
        <strong>{{ t("执行模式") }}</strong>
        <span class="model-tag">{{ aiReady ? (aiSettings.value?.model || t("已连接")) : t("未连接模型") }}</span>
      </header>

      <div class="mode-list" role="radiogroup" :aria-label="t('选择执行模式')">
        <button
          v-for="m in MODES"
          :key="m.id"
          type="button"
          class="mode-row"
          :class="[`tone-${m.tone}`, { active: assistant.autonomy === m.id }]"
          role="radio"
          :aria-checked="assistant.autonomy === m.id"
          @click="pick(m.id)"
        >
          <span class="mode-copy">
            <strong>{{ t(m.label) }}</strong>
            <small>{{ t(m.desc) }}</small>
          </span>
          <span v-if="assistant.autonomy === m.id" class="mode-current" aria-hidden="true">{{ t("当前") }}</span>
        </button>
      </div>

      <div v-if="confirmAuto" class="auto-confirm" role="alertdialog">
        <p>{{ t("开启全自动后，脚本、外部工具与云盘变更将自动执行，不再逐步确认（仍禁止永久删除）。") }}</p>
        <div class="auto-confirm-actions">
          <button type="button" class="auto-cancel" @click="confirmAuto = false; void nextTick(() => open && place())">{{ t("取消") }}</button>
          <button type="button" class="auto-go" @click="enableAuto">{{ t("确认开启") }}</button>
        </div>
      </div>

      <div class="pop-boundary" :class="{ warn: assistant.autonomy === 'auto' }">
        <Icon :name="assistant.autonomy === 'auto' ? 'gauge' : 'shield'" :size="13" />
        <span>
          {{ assistant.autonomy === "local"
            ? t("当前数据不会离开本机，不消耗任何模型额度。")
            : assistant.autonomy === "auto"
              ? t("全自动模式：技能脚本、外部工具与整理操作将免逐步确认自动执行，仍禁止永久删除。")
              : t("仅发送文件名、路径与脱敏编号，正文内容与凭据永不外发。") }}
        </span>
      </div>

      <div v-if="usage && usage.limit > 0" class="pop-budget">
        <div class="budget-row">
          <span>{{ t("本对话额度") }}</span>
          <span class="tnum">{{ formatTokens(usage.used) }} / {{ formatTokens(usage.limit) }}</span>
        </div>
        <div class="budget-bar" aria-hidden="true"><i :style="{ width: `${usageRatio}%` }" /></div>
      </div>

      <footer class="pop-foot">
        <button type="button" class="quiet" @click="open = false; openAISettings()">{{ t("AI 设置") }}</button>
      </footer>
    </div>
    </Teleport>
  </div>
</template>

<style scoped>
.autonomy-wrap {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.autonomy-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 0;
  height: 26px;
  padding: 0 9px;
  border: 0;
  border-radius: 999px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  color: var(--fg);
  font-size: 11.5px;
  font-weight: 550;
  white-space: nowrap;
  transition: background 120ms ease, box-shadow 120ms ease;
}

.autonomy-wrap.compact .autonomy-pill {
  min-height: 0;
  height: 24px;
  padding: 0 8px;
  font-size: 11px;
}

.autonomy-pill:hover {
  background: var(--aui-subtle-hover);
  box-shadow: 0 0 0 0.5px var(--aui-ring-strong);
}

.autonomy-pill.tone-local {
  color: var(--aui-ok);
  background: var(--aui-ok-bg);
}

.autonomy-pill.tone-smooth {
  color: var(--aui-info);
  background: var(--aui-info-bg);
}

.autonomy-pill.tone-auto {
  color: var(--aui-warn);
  background: var(--aui-warn-bg);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--aui-warn) 35%, transparent);
}

.autonomy-popover {
  position: fixed;
  z-index: 80;
  width: 296px;
  max-width: min(296px, 90vw);
  overflow-y: auto;
  padding: 12px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
  backdrop-filter: blur(22px);
  -webkit-backdrop-filter: blur(22px);
}

.pop-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
  font-size: 12px;
}

.model-tag {
  max-width: 150px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 11px;
  color: var(--fg-dim);
}

.mode-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.mode-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  width: 100%;
  padding: 7px 8px;
  border: 1px solid transparent;
  border-radius: 10px;
  background: transparent;
  text-align: left;
  color: var(--fg);
  justify-content: flex-start;
  white-space: normal;
}

.mode-row:hover {
  background: var(--glass-control);
}

.mode-row.active {
  border-color: color-mix(in srgb, var(--accent) 42%, transparent);
  background: var(--accent-soft);
}
.mode-row.tone-auto.active {
  border-color: color-mix(in srgb, var(--aui-warn) 42%, transparent);
  background: var(--aui-warn-bg);
}
.mode-row.tone-auto.active .mode-current {
  color: var(--aui-warn);
}
.auto-confirm {
  margin-top: 8px;
  padding: 9px 10px;
  border-radius: 10px;
  background: var(--aui-warn-bg);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--aui-warn) 32%, transparent);
}
.auto-confirm p {
  margin: 0 0 8px;
  font-size: 11px;
  line-height: 1.45;
  color: var(--fg);
}
.auto-confirm-actions {
  display: flex;
  justify-content: flex-end;
  gap: 6px;
}
.auto-confirm-actions button {
  min-height: 0;
  height: 25px;
  padding: 0 10px;
  border-radius: 7px;
  font-size: 11px;
  font-weight: 560;
}
.auto-cancel {
  background: transparent;
  border: 1px solid var(--line);
  color: var(--fg-dim);
}
.auto-go {
  background: color-mix(in srgb, var(--aui-warn) 22%, transparent);
  border: 1px solid color-mix(in srgb, var(--aui-warn) 48%, transparent);
  color: var(--aui-warn);
}
.auto-go:hover {
  background: color-mix(in srgb, var(--aui-warn) 30%, transparent);
}
.pop-boundary.warn svg { color: var(--aui-warn); }


.mode-copy {
  flex: 1;
  min-width: 0;
}

.mode-copy strong,
.mode-copy small {
  display: block;
}

.mode-copy strong {
  font-size: 12px;
  font-weight: 600;
}

.mode-current {
  flex: none;
  color: var(--accent);
  font-size: 10px;
  line-height: 1.6;
}

.mode-copy small {
  margin-top: 2px;
  font-size: 10px;
  line-height: 1.45;
  color: var(--fg-dim);
}

.pop-boundary {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin-top: 10px;
  padding-top: 9px;
  border-top: 1px solid var(--line);
  font-size: 10px;
  line-height: 1.5;
  color: var(--fg-dim);
}

.pop-boundary svg {
  flex: none;
  margin-top: 1px;
  color: var(--success);
}

.pop-budget {
  margin-top: 9px;
}

.budget-row {
  display: flex;
  justify-content: space-between;
  font-size: 10px;
  color: var(--fg-dim);
  margin-bottom: 4px;
}

.budget-bar {
  height: 4px;
  border-radius: 2px;
  background: color-mix(in srgb, var(--fg) 10%, transparent);
  overflow: hidden;
}

.budget-bar i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--accent);
}

.pop-foot {
  display: flex;
  justify-content: flex-end;
  margin-top: 8px;
}

.pop-foot button {
  min-height: 26px;
  padding: 2px 8px;
  font-size: 11px;
  color: var(--accent);
}

@media (prefers-reduced-transparency: reduce) {
  .autonomy-popover {
    backdrop-filter: none;
    -webkit-backdrop-filter: none;
  }
}
</style>
