<script setup lang="ts">
// PKP Native Glass Single-Card Composer:
// Clean glass card with textarea and a unified single-row toolbar (scope picker, / commands,
// @ mentions, per-turn extensions / autonomy, stop & send).
// Preserves all slash-menu and Teleported @-scope keyboard/a11y contracts.
import { computed, nextTick, onMounted, ref, useId, watch } from "vue";
import { SLASH_COMMANDS, type SlashCommandDef } from "../assistantux";
import { useAnchoredList, useOutsideClick } from "../dom";
import { t } from "../i18n";
import {
  accountName,
  assistant,
  assistantScopeLabel,
  cancelAssistantTask,
  currentId,
  drive,
  openAssistantFolderPicker,
  pickedEntries,
  setAssistantScope,
  submitComposer,
  ui,
} from "../store";
import AssistantAutonomy from "./AssistantAutonomy.vue";
import AssistantExtensions from "./AssistantExtensions.vue";
import Icon from "./Icon.vue";

const props = withDefaults(defineProps<{ compact?: boolean; inputId?: string }>(), {
  compact: false,
  inputId: "ai-prompt",
});

const busy = computed(
  () =>
    !!assistant.busy ||
    !!assistant.live ||
    assistant.running ||
    !!assistant.consent ||
    !!assistant.connect ||
    !!assistant.extensionFailure ||
    !!assistant.externalApproval,
);
const canSend = computed(() => !busy.value && !!assistant.prompt.trim());
const account = computed(() => accountName(currentId.value));
const currentFolder = computed(() => ui.view === "all" && ui.scope === "folder" && drive.trail.length > 0);

const placeholder = computed(() =>
  props.compact
    ? t("针对当前上下文提问，输入 / 查看指令…")
    : assistant.screen === "chat" && assistant.conversation?.turns.length
      ? t("继续对话，输入 / 查看快捷指令，@ 选择范围…")
      : t("找文件、清洗标题或按条件批量整理（输入 / 查看指令）…"),
);

const slashOpen = ref(false);
const slashActive = ref(0);
const slashMenu = ref<HTMLElement>();
const atOpen = ref(false);
const scopeId = useId();
const composer = ref<HTMLElement>();
const scopeMenu = ref<HTMLElement>();
const scopeActive = ref(0);
let scopeMention = false;
const { spot: scopeSpot, place: placeScope } = useAnchoredList(() => composer.value, scopeMenu, scopeMenu, atOpen, () => {
  atOpen.value = false;
});
useOutsideClick(`[data-assistant-scope="${scopeId}"]`, () => atOpen.value, () => {
  atOpen.value = false;
});
useOutsideClick(`[data-assistant-composer="${scopeId}"]`, () => slashOpen.value, () => {
  slashOpen.value = false;
});
const textarea = ref<HTMLTextAreaElement>();

const slashMatches = computed(() => {
  const query = assistant.prompt.startsWith("/") ? assistant.prompt.slice(1).trim().toLocaleLowerCase() : "";
  return SLASH_COMMANDS.filter((cmd) =>
    [cmd.command, ...(cmd.aliases ?? []), t(cmd.label), t(cmd.description)].some((text) =>
      text.toLocaleLowerCase().includes(query),
    ),
  );
});

const atOptions = computed(() => [
  { kind: "drive" as const, label: t("整个云盘"), note: account.value, disabled: false },
  {
    kind: "folder" as const,
    label: t("当前文件夹"),
    note: currentFolder.value ? drive.trail.map((c) => c.name).join(" / ") : t("当前没有可用的文件夹"),
    disabled: !currentFolder.value,
  },
  {
    kind: "selection" as const,
    label: t("文件页已选 {n} 项", { n: pickedEntries.value.length }),
    note: pickedEntries.value.length ? pickedEntries.value.slice(0, 2).map((e) => e.name).join("、") : t("请先在文件页选择项目"),
    disabled: !pickedEntries.value.length,
  },
  { kind: "browse" as const, label: t("选择其他文件夹"), note: t("浏览或搜索云盘文件夹"), disabled: false },
]);

async function showScope(mention = false) {
  if (busy.value) return;
  scopeMention = mention;
  slashOpen.value = false;
  scopeActive.value = 0;
  scopeSpot.placed = false;
  atOpen.value = true;
  await nextTick();
  if (atOpen.value) placeScope();
}

