<script setup lang="ts">
// AffectUI Clean × PKP Glass Conversation View:
// Sticky hairline navigation bar, conversation switcher, interactive Context Window
// 40-cell popover, pinned scroll thread, and slide-over Plan Review Drawer.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import AgentPixelMark from "./AgentPixelMark.vue";
import AssistantPlan from "./AssistantPlan.vue";
import AssistantTurn from "./AssistantTurn.vue";
import Icon from "./Icon.vue";
import type { Card } from "../agent";
import { formatTokens } from "../aiprompt";
import { useOutsideClick } from "../dom";
import { stamp } from "../format";
import { t } from "../i18n";
import {
  accountName,
  assistant,
  assistantHome,
  closePlanDrawer,
  newConversation,
  openAISettings,
  openConversation,
  retryTurnId,
} from "../store";

const conversation = computed(() => assistant.conversation);
const turns = computed(() => conversation.value?.turns ?? []);
const live = computed(() => {
  const l = assistant.live;
  return l && !turns.value.some((turn) => turn.id === l.turnId) ? { ...l, id: l.turnId } : null;
});
const exchanges = computed(() => (live.value ? [...turns.value, live.value] : turns.value));

const account = computed(() => accountName(assistant.account));
const initial = computed(() => Array.from(account.value)[0] ?? t("我"));
const title = computed(() => conversation.value?.title || turns.value[0]?.user || live.value?.user || t("新的对话"));

const planCards = computed(() => {
  const all: Card[] = [];
  for (const turn of turns.value) all.push(...turn.cards);
  if (live.value) all.push(...live.value.cards);
  return all.filter((c) => c.kind === "plan");
});
const numbers = computed(() => Object.fromEntries(planCards.value.map((c, i) => [c.id, i + 1])));
const usage = computed(() => conversation.value?.usage ?? null);

/* ---------- Context Window 40-Cell Grid Popover ---------- */
const ctxId = useId();
const ctxOpen = ref(false);
useOutsideClick(`[data-ctx-pop="${ctxId}"]`, () => ctxOpen.value, () => {
  ctxOpen.value = false;
});

const usagePct = computed(() => {
  const u = usage.value;
  if (!u || u.used <= 0) return 0;
  if (!u.limit || u.limit <= 0) return 24;
  return Math.min(100, Math.max(4, Math.round((u.used / u.limit) * 100)));
});

const ctxCells = computed(() => {
  const filled = Math.round((usagePct.value / 100) * 40);
  const sysCount = Math.min(filled, 5);
  const fileCount = Math.max(0, Math.round((filled - sysCount) * 0.55));
  return Array.from({ length: 40 }, (_, i) => {
    if (i < sysCount) return "sys";
    if (i < sysCount + fileCount) return "files";
    if (i < filled) return "chat";
    return "free";
  });
});

/* ---------- Quick Conversation Switcher ---------- */
const switchOpen = ref(false);
const busy = computed(() => !!assistant.busy || !!assistant.live || assistant.running || !!assistant.consent || !!assistant.connect);
useOutsideClick(".switch-wrap", () => switchOpen.value, () => {
  switchOpen.value = false;
});

function pickConversation(id: string) {
  switchOpen.value = false;
  if (id !== conversation.value?.id) void openConversation(id);
}

function startFresh() {
  switchOpen.value = false;
  newConversation();
}

const scrimDown = ref(false);

function onKey(e: KeyboardEvent) {
  if (e.defaultPrevented || e.key !== "Escape") return;
  let handled = false;
  if (ctxOpen.value) {
    ctxOpen.value = false;
    handled = true;
  }
  if (switchOpen.value) {
    switchOpen.value = false;
    handled = true;
  }
  if (assistant.planDrawer && !assistant.running && !assistant.confirming) {
    closePlanDrawer();
    handled = true;
  }
  if (handled) {
    e.preventDefault();
    e.stopPropagation();
  }
}

