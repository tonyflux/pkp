<script setup lang="ts">
// Phase 2 & 3 Global Right Copilot Drawer:
// - Embedded as the 3rd "AI 助手" tab in ContextPanel on Files & FileViewer
// - Or docked directly on Cleanup / Transfers / Shares / History via ⌘J
// Automatically binds scope to the active route, folder, selection, or opened
// file, includes an explicit single-file opt-in Document Companion bar on the
// viewer route, and lets the user expand to the full AI Assistant page anytime.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { Card } from "../agent";
import { t } from "../i18n";
import { PANEL_WIDE_DEFAULT_WIDTH, useRightPanelResize } from "../panelresize";
import {
  accountName,
  askCopilotDrawer,
  assistant,
  assistantScopeLabel,
  bindCopilotContext,
  cancelAssistantTask,
  drive,
  loadAISettings,
  openCopilotFullPage,
  retryTurnId,
  summarizeViewerDocument,
  ui,
  viewer,
  viewerCopilot,
} from "../store";
import AgentPixelMark from "./AgentPixelMark.vue";
import AssistantApprovalCard from "./AssistantApprovalCard.vue";
import AssistantComposer from "./AssistantComposer.vue";
import AssistantTurn from "./AssistantTurn.vue";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";

const props = withDefaults(defineProps<{ docked?: boolean }>(), { docked: false });
const drawerEl = ref<HTMLElement>();
const {
  width: panelWidth,
  dragging,
  onPointerDown,
  resetWidth,
  onHandleKey,
  min: minWidth,
  max: maxWidth,
} = useRightPanelResize(drawerEl, {
  enabled: () => props.docked,
  defaultWidth: () => PANEL_WIDE_DEFAULT_WIDTH,
});

function syncScope() {
  if (ui.route === "assistant") return;
  if (!props.docked && ui.panelTab !== "assistant") return;
  if (assistant.live || assistant.busy || assistant.running) return;
  assistant.scope = bindCopilotContext();
}

onMounted(() => {
  syncScope();
  void loadAISettings();
});
watch(
  () => [ui.route, ui.panelTab, drive.trail.map((c) => c.id).join("/"), drive.picked.join(","), viewer.entry?.id ?? ""],
  syncScope,
);

const conversation = computed(() => assistant.conversation);
const turns = computed(() => conversation.value?.turns ?? []);
const live = computed(() => {
  const l = assistant.live;
  return l && !turns.value.some((turn) => turn.id === l.turnId) ? { ...l, id: l.turnId } : null;
});
const exchanges = computed(() => (live.value ? [...turns.value, live.value] : turns.value));

const account = computed(() => accountName(assistant.account));
const initial = computed(() => Array.from(account.value)[0] ?? t("我"));

const planCards = computed(() => {
  const all: Card[] = [];
  for (const turn of turns.value) all.push(...turn.cards);
  if (live.value) all.push(...live.value.cards);
  return all.filter((c) => c.kind === "plan");
});
const numbers = computed(() => Object.fromEntries(planCards.value.map((c, i) => [c.id, i + 1])));

const contextLabel = computed(() => {
  if (ui.route === "viewer" && viewer.entry) return viewer.entry.name;
  if (ui.route === "files" && drive.picked.length > 0) return t("已选 {n} 项", { n: drive.picked.length });
  if (ui.route === "files") return drive.trail.at(-1)?.name || t("全部文件");
  if (ui.route === "cleanup") return t("重复与空目录清理");
  if (ui.route === "transfers") return t("传输中心");
  if (ui.route === "shares") return t("我的分享");
  if (ui.route === "history") return t("播放历史");
  return assistantScopeLabel(assistant.scope);
});

const viewerSummaryReady = computed(
  () => ui.route === "viewer" && !!viewer.entry && viewerCopilot.fileId === viewer.entry.id && !!viewerCopilot.answer,
);
const viewerErrorHere = computed(
  () => ui.route === "viewer" && !!viewer.entry && viewerCopilot.fileId === viewer.entry.id && !!viewerCopilot.error,
);

