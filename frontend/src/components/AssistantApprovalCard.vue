<script setup lang="ts">
// AffectUI Approval Card + Inline Diff + Top Countdown Drain + Batch Progress + Morph Receipt.
import { computed, onBeforeUnmount, ref, watch } from "vue";
import AgentPixelMark from "./AgentPixelMark.vue";
import type { Card, CardState } from "../agent";
import { cardRiskTier, describeActionRisk, formatExternalApprovalArgs, type RiskTier } from "../assistantux";
import { bytes, stamp } from "../format";
import { N_, num, t } from "../i18n";
import { modKey } from "../dom";
import { nameError } from "../organizer";
import {
  accountName,
  answerExternalTool,
  approvePlanCardInline,
  assistant,
  currentId,
  discardCard,
  draftPlanOf,
  openPlanCard,
  openPlanDrawer,
  renameDraftCardItem,
  runCard,
  saveCardAsOrgRule,
  stopAssistantOperation,
  stopPlanRun,
  toggleDraftCardItem,
  undoRecordById,
} from "../store";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";

const props = defineProps<{
  card?: Card;
  turnId: string;
  number?: number;
  live?: boolean;
  mcpApproval?: { kind?: "mcp" | "skill"; server: string; tool: string; arguments: string; args?: string[] } | null;
  compact?: boolean;
}>();

const detailOpen = ref(false);
const pointerHovered = ref(false);
const focusWithin = ref(false);
const hovering = computed(() => pointerHovered.value || focusWithin.value);
const countdown = ref(0);
const activeDiffIdx = ref(0);
let countdownTimer: number | null = null;

function clearCountdown() {
  if (countdownTimer !== null) {
    window.clearInterval(countdownTimer);
    countdownTimer = null;
  }
}

const isMCP = computed(() => !!props.mcpApproval);
const isSkillExec = computed(() => props.mcpApproval?.kind === "skill");
const tier = computed<RiskTier>(() => (isMCP.value ? "high" : props.card ? cardRiskTier(props.card) : "medium"));
const locked = computed(
  () =>
    !!props.live ||
    !!assistant.live ||
    assistant.running ||
    !!assistant.busy ||
    !!assistant.consent ||
    !!assistant.connect ||
    !!assistant.extensionFailure ||
    !!assistant.externalApproval ||
    assistant.planDrawer ||
    assistant.confirming,
);

const planCard = computed(() => (props.card?.kind === "plan" ? props.card : null));
const opCard = computed(() => (props.card?.kind === "operation" ? props.card : null));
const offlineCard = computed(() => (props.card?.kind === "offline" ? props.card : null));
const rowsCard = computed(() => (props.card && (props.card.kind === "download" || props.card.kind === "share") ? props.card : null));

const liveDraft = computed(() => (planCard.value ? draftPlanOf(planCard.value.planId) : null));
const inlineChanges = computed(() => {
  if (!liveDraft.value) return [];
  return liveDraft.value.changes.filter((c) => c.op === "move" || c.op === "trash" || c.op === "trashIfEmpty").slice(0, 10);
});
const canInlineDiff = computed(
  () => !!liveDraft.value && liveDraft.value.changes.length > 0 && liveDraft.value.changes.length <= 10 && inlineChanges.value.length > 0,
);

watch(inlineChanges, (list) => {
  if (activeDiffIdx.value >= list.length) activeDiffIdx.value = 0;
});

function stepDiff(delta: number) {
  if (!inlineChanges.value.length) return;
  activeDiffIdx.value = (activeDiffIdx.value + delta + inlineChanges.value.length) % inlineChanges.value.length;
}

const resolved = computed(() => {
  if (isMCP.value || !props.card) return false;
  return props.card.state === "done" || props.card.state === "failed" || props.card.state === "cancelled" || props.card.state === "undone";
});

const STATE_LABEL: Record<CardState, () => string> = {
  draft: () => t("待确认"),
  running: () => t("正在执行"),
  done: () => t("已执行"),
  failed: () => t("未成功"),
  cancelled: () => t("已放弃"),
  undone: () => t("已撤销"),
};

const stateText = computed(() => (props.card ? (STATE_LABEL[props.card.state]?.() ?? "") : ""));
const riskBadge = computed(() => {
  if (isSkillExec.value) return t("高风险 · 技能脚本");
  if (isMCP.value) return t("高风险 · 外部 MCP");
  return describeActionRisk(tier.value);
});

