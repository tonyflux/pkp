<script setup lang="ts">
// The file page's right column: a compact rail beside the canvas, one glass,
// two views of one panel. Overview is the account — storage, transfers, recent
// plays — whatever folder is open; Details is what is picked, or the folder
// itself when nothing is. Picking only changes which view shows: never the
// column's size, the canvas's, or its scroll.
//
// Under 960px it is the Info page of the workspace instead (`page`), with
// no collapse button: Files is the way back.
import { computed, nextTick, ref, watch } from "vue";
import { N_, t } from "../i18n";
import { lazyView } from "../lazyView";
import Icon from "./Icon.vue";
import PanelDetails from "./PanelDetails.vue";
import PanelOverview from "./PanelOverview.vue";
import { accountLabel } from "../format";
import { accounts, assistant, bindCopilotContext, currentAccount, drive, setPanelOpen, ui, viewer, type PanelTab } from "../store";
import { PANEL_DEFAULT_WIDTH, PANEL_WIDE_DEFAULT_WIDTH, useRightPanelResize } from "../panelresize";
import { vSlide } from "../slide";

const AssistantCopilotDrawer = lazyView(() => import("./AssistantCopilotDrawer.vue"));
const props = defineProps<{ page?: boolean }>();
const panelEl = ref<HTMLElement>();
const {
  width: panelWidth,
  dragging,
  onPointerDown,
  resetWidth,
  onHandleKey,
  min: minWidth,
  max: maxWidth,
} = useRightPanelResize(panelEl, {
  enabled: () => !props.page,
  defaultWidth: () => (ui.panelTab === "assistant" ? PANEL_WIDE_DEFAULT_WIDTH : PANEL_DEFAULT_WIDTH),
});

const tabs: { key: PanelTab; label: string }[] = [
  { key: "overview", label: N_("概览") },
  { key: "details", label: N_("详情") },
  { key: "assistant", label: N_("AI 助手") },
];

const body = ref<HTMLElement>();
const tabEls = ref<HTMLButtonElement[]>([]);

// Overview keeps its place across a look at Details; Details starts at the top for
// every new thing it describes.
let overviewTop = 0;
watch(
  () => ui.panelTab,
  async (tab, before) => {
    if (before === "overview" && body.value) overviewTop = body.value.scrollTop;
    if (tab === "assistant") {
      assistant.scope = bindCopilotContext();
      return;
    }
    await nextTick();
    if (body.value) body.value.scrollTop = tab === "overview" ? overviewTop : 0;
  },
  { flush: "pre" },
);
watch(
  () => drive.picked,
  async () => {
    if (ui.panelTab !== "details") return;
    await nextTick();
    if (body.value) body.value.scrollTop = 0;
  },
);

const multi = computed(() => accounts.list.length > 1);
const currentLabel = computed(() => accountLabel(currentAccount.value));

const caption = computed(() => {
  if (ui.panelTab === "overview") return t("云盘概览 · {name}", { name: multi.value ? currentLabel.value : t("当前账号") });
  if (ui.route === "viewer" && viewer.entry) return t("当前查看 · 文件信息");
  if (ui.view === "all" && ui.scope === "accounts") return t("所有账号");
  return drive.picked.length ? t("所选文件 · 详情") : t("当前文件夹 · 属性");
});

// A tab strip moves with the arrow keys, as the role promises.
function onTabKey(event: KeyboardEvent, index: number) {
  if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
  event.preventDefault();
  const next = (index + (event.key === "ArrowRight" ? 1 : tabs.length - 1)) % tabs.length;
  ui.panelTab = tabs[next].key;
  tabEls.value[next]?.focus();
}

// Put away, the column hands focus to the toolbar button that brings it
// back, rather than dropping it on the page body.
function collapse() {
  setPanelOpen(false);
  void nextTick(() => document.querySelector<HTMLElement>("[data-panel-toggle]")?.focus());
}
</script>

