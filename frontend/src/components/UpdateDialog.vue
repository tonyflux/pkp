<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { onLinux, onWindows, useMedia } from "../dom";
import { bytes } from "../format";
import { t } from "../i18n";
import { useUpdatePresentation } from "../updatePresentation";
import { cancelUpdate, downloadUpdate } from "../updatestore";
import AssistantSheet from "./AssistantSheet.vue";
import Icon from "./Icon.vue";
import Logo from "./Logo.vue";
import UpdateDownload from "./UpdateDownload.vue";
import UpdateNotes from "./UpdateNotes.vue";

const emit = defineEmits<{ (e: "later"): void; (e: "ignore"): void }>();
const { state, busy, pending, status, error, installReady, installLabel, installNote, restartAndInstall } = useUpdatePresentation();
const reduceMotion = useMedia("(prefers-reduced-motion: reduce)");
const downloading = computed(() => state.value?.phase === "downloading");
const heading = ref<HTMLElement>();
const title = computed(() => {
  const s = state.value;
  if (s?.phase === "downloading") return s.received === s.info?.size ? t("正在校验安装包…") : status.value;
  if (s?.phase === "error") return t("PKP {version} 下载失败", { version: s.info?.version ?? "" });
  if (installReady.value) return s?.phase === "ready" ? t("更新已就绪") : status.value;
  return t("PKP 有新版本了");
});
const footer = ref<HTMLElement>();
const morph = ref<HTMLElement>();
// Bridge the button and progress track with a single moving fill. Keep native
// controls and their labels at their final size throughout the transition.
watch(downloading, async () => {
  const from = footer.value?.querySelector(".primary, progress")?.getBoundingClientRect();
  await nextTick();
  if (!footer.value) return;
  if (document.activeElement === document.body && document.hasFocus()) heading.value?.focus({ preventScroll: true });
  if (!from || reduceMotion.value || !morph.value?.animate) return;
  const to = footer.value.querySelector(".primary, progress")?.getBoundingClientRect();
  if (!to?.width || !to.height) return;
  const box = footer.value.getBoundingClientRect();
  const fill = morph.value;
  fill.style.width = `${to.width}px`;
  fill.style.height = `${to.height}px`;
  fill.animate([
    { transform: `translate(${from.x - box.x}px, ${from.y - box.y}px) scale(${from.width / to.width}, ${from.height / to.height})`, opacity: .85 },
    { transform: `translate(${to.x - box.x}px, ${to.y - box.y}px) scale(1, 1)`, opacity: 0 },
  ], { duration: 260, easing: "cubic-bezier(.25,.75,.28,1)" });
});
</script>

<template>
  <!-- Keep the sheet inside #app so the restart lens refracts it along with the workspace. -->
  <div class="update-layer" @keydown.stop @keyup.stop>
    <AssistantSheet v-if="state?.info" in-place class="update-dialog" labelledby="update-title" :dismissable="!busy || downloading" :focus-fallback="() => null" @close="emit('later')">
      <header>
        <Logo :size="66" />
        <h2 id="update-title" ref="heading" tabindex="-1" data-autofocus aria-live="polite">{{ title }}</h2>
        <p class="version tnum"><span>{{ state.current }}</span><Icon name="arrowRight" :size="15" /><strong>{{ state.info.version }}</strong><span>·</span>{{ bytes(state.info.size) }}</p>
      </header>
      <UpdateNotes v-if="state.info.notes" compact :notes="state.info.notes" />
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <footer ref="footer">
        <span ref="morph" class="morph" aria-hidden="true" />
        <UpdateDownload v-if="downloading" :received="state.received" :size="state.info.size" :pending="pending" @cancel="cancelUpdate">
          <button type="button" @click="emit('later')">{{ t("在后台继续下载") }}</button>
        </UpdateDownload>
        <div v-else class="actions">
          <button type="button" class="quiet skip" :disabled="busy" @click="emit('ignore')">{{ t("忽略此版本") }}</button>
          <button type="button" :disabled="busy" @click="emit('later')">{{ t("稍后提醒") }}</button>
          <button v-if="installReady" type="button" class="primary" :class="{ working: busy }" :disabled="busy" @click="restartAndInstall"><Icon name="restore" :size="16" />{{ installLabel }}</button>
          <button v-else type="button" class="primary" :disabled="busy" @click="downloadUpdate"><Icon name="download" :size="16" />{{ state.phase === "error" ? t("重新下载") : t("下载更新") }}</button>
        </div>
        <p v-if="installReady" class="safety">{{ installNote }}</p>
        <p v-else class="safety">{{ onLinux || (onWindows && state.info.manualInstall) ? t("不会自动安装，账号与本地设置均会保留。") : t("下载完成后，你可以选择何时重启安装。") }}</p>
      </footer>
    </AssistantSheet>
  </div>
