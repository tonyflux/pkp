<script setup lang="ts">
// AffectUI Clean conversation turn: neutral hairline user bubble, 3×3 AgentPixelMark,
// unframed AssistantToolTrace + Markdown prose, inline Approval/Result cards, and Message Actions.
import { computed, onBeforeUpdate, onUpdated, ref } from "vue";
import { Browser } from "@wailsio/runtime";
import AgentPixelMark from "./AgentPixelMark.vue";
import AssistantApprovalCard from "./AssistantApprovalCard.vue";
import AssistantCard from "./AssistantCard.vue";
import AssistantCopyButton from "./AssistantCopyButton.vue";
import AssistantLinkPreviews from "./AssistantLinkPreviews.vue";
import AssistantSearchResults from "./AssistantSearchResults.vue";
import AssistantToolTrace from "./AssistantToolTrace.vue";
import Icon from "./Icon.vue";
import MarkdownDoc from "./MarkdownDoc";
import Orbit from "./Orbit.vue";
import { indexBlocked, type AssistantScope, type Card, type SearchResultGroup, type StatsCard, type Trace, type Turn } from "../agent";
import { t } from "../i18n";
import { extractPreviewLinks } from "../linkpreview";
import { presentSearchGroups } from "../assistantresults";
import { linkTarget, parseMarkdown, plainText } from "../markdown";
import { aiSettings, assistant, assistantScopeLabel, drive, indexReady, indexText, notify, openAISettings, retryTurn } from "../store";

const props = defineProps<{
  turnId: string;
  user: string;
  scope?: AssistantScope;
  text: string;
  traces: readonly Trace[];
  cards: readonly Card[];
  resultGroups?: readonly SearchResultGroup[];
  turn: Turn | null;
  initial: string;
  numbers: Record<string, number>;
  retry?: boolean;
  compact?: boolean;
}>();

const live = computed(() => !props.turn);
const indexRetry = computed(() => !!props.retry && !!props.turn && indexBlocked(props.turn));
const traceShowsFailedStep = computed(() => props.traces.some((step) => step.state === "failed"));

const blocks = computed(() => {
  const parsed = parseMarkdown(props.text).blocks;
  if (live.value) return parsed;
  const rows = presentSearchGroups(props.cards, props.resultGroups, false).flatMap((group) => group.card.rows);
  const names = new Set(rows.map((row) => row.name));
  return parsed.filter((block) => {
    if (block.t !== "table" || !block.rows.length || !names.size) return true;
    return !block.rows.every((row) => row.some((cell) => names.has(plainText(cell).trim())));
  });
});
const hasTrailing = computed(() => props.cards.length > 0 && !live.value && blocks.value.length > 1 && blocks.value.at(-1)?.t === "p");
const leading = computed(() => (hasTrailing.value ? blocks.value.slice(0, -1) : blocks.value));
const trailing = computed(() => (hasTrailing.value ? blocks.value.slice(-1) : []));
const previewLinks = computed(() => {
  if (live.value) return [];
  const cardUrls = props.cards.flatMap((c) => (c.kind === "offline" ? c.urls : []));
  return extractPreviewLinks(props.text, cardUrls);
});
const content = ref<HTMLElement | null>(null);

let selected: { anchor: Node; anchorOffset: number; focus: Node; focusOffset: number } | null = null;
onBeforeUpdate(() => {
  selected = null;
  const selection = window.getSelection();
  if (!selection || selection.isCollapsed || !selection.anchorNode || !selection.focusNode) return;
  if (!content.value?.contains(selection.anchorNode) && !content.value?.contains(selection.focusNode)) return;
  selected = {
    anchor: selection.anchorNode,
    anchorOffset: selection.anchorOffset,
    focus: selection.focusNode,
    focusOffset: selection.focusOffset,
  };
});
onUpdated(() => {
  const saved = selected;
  selected = null;
  if (!saved || !saved.anchor.isConnected || !saved.focus.isConnected) return;
  const length = (node: Node) => (node.nodeType === Node.TEXT_NODE ? node.textContent!.length : node.childNodes.length);
  const selection = window.getSelection();
  if (
    !selection ||
    (selection.anchorNode === saved.anchor &&
      selection.anchorOffset === saved.anchorOffset &&
      selection.focusNode === saved.focus &&
      selection.focusOffset === saved.focusOffset)
  ) {
    return;
  }
  selection.setBaseAndExtent(
    saved.anchor,
    Math.min(saved.anchorOffset, length(saved.anchor)),
    saved.focus,
    Math.min(saved.focusOffset, length(saved.focus)),
  );
});

