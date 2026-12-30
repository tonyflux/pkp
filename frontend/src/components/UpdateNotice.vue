<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useMedia } from "../dom";
import { t } from "../i18n";
import { preferences } from "../preferences";
import { notify, openSettings } from "../store";
import { updatePageOpen } from "../updatePresentation";
import { ignoreUpdate, remindUpdateLater, updates } from "../updatestore";
import Icon from "./Icon.vue";
import UpdateDialog from "./UpdateDialog.vue";

const props = defineProps<{ active: boolean }>();
const emit = defineEmits<{ (e: "open-change", open: boolean): void }>();
const introduced = ref(preferences.getItem("pkp.updateNotice") === "1");
const state = computed(() => updates.state);
const phase = computed(() => state.value?.phase);
const version = computed(() => state.value?.info?.version);
const offer = computed(() => state.value?.automatic && state.value.notice && state.value.info?.compatible &&
  (phase.value === "available" || phase.value === "ready") ? version.value : undefined);
const surface = ref<"dialog" | "result" | "">("");

// Notice is a trigger, not the lifetime of the sheet: Go clears it when the
// download starts. Only a download running off-screen needs a completion card.
watch([offer, phase, version, updatePageOpen], ([next, current, id, page], [previous, last, lastId]) => {
  if (page || !id || !state.value?.info?.compatible) {
    surface.value = "";
    return;
  }
  if (id !== lastId) surface.value = "";
  if (next && next !== previous) surface.value = "dialog";
  else if (previous && !next && current === last) surface.value = "";
  else if (id === lastId && last === "downloading" && !surface.value && (current === "ready" || current === "error")) surface.value = "result";
}, { immediate: true });

const candidate = computed(() => {
  if (!props.active || updatePageOpen.value || !state.value?.supported) return "";
  if (surface.value) return surface.value;
  return !introduced.value && state.value.automatic && !state.value.info ? "intro" : "";
});
const shown = ref(false);
const reduceMotion = useMedia("(prefers-reduced-motion: reduce)");
// In-place dialogs still own the modal slot until Vue removes their leaving DOM.
const leaving = ref(0);
function beforeLeave(el: Element) {
  el.setAttribute("inert", "");
  leaving.value++;
}
watch(() => shown.value || leaving.value > 0, (open) => emit("open-change", open), { flush: "post" });

// Wait for a quiet foreground frame. Only observe the DOM while an editor or
// another sheet is blocking a pending notice (teleported sheets can just vanish).
watch(candidate, (kind, _, onCleanup) => {
  shown.value = false;
  if (!kind) return;
  let timer = 0;
  const observer = new MutationObserver(schedule);
  function schedule() {
    if (!timer) timer = window.setTimeout(present, 200);
  }
  function present() {
    timer = 0;
    observer.disconnect();
    if (document.visibilityState !== "visible" || !document.hasFocus()) return;
    if (document.activeElement?.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])') ||
        document.querySelector('.scrim, [aria-modal="true"], [role="dialog"], [role="alertdialog"], [role="menu"], [data-select-list]')) {
      observer.observe(document.body, { childList: true, subtree: true });
      return;
    }
    stop();
    shown.value = true;
  }
  function stop() {
    window.clearTimeout(timer);
    observer.disconnect();
    window.removeEventListener("focus", schedule);
    document.removeEventListener("visibilitychange", schedule);
    document.removeEventListener("focusout", schedule);
  }
  window.addEventListener("focus", schedule);
  document.addEventListener("visibilitychange", schedule);
  document.addEventListener("focusout", schedule);
  onCleanup(stop);
  schedule();
}, { immediate: true });

function dismissIntro() {
  introduced.value = true;
  preferences.setItem("pkp.updateNotice", "1");
}
function viewUpdate() {
  if (surface.value === "result") surface.value = "dialog";
  else {
    dismissIntro();
    openSettings("updates");
  }
}
async function dismiss(ignore = false) {
  if (!surface.value) return dismissIntro();
  if (phase.value === "downloading") {
    surface.value = "";
    return;
  }
  if (updates.pending) return;
  const id = version.value;
  await (ignore ? ignoreUpdate() : remindUpdateLater());
  if (id !== version.value) return;
  // A read-only settings directory must not trap the user in a modal.
  if (updates.error) {
    if (ignore) return;
    notify(updates.error, "error");
  }
  surface.value = "";
}
</script>

<template>
  <Transition name="update-away" :css="active && !updatePageOpen && !reduceMotion" @before-leave="beforeLeave" @after-leave="leaving--">
    <UpdateDialog v-if="shown && candidate === 'dialog'" :key="version" :reduce-motion="reduceMotion" @later="dismiss()" @ignore="dismiss(true)" />
  </Transition>
  <aside v-if="shown && (candidate === 'intro' || candidate === 'result')" class="update-notice glass glass-sheet" role="status">
    <Icon :name="candidate === 'result' && phase === 'ready' ? 'check' : 'info'" :size="18" />
    <span v-if="candidate === 'intro'">{{ t("PKP 会自动从 GitHub 检查新版本（不会自动下载或安装），可在「关于与更新」中关闭。") }}</span>
    <span v-else-if="phase === 'ready'">{{ t("PKP {version} 已下载并通过校验", { version: version ?? '' }) }}</span>
    <span v-else>{{ t("PKP {version} 下载失败", { version: version ?? '' }) }}</span>
    <div class="actions">
      <button class="quiet" @click="viewUpdate">{{ t("查看更新") }}</button>
      <button class="quiet icon" :disabled="updates.pending" :aria-label="t('关闭')" @click="dismiss()"><Icon name="close" :size="14" /></button>
    </div>
  </aside>
</template>

<style scoped>
.update-notice { position: fixed; z-index: 33; bottom: 28px; right: 28px; display: flex; align-items: center; flex-wrap: wrap; gap: 12px; max-width: min(540px, calc(100vw - 40px)); padding: 16px; border-radius: 20px; font-size: 13px; line-height: 1.6; }
.update-notice > svg { flex: none; color: var(--accent); }
.update-notice > span { flex: 1; min-width: 160px; overflow-wrap: anywhere; }
.actions { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
button { font-size: 12px; }
</style>