const titleText = computed(() => {
  if (props.mcpApproval) {
    return isSkillExec.value
      ? t("运行技能脚本：{tool}", { tool: props.mcpApproval.tool })
      : t("调用外部工具：{tool}", { tool: props.mcpApproval.tool });
  }
  if (!props.card) return "";
  if (planCard.value) {
    const n = planCard.value.counts;
    if (!n.changes) return n.kept ? t("无待改动项，{n} 项保持原样", { n: n.kept }) : t("没有需要改动的项");
    return `${planCard.value.title} · ${t("{n} 项", { n: n.changes })}`;
  }
  return props.card.title;
});

const SOURCE_NOTE: Record<string, string> = {
  tmdb: N_("TMDB 精确匹配 · 未发送给模型"),
  rules: N_("本地规则生成 · 未使用模型"),
  model: N_("AI 拟定方案 · 需手动确认"),
  "": N_("AI 拟定方案 · 需手动确认"),
};

const formattedMCPArgs = computed(() => formatExternalApprovalArgs(props.mcpApproval, t("（无参数）")));

const consequence = computed(() => {
  if (isSkillExec.value) return t("将在本机运行该技能目录下的脚本或程序，并将退出码与输出返回给模型；仅批准本次运行。");
  if (isMCP.value) return t("工具返回结果会交给模型继续推理；仅批准本次调用。");
  if (planCard.value?.counts.trash) {
    return t("包含 {n} 项移到回收站的操作（不会永久删除，但请核对后手动批准）。", { n: planCard.value.counts.trash });
  }
  if (!opCard.value) return "";
  switch (opCard.value.action) {
    case "copy":
      return t("复制文件夹会包含其中的所有子项，原文件保持不变；提交后由云端继续处理。");
    case "restore":
      return t("将这些项目从回收站恢复，不会永久删除文件。");
    case "cancel_download":
      return t("取消下载会删除已下载的本地分片，云端文件保持不变。");
    case "restart_download":
      return t("将重新开始下载；已有下载进度可能被丢弃。");
    case "cancel_upload":
      return t("取消上传会丢弃未完成的上传进度。");
    case "remove_cloud_task":
      return t("仅移除云添加任务，保留已保存的云端文件。");
    case "remove_download":
      return t("删除下载记录将停止未完成的任务并删除临时分片；已下载的文件和云端文件均会保留。");
    case "remove_upload":
      return t("删除上传记录将停止未完成的任务并清除续传进度；本地原文件和已上传的云端文件均会保留。");
    case "cancel_share":
      return t("取消分享后，对应的外部分享链接将失效。");
    case "upload_files":
    case "upload_folder":
      return t("确认后将打开文件选择器，仅上传所选文件或文件夹。");
    case "upload_torrent":
      return t("确认后将打开种子添加窗口，需手动选择文件并提交。");
    case "extract_archive":
      return t("确认后将打开解压窗口，需在窗口内输入密码并选择要解压的文件，不会自动解压。");
    case "pause_download":
      return t("暂停所选下载，可稍后继续。");
    case "resume_download":
      return t("继续所选下载。");
    case "retry_upload":
      return t("重新提交所选上传任务。");
    case "retry_cloud_task":
      return t("重新提交所选云添加任务。");
    case "star":
      return t("为所选项目添加星标。");
    case "unstar":
      return t("移除所选项目的星标，文件保持不变。");
    case "create_folder":
      return t("在指定云端位置创建此文件夹。");
    case "open_file":
      return t("使用现有预览或播放器打开所选文件。");
    default:
      return "";
  }
});

const batchRunProgress = computed(() => {
  if (opCard.value && opCard.value.state === "running") {
    const { done, total } = opCard.value.progress;
    const pct = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : 25;
    return { done, total, pct };
  }
  if (planCard.value && planCard.value.state === "running") {
    const p = assistant.progress;
    if (p && p.total > 0) {
      return { done: p.done, total: p.total, pct: Math.min(100, Math.round((p.done / p.total) * 100)) };
    }
    return { done: 0, total: planCard.value.counts.changes, pct: 32 };
  }
  return null;
});

