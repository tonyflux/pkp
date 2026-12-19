<script setup lang="ts">
// PKP Native Glass Home Workbench:
// Left-aligned header with compact Running Now status pill & popover, unified insight strip,
// clean Decision Inbox without nested boxes, and segmented Ledger / Recent Conversations footer.
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import AgentPixelMark from "./AgentPixelMark.vue";
import ConfirmInline from "./ConfirmInline.vue";
import Icon from "./Icon.vue";
import { useOutsideClick } from "../dom";
import { bytes, stamp } from "../format";
import { num, t } from "../i18n";
import { emptyQuery, searchText } from "../searchquery";
import { vSlide } from "../slide";
import { classifyArrivalKind, cleanFileName, deleteOrgRule, loadOrgRules, type SavedOrgRule } from "../assistantux";
import {
  askAboutArrivals,
  askAssistant,
  assistant,
  assistantInsights,
  cleanArrivalTitles,
  currentId,
  deleteConversation,
  dismissArrival,
  dismissArrivals,
  drive,
  ensureArrivalSummary,
  inbox,
  indexReady,
  indexText,
  loadAssistantInsights,
  notify,
  openArrival,
  openArrivals,
  openAssistantRecord,
  openCleanup,
  openConversation,
  openLocalSearch,
  openTransfers,
  organizeEntries,
  pendingArrivals,
  pickedEntries,
  recordCounts,
  recordStatus,
  undoRecordById,
} from "../store";
import type { Arrival, ConversationInfo, OrganizeRecord } from "../../bindings/github.com/tonyflux/pkp/internal/services";

const locked = computed(
  () =>
    !!assistant.busy ||
    !!assistant.live ||
    assistant.running ||
    !!assistant.consent ||
    !!assistant.connect ||
    !!assistant.externalApproval ||
    !!assistant.extensionFailure,
);

onMounted(() => {
  void loadAssistantInsights();
  rules.value = loadOrgRules();
  window.addEventListener("keydown", onKey);
});
onBeforeUnmount(() => window.removeEventListener("keydown", onKey));

/* ---------- Running Now Top Popover ---------- */

const runningId = useId();
const runningOpen = ref(false);
useOutsideClick(`[data-running="${runningId}"]`, () => runningOpen.value, () => {
  runningOpen.value = false;
});
function onKey(e: KeyboardEvent) {
  if (e.key === "Escape" && runningOpen.value) runningOpen.value = false;
}

const indexPercent = computed(() => {
  if (indexReady.value) return 100;
  return Math.min(99, Math.max(0, Math.round(drive.indexProgress?.percent ?? 0)));
});
const RING_C = 2 * Math.PI * 9;
const indexRingOffset = computed(() => RING_C * (1 - indexPercent.value / 100));

/* ---------- Smart Arrival Decision Inbox ---------- */

const arrival = computed<Arrival | null>(() => pendingArrivals.value[0] ?? null);
const arrivalSummary = computed(() => (arrival.value ? inbox.summaries[arrival.value.id] : undefined));
const selectedArrivals = computed(() => pendingArrivals.value.filter((a) => arrivalPicks.value.includes(a.id)));
const allArrivalsPicked = computed(() => !!pendingArrivals.value.length && selectedArrivals.value.length === pendingArrivals.value.length);
const arrivalKind = computed<"media" | "general">(() => {
  const source = pendingArrivals.value.length > 1 && selectedArrivals.value.length ? selectedArrivals.value : pendingArrivals.value;
  if (!source.length) return "media";
  return source.some((a) => classifyArrivalKind(a.name, a.savedTo) === "media") ? "media" : "general";
});
const canCleanSingleArrival = computed(
  () => !!arrival.value && (cleanFileName(arrival.value.name) !== arrival.value.name || (arrivalSummary.value?.files ?? 0) > 1),
);

const inboxCollapsed = ref(false);
const arrivalPicks = ref<string[]>([]);
const dismissing = ref(false);
const batchLocked = computed(() => locked.value || dismissing.value);

watch(pendingArrivals, (list) => {
  arrivalPicks.value = arrivalPicks.value.filter((id) => list.some((a) => a.id === id));
});
watch(currentId, () => {
  arrivalPicks.value = [];
  rules.value = loadOrgRules();
  void loadAssistantInsights();
});
watch(
  arrival,
  (a) => {
    if (a) void ensureArrivalSummary(a);
  },
  { immediate: true },
);