function followLink(href: string) {
  if (!linkTarget(href)) return;
  if (href.startsWith("#")) {
    let anchor = href.slice(1);
    try {
      anchor = decodeURIComponent(anchor);
    } catch {
      // Malformed escape is looked up as written.
    }
    content.value?.querySelector<HTMLElement>(`[data-anchor="${CSS.escape(anchor.toLowerCase())}"]`)?.scrollIntoView({ block: "nearest", behavior: "auto" });
    return;
  }
  void Browser.OpenURL(href).catch((err: unknown) =>
    notify(t("无法打开链接：{error}", { error: err instanceof Error ? err.message : String(err) }), "error"),
  );
}

const ending = computed(() => {
  const done = props.turn;
  if (!done) return null;
  if (done.error) return { tone: "error", text: done.error };
  if (done.denied || done.stop === "denied") return { tone: "info", text: done.notice || t("未发送：保留本地结果") };
  if (done.notice) return { tone: done.stop === "cancel" ? "info" : "warning", text: done.notice };
  if (!(done.text ?? props.text).trim() && !(done.cards ?? props.cards).length && !(done.traces ?? props.traces).length) {
    return { tone: "warning", text: t("模型未返回任何内容，请点击重试或换个问法。") };
  }
  return null;
});

function isApprovalCard(card: Card): boolean {
  return card.kind === "plan" || card.kind === "operation" || card.kind === "offline" || card.kind === "download" || card.kind === "share";
}

const hasPlan = computed(() => props.cards.some((card) => card.kind === "plan"));

const uniqueStatsCards = computed<StatsCard[]>(() => {
  const byKey = new Map<string, StatsCard>();
  for (const card of props.cards) {
    if (card.kind !== "stats") continue;
    const key = card.folderId || card.path || "__root__";
    const existing = byKey.get(key);
    if (!existing || (!existing.stats && card.stats)) byKey.set(key, card);
  }
  return [...byKey.values()];
});

const primaryStatsCard = computed<StatsCard | null>(() => {
  if (hasPlan.value || !uniqueStatsCards.value.length) return null;
  const depth = (c: StatsCard) => (c.path ? c.path.split("/").filter(Boolean).length : 0);
  return uniqueStatsCards.value.reduce((best, cur) => (depth(cur) < depth(best) ? cur : best));
});

const extraStatsCards = computed<StatsCard[]>(() => {
  if (!primaryStatsCard.value) return [];
  return uniqueStatsCards.value.filter((card) => card !== primaryStatsCard.value);
});

const shown = computed(() =>
  props.cards.filter((card) => {
    if (card.kind === "files") return !hasPlan.value && card.query == null;
    if (card.kind === "stats") return !hasPlan.value && card === primaryStatsCard.value;
    return true;
  }),
);
</script>

