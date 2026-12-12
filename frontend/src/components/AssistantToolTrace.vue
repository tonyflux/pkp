<script setup lang="ts">
// AffectUI Unframed Thinking State + Trace Waterfall + Dual-Phase Wait +
// In-Place Failed Step Recovery (embedded local index progress / single-step retry).
import { computed, onBeforeUnmount, ref, watch } from "vue";
import Icon from "./Icon.vue";
import type { Trace } from "../agent";
import { t } from "../i18n";
import { drive, indexReady, indexText } from "../store";

const props = defineProps<{
  traces: readonly Trace[];
  live?: boolean;
  hasStreamingText?: boolean;
  canRetry?: boolean;
  indexBlocked?: boolean;
  modelLabel?: string;
}>();

const emit = defineEmits<{
  (e: "retry"): void;
}>();

const hasFailed = computed(() => props.traces.some((s) => s.state === "failed"));
const expanded = ref(!props.live && hasFailed.value && (!!props.canRetry || !!props.indexBlocked));
const elapsedSec = ref(0);
let timer: number | null = null;

function stopTimer() {
  if (timer !== null) {
    window.clearInterval(timer);
    timer = null;
  }
}

const runningTrace = computed(() => props.traces.find((s) => s.state === "running") ?? null);
const firstFailedIdx = computed(() => props.traces.findIndex((s) => s.state === "failed"));
const waitingForModel = computed(() => !!props.live && props.traces.length > 0 && !runningTrace.value && !props.hasStreamingText);
const timerActive = computed(() => !!props.live && (!props.hasStreamingText || !!runningTrace.value));

watch(
  timerActive,
  (running) => {
    stopTimer();
    if (running) {
      const start = Date.now();
      elapsedSec.value = 0;
      timer = window.setInterval(() => {
        elapsedSec.value = Math.round((Date.now() - start) / 100) / 10;
      }, 200);
    }
  },
  { immediate: true },
);

watch(
  () => !props.live && hasFailed.value && (!!props.canRetry || !!props.indexBlocked),
  (shouldOpen) => {
    if (shouldOpen) expanded.value = true;
  },
);

onBeforeUnmount(stopTimer);

const EXTERNAL_TOOLS = new Set(["run_skill_script", "read_skill"]);
const REMOTE_DRIVE_TOOLS = new Set(["list_trash", "list_shares", "transfer_status", "storage_quota"]);
const isExternalTool = (tool: string) => tool.startsWith("mcp_") || EXTERNAL_TOOLS.has(tool);
const hasMCP = computed(() => props.traces.some((s) => isExternalTool(s.tool)));
const hasRemoteDrive = computed(() => props.traces.some((s) => REMOTE_DRIVE_TOOLS.has(s.tool)));
const failedCount = computed(() => props.traces.filter((s) => s.state === "failed").length);

const totalMs = computed(() => {
  const sum = props.traces.reduce((acc, s) => acc + (s.durationMs ?? 0), 0);
  return sum > 0 ? sum : null;
});

const waterfallRows = computed(() => {
  const weights = props.traces.map((s) => Math.max(80, s.durationMs ?? 120));
  const sum = Math.max(1, weights.reduce((a, b) => a + b, 0));
  let cursor = 0;
  return props.traces.map((step, idx) => {
    const w = weights[idx];
    const leftPct = Math.round((cursor / sum) * 100);
    const widthPct = Math.max(12, Math.round((w / sum) * 100));
    cursor += w;
    const tone =
      step.state === "failed"
        ? "danger"
        : step.state === "running"
          ? "info"
          : isExternalTool(step.tool)
            ? "violet"
            : "ok";
    return { step, leftPct: Math.min(88, leftPct), widthPct: Math.min(100 - Math.min(88, leftPct), widthPct), tone };
  });
});

const indexPercent = computed(() => {
  if (indexReady.value) return 100;
  return Math.min(99, Math.max(0, Math.round(drive.indexProgress?.percent ?? 0)));
});

const summaryLabel = computed(() => {
  if (props.live) {
    if (runningTrace.value) {
      return t("{label}（{sec}s）", { label: runningTrace.value.label, sec: elapsedSec.value.toFixed(1) });
    }
    if (waitingForModel.value) {
      return t("本地查询已完成 · 正等待模型分析（{sec}s）", { sec: elapsedSec.value.toFixed(1) });
    }
    if (props.hasStreamingText) {
      return t("正在生成回答");
    }
    return t("正在整理上下文（{sec}s）", { sec: elapsedSec.value.toFixed(1) });
  }
  const n = props.traces.length;
  const timePart = totalMs.value ? ` · ${(totalMs.value / 1000).toFixed(2)}s` : "";
  const boundaryPart = hasMCP.value ? t("第三方工具已调用") : t("未发送文件内容");
  if (failedCount.value) {
    return t("已执行 {n} 步（{failed} 项异常）{time} · {boundary}", {
      n,
      failed: failedCount.value,
      time: timePart,
      boundary: boundaryPart,
    });
  }
  if (hasRemoteDrive.value) {
    return t("已完成 {n} 步查询{time} · {boundary}", {
      n,
      time: timePart,
      boundary: boundaryPart,
    });
  }
  return t("已完成 {n} 步本地查询{time} · {boundary}", {
    n,
    time: timePart,
    boundary: boundaryPart,
  });
});
</script>