async function ignoreSelected() {
  if (batchLocked.value || !selectedArrivals.value.length) return;
  dismissing.value = true;
  try {
    await dismissArrivals([...selectedArrivals.value]);
  } finally {
    dismissing.value = false;
  }
}

const arrivalLine = computed(() => {
  const a = arrival.value;
  if (!a) return "";
  const s = arrivalSummary.value;
  const parts = [a.savedTo || t("全部文件")];
  if (s?.state === "ready") parts.push(t("{n} 项", { n: s.files }));
  parts.push(stamp(a.completedAt, ""));
  return parts.filter(Boolean).join(" · ");
});

/* ---------- Zero-Token Live Insights & Micro-Charts ---------- */

const dupShare = computed(() => {
  if (!assistantInsights.dupGroups) return 0;
  return Math.min(100, Math.max(12, assistantInsights.dupGroups * 14));
});

function openCleanupDuplicates() {
  openCleanup();
}

function openFailedTransfers() {
  openTransfers("cloud", "attention");
}

function openQuotaOverview() {
  void askAssistant(t("分析当前账号占用空间最多的文件夹与大文件"));
}

/* ---------- Continue, Rules & Segmented Ledger / Conversations ---------- */

const picked = computed(() => pickedEntries.value);
const pickedWhere = computed(() => drive.trail.map((c) => c.name).join(" / ") || t("全部文件"));
const lastPlan = computed<ConversationInfo | null>(() => assistant.conversations.find((c) => c.planPending) ?? null);
const rules = ref<SavedOrgRule[]>([]);
const ledgerTab = ref<"ledger" | "talks">("ledger");

function removeRule(id: string) {
  try {
    rules.value = deleteOrgRule(id);
  } catch {
    notify(t("无法更新本机的整理规则，请检查存储权限和可用空间。"), "error");
  }
}

function runRulePrompt(rule: SavedOrgRule) {
  assistant.prompt = t("按「{name}」规则整理 {where}", { name: rule.name, where: rule.sourcePath || t("当前目录") });
  document.getElementById("ai-prompt")?.focus();
}

function folderOf(r: OrganizeRecord): string {
  return (r.scope || t("全部文件")).split(" / ").pop() ?? "";
}

const records = computed(() =>
  assistant.history.slice(0, 6).map((r) => {
    const n = recordCounts(r);
    return {
      r,
      undoable: !r.undo && n.done > 0,
      title: r.task || t("整理"),
      detail: [stamp(r.at, ""), folderOf(r), t("{n} 项 · {status}", { n: n.items, status: r.undo ? t("已撤销") : n.done ? t("可撤销") : recordStatus(r) })]
        .filter(Boolean)
        .join(" · "),
    };
  }),
);

const talks = computed(() => assistant.conversations.slice(0, 6));
const deleting = ref("");
</script>