function toggleScope() {
  if (atOpen.value) atOpen.value = false;
  else void showScope(assistant.prompt.endsWith("@"));
  textarea.value?.focus({ preventScroll: true });
}

function resize() {
  const el = textarea.value;
  if (!el) return;
  el.style.height = "auto";
  el.style.height = `${Math.min(120, Math.max(24, el.scrollHeight))}px`;
}

onMounted(() => {
  if (assistant.prompt) void nextTick(resize);
});

watch(
  () => assistant.prompt,
  (val) => {
    void nextTick(resize);
    slashActive.value = 0;
    if (val.endsWith("@")) {
      void showScope(true);
    } else if (val.startsWith("/") && !val.includes("\n")) {
      slashOpen.value = true;
      atOpen.value = false;
    } else {
      slashOpen.value = false;
      atOpen.value = false;
    }
  },
);

function pickSlash(cmd: SlashCommandDef) {
  slashOpen.value = false;
  assistant.prompt = t(cmd.prompt);
  void nextTick(() => textarea.value?.focus());
}

function pickAt(kind: "drive" | "folder" | "selection" | "browse") {
  if (!currentId.value || busy.value || !atOptions.value.some((option) => option.kind === kind && !option.disabled)) return;
  atOpen.value = false;
  const prompt = assistant.prompt;
  const mention = scopeMention && prompt.endsWith("@");
  const finish = () => {
    if (mention && assistant.prompt === prompt) assistant.prompt = prompt.slice(0, -1);
    void nextTick(() => textarea.value?.focus({ preventScroll: true }));
  };
  if (kind === "browse") openAssistantFolderPicker(finish);
  else {
    setAssistantScope(kind);
    finish();
  }
}

function onKeydown(event: KeyboardEvent) {
  if (event.isComposing) return;
  if (event.key === "Escape" && (slashOpen.value || atOpen.value)) {
    slashOpen.value = false;
    atOpen.value = false;
    event.preventDefault();
    event.stopPropagation();
    return;
  }
  if (atOpen.value) {
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : -1;
      do {
        scopeActive.value = (scopeActive.value + step + atOptions.value.length) % atOptions.value.length;
      } while (atOptions.value[scopeActive.value].disabled);
      void nextTick(() => scopeMenu.value?.querySelectorAll<HTMLElement>('[role="option"]')[scopeActive.value]?.scrollIntoView?.({ block: "nearest" }));
      return;
    }
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      pickAt(atOptions.value[scopeActive.value].kind);
      return;
    }
  }
  if (slashOpen.value) {
    if ((event.key === "ArrowDown" || event.key === "ArrowUp") && slashMatches.value.length) {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : -1;
      slashActive.value = (slashActive.value + step + slashMatches.value.length) % slashMatches.value.length;
      void nextTick(() => slashMenu.value?.querySelectorAll<HTMLElement>('[role="option"]')[slashActive.value]?.scrollIntoView({ block: "nearest" }));
      return;
    }
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      const command = slashMatches.value[slashActive.value];
      if (command) pickSlash(command);
      return;
    }
  }
  if (event.key === "Enter" && !event.shiftKey && !event.metaKey && !event.ctrlKey) {
    event.preventDefault();
    submit();
  }
}

function submit() {
  slashOpen.value = false;
  atOpen.value = false;
  if (canSend.value) void submitComposer();
}
</script>