const isLatestActiveTurn = computed(() => {
  const conv = assistant.conversation;
  if (!conv) return false;
  if (currentId.value && assistant.account && assistant.account !== currentId.value) return false;
  return conv.turns[conv.turns.length - 1]?.id === props.turnId;
});
const autoCountdownAllowed = computed(
  () =>
    !isMCP.value &&
    !!props.card &&
    assistant.freshCardIds.includes(props.card.id) &&
    isLatestActiveTurn.value &&
    props.card.state === "draft" &&
    tier.value === "low" &&
    assistant.autonomy === "smooth" &&
    !locked.value,
);

function autoCountdownPaused(): boolean {
  if (hovering.value || !autoCountdownAllowed.value) return true;
  if (assistant.prompt.trim().length > 0) return true;
  if (document.querySelector(".scrim, [aria-modal='true']")) return true;
  const tag = document.activeElement?.tagName ?? "";
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function approve() {
  clearCountdown();
  if (isMCP.value) {
    answerExternalTool(true);
    return;
  }
  if (!props.card || locked.value || props.card.state !== "draft") return;
  if (planCard.value) void approvePlanCardInline(props.turnId, props.card.id);
  else void runCard(props.turnId, props.card.id);
}

function reject() {
  clearCountdown();
  if (isMCP.value) {
    answerExternalTool(false);
    return;
  }
  if (!props.card || locked.value || props.card.state !== "draft") return;
  void discardCard(props.turnId, props.card.id);
}

watch(
  autoCountdownAllowed,
  (allowed) => {
    clearCountdown();
    if (!allowed) {
      countdown.value = 0;
      return;
    }
    countdown.value = 5;
    countdownTimer = window.setInterval(() => {
      if (autoCountdownPaused()) return;
      countdown.value -= 1;
      if (countdown.value <= 0) {
        approve();
      }
    }, 1000);
  },
  { immediate: true },
);

onBeforeUnmount(clearCountdown);

function onFocusOut(e: FocusEvent) {
  const host = e.currentTarget instanceof HTMLElement ? e.currentTarget : null;
  const next = e.relatedTarget instanceof Node ? e.relatedTarget : null;
  if (!host || !next || !host.contains(next)) {
    focusWithin.value = false;
  }
}

function cancelRenameInput(currentName: string, event: KeyboardEvent) {
  const input = event.target instanceof HTMLInputElement ? event.target : null;
  if (input) {
    input.value = currentName;
    input.blur();
  }
}

function onRenameInput(planId: string, itemId: string, currentName: string, event: Event) {
  const input = event.target instanceof HTMLInputElement ? event.target : null;
  if (!input) return;
  const wanted = input.value.trim();
  if (nameError(wanted) || !renameDraftCardItem(planId, itemId, wanted)) {
    input.value = currentName;
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.isComposing) return;
  const target = e.target instanceof HTMLElement ? e.target : null;
  const inRenameInput = target?.classList.contains("rename-input") ?? false;
  if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
    e.preventDefault();
    if (inRenameInput && target instanceof HTMLInputElement) target.blur();
    approve();
  } else if (e.key === "Escape") {
    if (inRenameInput) return;
    if ((isMCP.value || props.card?.state === "draft") && !(locked.value && !isMCP.value)) {
      e.preventDefault();
      e.stopPropagation();
      reject();
    }
  }
}

function receiptSummary(): string {
  if (!props.card) return "";
  if (props.card.note) return props.card.note;
  if (planCard.value) return t("涉及 {n} 项", { n: planCard.value.counts.changes });
  if (opCard.value) return t("已处理 {done} / {total} 项", { done: opCard.value.progress.done, total: opCard.value.progress.total });
  return stateText.value;
}
</script>