const quickActions = computed(() => {
  if (ui.route === "viewer" && viewer.entry) {
    return [
      { label: t("查找同目录相似文件"), prompt: t("查看当前文件所在目录中还有哪些相关文件") },
      { label: t("规范命名当前文件"), prompt: t("规范当前文件的命名，生成预览方案") },
      { label: t("生成分享建议"), prompt: t("为当前选中的文件创建分享链接") },
    ];
  }
  if (ui.route === "files" && drive.picked.length > 0) {
    return [
      { label: t("整理选中文件"), prompt: t("按类型与清晰命名规范整理所选文件") },
      { label: t("清理冗余标题"), prompt: t("去除选中文件名称里的标签、emoji 和多余前缀") },
      { label: t("批量加入下载队列"), prompt: t("把选中的这些文件加入本地下载队列") },
    ];
  }
  if (ui.route === "cleanup") {
    return [
      { label: t("评估重复副本空间"), prompt: t("统计当前账号最占用空间的目录与重复大文件") },
      { label: t("查找已看完的大视频"), prompt: t("查找已播放完成且大于 1GB 的视频") },
      { label: t("检查待处理云添加"), prompt: t("查看当前账号最近失败或未完成的云添加任务") },
    ];
  }
  if (ui.route === "transfers") {
    return [
      { label: t("检查云添加与传输状态"), prompt: t("汇总当前云添加、上传与下载任务状态") },
      { label: t("清理失败任务"), prompt: t("列出可以处理或重新整理位置的云添加任务") },
      { label: t("统计最近保存文件"), prompt: t("列出最近 7 天新增到云盘的文件") },
    ];
  }
  if (ui.route === "shares") {
    return [
      { label: t("梳理我的分享链接"), prompt: t("列出我的分享并统计访问与有效状态") },
      { label: t("检索可分享的高清影片"), prompt: t("找出当前云盘里体积较大的视频文件") },
      { label: t("查找未看完的视频"), prompt: t("找出当前未看完的视频按最近播放排序") },
    ];
  }
  if (ui.route === "history") {
    return [
      { label: t("还有哪些视频没看完"), prompt: t("列出最近播放过但还没看完的视频") },
      { label: t("清理已看完的大文件"), prompt: t("查找已看完且体积超过 2GB 的视频") },
      { label: t("整理追剧目录"), prompt: t("查找尚未归类的剧集视频文件") },
    ];
  }
  return [
    { label: t("整理当前目录"), prompt: t("整理当前目录里的文件，生成可审阅的归类改名方案") },
    { label: t("查看目录空间分布"), prompt: t("统计当前目录中各类文件数量与最大文件") },
    { label: t("查找未看完视频"), prompt: t("在当前目录查找还没看完的视频") },
  ];
});

const scroller = ref<HTMLElement>();
const pinned = ref(true);
let selecting = false;

function hasSelection() {
  const selection = window.getSelection();
  const el = scroller.value;
  if (!selection || selection.isCollapsed || !el) return false;
  for (let i = 0; i < selection.rangeCount; i++) {
    if (selection.getRangeAt(i).intersectsNode(el)) return true;
  }
  return false;
}

function onSelection() {
  if (hasSelection()) pinned.value = false;
}

function onScroll() {
  const el = scroller.value;
  if (el && !selecting) pinned.value = !hasSelection() && el.scrollHeight - el.scrollTop - el.clientHeight < 80;
}

function onScrollPointerDown(event: PointerEvent) {
  if (event.button !== 0 || !(event.target instanceof Element) || event.target.closest("button, a, input, textarea, select")) return;
  selecting = true;
}

function onPointerUp() {
  selecting = false;
  onSelection();
}

async function follow() {
  await nextTick();
  const el = scroller.value;
  if (hasSelection()) pinned.value = false;
  if (el && pinned.value && !selecting) el.scrollTop = el.scrollHeight;
}

watch(
  () => [exchanges.value.length, live.value?.turnId, live.value?.text.length, live.value?.traces.length, live.value?.cards.length],
  () => void follow(),
);

watch(
  () => assistant.conversation?.id,
  () => {
    pinned.value = true;
    void follow();
  },
);

watch(
  () => assistant.externalApproval,
  (approval) => {
    if (approval) void follow();
  },
);

onMounted(() => {
  document.addEventListener("selectionchange", onSelection);
  document.addEventListener("pointerup", onPointerUp);
  document.addEventListener("pointercancel", onPointerUp);
  void follow();
});

onBeforeUnmount(() => {
  document.removeEventListener("selectionchange", onSelection);
  document.removeEventListener("pointerup", onPointerUp);
  document.removeEventListener("pointercancel", onPointerUp);
});

const status = computed(() => {
  if (assistant.busy && !assistant.live) return { text: assistant.busy, tone: "busy" };
  if (assistant.notice) return { text: assistant.notice, tone: assistant.noticeTone };
  return null;
});
const cancellable = computed(() => !!assistant.busy && !assistant.running && !assistant.live);
</script>

