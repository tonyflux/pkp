<script setup lang="ts">
// What floats over the bottom corner, and only while there is something to
// say: a notice, a shortcut export, or an index still being built (first
// build, or Rebuild Index after it cleared the index).
// The weekly re-check walks an index that already answers, so
// it stays off the page (Settings shows it). Counts live on the file canvas's
// foot and transfers in the Overview, so the corner is otherwise left
// to the page.
//
// A notice that something worked, or is under way, leaves by itself once
// there has been time to read it, but not from under the pointer or while
// its close button has focus. A failure stays until it is closed: this is
// the only place it is told.
//
// The first build of a big drive takes many minutes: after a few seconds
// its pill folds to the spinning glyph, opening again under the pointer or
// focus; a click folds it at once.
import { computed, onBeforeUnmount, ref, watch } from "vue";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";
import { cleanup, dismiss, drive, indexText, ui } from "../store";
import { fileTasks } from "../filetasks";
import { cancelShortcutExport } from "../shortcut-export";
import { t } from "../i18n";

// The compact playback bar and the file-task strip are rows under the canvas:
// the pill stays over the canvas's corner, above both, never over their
// controls.
defineProps<{ aboveBar?: boolean }>();

const building = computed(() => drive.indexProgress?.phase === "full" && !drive.indexProgress.ready);
// A live export isn't a timed notice. Keep it visible even if another notice arrives.
const shortcuts = computed(() => {
  const task = ui.shortcutExport;
  if (!task?.id) return "";
  return task.total === 1 ? t("正在创建快捷方式…") : t("正在创建快捷方式 · {done} / {total}", { done: task.done, total: task.total });
});
// A hidden receipt no longer occupies a row in the stack.
const tasksUp = computed(() => fileTasks.visible && fileTasks.items.length > 0);
const tasksExpanded = computed(() => tasksUp.value && fileTasks.open);
// Leave room for the file count and up to two rows of batch actions.
const selecting = computed(() => ui.route === "files" && drive.picked.length > 1);
const lifted = computed(() => ui.route === "cleanup" && cleanup[cleanup.tab].stage === "result");

const pill = ref<HTMLElement>();
let timer: number | undefined;

// 4s, and 0.1s more for each character, up to 10s. Leaving the pill starts
// the time over.
function arm() {
  window.clearTimeout(timer);
  if (!ui.message || ui.messageTone === "error") return;
  timer = window.setTimeout(() => {
    if (!pill.value?.matches(":hover, :focus-within")) dismiss();
  }, Math.min(10_000, 4_000 + 100 * ui.message.length));
}

// A notice that came while the pill was away (the immersive player) gets
// its time once the pill is back.
watch(() => ui.messageSerial, arm, { immediate: true });
onBeforeUnmount(() => {
  window.clearTimeout(timer);
  window.clearTimeout(foldTimer);
});

const folded = ref(false);
const peek = ref(false);
let foldTimer: number | undefined;
watch(
  building,
  (on) => {
    window.clearTimeout(foldTimer);
    folded.value = false;
    if (on) foldTimer = window.setTimeout(() => (folded.value = true), 5_000);
  },
  { immediate: true },
);
const progressOnly = computed(() => building.value && !ui.message && !shortcuts.value);
const mini = computed(() => progressOnly.value && folded.value && !peek.value);

function fold() {
  if (!progressOnly.value) return;
  window.clearTimeout(foldTimer);
  folded.value = true;
  peek.value = false;
}

function leave() {
  peek.value = false;
  arm();
}
</script>