<template>
  <form ref="composer" class="ai-composer" :class="{ compact }" :data-assistant-composer="scopeId" :aria-busy="busy" @submit.prevent="submit">
    <!-- Slash Command Menu -->
    <div v-if="slashOpen" :id="`${inputId}-commands`" ref="slashMenu" class="float-menu" role="listbox" :aria-label="t('快捷指令')">
      <button
        v-for="(cmd, index) in slashMatches"
        :id="`${inputId}-command-${index}`"
        :key="cmd.command"
        type="button"
        class="menu-row"
        :class="{ active: index === slashActive }"
        role="option"
        :aria-selected="index === slashActive"
        @click="pickSlash(cmd)"
      >
        <span class="cmd-tag">{{ cmd.command }}</span>
        <span class="cmd-copy">
          <strong>{{ t(cmd.label) }}</strong>
          <small>{{ t(cmd.description) }}</small>
        </span>
      </button>
      <p v-if="!slashMatches.length" class="menu-empty" role="status">{{ t("没有匹配的快捷指令") }}</p>
    </div>

    <!-- @ Scope Mention Menu -->
    <Teleport to="body">
      <div
        v-if="atOpen"
        :id="`${inputId}-scopes`"
        ref="scopeMenu"
        class="float-menu scope-menu"
        role="listbox"
        :aria-label="t('引用范围')"
        :data-assistant-scope="scopeId"
        :style="{
          top: `${scopeSpot.top}px`,
          left: `${Math.max(8, scopeSpot.left)}px`,
          maxHeight: `${scopeSpot.maxHeight}px`,
          visibility: scopeSpot.placed ? 'visible' : 'hidden',
        }"
      >
        <button
          v-for="(opt, index) in atOptions"
          :id="`${inputId}-scope-${index}`"
          :key="opt.kind"
          type="button"
          class="menu-row"
          :class="{ active: index === scopeActive }"
          :aria-disabled="opt.disabled || undefined"
          :aria-selected="index === scopeActive"
          tabindex="-1"
          role="option"
          @mousedown.prevent
          @click="pickAt(opt.kind)"
        >
          <Icon name="folder" :size="14" />
          <span class="cmd-copy">
            <strong>{{ opt.label }}</strong>
            <small v-if="opt.note">{{ opt.note }}</small>
          </span>
        </button>
      </div>
    </Teleport>

    <textarea
      :id="inputId"
      ref="textarea"
      v-model="assistant.prompt"
      rows="1"
      autocomplete="off"
      spellcheck="false"
      :placeholder="placeholder"
      :aria-label="t('描述要找的文件或整理方式')"
      :aria-controls="slashOpen ? `${inputId}-commands` : atOpen ? `${inputId}-scopes` : undefined"
      :aria-activedescendant="slashOpen && slashMatches.length ? `${inputId}-command-${slashActive}` : atOpen ? `${inputId}-scope-${scopeActive}` : undefined"
      :disabled="assistant.running"
      @keydown="onKeydown"
    />

    <div class="tools">
      <button
        class="scope"
        :class="{ quiet: compact }"
        type="button"
        :data-assistant-scope="scopeId"
        :aria-label="t('助手范围')"
        aria-haspopup="listbox"
        :aria-expanded="atOpen"
        :disabled="busy"
        :title="`${account} · ${assistantScopeLabel(assistant.scope)}`"
        @mousedown.prevent
        @click="toggleScope"
      >
        <Icon name="folder" :size="13" />
        <span>{{ compact ? assistantScopeLabel(assistant.scope) : `${account} · ${assistantScopeLabel(assistant.scope)}` }}</span>
      </button>

      <button
        v-if="!compact"
        type="button"
        class="chip-btn"
        :disabled="busy"
        :title="t('快捷指令')"
        @mousedown.prevent
        @click="slashOpen = !slashOpen; atOpen = false; slashActive = 0; if (slashOpen) textarea?.focus()"
      >
        /
      </button>

      <button
        v-if="!compact"
        type="button"
        class="chip-btn"
        :disabled="busy"
        :title="t('选择范围')"
        @mousedown.prevent
        @click="toggleScope"
      >
        @
      </button>

      <AssistantExtensions v-if="!compact" :disabled="busy" />
      <AssistantAutonomy v-if="compact" compact />

      <span class="spacer" />

      <button v-if="assistant.live" class="stop" type="button" @click="cancelAssistantTask()">
        <Icon name="stop" :size="12" />
        {{ t("停止") }}
      </button>
      <button class="send" type="submit" :aria-label="t('发送')" :title="t('发送')" :disabled="!canSend">
        <Icon name="arrowRight" :size="15" />
      </button>
    </div>
  </form>
</template>

<style scoped>
.ai-composer {
  position: relative;
  flex: none;
  align-self: center;
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: min(860px, calc(100% - 56px));
  margin: 6px auto 16px;
  padding: 11px 14px 9px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
  transition: box-shadow 150ms ease, background 150ms ease;
}

.ai-composer:focus-within {
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent) 48%, var(--line-strong)), var(--shadow-island);
}

.ai-composer.compact {
  width: 100%;
  margin: 0;
  padding: 9px 11px 8px;
  border-radius: 12px;
}