<template>
  <!-- Resolved State Morph: single compact receipt row with inline Rewind -->
  <section
    v-if="resolved && card"
    class="approval-morph"
    :class="[`is-${card.state}`, { compact }]"
    :aria-label="titleText"
  >
    <div class="morph-row">
      <span class="morph-icon" :class="card.state" aria-hidden="true">
        <Icon :name="card.state === 'done' ? 'check' : card.state === 'undone' ? 'restore' : card.state === 'failed' ? 'alert' : 'close'" :size="13" />
      </span>
      <div class="morph-copy">
        <strong>{{ titleText }}</strong>
        <span class="morph-meta">{{ stateText }} · {{ receiptSummary() }}</span>
      </div>
      <div class="morph-actions">
        <button
          v-if="planCard && card.state === 'done'"
          type="button"
          class="sec-btn"
          :disabled="locked"
          @click="saveCardAsOrgRule(planCard)"
        >
          {{ t("保存规则") }}
        </button>
        <button
          v-if="planCard?.recordId && card.state === 'done'"
          type="button"
          class="sec-btn rewind"
          :disabled="locked"
          @click="undoRecordById(planCard.recordId)"
        >
          <Icon name="restore" :size="12" />
          {{ t("撤销") }}
        </button>
        <button
          v-if="planCard?.recordId"
          type="button"
          class="sec-btn"
          :disabled="locked"
          @click="openPlanCard(card.id)"
        >
          {{ t("完整回执") }}
        </button>
        <button
          v-else-if="opCard?.results.length || offlineCard?.urls.length || rowsCard?.rows.length"
          type="button"
          class="sec-btn"
          @click="detailOpen = !detailOpen"
        >
          {{ detailOpen ? t("收起") : t("详情") }}
        </button>
      </div>
    </div>

    <div v-if="detailOpen" class="morph-detail">
      <ul v-if="opCard?.results.length" class="mini-list">
        <li v-for="(r, idx) in opCard.results.slice(0, 8)" :key="idx" :class="{ err: !!r.error }">
          <span>{{ r.name || t("未命名项目") }}</span>
          <small>{{ r.error || t("已提交") }}</small>
        </li>
        <li v-if="opCard.results.length > 8" class="dim">{{ t("另有 {n} 项", { n: opCard.results.length - 8 }) }}</li>
      </ul>
      <ul v-else-if="rowsCard?.rows.length" class="mini-list">
        <li v-for="r in rowsCard.rows.slice(0, 8)" :key="r.id">
          <span>{{ r.name }}</span>
          <small>{{ r.path || t("全部文件") }}</small>
        </li>
        <li v-if="rowsCard.rows.length > 8" class="dim">{{ t("另有 {n} 项", { n: rowsCard.rows.length - 8 }) }}</li>
      </ul>
      <ul v-else-if="offlineCard?.urls.length" class="mini-list">
        <li v-for="u in offlineCard.urls.slice(0, 5)" :key="u">
          <span>{{ u }}</span>
        </li>
        <li v-if="offlineCard.urls.length > 5" class="dim">{{ t("另有 {n} 个链接", { n: offlineCard.urls.length - 5 }) }}</li>
      </ul>
    </div>
  </section>

  <!-- Active Approval Card -->
  <section
    v-else-if="card || mcpApproval"
    class="approval-card"
    :class="[`tier-${tier}`, { compact, running: card?.state === 'running' }]"
    tabindex="0"
    @mouseenter="pointerHovered = true"
    @mouseleave="pointerHovered = false"
    @focusin="focusWithin = true"
    @focusout="onFocusOut"
    @keydown="onKeydown"
  >
    <div v-if="autoCountdownAllowed && countdown > 0" class="countdown-drain" :style="{ width: `${(countdown / 5) * 100}%` }" />

    <header class="card-head">
      <div class="head-left">
        <AgentPixelMark v-if="isMCP" tone="warn" size="sm" :active="true" />
        <span v-if="number" class="seq tnum">{{ String(number).padStart(2, "0") }}</span>
        <span class="risk-badge" :class="`tier-${tier}`">{{ riskBadge }}</span>
        <span v-if="assistant.account" class="account-pill">{{ accountName(assistant.account) }}</span>
      </div>
      <span v-if="autoCountdownAllowed && countdown > 0" class="cd-pill tnum" role="status">
        {{ hovering ? t("悬停已暂停（{n}s）", { n: countdown }) : t("{n}s 后自动执行低风险操作", { n: countdown }) }}
      </span>
      <span v-else class="stamp" :class="card?.state ?? 'draft'">{{ isMCP ? t("待批准") : stateText }}</span>
    </header>

    <h3 class="card-title">{{ titleText }}</h3>

    <!-- MCP / Skill Script Permission Request Body -->
    <div v-if="mcpApproval" class="mcp-body">
      <div class="mcp-meta">
        <span><b>{{ isSkillExec ? t("技能名称") : t("服务器") }}</b> {{ mcpApproval.server }}</span>
        <span><b>{{ isSkillExec ? t("脚本") : t("工具") }}</b> <code class="mono">{{ mcpApproval.tool }}</code></span>
      </div>
      <pre class="mcp-args">{{ formattedMCPArgs }}</pre>
    </div>

    <!-- Plan Inline Diff -->
    <template v-else-if="planCard">
      <div class="plan-metrics">
        <div><strong class="tnum">{{ num(planCard.counts.changes) }}</strong><span>{{ t("变更") }}</span></div>
        <div><strong class="tnum">{{ num(planCard.counts.kept) }}</strong><span>{{ t("保持原样") }}</span></div>
        <div><strong class="tnum">{{ num(planCard.counts.trash) }}</strong><span>{{ t("移到回收站") }}</span></div>
      </div>

      <p v-if="planCard.counts.conflicts" class="conflict-note">
        <Icon name="alert" :size="13" />
        {{ t("{n} 项路径冲突，请打开详情处理", { n: planCard.counts.conflicts }) }}
      </p>

      <div v-if="canInlineDiff && planCard.state === 'draft'" class="diff-box">
        <div v-if="inlineChanges.length > 1" class="diff-toolbar">
          <span class="tnum">{{ t("涉 {n} 项预览", { n: inlineChanges.length }) }}</span>
          <div class="diff-step">
            <span class="mono">{{ activeDiffIdx + 1 }} / {{ inlineChanges.length }}</span>
            <button type="button" class="step-btn" @click="stepDiff(-1)">&lt;</button>
            <button type="button" class="step-btn" @click="stepDiff(1)">&gt;</button>
          </div>
        </div>
        <ul class="diff-list">
          <li
            v-for="(c, idx) in inlineChanges"
            :key="c.item.id"
            class="diff-row"
            :class="{ trash: c.op === 'trash' || c.op === 'trashIfEmpty', active: inlineChanges.length > 1 && idx === activeDiffIdx }"
          >
            <input
              type="checkbox"
              :checked="c.selected"
              :disabled="locked || !!c.locked"
              :aria-label="c.item.name"
              @change="toggleDraftCardItem(planCard.planId, c.item.id, ($event.target as HTMLInputElement).checked)"
            />
            <div class="diff-copy">
              <span class="diff-del" :title="c.item.name">{{ c.item.name }}</span>
              <div class="to-line">
                <span class="arrow">→</span>
                <span v-if="c.op === 'trash' || c.op === 'trashIfEmpty'" class="trash-label">{{ t("移到回收站") }}</span>
                <template v-else>
                  <span v-if="c.toPath.length" class="to-dir">{{ c.toPath.join(" / ") }} /</span>
                  <input
                    class="rename-input diff-add"
                    type="text"
                    :value="c.name"
                    :disabled="locked || !c.selected"
                    :aria-label="t('新文件名')"
                    @keydown.escape.stop.prevent="cancelRenameInput(c.name, $event)"
                    @change="onRenameInput(planCard.planId, c.item.id, c.name, $event)"
                  />
                </template>
              </div>
            </div>
          </li>
        </ul>
      </div>

      <div v-else-if="planCard.sample" class="sample-row">
        <Icon name="film" :size="15" />
        <div>
          <strong>{{ planCard.sample.from }}</strong>
          <small>→ {{ planCard.sample.to }}</small>
        </div>
      </div>
    </template>

    <!-- Offline / Operation / Download / Share Body -->
    <template v-else-if="offlineCard">
      <ul class="mini-list">
        <li v-for="url in offlineCard.urls.slice(0, 4)" :key="url"><span>{{ url }}</span></li>
        <li v-if="offlineCard.urls.length > 4" class="dim">{{ t("另有 {n} 个链接", { n: offlineCard.urls.length - 4 }) }}</li>
        <li v-if="offlineCard.taskIds.length"><span>{{ t("重新添加 {n} 个失败任务", { n: offlineCard.taskIds.length }) }}</span></li>
      </ul>
      <p class="dest-line"><Icon name="folder" :size="13" /> {{ t("保存到 {path}", { path: offlineCard.path || t("全部文件") }) }}</p>
    </template>

    <template v-else-if="opCard">
      <p v-if="opCard.path" class="dest-line"><Icon name="folder" :size="13" /> {{ opCard.path }}</p>
      <p v-if="opCard.name" class="dest-line">{{ t("名称：{name}", { name: opCard.name }) }}</p>
      <ul v-if="opCard.rows.length" class="mini-list">
        <li v-for="r in opCard.rows.slice(0, 5)" :key="r.id">
          <span>{{ r.name }}</span>
          <small>{{ r.folder ? t("文件夹") : bytes(r.size, "") }}</small>
        </li>
        <li v-if="opCard.rows.length > 5" class="dim">{{ t("另有 {n} 项", { n: opCard.rows.length - 5 }) }}</li>
      </ul>
    </template>

    <template v-else-if="rowsCard">
      <ul class="mini-list">
        <li v-for="r in rowsCard.rows.slice(0, 5)" :key="r.id">
          <span>{{ r.name }}</span>
          <small>{{ r.path || t("全部文件") }} · {{ stamp(r.modified, "") }}</small>
        </li>
        <li v-if="rowsCard.rows.length > 5" class="dim">{{ t("另有 {n} 项", { n: rowsCard.rows.length - 5 }) }}</li>
      </ul>
    </template>

    <!-- Live Batch Execution Progress Bar -->
    <div v-if="batchRunProgress" class="batch-run" role="status">
      <div class="batch-top">
        <span class="batch-msg"><Orbit :size="12" /> {{ t("正在处理 {done} / {total}", { done: batchRunProgress.done, total: batchRunProgress.total }) }}</span>
        <span class="mono tnum">{{ batchRunProgress.pct }}%</span>
        <button v-if="opCard" type="button" class="quiet-btn sm" :disabled="opCard.stopped" @click="stopAssistantOperation()">{{ t("停止") }}</button>
        <button v-else-if="planCard" type="button" class="quiet-btn sm" :disabled="assistant.stopping" @click="stopPlanRun()">{{ t("停止") }}</button>
      </div>
      <div class="aui-prog-track"><div class="aui-prog-fill shimmer" :style="{ width: `${batchRunProgress.pct}%` }" /></div>
    </div>

    <p v-if="consequence" class="consequence" :class="{ danger: tier === 'high' }">{{ consequence }}</p>

    <footer class="card-foot">
      <span v-if="planCard" class="basis">
        <Icon name="shield" :size="12" />
        {{ t(SOURCE_NOTE[planCard.source] ?? SOURCE_NOTE[""]) }}
      </span>
      <span v-else-if="(isMCP || card?.state === 'draft') && !compact" class="kbd-hint">
        <kbd>{{ modKey }}⏎</kbd> {{ t("批准") }} · <kbd>Esc</kbd> {{ t("放弃") }}
      </span>
      <div class="actions">
        <button
          v-if="planCard && card?.state === 'draft'"
          type="button"
          class="quiet-btn"
          :disabled="locked"
          @click="openPlanDrawer(planCard.id)"
        >
          {{ t("审阅全部") }}
        </button>
        <button
          v-if="isMCP || card?.state === 'draft'"
          type="button"
          class="sec-btn"
          :disabled="locked && !isMCP"
          @click="reject"
        >
          {{ t("放弃") }}
        </button>
        <button
          v-if="isMCP || card?.state === 'draft'"
          type="button"
          class="pri-btn approve-btn"
          :class="{ 'is-high': tier === 'high' }"
          :disabled="locked && !isMCP"
          @click="approve"
        >
          {{ isSkillExec ? t("批准运行") : isMCP ? t("批准调用") : tier === 'high' ? t("确认高风险操作") : t("批准执行") }}
        </button>
      </div>
    </footer>
  </section>