<template>
  <aside
    ref="drawerEl"
    class="copilot-drawer"
    :class="{ panel: props.docked, glass: props.docked, 'glass-sheet': props.docked, docked: props.docked, resizing: dragging }"
    :style="props.docked ? { width: `${panelWidth}px` } : undefined"
    :aria-label="t('AI 助手侧边栏')"
  >
    <div
      v-if="props.docked"
      class="resize-handle"
      :class="{ dragging }"
      role="separator"
      aria-orientation="vertical"
      :aria-label="t('调整右侧栏宽度')"
      :aria-valuemin="minWidth"
      :aria-valuemax="maxWidth"
      :aria-valuenow="panelWidth"
      tabindex="0"
      :title="t('拖动调整宽度，双击恢复默认')"
      @pointerdown="onPointerDown"
      @dblclick="resetWidth"
      @keydown="onHandleKey"
    />
    <header class="copilot-head">
      <div class="head-left">
        <span class="head-icon" aria-hidden="true"><AgentPixelMark :active="!!assistant.live" size="sm" /></span>
        <span class="scope-pill" :title="contextLabel">{{ contextLabel }}</span>
      </div>
      <div class="head-actions">
        <button
          type="button"
          class="quiet expand-btn"
          :title="t('在完整页面打开')"
          :aria-label="t('在完整页面打开')"
          @click="openCopilotFullPage()"
        >
          <Icon name="expand" :size="14" />
          <span>{{ t("全屏") }}</span>
        </button>
        <button
          v-if="props.docked"
          type="button"
          class="quiet icon close-btn"
          :title="t('收起 AI 助手')"
          :aria-label="t('收起 AI 助手')"
          @click="ui.copilotOpen = false"
        >
          <Icon name="close" :size="15" />
        </button>
      </div>
    </header>

    <!-- Phase 3: Explicit single-file opt-in Document Companion bar in FileViewer -->
    <section v-if="ui.route === 'viewer' && viewer.entry" class="doc-companion">
      <div class="doc-bar">
        <div class="doc-meta">
          <Icon name="document" :size="14" />
          <span :title="viewer.entry.name">{{ viewer.entry.name }}</span>
        </div>
        <button
          type="button"
          class="doc-btn"
          :disabled="viewerCopilot.loading && viewerCopilot.fileId === viewer.entry.id"
          @click="summarizeViewerDocument()"
        >
          <Orbit v-if="viewerCopilot.loading && viewerCopilot.fileId === viewer.entry.id" :size="12" />
          <Icon v-else name="spark" :size="12" />
          <span>{{ viewerCopilot.loading && viewerCopilot.fileId === viewer.entry.id ? t("正在总结…") : t("总结当前文档") }}</span>
        </button>
      </div>
      <p v-if="viewerErrorHere" class="doc-error" role="status">{{ viewerCopilot.error }}</p>
      <div v-else-if="viewerSummaryReady" class="doc-summary">
        <div class="doc-summary-head">
          <strong>{{ t("文档核心要点") }}</strong>
          <small>{{ t("已读取前 {n} 字", { n: viewerCopilot.charCount }) }}</small>
        </div>
        <p>{{ viewerCopilot.answer }}</p>
      </div>
    </section>

    <div ref="scroller" class="copilot-scroll" @scroll.passive="onScroll" @pointerdown="onScrollPointerDown">
      <template v-if="exchanges.length || assistant.externalApproval">
        <AssistantTurn
          v-for="turn in exchanges"
          :key="turn.id"
          :turn-id="turn.id"
          :user="turn.user"
          :scope="turn.scope"
          :text="turn.text"
          :traces="turn.traces"
          :cards="turn.cards"
          :result-groups="turn.resultGroups"
          :turn="'stop' in turn ? turn : null"
          :retry="turn.id === retryTurnId"
          :initial="initial"
          :numbers="numbers"
          compact
        />
        <AssistantApprovalCard
          v-if="!live && assistant.externalApproval"
          turn-id="copilot-mcp"
          :mcp-approval="assistant.externalApproval"
          compact
        />
      </template>

      <div v-else class="copilot-empty">
        <div class="empty-badge">
          <AgentPixelMark :active="false" />
        </div>
        <strong>{{ t("当前页助手") }}</strong>
        <p>{{ t("已关联「{where}」。默认仅发送文件名与脱敏编号，云盘变更均先预览。", { where: contextLabel }) }}</p>
        <div class="quick-list">
          <button
            v-for="item in quickActions"
            :key="item.label"
            type="button"
            class="quick-btn"
            :disabled="!!assistant.busy || !!assistant.live || assistant.running"
            @click="askCopilotDrawer(item.prompt, bindCopilotContext())"
          >
            <span>{{ item.label }}</span>
            <Icon name="arrowRight" :size="13" />
          </button>
        </div>
      </div>
    </div>

    <p v-if="status" class="copilot-status" :class="status.tone" role="status">
      <Orbit v-if="status.tone === 'busy'" :size="13" />
      <span>{{ status.text }}</span>
      <button v-if="cancellable" type="button" class="quiet" @click="cancelAssistantTask()">{{ t("取消") }}</button>
    </p>

    <div class="copilot-foot">
      <AssistantComposer compact input-id="copilot-prompt" />
    </div>
  </aside>