<template>
  <div v-if="traces.length || live" class="tool-trace" :class="{ live, expanded: expanded || live }">
    <button
      v-if="!live"
      type="button"
      class="trace-trigger"
      :class="{ warn: failedCount > 0 }"
      :aria-expanded="expanded"
      @click="expanded = !expanded"
    >
      <span class="dot" :class="failedCount ? 'danger' : 'ok'" />
      <span>{{ summaryLabel }}</span>
      <Icon :name="expanded ? 'chevronUp' : 'chevronDown'" :size="12" />
    </button>

    <div v-else class="trace-live" role="status">
      <span class="dot info pulse" />
      <span class="aui-shimmer-text">{{ summaryLabel }}</span>
    </div>

    <!-- Dual-Phase Wait Rail (Local tools done -> waiting on remote model) -->
    <div v-if="waitingForModel" class="dual-phase" role="status">
      <div class="phase-card done">
        <div class="phase-top">
          <span><i class="dot ok" /> {{ t("本机查询已完成") }}</span>
          <span class="mono">{{ t("{n} 步", { n: traces.length }) }}</span>
        </div>
        <small>{{ hasMCP ? t("已按需调用扩展") : t("未发送原始文件内容") }}</small>
      </div>
      <div class="phase-card waiting">
        <div class="phase-top">
          <span><i class="dot info" /> {{ t("等待模型响应") }}</span>
          <span class="mono">{{ modelLabel || t("脱敏编号") }}</span>
        </div>
        <div class="aui-prog-track"><div class="aui-prog-fill shimmer" style="width: 68%;" /></div>
      </div>
    </div>

    <!-- Expanded Timeline: Agent Time Split + Waterfall Tool Rows -->
    <div v-if="(expanded || live) && traces.length" class="timeline">
      <div v-if="!live && waterfallRows.length > 1 && totalMs" class="split-bar" aria-hidden="true">
        <div
          v-for="(item, idx) in waterfallRows"
          :key="idx"
          class="split-seg"
          :class="item.tone"
          :style="{ width: `${item.widthPct}%` }"
        />
      </div>

      <ul class="trace-steps" :aria-label="t('已执行的步骤')">
        <li v-for="(item, i) in waterfallRows" :key="i" :class="item.step.state">
          <div class="step-row">
            <span class="dot" :class="item.step.state === 'failed' ? 'danger' : item.step.state === 'running' ? 'info' : 'ok'" />
            <span class="step-tool mono">{{ item.step.tool }}</span>
            <span class="step-copy">
              <strong class="step-label">{{ item.step.label }}</strong>
              <span v-if="item.step.detail" class="step-detail"> · {{ item.step.detail }}</span>
            </span>
            <span class="wf-lane" aria-hidden="true">
              <i class="wf-span" :class="item.tone" :style="{ left: `${item.leftPct}%`, width: `${item.widthPct}%` }" />
            </span>
            <span class="step-end">
              <span v-if="item.step.durationMs" class="step-time mono">{{ (item.step.durationMs / 1000).toFixed(2) }}s</span>
              <button
                v-if="item.step.state === 'failed' && canRetry && !indexBlocked"
                type="button"
                class="step-retry"
                @click="emit('retry')"
              >
                {{ t("重试此步") }}
              </button>
            </span>
          </div>

          <!-- In-place Local Index Recovery embedded directly inside failed index step -->
          <div v-if="item.step.state === 'failed' && indexBlocked && i === firstFailedIdx" class="step-recovery" role="status">
            <div class="rec-top">
              <span>{{ indexReady ? t("索引已就绪") : t("正在建立索引") }} · {{ drive.indexProgress ? indexText(drive.indexProgress) : `${indexPercent}%` }}</span>
              <button v-if="canRetry" type="button" class="step-retry pri" :disabled="!indexReady" @click="emit('retry')">
                {{ t("重试原问题") }}
              </button>
            </div>
            <div class="aui-prog-track"><div class="aui-prog-fill" :class="indexReady ? 'ok' : 'warn shimmer'" :style="{ width: `${indexPercent}%` }" /></div>
          </div>
        </li>
      </ul>
    </div>
  </div>
</template>

<style scoped>
.tool-trace { margin: 2px 0 12px; }