<template>
  <div class="ai-turn" :class="{ live, compact }" :data-turn="turnId">
    <div v-if="user" class="user-turn">
      <span class="bubble">
        <span>{{ user }}</span>
        <small v-if="scope" class="request-scope">{{ t("范围：{name}", { name: assistantScopeLabel(scope) }) }}</small>
      </span>
      <b v-if="!compact" class="avatar" aria-hidden="true">{{ initial }}</b>
    </div>

    <article class="assistant-turn" :aria-busy="live">
      <span v-if="!compact" class="mark" aria-hidden="true">
        <AgentPixelMark :active="live" :tone="turn?.error ? 'danger' : 'info'" />
      </span>

      <div ref="content" class="content">
        <AssistantToolTrace
          :traces="traces"
          :live="live"
          :has-streaming-text="leading.length > 0"
          :can-retry="!!retry"
          :index-blocked="indexRetry"
          :model-label="aiSettings.value?.model ?? ''"
          @retry="retryTurn(turnId)"
        />

        <MarkdownDoc v-if="leading.length" class="answer" :blocks="leading" @link="followLink">
          <template #code="{ code, language }">
            <div class="answer-code">
              <div class="code-toolbar"><span>{{ language }}</span><AssistantCopyButton :text="code" :label="t('复制代码')" /></div>
              <pre class="md-code"><code>{{ code }}</code></pre>
            </div>
          </template>
        </MarkdownDoc>
        <span v-if="live && leading.length" class="caret" aria-hidden="true" />

        <AssistantLinkPreviews v-if="!live && previewLinks.length" :links="previewLinks" :compact="compact" />

        <!-- Inline MCP Approval inside the live turn -->
        <AssistantApprovalCard
          v-if="live && assistant.externalApproval"
          :turn-id="turnId"
          :mcp-approval="assistant.externalApproval"
          :compact="compact"
        />

        <AssistantSearchResults :cards="cards" :result-groups="resultGroups" :live="live" :turn-id="turnId" />

        <template v-for="c in shown" :key="c.id">
          <AssistantApprovalCard
            v-if="isApprovalCard(c)"
            :card="c"
            :turn-id="turnId"
            :number="numbers[c.id]"
            :live="live"
            :compact="compact"
          />
          <AssistantCard
            v-else
            :card="c"
            :turn-id="turnId"
            :number="numbers[c.id] ?? 1"
            :live="live"
            :extra-stats="c.kind === 'stats' ? extraStatsCards : undefined"
          />
        </template>

        <MarkdownDoc v-if="trailing.length" class="answer after" :blocks="trailing" @link="followLink" />

        <div v-if="indexRetry && !traceShowsFailedStep" class="index-retry" role="status" aria-live="polite">
          <Icon v-if="indexReady" name="check" :size="16" />
          <Orbit v-else :size="16" />
          <div class="index-copy">
            <strong>{{ indexReady ? t("索引已就绪") : t("正在建立索引") }}</strong>
            <span>{{ indexReady ? t("现在可以使用原来的问题和范围重新查询。") : t("当前暂时无法搜索文件。请等待索引完成后点击“重试原问题”，无需重新输入。") }}</span>
            <small v-if="drive.indexProgress">{{ indexText(drive.indexProgress) }}</small>
          </div>
          <button class="pri-btn" type="button" :disabled="!indexReady" @click="retryTurn(turnId)">{{ t("重试原问题") }}</button>
        </div>

        <p v-if="ending" class="ending" :class="ending.tone">
          {{ ending.text }}
          <button v-if="retry && !indexRetry" type="button" class="retry" @click="retryTurn(turnId)"><Icon name="restore" :size="12" />{{ t("重试") }}</button>
        </p>

        <p v-if="turn?.stop === 'budget'" class="ending info">
          {{ t("可在「AI 设置」中调高单个对话上限或开启不限制，将于下一轮生效（费用仍按实际用量结算）。") }}
          <button type="button" class="retry" @click="openAISettings()">{{ t("前往 AI 设置") }}<Icon name="arrowRight" :size="12" /></button>
        </p>

        <p v-if="turn?.modeNote" class="ending info">{{ turn.modeNote }}</p>

        <footer v-if="!live && text.trim()" class="answer-footer">
          <AssistantCopyButton :text="text" :label="t('复制回答')" />
        </footer>
      </div>
    </article>
  </div>
</template>

<style scoped>
.ai-turn { margin-bottom: 22px; }
.ai-turn.compact { margin-bottom: 16px; }

.user-turn {
  display: flex;
  align-items: flex-end;
  justify-content: flex-end;
  gap: 8px;
  margin: 0 0 18px;
}
.ai-turn.compact .user-turn { margin-bottom: 12px; }

.bubble {
  max-width: 82%;
  box-sizing: border-box;
  padding: 9px 13px;
  border-radius: 12px 12px 4px 12px;
  background: var(--aui-subtle-hover);
  border: 1px solid var(--line);
  font-size: 13px;
  line-height: 1.55;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  -webkit-user-select: text;
  user-select: text;
  --default-contextmenu: show;
}
.ai-turn.compact .bubble { max-width: 100%; padding: 7px 10px; font-size: 12px; }

.request-scope { display: block; margin-top: 4px; font-size: 10.5px; color: var(--fg-dim); }