</template>

<style scoped>
.update-layer { position: fixed; inset: 0; z-index: 39; }
.update-layer :deep(.update-dialog) { --dur: 280ms; }
.update-layer :deep(.update-dialog .ai-sheet) { padding: 24px; width: min(510px, calc(100vw - 32px)); animation: update-in 280ms var(--ease); scrollbar-width: thin; }
.update-layer :deep(.ai-sheet > *) { flex-shrink: 0; }
header { display: flex; flex-direction: column; align-items: center; text-align: center; margin-bottom: 20px; }
#update-title { margin: 10px 0 6px; padding: 0; font-size: 22px; line-height: 1.3; letter-spacing: -.025em; text-wrap: balance; overflow-wrap: anywhere; }
h2:focus { outline: none; }
.version { display: flex; align-items: center; flex-wrap: wrap; justify-content: center; gap: 8px; margin: 0; font-size: 13px; line-height: 1.55; color: var(--fg-dim); overflow-wrap: anywhere; }
.version strong { color: var(--fg); font-weight: 600; }
.error { color: var(--danger); font-size: 13px; line-height: 1.55; overflow-wrap: anywhere; margin: 12px 0 0; }
footer { position: relative; margin-top: 20px; }
.morph { position: absolute; left: 0; top: 0; z-index: 1; border-radius: 11px; background: var(--primary); pointer-events: none; opacity: 0; transform-origin: 0 0; }
.actions { display: flex; align-items: center; justify-content: flex-end; flex-wrap: wrap; gap: 8px; }
.actions, .download { min-height: 60px; animation: update-actions 240ms var(--ease); }
button { max-width: 100%; min-height: 38px; padding: 8px 13px; font-size: 13px; line-height: 1.4; border-radius: 11px; white-space: normal; overflow-wrap: anywhere; }
.skip { margin-right: auto; padding-inline: 6px; font-size: 12px; }
.safety { font-size: 11px; line-height: 1.55; color: var(--fg-dim); margin: 6px 0 0; min-height: 3.1em; text-align: center; text-wrap: pretty; display: grid; align-items: center; }
@keyframes update-in { from { transform: scale(.96); } }
@keyframes update-actions { from { opacity: .45; } }
.update-layer.update-away-leave-active { transition: opacity 180ms ease-out; pointer-events: none; }
.update-away-leave-active :deep(.ai-sheet) { animation: none; transition: transform 180ms ease-out; }
.update-layer.update-away-leave-to { opacity: 0; }
.update-away-leave-to :deep(.ai-sheet) { transform: scale(.97); }
@media (prefers-reduced-motion: reduce) {
  .update-layer :deep(.update-dialog), .update-layer :deep(.update-dialog::before), .update-layer :deep(.ai-sheet), .actions, .download { animation: none; }
  .update-layer.update-away-leave-active, .update-away-leave-active :deep(.ai-sheet) { transition: none; }
}
@media (max-height: 580px), (max-width: 520px) {
  .update-layer :deep(.update-dialog .ai-sheet) { padding: 18px; }
  header { margin-bottom: 14px; }
  header .logo { width: 48px; height: 48px; }
  #update-title { font-size: 19px; }
  footer { margin-top: 14px; }
}
</style>
