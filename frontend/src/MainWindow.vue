<script setup lang="ts">
import { nextTick, onMounted, shallowRef, watch, type Component } from "vue";
import { t } from "./i18n";
import { mainPage } from "./windowRole";
import LockScreen from "./components/LockScreen.vue";
import { installShortcuts } from "./shortcuts";
import { usePersonalLogin } from "./personal";
import type { MainSurface } from "./startup";
import { appLock, appLocked, bootstrap, watchAppLock, workspaceActive, workspaceRendered } from "./store";

const emit = defineEmits<{ (event: "surface", phase: MainSurface): void }>();
const Workspace = shallowRef<Component>();
const importFailed = shallowRef(false);
const reload = () => location.reload();
let loading = false;

usePersonalLogin();

// Never load the library just to launch a detached shortcut. A visible cold
// start, including an unlock later, must prove that App.vue actually rendered.
watch([workspaceActive, () => appLock.state?.locked], async ([active, locked]) => {
  if (locked || (mainPage && locked == null)) return;
  if (!active) {
    emit("surface", "dormant");
    return;
  }
  if (loading) return;
  loading = true;
  window.pkpStartup?.progress("workspace");
  try {
    Workspace.value = (await import("./App.vue")).default;
  } catch (error) {
    importFailed.value = true;
    window.pkpStartup?.report("import", error);
  }
}, { immediate: true });

async function rendered(phase: "locked" | "visible") {
  // Nested setup/render hooks can fail after Vue mounted the coordinator.
  await nextTick();
  if (window.pkpStartup?.failed || appLocked.value !== (phase === "locked")) return;
  const selector = phase === "locked" ? "[data-lock-screen]" : ".boot-cover,.login-wrap,.shell,.signedout-settings,.signedout-lan";
  if (!document.getElementById("app")?.querySelector(selector)) {
    window.pkpStartup?.report("mount", new Error());
    return;
  }
  if (phase === "visible") workspaceRendered.value = true;
  emit("surface", phase);
}

onMounted(() => {
  void bootstrap(watchAppLock()).catch(error => {
    if (window.pkpStartup && !workspaceRendered.value) window.pkpStartup.report("mount", error);
    else console.error(error);
  });
  installShortcuts();
});
</script>

<template>
  <component :is="Workspace" v-if="Workspace && (!appLocked || workspaceRendered)" @vue:mounted="rendered('visible')" />
  <button v-else-if="importFailed && !mainPage" class="pill" @click="reload">{{ t("重试") }}</button>
  <LockScreen v-if="appLocked" @vue:mounted="rendered('locked')" />
</template>