<template>
  <div class="ai-home">
    <div class="home-scroll">
      <div class="home-inner">
        <!-- Left-Aligned Workbench Header & Running Now Pill -->
        <header class="home-head">
          <div class="home-title">
            <h1>{{ t("查找或整理云盘文件") }}</h1>
            <div class="hero-kicker">
              <AgentPixelMark :active="!!assistant.live || !!assistant.busy" size="sm" />
              <span>{{ t("纯本地索引检索 · 所有变更先预览再执行") }}</span>
            </div>
          </div>

          <div class="bar-right" :data-running="runningId">
            <button
              type="button"
              class="status-pill"
              :aria-expanded="runningOpen"
              aria-haspopup="dialog"
              @click="runningOpen = !runningOpen"
            >
              <span class="dot" :class="pendingArrivals.length ? 'warn pulse' : indexReady ? 'ok' : 'info pulse'" />
              <span v-if="pendingArrivals.length" class="tnum">{{ t("{n} 项待决定", { n: pendingArrivals.length }) }}</span>
              <span v-else>{{ indexReady ? t("索引就绪") : t("索引同步中") }}</span>
              <Icon name="chevronDown" :size="11" />
            </button>

            <div v-if="runningOpen" class="running-pop" role="dialog" :aria-label="t('运行状态概览')">
              <div class="rp-head">
                <span>{{ t("运行状态") }}</span>
                <span class="tnum">{{ indexPercent }}%</span>
              </div>

              <div class="rp-item">
                <svg class="ring-mini" viewBox="0 0 24 24" aria-hidden="true">
                  <circle class="track" cx="12" cy="12" r="9" />
                  <circle
                    class="val"
                    :class="{ ok: indexReady }"
                    cx="12"
                    cy="12"
                    r="9"
                    :stroke-dasharray="RING_C"
                    :stroke-dashoffset="indexRingOffset"
                  />
                </svg>
                <div class="rp-copy">
                  <strong>{{ indexReady ? t("本地索引已就绪") : t("正在建立索引") }}</strong>
                  <small>{{ drive.indexProgress ? indexText(drive.indexProgress) : t("仅在本地执行") }}</small>
                </div>
              </div>

              <div v-if="pendingArrivals.length" class="rp-item">
                <span class="dot warn" />
                <div class="rp-copy">
                  <strong>{{ t("待整理新文件 · {n} 项", { n: pendingArrivals.length }) }}</strong>
                  <small>{{ arrival?.name }}</small>
                </div>
                <button
                  type="button"
                  class="btn-sm"
                  :disabled="locked"
                  @click="runningOpen = false; pendingArrivals.length === 1 && arrival ? openArrival(arrival) : openArrivals(pendingArrivals)"
                >
                  {{ t("查看") }}
                </button>
              </div>
            </div>
          </div>
        </header>

        <!-- Single-Row Micro-Chart Insights Strip -->
        <section class="insights-section" :aria-label="t('本地概览')">
          <div class="insight-grid">
            <button type="button" class="insight-card" @click="openCleanupDuplicates()">
              <small><span class="dot" :class="assistantInsights.dupGroups ? 'warn' : 'ok'" />{{ t("可回收重复空间") }}</small>
              <strong class="tnum">{{ assistantInsights.dupGroups ? bytes(assistantInsights.dupWaste, "0 B", 1) : t("暂无冗余") }}</strong>
              <div class="aui-prog-track"><div class="aui-prog-fill warn" :style="{ width: `${dupShare}%` }" /></div>
              <span class="in-sub">{{ assistantInsights.dupGroups ? t("{n} 组重复文件 · 前往清理", { n: num(assistantInsights.dupGroups) }) : t("打开重复扫描") }}</span>
            </button>

            <button type="button" class="insight-card" :disabled="locked" @click="openLocalSearch(searchText({ ...emptyQuery(), category: 'video', played: 'unfinished', sort: 'played', asc: false }))">
              <small><span class="dot info" />{{ t("未看完视频") }}</small>
              <strong class="tnum">{{ t("{n} 个", { n: num(assistantInsights.unfinishedLarge) }) }}</strong>
              <div class="aui-prog-track"><div class="aui-prog-fill" :style="{ width: assistantInsights.unfinishedLarge ? '62%' : '0%' }" /></div>
              <span class="in-sub">{{ t("点击直接筛选") }}</span>
            </button>

            <button type="button" class="insight-card" @click="openFailedTransfers()">
              <small><span class="dot" :class="assistantInsights.failedCloudTasks ? 'danger' : 'ok'" />{{ t("失败待重试任务") }}</small>
              <strong class="tnum">{{ t("{n} 个", { n: num(assistantInsights.failedCloudTasks) }) }}</strong>
              <div class="uptime-ticks" :class="{ warn: assistantInsights.failedCloudTasks > 0 }" aria-hidden="true">
                <i v-for="n in 8" :key="n" :style="{ height: `${5 + ((n * 3) % 6)}px` }" />
              </div>
              <span class="in-sub">{{ assistantInsights.failedCloudTasks ? t("点击前往传输中心处理") : t("当前云添加运行正常") }}</span>
            </button>

            <button type="button" class="insight-card" :disabled="locked" @click="openQuotaOverview()">
              <small><span class="dot info" />{{ t("最大目录") }}</small>
              <strong class="tnum">{{ assistantInsights.topFolder || t("整个云盘") }}</strong>
              <svg class="micro-spark" viewBox="0 0 120 16" preserveAspectRatio="none" aria-hidden="true">
                <path d="M0 13 L20 11 L40 12 L60 8 L80 9 L100 4 L120 2" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
              </svg>
              <span class="in-sub">{{ assistantInsights.topFolderBytes ? bytes(assistantInsights.topFolderBytes, "0 B", 1) : t("点击查看目录分析") }}</span>
            </button>
          </div>
        </section>

        <!-- Collapsible Decision Inbox: single arrival -->
        <section v-if="arrival && pendingArrivals.length === 1" class="aui-panel triage-card" :class="{ collapsed: inboxCollapsed }" aria-labelledby="ai-home-inbox">
          <div class="triage-head">
            <div class="head-meta">
              <span class="pill" :class="arrivalKind === 'general' ? 'warn' : 'info'">
                {{ arrivalKind === "general" ? t("通用视频 · 规则分类") : t("影视剧 · 匹配整理") }}
              </span>
              <span class="pill ok">{{ t("未使用模型") }}</span>
            </div>
            <button type="button" class="quiet-btn" @click="inboxCollapsed = !inboxCollapsed">
              {{ inboxCollapsed ? t("展开") : t("收起") }}
            </button>
          </div>

          <div v-if="!inboxCollapsed" class="triage-body">
            <div class="triage-copy">
              <h2 id="ai-home-inbox">{{ arrival.name }}</h2>
              <p class="meta">{{ arrivalLine }}</p>
            </div>
            <div class="triage-actions">
              <button class="quiet-btn" type="button" :disabled="locked" @click="dismissArrival(arrival)">{{ t("忽略") }}</button>
              <template v-if="arrivalKind === 'general'">
                <button v-if="canCleanSingleArrival" class="sec-btn" type="button" :disabled="locked" @click="cleanArrivalTitles([arrival])">{{ t("清洗标题") }}</button>
                <button class="pri-btn" type="button" :disabled="locked" @click="askAboutArrivals([arrival], t('清洗此新视频的标题并按内容归类到合适文件夹'))">
                  {{ t("自动归类") }}
                  <Icon name="arrowRight" :size="13" />
                </button>
              </template>
              <template v-else>
                <button class="pri-btn" type="button" :disabled="locked" @click="openArrival(arrival)">
                  {{ t("查看整理建议") }}
                  <Icon name="arrowRight" :size="13" />
                </button>
              </template>
            </div>
          </div>
          <p v-else class="collapsed-line">{{ arrival.name }} · {{ arrivalLine }}</p>
        </section>

        <!-- Collapsible Decision Inbox: multiple arrivals -->
        <section v-if="pendingArrivals.length > 1" class="aui-panel triage-card" :class="{ collapsed: inboxCollapsed }" :aria-label="t('批量处理新文件提醒')">
          <header class="triage-head">
            <div class="head-meta">
              <span class="pill" :class="arrivalKind === 'general' ? 'warn' : 'info'">
                {{ arrivalKind === "general" ? t("通用新文件 · {n} 项", { n: pendingArrivals.length }) : t("待整理新文件 · {n} 项", { n: pendingArrivals.length }) }}
              </span>
              <span class="pill ok">{{ t("本地分类") }}</span>
            </div>
            <div class="head-tools">
              <label v-if="!inboxCollapsed" class="arrival-check">
                <input
                  type="checkbox"
                  :checked="allArrivalsPicked"
                  :indeterminate="!!selectedArrivals.length && !allArrivalsPicked"
                  :disabled="batchLocked"
                  @change="arrivalPicks = allArrivalsPicked ? [] : pendingArrivals.map((a) => a.id)"
                />
                {{ t("全选") }}
              </label>
              <button type="button" class="quiet-btn" @click="inboxCollapsed = !inboxCollapsed">
                {{ inboxCollapsed ? t("展开") : t("收起") }}
              </button>
            </div>
          </header>

          <template v-if="!inboxCollapsed">
            <ul class="arrival-options">
              <li v-for="a in pendingArrivals" :key="a.id">
                <label class="arrival-option" :class="{ picked: arrivalPicks.includes(a.id) }">
                  <input v-model="arrivalPicks" type="checkbox" :value="a.id" :disabled="batchLocked" />
                  <span>
                    <strong>{{ a.name }}</strong>
                    <small>{{ stamp(a.completedAt, "") }}<template v-if="a.savedTo"> · {{ a.savedTo }}</template></small>
                  </span>
                </label>
              </li>
            </ul>
            <footer class="arrival-batch-actions">
              <span class="minor">{{ t("已选 {n} 项", { n: selectedArrivals.length }) }}</span>
              <button class="quiet-btn" type="button" :disabled="batchLocked || !selectedArrivals.length" @click="ignoreSelected">{{ t("忽略选中") }}</button>
              <button v-if="arrivalKind === 'general'" class="sec-btn" type="button" :disabled="batchLocked || !selectedArrivals.length" @click="cleanArrivalTitles(selectedArrivals)">{{ t("清洗标题") }}</button>
              <button
                v-if="arrivalKind === 'general'"
                class="pri-btn"
                type="button"
                :disabled="batchLocked || !selectedArrivals.length"
                @click="askAboutArrivals(selectedArrivals, t('清洗选中新视频的冗余标题并按主题归类'))"
              >
                {{ t("AI 清洗并归类") }}
                <Icon name="arrowRight" :size="13" />
              </button>
              <button
                v-else
                class="pri-btn"
                type="button"
                :disabled="batchLocked || !selectedArrivals.length"
                @click="openArrivals(selectedArrivals)"
              >
                {{ t("批量查看建议") }}
                <Icon name="arrowRight" :size="13" />
              </button>
            </footer>
          </template>
          <p v-else class="collapsed-line">{{ t("{n} 项新文件待处理 · 点击展开审阅", { n: pendingArrivals.length }) }}</p>
        </section>

        <!-- Quick Continuation & Saved Rules -->
        <section v-if="picked.length || lastPlan || rules.length" class="quick-actions" aria-label="continue">
          <button v-if="picked.length" class="action-row" type="button" :disabled="locked" @click="organizeEntries(picked)">
            <span class="action-icon"><Icon name="folder" :size="15" /></span>
            <span class="action-copy">
              <strong>{{ t("整理文件页已选的 {n} 项", { n: picked.length }) }}</strong>
              <small>{{ pickedWhere }}</small>
            </span>
            <Icon class="row-arrow" name="chevronRight" :size="14" />
          </button>

          <button v-if="lastPlan" class="action-row" type="button" :disabled="locked" @click="openConversation(lastPlan.id)">
            <span class="action-icon"><Icon name="clock" :size="15" /></span>
            <span class="action-copy">
              <strong>{{ t("继续待确认计划：{name}", { name: lastPlan.title || t("未命名对话") }) }}</strong>
              <small>{{ stamp(lastPlan.updatedAt, "") }}</small>
            </span>
            <Icon class="row-arrow" name="chevronRight" :size="14" />
          </button>

          <div v-if="rules.length" class="rules-strip">
            <span class="minor">{{ t("已存整理规则") }}</span>
            <div class="rule-pills">
              <span v-for="rule in rules" :key="rule.id" class="rule-pill">
                <button type="button" class="rule-run" :disabled="locked" @click="runRulePrompt(rule)">{{ rule.name }}</button>
                <button type="button" class="rule-del" :aria-label="t('删除规则')" @click="removeRule(rule.id)">
                  <Icon name="close" :size="11" />
                </button>
              </span>
            </div>
          </div>
        </section>

        <!-- Segmented Footer: Ledger / Conversations -->
        <section class="aui-panel ledger-panel" :aria-label="t('整理记录与最近对话')">
          <div class="ledger-head">
            <div v-slide class="seg-group" role="tablist">
              <button
                type="button"
                class="seg-btn"
                :class="{ active: ledgerTab === 'ledger' }"
                role="tab"
                :aria-selected="ledgerTab === 'ledger'"
                @click="ledgerTab = 'ledger'"
              >
                {{ t("近期任务（支持撤销）") }}
              </button>
              <button
                type="button"
                class="seg-btn"
                :class="{ active: ledgerTab === 'talks' }"
                role="tab"
                :aria-selected="ledgerTab === 'talks'"
                @click="ledgerTab = 'talks'"
              >
                {{ t("最近对话") }} ({{ talks.length }})
              </button>
            </div>
            <span class="minor">{{ ledgerTab === "ledger" ? t("本账号") : t("保存在本机") }}</span>
          </div>

          <!-- Ledger Tab -->
          <div v-if="ledgerTab === 'ledger'">
            <p v-if="assistant.historyError" class="empty error">{{ t("读取最近任务失败：{error}", { error: assistant.historyError }) }}</p>
            <p v-else-if="!records.length" class="empty">{{ t("还没有整理记录") }}</p>
            <ul v-else class="ledger-list">
              <li v-for="row in records" :key="row.r.id" class="ledger-row">
                <button class="list-row" type="button" :disabled="locked" @click="openAssistantRecord(row.r)">
                  <span class="pill" :class="row.r.undo ? 'neutral' : 'ok'">{{ row.r.undo ? t("已撤销") : t("已执行") }}</span>
                  <span class="list-copy">
                    <strong>{{ row.title }}</strong>
                    <small>{{ row.detail }}</small>
                  </span>
                </button>
                <button
                  v-if="row.undoable"
                  class="sec-btn undo-chip"
                  type="button"
                  :disabled="locked"
                  @click="undoRecordById(row.r.id)"
                >
                  <Icon name="restore" :size="12" />
                  {{ t("撤销") }}
                </button>
              </li>
            </ul>
          </div>

          <!-- Conversations Tab -->
          <div v-else>
            <p v-if="!talks.length" class="empty">{{ t("还没有对话") }}</p>
            <ul v-else class="ledger-list">
              <li v-for="c in talks" :key="c.id" class="ledger-row-wrap">
                <div class="ledger-row">
                  <button class="list-row" type="button" :disabled="locked" @click="openConversation(c.id)">
                    <AgentPixelMark size="sm" />
                    <span class="list-copy">
                      <strong>{{ c.title || t("未命名的对话") }}</strong>
                      <small>{{ [stamp(c.updatedAt, ""), t("{n} 轮", { n: c.turns }), c.planPending ? t("计划尚未执行") : ""].filter(Boolean).join(" · ") }}</small>
                    </span>
                  </button>
                  <button
                    class="quiet-btn icon remove"
                    type="button"
                    :aria-label="t('删除对话「{name}」', { name: c.title || t('未命名的对话') })"
                    :title="t('删除对话')"
                    :disabled="locked"
                    @click="deleting = deleting === c.id ? '' : c.id"
                  >
                    <Icon name="trash" :size="13" />
                  </button>
                </div>
                <ConfirmInline
                  v-if="deleting === c.id"
                  :message="t('删除对话仅清除聊天记录，已执行的整理与结果记录仍会保留。')"
                  :confirm-label="t('删除对话')"
                  danger
                  @cancel="deleting = ''"
                  @confirm="(deleting = ''), deleteConversation(c.id)"
                />
              </li>
            </ul>
          </div>
        </section>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ai-home { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.home-scroll { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; scrollbar-width: thin; }

.home-inner {
  width: min(860px, 100%);
  margin: 0 auto;
  padding: 20px 28px 22px;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

/* ---------- Workbench Header & Running Now ---------- */
.home-head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 16px;
}

.home-title {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.home-title h1 {
  margin: 0;
  font-size: 20px;
  font-weight: 620;
  letter-spacing: -0.02em;
}

.hero-kicker {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  color: var(--fg-dim);
}

.bar-right {
  position: relative;
  display: flex;
  align-items: center;
  flex: none;
}

.status-pill {
  min-height: 0;
  height: 28px;
  padding: 0 11px;
  border: 0;
  border-radius: 999px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  font-weight: 550;
  color: var(--fg-dim);
  transition: background 120ms ease, color 120ms ease;
}

.status-pill:hover {
  background: var(--aui-subtle-hover);
  color: var(--fg);
}

.dot { width: 6px; height: 6px; border-radius: 50%; display: inline-block; flex: none; background: var(--fg-dim); }
.dot.info { background: var(--aui-info); }
.dot.ok { background: var(--aui-ok); }
.dot.warn { background: var(--aui-warn); }
.dot.danger { background: var(--aui-danger); }
.dot.pulse { animation: aui-pulse 1.8s ease-in-out infinite; }
@keyframes aui-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.35; } }