<template>
  <aside
    ref="panelEl"
    class="panel glass glass-sheet"
    :class="{ page, resizing: dragging }"
    :style="!page ? { width: `${panelWidth}px` } : undefined"
    :aria-label="t('上下文信息栏')"
  >
    <div
      v-if="!page"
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
    <header class="head">
      <div v-slide class="tabs" role="tablist" :aria-label="t('信息视图')">
        <button
          v-for="(tab, i) in tabs"
          :id="`panel-tab-${tab.key}`"
          :key="tab.key"
          ref="tabEls"
          role="tab"
          :aria-selected="ui.panelTab === tab.key"
          :aria-controls="`panel-${tab.key}`"
          :tabindex="ui.panelTab === tab.key ? 0 : -1"
          :class="{ on: ui.panelTab === tab.key }"
          @click="ui.panelTab = tab.key"
          @keydown="onTabKey($event, i)"
        >
          {{ t(tab.label) }}
        </button>
      </div>
      <button v-if="!page" class="quiet icon collapse" :title="t('收起信息栏')" :aria-label="t('收起信息栏')" @click="collapse">
        <Icon name="panel" :size="19" />
      </button>
    </header>

    <div ref="body" class="body" :class="{ 'copilot-body': ui.panelTab === 'assistant' }">
      <AssistantCopilotDrawer
        v-if="ui.panelTab === 'assistant'"
        id="panel-assistant"
        key="assistant"
        class="view"
        role="tabpanel"
        aria-labelledby="panel-tab-assistant"
      />
      <PanelOverview
        v-else-if="ui.panelTab === 'overview'"
        id="panel-overview"
        key="overview"
        class="view"
        role="tabpanel"
        aria-labelledby="panel-tab-overview"
      />
      <p
        v-else-if="ui.route === 'files' && ui.view === 'all' && ui.scope === 'accounts'"
        id="panel-details"
        class="view"
        role="tabpanel"
        aria-labelledby="panel-tab-details"
      >
        {{ t("汇集各账号的文件，云盘仍分别管理") }}
      </p>
      <PanelDetails v-else id="panel-details" key="details" class="view" role="tabpanel" aria-labelledby="panel-tab-details" />
    </div>

    <footer v-if="ui.panelTab !== 'assistant'" class="foot">
      <Icon name="folder" :size="14" />
      <span>{{ caption }}</span>
    </footer>
  </aside>
</template>

<style scoped>
/* The information column uses a quiet reading surface beside the file list. */
.panel {
  position: relative;
  flex: none;
  width: 264px;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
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
  .panel {
    background: var(--canvas);
  }
}

/* The Info page under 960px: the workspace's whole width. */
.panel.page {
  flex: 1;
  width: auto;
  min-width: 0;
}

.head {
  flex: none;
  min-height: 56px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 8px 8px 8px 12px;
  border-bottom: 1px solid var(--line);
}

.tabs {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 2px;
  overflow-x: auto;
  scrollbar-width: none;
}

.tabs::-webkit-scrollbar {
  display: none;
}

.collapse {
  flex: none;
}

.tabs button {
  flex: none;
  min-height: 40px;
  padding: 0 10px;
  border-color: transparent;
  background: transparent;
  color: var(--fg-dim);
  font-size: 14px;
  font-weight: 500;
}

.tabs::before {
  background: var(--glass-control);
  border: 1px solid transparent;
  box-shadow: none;
}

.tabs button.on {
  color: var(--fg);
  font-weight: 600;
  background: transparent;
  border-color: transparent;
}

.collapse {
  flex: none;
  width: 40px;
  height: 40px;
  min-height: 40px;
}

/* The views switch in place, with no animation: a fade held at its first
   frame — WebKit holds animations in a
   window it is not drawing — left the column's middle blank under its
   tabs. */
.body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  padding: 16px;
}

.body.copilot-body {
  overflow: hidden;
  padding: 0;
  display: flex;
  flex-direction: column;
}

.page .body > .view {
  max-width: 420px;
  margin: 0 auto;
}

.page .body.copilot-body > .view {
  max-width: none;
  margin: 0;
}

.foot {
  flex: none;
  height: 40px;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 0 16px;
  border-top: 1px solid var(--line);
  font-size: 12px;
  color: var(--fg-dim);
}

.foot span {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.page .foot {
  justify-content: center;
}
</style>