.trace-trigger,
.trace-live {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  max-width: 100%;
  min-height: 0;
  height: 26px;
  padding: 0 10px;
  border: 0;
  border-radius: 999px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  font-size: 11.5px;
  color: var(--fg-dim);
}
.trace-trigger { cursor: pointer; }
.trace-trigger:hover { background: var(--aui-subtle-hover); color: var(--fg); }
.trace-trigger.warn { color: var(--aui-danger); box-shadow: 0 0 0 0.5px color-mix(in srgb, var(--aui-danger) 45%, transparent); }

/* Dual-Phase Wait */
.dual-phase {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.3fr);
  margin-top: 8px;
  border-radius: var(--aui-r-md);
  background: var(--aui-surface);
  border: 1px solid var(--line);
  overflow: hidden;
}

.phase-card {
  padding: 8px 10px;
  background: transparent;
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.phase-card + .phase-card { border-left: 1px solid var(--line); }
.phase-card.done { background: color-mix(in srgb, var(--aui-ok-bg) 55%, transparent); }
.phase-card.waiting { background: color-mix(in srgb, var(--aui-info-bg) 55%, transparent); }

.phase-top { display: flex; align-items: center; justify-content: space-between; gap: 6px; font-size: 11px; font-weight: 560; }
.phase-top > span:first-child { display: inline-flex; align-items: center; gap: 5px; }
.phase-card small { font-size: 10.5px; color: var(--fg-dim); }

/* Timeline + Waterfall */
.timeline {
  margin: 8px 0 0 5px;
  padding: 2px 0 2px 12px;
  border-left: 1px solid var(--line);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.split-bar {
  display: flex;
  gap: 1.5px;
  height: 4px;
  border-radius: 999px;
  overflow: hidden;
  background: var(--aui-subtle-hover);
}
.split-seg { height: 100%; }
.split-seg.ok { background: var(--aui-ok); }
.split-seg.info { background: var(--aui-info); }
.split-seg.violet { background: var(--aui-violet); }
.split-seg.danger { background: var(--aui-danger); }

.trace-steps {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.trace-steps li {
  border-radius: var(--aui-r-md);
  background: transparent;
  box-shadow: none;
  overflow: hidden;
  transition: background 120ms ease;
}
.trace-steps li:hover {
  background: var(--aui-subtle);
}
.trace-steps li.failed {
  background: var(--aui-danger-bg);
  border: 1px solid color-mix(in srgb, var(--aui-danger) 42%, transparent);
}

.step-row {
  display: grid;
  grid-template-columns: auto auto minmax(0, 1fr) 64px auto;
  align-items: center;
  gap: 7px;
  min-height: 27px;
  padding: 3px 8px;
  font-size: 11px;
}

.step-end {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
}

.dot { width: 6px; height: 6px; border-radius: 50%; flex: none; }
.dot.ok { background: var(--aui-ok); }
.dot.info { background: var(--aui-info); }
.dot.danger { background: var(--aui-danger); }
.dot.pulse { animation: trace-pulse 1.6s ease-in-out infinite; }
@keyframes trace-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.35; } }

.mono { font-family: var(--font-mono, monospace); font-variant-numeric: tabular-nums; }
.step-tool { color: var(--fg); font-weight: 560; max-width: 140px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.step-copy { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--fg-dim); }
.step-label { color: var(--fg); font-weight: 500; }

.wf-lane { position: relative; height: 5px; border-radius: 999px; background: var(--aui-tray); overflow: hidden; }
.wf-span { position: absolute; top: 0; bottom: 0; border-radius: 999px; background: var(--aui-info); }
.wf-span.ok { background: var(--aui-ok); }
.wf-span.violet { background: var(--aui-violet); }
.wf-span.danger { background: var(--aui-danger); }

.step-time { font-size: 10px; color: var(--fg-dim); text-align: right; }

.step-retry {
  min-height: 0;
  height: 24px;
  padding: 0 9px;
  border: 0;
  border-radius: var(--aui-r-sm);
  background: var(--aui-surface);
  box-shadow: 0 0 0 1px var(--aui-ring);
  color: var(--fg);
  font-size: 11px;
  font-weight: 550;
}
.step-retry.pri { background: var(--aui-primary); color: var(--aui-on-primary); box-shadow: none; }
.step-retry:disabled { opacity: 0.48; }

.step-recovery {
  padding: 6px 8px 8px;
  border-top: 0.5px solid var(--line);
  background: var(--aui-tray);
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 11px;
  color: var(--fg-dim);
}
.rec-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; }

@media (max-width: 560px) {
  .dual-phase { grid-template-columns: 1fr; }
  .step-row { grid-template-columns: auto minmax(0, 1fr) auto; }
  .step-tool, .wf-lane { display: none; }
}
</style>