<template>
  <div
    v-if="ui.message || shortcuts || building"
    ref="pill"
    class="pill glass"
    :class="{ alert: ui.message && ui.messageTone === 'error', lifted, selecting, 'above-bar': aboveBar, 'above-tasks': tasksUp, 'expanded-tasks': tasksExpanded, mini }"
    role="status"
    :tabindex="progressOnly ? 0 : undefined"
    :title="mini ? indexText(drive.indexProgress) : undefined"
    @mouseenter="peek = true"
    @mouseleave="leave"
    @focusin="peek = true"
    @focusout="leave"
    @click="fold"
  >
    <div v-if="ui.message" class="line" :class="{ alert: ui.messageTone === 'error' }">
      <span class="glyph">
        <Icon :name="ui.messageTone === 'error' ? 'alert' : 'info'" :size="18" />
      </span>
      <span class="text message">{{ ui.message }}</span>
      <button class="quiet icon" :title="t('关闭')" @keydown.stop @click="dismiss"><Icon name="close" :size="16" /></button>
    </div>
    <div v-if="shortcuts || !ui.message" class="line">
      <span class="glyph busy">
        <Icon name="transfer" :size="18" />
        <Orbit class="late" :size="18" :label="shortcuts || t('正在建立索引')" />
      </span>
      <span class="text" :class="{ message: shortcuts }">{{ shortcuts || indexText(drive.indexProgress) }}</span>
      <button v-if="shortcuts" class="working" :disabled="ui.shortcutExport?.stopping" @keydown.stop @click="cancelShortcutExport">
        {{ ui.shortcutExport?.stopping ? t('正在停止…') : t('取消') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
/* Over the content's bottom-right corner, clear of the window edge and bottom bars. */
.pill {
  /* What stands between the shell's foot and the canvas's: the compact
     playback bar (64px) and the stack's gap under it. */
  --foot: 0px;
  position: absolute;
  right: 20px;
  bottom: calc(20px + var(--foot));
  min-height: 50px;
  padding: 6px 8px;
  /* Half the one-line height: a single line is still a capsule, and a
     wrapped notice grows taller with the same corners. */
  border-radius: 25px;
  font-size: 15px;
  font-weight: 500;
  color: var(--fg);
  max-width: min(640px, calc(100% - 36px));
  z-index: 20;
}

.pill.alert {
  border-color: color-mix(in srgb, var(--danger) 45%, transparent);
}

.line {
  display: flex;
  align-items: center;
  gap: 14px;
  min-height: 36px;
}

.line.alert {
  color: var(--danger);
}

.line + .line {
  margin-top: 6px;
}

.pill.lifted {
  bottom: calc(112px + var(--foot));
}

.pill.selecting {
  bottom: calc(168px + var(--foot));
}

/* Expanded receipts can occupy up to 440px; keep notices off their controls. */
.pill.expanded-tasks {
  top: 112px;
  bottom: auto;
}

.pill.above-bar {
  --foot: 80px;
}

/* The task strip (collapsed about 52px) sits below the bar when both are up. */
.pill.above-tasks {
  --foot: 62px;
}

.pill.above-bar.above-tasks {
  --foot: 136px;
}

@media (max-width: 959px) {
  .pill.above-bar {
    --foot: 76px;
  }

  .pill.above-bar.above-tasks {
    --foot: 132px;
  }
}

/* At narrow widths the playback timeline moves to its own row. */
@media (max-width: 800px) {
  .pill.above-bar {
    --foot: 106px;
  }

  .pill.above-bar.above-tasks {
    --foot: 162px;
  }
}

/* Wrapped task strips have no fixed height; keep notices above their controls. */
@media (max-width: 680px) {
  .pill.above-tasks {
    top: 112px;
    bottom: auto;
  }
}

.text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding-right: 10px;
}

/* No trailing button: the text still needs the right-hand breathing room. */
.text:last-child {
  padding-right: 14px;
}

/* A notice names whole files and where they went, so it wraps instead of
   losing its end to the ellipsis. The block padding keeps one line within
   the 36px glyph, so the pill only grows once the text wraps. */
.message {
  padding-block: 7px;
  white-space: normal;
  overflow-wrap: anywhere;
}

/* The text gives way to a long notice; the round buttons never do. */
.line > button {
  flex: none;
  margin-left: auto;
  border-radius: 18px;
}

/* The glyph sits in a darker well cut into the pill, as in the mock. */
.glyph {
  display: grid;
  place-items: center;
  flex: none;
  width: 36px;
  height: 36px;
  border-radius: 50%;
  background: var(--glass-inset);
  box-shadow: inset 0 1px 2px rgba(0, 0, 0, 0.12);
}

.glyph > * {
  grid-area: 1 / 1;
}

/* Same 350ms as .late, so the icon leaves as the orbit arrives. */
.glyph > svg {
  transition: opacity 0.2s var(--ease) 0.35s;
}

.glyph.busy > svg {
  opacity: 0;
}

/* Folded: just the glyph, in a circle (6px all round, as the pill's height
   already has). The text stays for VoiceOver. */
.pill.mini {
  padding-inline: 6px;
}

.pill.mini .text {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  overflow: hidden;
  clip-path: inset(50%);
}
</style>