/* ---------- Scroll Pinning ---------- */
const scroller = ref<HTMLElement | null>(null);
const pinned = ref(true);
let selecting = false;
let outer: HTMLElement | null = null;
let observer: ResizeObserver | null = null;

function scrollRegion() {
  const el = scroller.value;
  return el && getComputedStyle(el).overflowY === "visible" ? outer : el;
}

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
  const el = scrollRegion();
  if (el && !selecting) pinned.value = !hasSelection() && el.scrollHeight - el.scrollTop - el.clientHeight < 80;
}

function onPointerDown(event: PointerEvent) {
  if (event.button !== 0 || !(event.target instanceof Element) || event.target.closest("button, a, input, textarea, select")) return;
  selecting = true;
}

function onPointerUp() {
  selecting = false;
  onSelection();
}

async function follow() {
  await nextTick();
  const el = scrollRegion();
  if (hasSelection()) pinned.value = false;
  if (el && pinned.value && !selecting) el.scrollTop = el.scrollHeight;
}

function latest() {
  if (hasSelection()) window.getSelection()?.removeAllRanges();
  pinned.value = true;
  void follow();
}

watch(
  () => [turns.value.length, live.value?.turnId, live.value?.text.length, live.value?.traces.length, live.value?.cards.length],
  () => void follow(),
);
watch(
  () => conversation.value?.id,
  () => {
    pinned.value = true;
    ctxOpen.value = false;
    void follow();
  },
);

onMounted(() => {
  outer = scroller.value?.closest<HTMLElement>(".assistant") ?? null;
  outer?.addEventListener("scroll", onScroll, { passive: true });
  document.addEventListener("selectionchange", onSelection);
  document.addEventListener("pointerup", onPointerUp);
  document.addEventListener("pointercancel", onPointerUp);
  window.addEventListener("keydown", onKey);
  observer = new ResizeObserver(() => void follow());
  if (scroller.value) observer.observe(scroller.value);
  if (scroller.value?.firstElementChild) observer.observe(scroller.value.firstElementChild);
  if (outer) observer.observe(outer);
  void follow();
});

onBeforeUnmount(() => {
  outer?.removeEventListener("scroll", onScroll);
  document.removeEventListener("selectionchange", onSelection);
  document.removeEventListener("pointerup", onPointerUp);
  document.removeEventListener("pointercancel", onPointerUp);
  window.removeEventListener("keydown", onKey);
  observer?.disconnect();
});
</script>