.running-pop {
  position: absolute;
  top: calc(100% + 6px);
  right: 0;
  z-index: 40;
  width: 300px;
  padding: 10px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
}

.rp-head {
  display: flex;
  justify-content: space-between;
  font-size: 10.5px;
  font-weight: 600;
  color: var(--fg-dim);
  margin-bottom: 8px;
}

.rp-item {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 7px 8px;
  border-radius: var(--aui-r-md);
  background: var(--aui-subtle);
}
.rp-item + .rp-item { margin-top: 6px; }
.rp-copy { flex: 1; min-width: 0; }
.rp-copy strong,
.rp-copy small { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rp-copy strong { font-size: 12px; font-weight: 560; }
.rp-copy small { font-size: 11px; color: var(--fg-dim); }

.ring-mini { width: 22px; height: 22px; flex: none; transform: rotate(-90deg); }
.ring-mini circle { fill: none; stroke-width: 2.5; }
.ring-mini .track { stroke: var(--aui-ring); }
.ring-mini .val { stroke: var(--aui-info); stroke-linecap: round; }
.ring-mini .val.ok { stroke: var(--aui-ok); }

/* ---------- Shared PKP Glass Surfaces, Pills & Buttons ---------- */
.aui-panel {
  padding: 13px 16px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
}

.pill {
  height: 22px;
  padding: 0 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 550;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  white-space: nowrap;
}
.pill.neutral { background: var(--aui-subtle); color: var(--fg-dim); box-shadow: 0 0 0 1px var(--aui-ring); }
.pill.info { background: var(--aui-info-bg); color: var(--aui-info); }
.pill.ok { background: var(--aui-ok-bg); color: var(--aui-ok); }
.pill.warn { background: var(--aui-warn-bg); color: var(--aui-warn); }

.pri-btn,
.sec-btn,
.quiet-btn,
.btn-sm {
  min-height: 0;
  height: 30px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--aui-r-md);
  font-size: 12px;
  font-weight: 560;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  white-space: nowrap;
}