.ai-composer > textarea {
  width: 100%;
  min-height: 24px;
  max-height: 120px;
  padding: 1px 2px;
  border: 0;
  background: none;
  resize: none;
  color: var(--fg);
  font: inherit;
  font-size: 13.5px;
  line-height: 1.5;
  outline: none;
}

.ai-composer.compact > textarea {
  font-size: 12.5px;
}

.float-menu {
  position: absolute;
  bottom: calc(100% + 6px);
  left: 4px;
  z-index: 40;
  width: min(360px, 100%);
  max-height: min(340px, 50vh);
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: none;
  padding: 6px;
  border-radius: var(--aui-r-lg);
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
}

.scope-menu {
  position: fixed;
  bottom: auto;
  z-index: 30;
  width: min(360px, calc(100vw - 16px));
}

.float-menu::-webkit-scrollbar {
  display: none;
}

.menu-row {
  display: flex;
  align-items: flex-start;
  justify-content: flex-start;
  gap: 9px;
  width: 100%;
  padding: 7px 9px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: transparent;
  text-align: left;
  white-space: normal;
}

.menu-row:hover:not([aria-disabled="true"]):not(:disabled),
.menu-row:focus-visible,
.menu-row.active {
  background: var(--aui-subtle-hover);
}

.menu-row[aria-disabled="true"] {
  color: var(--fg-dim);
  cursor: not-allowed;
}

.menu-empty {
  margin: 0;
  padding: 10px 8px;
  color: var(--fg-dim);
  font-size: 12px;
}

.cmd-tag {
  flex: 0 0 auto;
  min-width: 84px;
  padding: 2px 6px;
  border-radius: var(--aui-r-sm);
  background: var(--aui-info-bg);
  color: var(--aui-info);
  font-family: var(--font-mono, monospace);
  font-size: 11px;
  font-weight: 600;
  line-height: 1.5;
  text-align: center;
  white-space: nowrap;
}

.cmd-copy {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  overflow-wrap: anywhere;
}

.cmd-copy strong,
.cmd-copy small {
  display: block;
}
.cmd-copy strong { font-size: 12px; font-weight: 560; line-height: 1.4; }
.cmd-copy small { font-size: 11px; line-height: 1.4; color: var(--fg-dim); }

.tools {
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 28px;
  min-width: 0;
}

.scope {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  justify-content: flex-start;
  max-width: min(260px, 44%);
  min-width: 0;
  min-height: 0;
  height: 26px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--aui-r-sm);
  background: transparent;
  font-size: 11.5px;
  color: var(--fg-dim);
}
.ai-composer.compact .scope {
  max-width: 52%;
}
.scope svg { flex: none; }
.scope span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.scope:hover:not(:disabled) { background: var(--aui-subtle-hover); color: var(--fg); }

.chip-btn {
  flex: none;
  min-width: 26px;
  min-height: 0;
  height: 26px;
  padding: 0 7px;
  border: 0;
  border-radius: var(--aui-r-sm);
  background: transparent;
  font-family: var(--font-mono, monospace);
  font-size: 12px;
  font-weight: 600;
  color: var(--fg-dim);
}
.chip-btn:hover:not(:disabled) { background: var(--aui-subtle-hover); color: var(--fg); }

.spacer { flex: 1; }

.stop {
  flex: none;
  min-height: 0;
  height: 28px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--aui-r-md);
  background: var(--aui-subtle);
  box-shadow: 0 0 0 1px var(--aui-ring);
  font-size: 11.5px;
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.send {
  flex: none;
  min-height: 0;
  width: 30px;
  height: 30px;
  padding: 0;
  border: 0;
  border-radius: 9px;
  background: var(--aui-primary);
  color: var(--aui-on-primary);
  display: grid;
  place-items: center;
}
.send:hover:not(:disabled) { background: var(--aui-primary-hover); }
.send:disabled { opacity: 0.4; }
.send svg { transform: rotate(-45deg); }

@media (max-width: 959px) {
  .ai-composer:not(.compact) {
    width: calc(100% - 36px);
  }
}

@media (max-width: 550px) {
  .ai-composer:not(.compact) {
    width: calc(100% - 24px);
    margin: 6px auto 12px;
  }
}
</style>