.avatar {
  display: grid;
  place-items: center;
  flex: none;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  background: var(--aui-subtle-hover);
  border: 1px solid var(--line);
  color: var(--fg);
  font-size: 10.5px;
}

.assistant-turn { display: flex; align-items: flex-start; gap: 11px; }
.mark { display: grid; place-items: center; flex: none; width: 22px; height: 22px; margin-top: 2px; }

.content { flex: 1; min-width: 0; }
.say { margin: 0 0 8px; font-size: 13px; line-height: 1.7; white-space: pre-wrap; overflow-wrap: anywhere; }
.answer.after { margin-top: 12px; }
.answer { font-size: 13.5px; line-height: 1.7; overflow-wrap: anywhere; -webkit-user-select: text; user-select: text; --default-contextmenu: show; }
.ai-turn.compact .answer { font-size: 12.5px; line-height: 1.6; }

.answer :deep(p) { margin: 0 0 8px; white-space: pre-wrap; }
.answer :deep(h1), .answer :deep(h2), .answer :deep(h3) { margin: 12px 0 6px; font-size: 1.04em; line-height: 1.45; }
.answer :deep(> :first-child) { margin-top: 0; }
.answer :deep(ul), .answer :deep(ol) { margin: 6px 0 10px; padding-left: 18px; }
.answer :deep(li) { margin: 3px 0; }
.answer :deep(blockquote) { margin: 8px 0; padding: 2px 10px; border-left: 2px solid var(--aui-ring-strong); color: var(--fg-dim); }
.answer :deep(a) { color: var(--aui-info); text-decoration: underline; text-underline-offset: 3px; }
.answer :deep(code) { padding: 1.5px 4px; border-radius: 4px; background: var(--aui-subtle-hover); font-family: var(--font-mono, monospace); font-size: 0.9em; }

.answer-code {
  margin: 10px 0;
  border-radius: var(--aui-r-lg);
  background: var(--aui-tray);
  box-shadow: 0 0 0 0.5px var(--aui-ring);
  overflow: hidden;
}
.code-toolbar { display: flex; align-items: center; justify-content: space-between; padding: 5px 10px; border-bottom: 0.5px solid var(--line); color: var(--fg-dim); font-family: var(--font-mono, monospace); font-size: 10.5px; }
.answer :deep(.md-code) { margin: 0; padding: 10px; overflow-x: auto; white-space: pre; line-height: 1.55; }
.answer :deep(.md-code code) { padding: 0; background: none; }
.answer :deep(.md-table) { margin: 10px 0; overflow-x: auto; }
.answer :deep(table) { border-collapse: collapse; font-size: 12px; }
.answer :deep(th), .answer :deep(td) { padding: 5px 9px; border: 0.5px solid var(--line); }
.answer :deep(th) { background: var(--aui-subtle); }

.thinking { display: flex; align-items: center; gap: 7px; color: var(--fg-dim); }
.caret { display: inline-block; width: 2px; height: 1em; margin-left: 2px; vertical-align: -0.15em; background: var(--aui-info); animation: blink 1s steps(1) infinite; }
@keyframes blink { 50% { opacity: 0; } }

.ending { margin: 8px 0 0; font-size: 12px; line-height: 1.6; color: var(--fg-dim); overflow-wrap: anywhere; }
.ending.warning { color: var(--aui-warn); }
.ending.error { color: var(--aui-danger); }

.index-retry {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin: 10px 0;
  padding: 10px 12px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
  font-size: 12px;
}
.index-copy { flex: 1 1 200px; min-width: 0; }
.index-copy strong, .index-copy span, .index-copy small { display: block; }
.index-copy span, .index-copy small { color: var(--fg-dim); }
.pri-btn { min-height: 0; height: 28px; padding: 0 12px; border: 0; border-radius: var(--aui-r-md); background: var(--aui-primary); color: var(--aui-on-primary); font-size: 11.5px; font-weight: 560; }
.pri-btn:disabled { opacity: 0.45; }

.retry {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 0;
  height: 24px;
  margin-left: 6px;
  padding: 0 9px;
  border: 0;
  border-radius: var(--aui-r-sm);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  font-size: 11.5px;
  color: var(--fg);
}

.answer-footer { margin-top: 8px; }

@media (prefers-reduced-motion: reduce) {
  .caret { animation: none; }
}
</style>