.btn-sm {
  height: 26px;
  padding: 0 10px;
  font-size: 11.5px;
}

.pri-btn { background: var(--aui-primary); color: var(--aui-on-primary); }
.pri-btn:hover:not(:disabled) { background: var(--aui-primary-hover); }
.sec-btn, .btn-sm { background: var(--aui-subtle); color: var(--fg); box-shadow: 0 0 0 1px var(--aui-ring); }
.sec-btn:hover:not(:disabled), .btn-sm:hover:not(:disabled) { background: var(--aui-subtle-hover); }
.quiet-btn { background: transparent; color: var(--fg-dim); }
.quiet-btn:hover:not(:disabled) { background: var(--aui-subtle); color: var(--fg); }
.pri-btn:disabled, .sec-btn:disabled, .quiet-btn:disabled, .btn-sm:disabled { opacity: 0.45; cursor: not-allowed; }

/* ---------- Micro-Chart Insights Strip ---------- */
.insight-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
}

.insight-card {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  justify-content: flex-start;
  min-height: 0;
  gap: 6px;
  padding: 12px 14px;
  border: 0;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
  text-align: left;
  transition: background 120ms ease, box-shadow 120ms ease;
}

.insight-card:hover {
  background: var(--aui-subtle-hover);
  box-shadow: 0 0 0 1px var(--aui-ring-strong), var(--shadow-island);
}