<template>
  <div class="ai-chat">
    <div class="chat-nav">
      <button class="back" type="button" :disabled="busy" @click="assistantHome()">
        <Icon name="chevronLeft" :size="14" />
        {{ t("返回首页") }}
      </button>

      <div class="switch-wrap">
        <button
          type="button"
          class="switch-btn"
          :disabled="busy"
          :aria-expanded="switchOpen"
          aria-haspopup="listbox"
          @click="switchOpen = !switchOpen"
        >
          <AgentPixelMark :active="!!live" size="sm" />
          <span>{{ title }}</span>
          <Icon name="chevronDown" :size="12" />
        </button>

        <div v-if="switchOpen" class="switch-pop" role="listbox" :aria-label="t('切换最近对话')">
          <button type="button" class="pop-new" @click="startFresh">
            <Icon name="plus" :size="13" />
            <span>{{ t("新建对话") }}</span>
          </button>
          <button
            v-for="c in assistant.conversations.slice(0, 8)"
            :key="c.id"
            type="button"
            class="pop-item"
            :class="{ active: c.id === conversation?.id }"
            role="option"
            :aria-selected="c.id === conversation?.id"
            @click="pickConversation(c.id)"
          >
            <strong>{{ c.title || t("未命名的对话") }}</strong>
            <small>{{ stamp(c.updatedAt, "") }} · {{ t("{n} 轮", { n: c.turns }) }}</small>
          </button>
        </div>
      </div>

      <div v-if="usage && usage.used > 0" class="ctx-wrap" :data-ctx-pop="ctxId">
        <button
          type="button"
          class="token-pill tnum"
          :aria-expanded="ctxOpen"
          aria-haspopup="dialog"
          @click="ctxOpen = !ctxOpen"
        >
          <span class="dot" />
          <span>{{ formatTokens(usage.used) }}<template v-if="usage.limit"> / {{ formatTokens(usage.limit) }}</template></span>
          <Icon name="chevronDown" :size="11" />
        </button>

        <div v-if="ctxOpen" class="ctx-pop" role="dialog" :aria-label="t('对话上下文额度')">
          <div class="ctx-head">
            <strong>{{ t("对话上下文额度") }}</strong>
            <span class="tnum">{{ usage.limit ? `${usagePct}%` : formatTokens(usage.used) }}</span>
          </div>
          <div class="aui-prog-track"><div class="aui-prog-fill" :style="{ width: `${usagePct}%` }" /></div>
          <div class="ctx-grid" aria-hidden="true">
            <i v-for="(kind, idx) in ctxCells" :key="idx" :class="kind" />
          </div>
          <div class="ctx-foot">
            <span>{{ t("已用 {used}", { used: formatTokens(usage.used) }) }}<template v-if="usage.limit"> / {{ formatTokens(usage.limit) }}</template></span>
            <button type="button" class="ctx-settings" @click="ctxOpen = false; openAISettings()">{{ t("前往 AI 设置") }}</button>
          </div>
        </div>
      </div>
    </div>

    <div ref="scroller" class="chat-scroll" @scroll.passive="onScroll" @pointerdown="onPointerDown">
      <div class="chat-inner">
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
          :initial="initial"
          :numbers="numbers"
          :retry="turn.id === retryTurnId"
        />

        <p v-if="!turns.length && !live" class="empty">
          {{ t("输入要查找的内容或整理需求；按 / 查看指令，按 @ 指定范围。") }}
        </p>
      </div>
    </div>

    <div v-if="!pinned" class="latest-dock">
      <button class="latest" type="button" @click="latest"><Icon name="chevronDown" :size="13" />{{ t("回到最新") }}</button>
    </div>

    <!-- Slide-over Plan Review Drawer -->
    <div
      v-if="assistant.planDrawer && assistant.plan"
      class="plan-drawer-scrim"
      @pointerdown.self="scrimDown = true"
      @pointercancel="scrimDown = false"
      @click.self="if (scrimDown) closePlanDrawer(); scrimDown = false"
    >
      <aside class="plan-drawer" :aria-label="t('完整整理方案')">
        <header class="drawer-head">
          <strong>{{ t("审阅完整方案") }}</strong>
          <button type="button" class="quiet icon" :disabled="assistant.running" :aria-label="t('关闭')" @click="closePlanDrawer()">
            <Icon name="close" :size="15" />
          </button>
        </header>
        <div class="drawer-body">
          <AssistantPlan />
        </div>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.ai-chat { position: relative; flex: 1; min-height: 0; display: flex; flex-direction: column; }

.chat-nav {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  width: min(860px, calc(100% - 56px));
  margin: 10px auto 4px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--line);
}

.back {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 0;
  height: 28px;
  padding: 0 9px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: transparent;
  font-size: 12px;
  color: var(--fg-dim);
}
.back:hover:not(:disabled) { background: var(--aui-subtle); color: var(--fg); }

.switch-wrap { position: relative; flex: 1; min-width: 0; }

.switch-btn {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  max-width: 100%;
  min-height: 0;
  height: 28px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  font-size: 12px;
  font-weight: 560;
}
.switch-btn:hover:not(:disabled) { background: var(--aui-subtle-hover); }
.switch-btn span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.switch-pop {
  position: absolute;
  top: calc(100% + 6px);
  left: 0;
  z-index: 30;
  width: 280px;
  max-height: 320px;
  overflow-y: auto;
  padding: 6px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
}