</template>

<style scoped>
.approval-card {
  position: relative;
  overflow: hidden;
  margin: 0 0 12px;
  padding: 13px 15px 12px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  border: 1px solid var(--line);
  box-shadow: var(--shadow-island);
  outline: none;
}

.approval-card:focus-visible {
  border-color: var(--aui-info);
  box-shadow: 0 0 0 1px var(--aui-info), var(--shadow-island);
}

.approval-card.tier-high {
  border-color: color-mix(in srgb, var(--aui-danger) 32%, var(--line));
  box-shadow: var(--shadow-island);
}

.approval-card.compact { padding: 11px 12px; }

.countdown-drain {
  position: absolute;
  top: 0;
  left: 0;
  height: 2px;
  background: var(--aui-warn);
  transition: width 300ms linear;
}

.card-head { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px 8px; }
.head-left { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; min-width: 0; }
.seq { font-family: var(--font-mono, monospace); font-size: 10.5px; color: var(--fg-dim); }

.risk-badge,
.account-pill,
.cd-pill {
  height: 20px;
  padding: 0 7px;
  border-radius: 999px;
  font-size: 10.5px;
  font-weight: 550;
  display: inline-flex;
  align-items: center;
  white-space: nowrap;
}
.risk-badge.tier-low { color: var(--aui-ok); background: var(--aui-ok-bg); }
.risk-badge.tier-medium { color: var(--aui-warn); background: var(--aui-warn-bg); }
.risk-badge.tier-high { color: var(--aui-danger); background: var(--aui-danger-bg); }
.account-pill, .cd-pill { color: var(--fg-dim); background: var(--aui-subtle); box-shadow: 0 0 0 0.5px var(--aui-ring); }
.stamp { font-size: 11px; color: var(--aui-warn); white-space: nowrap; }

