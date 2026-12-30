<script setup lang="ts">
import { nextTick, onMounted, ref, shallowRef, watch, type Component } from "vue";
import { Window } from "@wailsio/runtime";
import { DriveService, type ViewerWindowState } from "../bindings/github.com/tonyflux/pkp/internal/services";
import LockScreen from "./components/LockScreen.vue";
import { appLocked, bootstrapViewerWindow, dismiss, ui, useBackgroundCleanup, useTelemetryActivity, viewer, watchAppLock } from "./store";
import { t } from "./i18n";

const content = shallowRef<Component>();
const folder = shallowRef<ViewerWindowState | null>(null);
const failure = ref("");
useTelemetryActivity();
useBackgroundCleanup();
const folderName = ref("");
watch([() => folderName.value || viewer.entry?.name, appLocked], ([name, locked]) => {
  void Window.SetTitle(locked ? "PKP" : name || "PKP").catch(() => undefined);
}, { immediate: true });

async function start() {
  failure.value = "";
  try {
    await watchAppLock();
    folder.value = await bootstrapViewerWindow();
    // The native caller chooses the view at runtime; folder windows skip the document readers.
    content.value = folder.value ? (await import("./components/ShortcutFolder.vue")).default : (await import("./components/FileViewer.vue")).default;
    await nextTick();
  } catch (err) {
    failure.value = err instanceof Error ? err.message : String(err);
  }
  await DriveService.ContentReady(!failure.value);
}
onMounted(start);
</script>

<template>
  <main class="viewer-window">
    <component :is="content" v-if="content && folder" :root="folder.entry" :owner="folder.source" @title="folderName = $event" />
    <component :is="content" v-else-if="content" />
    <div v-else-if="failure" class="failure" role="alert">
      <p>{{ t("无法打开查看窗口：{error}", { error: failure }) }}</p>
      <button @click="start">{{ t("重试") }}</button>
      <button @click="Window.Close()">{{ t("关闭") }}</button>
    </div>
    <button v-if="ui.message && ui.messageTone === 'error'" class="toast" role="alert" @click="dismiss">{{ ui.message }}</button>
  </main>
  <LockScreen v-if="appLocked" />
</template>

<style scoped>
.viewer-window { position: relative; height: 100%; display: flex; background: #202022; }
.failure { margin: auto; padding: 24px; text-align: center; }
.failure button { margin: 4px; }
.toast { position: absolute; z-index: 5; bottom: 24px; left: 24px; max-width: calc(100% - 48px); color: var(--danger); background: var(--canvas); }
</style>