.pop-new,
.pop-item {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  width: 100%;
  min-height: 0;
  padding: 7px 9px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: transparent;
  text-align: left;
}
.pop-new {
  flex-direction: row;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--aui-info);
  border-bottom: 1px solid var(--line);
  border-radius: var(--aui-r-md) var(--aui-r-md) 0 0;
  margin-bottom: 4px;
}
.pop-new:hover, .pop-item:hover, .pop-item.active { background: var(--aui-subtle-hover); }
.pop-item strong { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 12px; font-weight: 560; }
.pop-item small { font-size: 10.5px; color: var(--fg-dim); }

.ctx-wrap { position: relative; flex: none; }

.token-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 0;
  height: 26px;
  padding: 0 10px;
  border: 0;
  border-radius: 999px;
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  font-family: var(--font-mono, monospace);
  font-size: 11px;
  color: var(--fg-dim);
}
.token-pill:hover { background: var(--aui-subtle-hover); color: var(--fg); }
.token-pill .dot { width: 6px; height: 6px; border-radius: 50%; background: var(--aui-info); }

.ctx-pop {
  position: absolute;
  top: calc(100% + 6px);
  right: 0;
  z-index: 35;
  width: 290px;
  padding: 11px 12px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
}

.ctx-head { display: flex; align-items: baseline; justify-content: space-between; margin-bottom: 7px; font-size: 11.5px; }
.ctx-head span { font-family: var(--font-mono, monospace); color: var(--fg-dim); }
.ctx-grid { display: grid; grid-template-columns: repeat(10, 1fr); gap: 3px; margin: 9px 0; }
.ctx-grid i { display: block; height: 8px; border-radius: 2px; background: var(--aui-subtle-hover); }
.ctx-grid i.sys { background: var(--aui-violet); opacity: 0.85; }
.ctx-grid i.files { background: var(--aui-info); opacity: 0.88; }
.ctx-grid i.chat { background: var(--aui-ok); opacity: 0.85; }
.ctx-foot { display: flex; align-items: center; justify-content: space-between; font-size: 11px; color: var(--fg-dim); }
.ctx-settings { min-height: 0; border: 0; background: transparent; padding: 3px 7px; border-radius: var(--aui-r-sm); font-size: 11px; color: var(--aui-info); }
.ctx-settings:hover { background: var(--aui-info-bg); }

.chat-scroll { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; scrollbar-width: thin; }
.chat-inner { width: min(860px, calc(100% - 56px)); margin: 0 auto; padding: 12px 0 24px; }
.empty { margin: 0; font-size: 13px; line-height: 1.7; color: var(--fg-dim); }

.latest-dock { position: absolute; bottom: 12px; inset-inline: 0; display: flex; justify-content: center; pointer-events: none; }
.latest {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 0;
  height: 30px;
  padding: 0 12px;
  border: 0;
  border-radius: 999px;
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
  color: var(--fg);
  font-size: 11.5px;
  pointer-events: auto;
}

.plan-drawer-scrim { position: absolute; inset: 0; z-index: 50; display: flex; justify-content: flex-end; background: var(--scrim); }
.plan-drawer {
  width: min(680px, 92%);
  height: 100%;
  display: flex;
  flex-direction: column;
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
}
.drawer-head { flex: none; display: flex; align-items: center; justify-content: space-between; padding: 10px 16px; border-bottom: 0.5px solid var(--line); font-size: 13px; }
.drawer-body { flex: 1; min-height: 0; display: flex; flex-direction: column; }

@media (max-width: 959px) {
  .chat-nav,
  .chat-inner { width: min(860px, calc(100% - 36px)); }
}

@media (max-width: 550px) {
  .chat-nav,
  .chat-inner { width: calc(100% - 24px); }
  .chat-scroll { flex: none; overflow: visible; }
  .ctx-wrap { display: none; }
}
</style>