.card-title { margin: 8px 0 9px; font-size: 13.5px; font-weight: 600; line-height: 1.4; overflow-wrap: anywhere; }

.plan-metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
  padding: 8px 11px;
  margin-bottom: 10px;
  border-radius: var(--aui-r-md);
  background: var(--aui-tray);
  box-shadow: 0 0 0 1px var(--aui-ring);
}
.plan-metrics div { display: flex; flex-direction: column; }
.plan-metrics strong { font-size: 15px; font-weight: 600; }
.plan-metrics span { font-size: 10px; color: var(--fg-dim); }

.conflict-note { display: flex; align-items: center; gap: 6px; margin: 0 0 8px; font-size: 11px; color: var(--aui-danger); }

.diff-box {
  margin: 0 0 10px;
  border-radius: var(--aui-r-md);
  background: var(--aui-tray);
  box-shadow: 0 0 0 1px var(--aui-ring);
  overflow: hidden;
}

.diff-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: 30px;
  padding: 0 10px;
  border-bottom: 1px solid var(--line);
  font-size: 11px;
  color: var(--fg-dim);
}
.diff-step { display: inline-flex; align-items: center; gap: 5px; }
.step-btn {
  min-height: 0;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: var(--aui-r-sm);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  color: var(--fg);
  font-size: 11px;
}

