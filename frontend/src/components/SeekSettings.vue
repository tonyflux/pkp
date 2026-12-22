<script setup lang="ts">
import { nextTick, ref, watch } from "vue";
import Icon from "./Icon.vue";
import Toggle from "./Toggle.vue";
import SelectMenu from "./SelectMenu.vue";
import { useOutsideClick } from "../dom";
import { seekInterval, setSeekInterval } from "../seek";
import { rememberSpeed, resumePolicy, setRememberSpeed, setResumePolicy, type ResumePolicy } from "../playbackprefs";
import { player } from "../store";
import { t } from "../i18n";

const emit = defineEmits<{ "update:open": [value: boolean] }>();

const open = ref(false);
const entry = ref<HTMLButtonElement>();
const input = ref<HTMLInputElement>();

watch(open, (value) => {
  emit("update:open", value);
  if (value) input.value?.focus();
}, { flush: "post" });

function inputInterval(event: Event) {
  const field = event.target as HTMLInputElement;
  if (field.validity.valid) setSeekInterval(Number(field.value));
}

// Input already committed each valid edit. Never replay a stale field on blur.
function restoreInterval(event: Event) {
  const field = event.target as HTMLInputElement;
  const saved = String(seekInterval.value);
  if (field.value !== saved) field.value = saved;
}

function close() {
  open.value = false;
  void nextTick(() => entry.value?.focus());
}

function focusOut(event: FocusEvent) {
  const next = event.relatedTarget as HTMLElement | null;
  if (next && !(event.currentTarget as HTMLElement).contains(next) && !next.closest("[data-select-list]")) open.value = false;
}

function policyClosed() {
  void nextTick(() => {
    if (open.value && document.activeElement && !entry.value?.parentElement?.contains(document.activeElement)) open.value = false;
  });
}

useOutsideClick("[data-seek-settings], [data-select-list]", () => open.value, () => { open.value = false; });
</script>

<template>
  <div class="seek-settings" data-seek-settings @focusout="focusOut">
    <button ref="entry" type="button" class="entry" :title="t('播放设置')" :aria-label="t('播放设置')" aria-haspopup="dialog" :aria-expanded="open" @click="open = !open" @keydown.space.stop @keydown.enter.stop>
      <Icon name="settings" :size="19" />
    </button>
    <div v-if="open" class="panel" role="dialog" :aria-label="t('播放设置')" @keydown.stop @keydown.esc.prevent.stop="close()">
      <strong>{{ t("播放设置") }}</strong>
      <label>
        <span>{{ t("快进 / 后退间隔") }}</span>
        <input
          ref="input"
          type="number"
          inputmode="numeric"
          min="1"
          max="999"
          required
          step="1"
          :value="seekInterval"
          :aria-label="t('快进 / 后退间隔')"
          :title="t('设置播放器按钮和方向键每次跳转的秒数（1–999 秒，默认 15 秒）。')"
          @input="inputInterval"
          @change="restoreInterval"
          @blur="restoreInterval"
          @keydown.enter.prevent="($event.target as HTMLInputElement).blur()"
        />
      </label>
      <small>{{ t("设置播放器按钮和方向键每次跳转的秒数（1–999 秒，默认 15 秒）。") }}</small>
      <div class="preference">
        <span>{{ t("记住播放速度") }}</span>
        <Toggle :model-value="rememberSpeed" :label="t('记住播放速度')" @update:model-value="setRememberSpeed($event, player.state.speed)" />
      </div>
      <small>{{ t("关闭时每次播放新文件恢复 1×。") }}</small>
      <div class="preference">
        <span>{{ t("再次播放时") }}</span>
        <SelectMenu
          class="policy"
          dark
          :label="t('再次播放时')"
          :model-value="resumePolicy"
          :options="[
            { value: 'ask', label: t('每次询问') },
            { value: 'auto', label: t('自动继续') },
            { value: 'start', label: t('从头播放') },
          ]"
          @update:model-value="setResumePolicy($event as ResumePolicy)"
          @close="policyClosed"
        >
          <template #default="{ label }">{{ label }}<Icon name="chevronDown" :size="14" /></template>
        </SelectMenu>
      </div>
    </div>
  </div>
</template>

<style scoped>
.seek-settings {
  position: relative;
  flex: none;
  min-width: 0;
  max-width: 100%;
}
.entry {
  width: 40px;
  height: 40px;
  min-height: 40px;
  padding: 0;
  border-color: transparent;
  background: transparent;
  color: #ededed;
}
.entry:hover, .entry[aria-expanded="true"] {
  background: rgba(255, 255, 255, 0.12);
}
.panel {
  box-sizing: border-box;
  position: absolute;
  right: 0;
  bottom: calc(100% + 13px);
  z-index: 5;
  width: 280px;
  max-width: calc(100vw - 32px);
  max-height: calc(100vh - 80px);
  overflow-y: auto;
  padding: 14px;
  border: 1px solid rgba(255, 255, 255, 0.14);
  border-radius: 14px;
  background: rgba(32, 32, 34, 0.98);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.3);
  color: #f5f5f5;
  font-size: 13px;
}
.panel strong {
  display: block;
  margin-bottom: 12px;
  font-size: 15px;
}
.panel label, .panel .preference {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.panel input[type="number"], .panel .policy {
  width: 72px;
  min-height: 36px;
  padding: 6px 8px;
  border-color: rgba(255, 255, 255, 0.2);
  background: rgba(255, 255, 255, 0.08);
  color: #f5f5f5;
  font: inherit;
}
.panel .policy {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  width: auto;
  max-width: 60%;
  border: 1px solid rgba(255, 255, 255, 0.2);
  border-radius: 9px;
  cursor: pointer;
}
.panel .policy:focus-visible {
  outline: 2px solid #86c8ff;
  outline-offset: 2px;
}
.panel .preference {
  margin-top: 14px;
}
.panel small {
  display: block;
  margin-top: 8px;
  color: #b5b5b5;
  line-height: 1.4;
}
</style>