.insight-card small {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 11.5px;
  color: var(--fg-dim);
}

.insight-card strong {
  font-size: 15px;
  line-height: 1.3;
  font-weight: 600;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.in-sub {
  font-size: 11px;
  color: var(--fg-dim);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.uptime-ticks {
  display: flex;
  align-items: flex-end;
  gap: 3px;
  height: 12px;
  margin-top: 2px;
}
.uptime-ticks i { flex: 1; border-radius: 1.5px; background: var(--aui-ok); opacity: 0.78; }
.uptime-ticks.warn i { background: var(--aui-danger); }

.micro-spark {
  width: 100%;
  height: 12px;
  margin-top: 2px;
  color: var(--aui-info);
}

/* ---------- Decision Inbox ---------- */
.triage-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.head-meta,
.head-tools {
  display: flex;
  align-items: center;
  gap: 6px;
}

.triage-body {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 10px;
  padding: 10px 0 2px;
  border-top: 1px solid var(--line);
}

.triage-copy { flex: 1; min-width: 180px; }
.triage-copy h2 { margin: 0; font-size: 13px; font-weight: 560; overflow-wrap: anywhere; }
.triage-copy .meta { margin: 2px 0 0; font-size: 11.5px; color: var(--fg-dim); }
.triage-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.collapsed-line { margin: 8px 0 0; font-size: 12px; color: var(--fg-dim); }

.arrival-check { display: inline-flex; align-items: center; gap: 5px; font-size: 11.5px; color: var(--fg-dim); }
.arrival-check input { accent-color: var(--primary); }
.arrival-options {
  max-height: 200px;
  overflow-y: auto;
  list-style: none;
  margin: 10px 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.arrival-option {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 8px 10px;
  border-radius: var(--aui-r-md);
  background: transparent;
  cursor: pointer;
  transition: background 120ms ease;
}
.arrival-option:hover { background: var(--aui-subtle); }
.arrival-option.picked { background: color-mix(in srgb, var(--accent) 11%, var(--aui-subtle)); }
.arrival-option input { flex: none; accent-color: var(--primary); }
.arrival-option span { min-width: 0; flex: 1; }
.arrival-option strong, .arrival-option small { display: block; overflow-wrap: anywhere; }
.arrival-option strong { font-size: 12.5px; font-weight: 550; }
.arrival-option small { margin-top: 2px; font-size: 11px; color: var(--fg-dim); }
.arrival-batch-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; padding-top: 2px; }
.arrival-batch-actions .minor { margin-right: auto; }
.minor { font-size: 11.5px; color: var(--fg-dim); }

/* ---------- Quick Continuation & Rules ---------- */
.quick-actions { display: flex; flex-direction: column; gap: 8px; }
.action-row {
  display: flex;
  align-items: center;
  width: 100%;
  min-height: 0;
  gap: 11px;
  padding: 9px 12px;
  border: 0;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
  text-align: left;
}
.action-row:hover:not(:disabled) { background: var(--aui-subtle-hover); box-shadow: 0 0 0 1px var(--aui-ring-strong); }
.action-icon { display: grid; place-items: center; flex: none; width: 30px; height: 30px; border-radius: var(--aui-r-md); color: var(--aui-info); background: var(--aui-info-bg); }
.action-copy { flex: 1; min-width: 0; }
.action-copy strong, .action-copy small { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.action-copy strong { font-size: 13px; font-weight: 560; }
.action-copy small { font-size: 11.5px; color: var(--fg-dim); }
.row-arrow { color: var(--fg-dim); }

.rules-strip { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.rule-pills { display: flex; flex-wrap: wrap; gap: 6px; }
.rule-pill {
  display: inline-flex;
  align-items: center;
  border-radius: 999px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  overflow: hidden;
}
.rule-run, .rule-del { min-height: 0; height: 24px; border: 0; background: transparent; font-size: 11.5px; }
.rule-run { padding: 0 8px 0 10px; }
.rule-del { padding: 0 8px 0 2px; color: var(--fg-dim); }

/* ---------- Segmented Ledger / Conversations ---------- */
.ledger-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}

.seg-group {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 3px;
  border-radius: var(--aui-r-md);
  background: var(--aui-tray);
  box-shadow: inset 0 0 0 1px var(--line);
}

.seg-group::before {
  background: color-mix(in srgb, var(--accent) 18%, var(--glass-sheet));
  border: 1px solid color-mix(in srgb, var(--accent) 38%, var(--line-strong));
  box-shadow: 0 1px 4px rgba(0, 0, 0, 0.14);
}

.seg-btn {
  min-height: 0;
  height: 26px;
  padding: 0 11px;
  border: 0;
  border-radius: var(--aui-r-sm);
  background: transparent;
  font-size: 12px;
  font-weight: 540;
  color: var(--fg-dim);
}
.seg-btn:hover:not(.active) {
  background: transparent;
  color: var(--fg);
}
.seg-btn.active {
  background: transparent;
  color: var(--accent);
  font-weight: 620;
}

.ledger-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 0; }
.ledger-list > li + li { border-top: 1px solid var(--line); }
.ledger-row { display: flex; align-items: center; gap: 8px; padding: 4px 0; }
.list-row {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: 10px;
  min-height: 40px;
  padding: 5px 8px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: transparent;
  text-align: left;
}
.list-row:hover:not(:disabled) { background: var(--aui-subtle); }
.list-copy { flex: 1; min-width: 0; }
.list-copy strong, .list-copy small { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.list-copy strong { font-size: 12.5px; font-weight: 550; }
.list-copy small { font-size: 11px; color: var(--fg-dim); }
.remove { min-height: 0; height: 28px; width: 28px; padding: 0; }
.empty { margin: 8px 2px 2px; font-size: 12px; color: var(--fg-dim); }
.empty.error { color: var(--aui-danger); }

@media (max-width: 960px) {
  .home-inner { padding: 16px 18px; }
  .insight-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}

@media (max-width: 550px) {
  .insight-grid { grid-template-columns: minmax(0, 1fr); }
  .home-inner { padding: 14px 12px; }
  .home-head { flex-direction: column; align-items: flex-start; gap: 8px; }
}
</style>