.diff-list { margin: 0; padding: 0; list-style: none; }
.diff-row { display: flex; align-items: flex-start; gap: 8px; padding: 7px 10px; font-size: 11.5px; }
.diff-row + .diff-row { border-top: 1px solid var(--line); }
.diff-row.active { background: var(--aui-subtle-hover); }
.diff-row input[type="checkbox"] { flex: none; margin-top: 2px; accent-color: var(--aui-info); }

.diff-copy { flex: 1; min-width: 0; }
.diff-del {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-decoration: line-through;
  padding: 0 4px;
  border-radius: 3px;
  background: var(--aui-danger-bg);
  color: var(--aui-danger);
}

.to-line { display: flex; align-items: center; gap: 5px; margin-top: 3px; min-width: 0; }
.to-line .arrow { color: var(--fg-dim); flex: none; }
.to-dir { color: var(--fg-dim); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 40%; }
.trash-label { color: var(--aui-danger); font-weight: 560; }

.rename-input.diff-add {
  flex: 1;
  min-width: 0;
  padding: 2px 6px;
  border: 0;
  border-radius: 4px;
  background: var(--aui-ok-bg);
  color: var(--aui-ok);
  box-shadow: 0 0 0 0.5px color-mix(in srgb, var(--aui-ok) 35%, transparent);
  font-size: 11.5px;
  font-weight: 540;
}

.sample-row { display: flex; align-items: center; gap: 9px; padding: 8px 10px; margin-bottom: 10px; border-radius: var(--aui-r-md); background: var(--aui-subtle); font-size: 11.5px; }
.sample-row > div { min-width: 0; }
.sample-row strong, .sample-row small { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sample-row small { color: var(--fg-dim); }

.mini-list { margin: 0 0 8px; padding: 0; list-style: none; border-radius: var(--aui-r-md); background: var(--aui-subtle); box-shadow: 0 0 0 1px var(--aui-ring); overflow: hidden; }
.mini-list li { display: flex; justify-content: space-between; gap: 8px; padding: 6px 9px; font-size: 11px; }
.mini-list li + li { border-top: 1px solid var(--line); }
.mini-list span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mini-list small { flex: none; color: var(--fg-dim); }
.mini-list li.err small { color: var(--aui-danger); }

.dest-line { display: flex; align-items: center; gap: 6px; margin: 0 0 8px; font-size: 11px; color: var(--fg-dim); }
.mcp-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 14px; margin-bottom: 8px; font-size: 11.5px; }
.mcp-meta b { color: var(--fg-dim); font-weight: 500; margin-right: 4px; }
.mcp-meta code.mono {
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
  color: var(--fg);
}
.mcp-args {
  margin: 0 0 10px;
  padding: 8px 10px;
  max-height: 150px;
  overflow: auto;
  border-radius: var(--aui-r-md);
  background: var(--aui-tray);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
  font: 11px/1.5 var(--font-mono, monospace);
  white-space: pre-wrap;
  word-break: break-word;
}