</template>

<style scoped>
.copilot-drawer {
  flex: 1;
  min-width: 0;
  min-height: 0;
  width: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.copilot-drawer.docked {
  position: relative;
  flex: none;
  width: 328px;
  border-radius: var(--radius-island);
  background: var(--glass-panel);
  box-shadow: var(--shadow-island);
}

.resize-handle {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  width: 6px;
  z-index: 12;
  cursor: col-resize;
  touch-action: none;
  outline: none;
}

.resize-handle::after {
  content: "";
  position: absolute;
  top: 12px;
  bottom: 12px;
  left: 1px;
  width: 2px;
  border-radius: 999px;
  background: transparent;
  transition: background 140ms ease;
}

.resize-handle:hover::after,
.resize-handle:focus-visible::after,
.resize-handle.dragging::after {
  background: var(--accent);
}

@media (prefers-reduced-transparency: reduce) {
  .copilot-drawer.docked {
    background: var(--canvas);
  }
}

.copilot-head {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--line);
}

.head-left {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
  flex: 1;
}

.head-icon {
  flex: none;
  width: 22px;
  height: 22px;
  border-radius: var(--aui-r-sm);
  display: grid;
  place-items: center;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
}

.scope-pill {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
  font-size: 11px;
  color: var(--fg-dim);
}

.head-actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
}

.expand-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 0;
  height: 26px;
  padding: 0 8px;
  border-radius: var(--aui-r-sm);
  font-size: 11px;
  color: var(--fg-dim);
}

.expand-btn:hover {
  color: var(--fg);
  background: var(--glass-control);
}

.close-btn {
  width: 26px;
  height: 26px;
  min-height: 0;
  padding: 0;
}

.doc-companion {
  flex: none;
  padding: 9px 12px;
  border-bottom: 1px solid var(--line);
  background: var(--glass-inset);
}

.doc-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.doc-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: 12px;
  color: var(--fg-dim);
}

.doc-meta svg { flex: none; color: var(--accent); }
.doc-meta span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.doc-btn {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 0;
  height: 26px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: var(--aui-primary);
  color: var(--aui-on-primary);
  font-size: 11px;
  font-weight: 560;
}

.doc-error {
  margin: 6px 0 0;
  font-size: 11px;
  color: var(--danger);
}

.doc-summary {
  margin-top: 8px;
  padding: 8px 10px;
  border-radius: 9px;
  background: var(--glass-sheet);
  border: 1px solid var(--line);
  max-height: 150px;
  overflow-y: auto;
}

.doc-summary-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  margin-bottom: 4px;
  font-size: 11px;
}

.doc-summary-head small {
  color: var(--fg-dim);
}

.doc-summary p {
  margin: 0;
  font-size: 12px;
  line-height: 1.55;
  white-space: pre-wrap;
  color: var(--fg);
}

.copilot-scroll {
  flex: 1;
  min-height: 0;
  box-sizing: border-box;
  overflow-y: auto;
  overflow-x: hidden;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  padding: 12px 14px;
}

.copilot-empty {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  padding: 12px 2px;
}

.empty-badge {
  width: 34px;
  height: 34px;
  border-radius: 10px;
  display: grid;
  place-items: center;
  background: var(--accent-soft);
  color: var(--accent);
  margin-bottom: 10px;
}

.copilot-empty strong {
  font-size: 14px;
  font-weight: 600;
}

.copilot-empty p {
  margin: 5px 0 12px;
  font-size: 12px;
  line-height: 1.5;
  color: var(--fg-dim);
}

.quick-list {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.quick-btn {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: 100%;
  min-height: 0;
  padding: 8px 10px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  font-size: 12px;
  text-align: left;
  color: var(--fg);
  transition: background 120ms ease, box-shadow 120ms ease;
}

.quick-btn:hover {
  box-shadow: 0 0 0 0.5px var(--aui-ring-strong);
  background: var(--aui-subtle-hover);
}

.quick-btn svg {
  flex: none;
  color: var(--fg-dim);
}

.copilot-status {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0 12px 4px;
  font-size: 11px;
  color: var(--fg-dim);
}

.copilot-status.warning { color: var(--warning); }
.copilot-status.error { color: var(--danger); }
.copilot-status.success { color: var(--success); }

.copilot-foot {
  flex: none;
  padding: 8px 10px 10px;
  border-top: 1px solid var(--line);
}
</style>