.batch-run {
  margin: 0 0 10px;
  padding: 8px 10px;
  border-radius: var(--aui-r-md);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 11.5px;
}
.batch-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.batch-msg { display: inline-flex; align-items: center; gap: 6px; flex: 1; min-width: 0; }
.mono { font-family: var(--font-mono, monospace); font-variant-numeric: tabular-nums; }

.consequence { margin: 0 0 10px; padding-left: 9px; border-left: 2px solid var(--aui-ring-strong); font-size: 11.5px; line-height: 1.5; color: var(--fg-dim); }
.consequence.danger {
  padding: 5px 0 5px 10px;
  border-radius: 0;
  background: transparent;
  border-left: 2px solid color-mix(in srgb, var(--aui-danger) 70%, transparent);
  color: color-mix(in srgb, var(--aui-danger) 75%, var(--fg));
}

.card-foot { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 10px; padding-top: 10px; border-top: 1px solid var(--line); }
.basis { display: inline-flex; align-items: center; gap: 5px; font-size: 11px; color: var(--fg-dim); }
.kbd-hint { display: inline-flex; align-items: center; gap: 4px; font-size: 11px; color: var(--fg-dim); }
.kbd-hint kbd {
  font-family: var(--font-mono, monospace);
  font-size: 10px;
  line-height: 1.35;
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
  color: var(--fg-dim);
}
.actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-left: auto; }

.pri-btn,
.sec-btn,
.quiet-btn {
  min-height: 0;
  height: 32px;
  padding: 0 14px;
  border: 0;
  border-radius: 9px;
  font-size: 12px;
  font-weight: 560;
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.pri-btn { background: var(--aui-primary); color: var(--aui-on-primary); padding: 0 16px; }
.pri-btn:hover:not(:disabled) { background: var(--aui-primary-hover); }
.pri-btn.is-high {
  background: #c93b3b;
  color: #ffffff;
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.14);
}
.pri-btn.is-high:hover:not(:disabled) { background: #b73232; }
.pri-btn.is-high:active:not(:disabled) { background: #a32929; }
.sec-btn {
  background: var(--aui-subtle);
  color: var(--fg);
  box-shadow: 0 0 0 1px var(--line);
}
.sec-btn:hover:not(:disabled) { background: var(--aui-subtle-hover); }
.quiet-btn { background: transparent; color: var(--fg-dim); padding: 0 10px; }
.quiet-btn:hover:not(:disabled) { background: var(--aui-subtle); color: var(--fg); }
.quiet-btn.sm { min-height: 0; height: 24px; padding: 0 8px; font-size: 11px; }
.pri-btn:disabled, .sec-btn:disabled, .quiet-btn:disabled { opacity: 0.45; cursor: not-allowed; }

/* Morphed Compact Receipt Row */
.approval-morph {
  margin: 0 0 10px;
  padding: 9px 12px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  border: 1px solid var(--line);
  box-shadow: var(--shadow-island);
}
.morph-row { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 9px; min-width: 0; }
.morph-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  border-radius: var(--aui-r-sm);
  color: var(--aui-ok);
  background: var(--aui-ok-bg);
}
.morph-icon.failed { color: var(--aui-danger); background: var(--aui-danger-bg); }
.morph-icon.cancelled, .morph-icon.undone { color: var(--fg-dim); background: var(--aui-subtle); }
.morph-copy { flex: 1 1 160px; min-width: 0; }
.morph-copy strong, .morph-meta { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.morph-copy strong { font-size: 12px; font-weight: 560; }
.morph-meta { font-size: 11px; color: var(--fg-dim); }
.morph-actions { flex: none; display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.approval-morph.compact .morph-actions { flex: 1 0 100%; justify-content: flex-start; padding-left: 31px; }
.morph-actions .sec-btn { height: 26px; padding: 0 9px; font-size: 11px; }
.morph-actions .rewind { color: var(--aui-info); }
.morph-detail { margin-top: 8px; }

@media (prefers-reduced-motion: reduce) {
  .countdown-drain { transition: none; }
}
</style>
