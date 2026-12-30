<script setup lang="ts">
import { defineAsyncComponent, h, onMounted } from "vue";
import { t } from "./i18n";
import LockScreen from "./components/LockScreen.vue";
import { installShortcuts } from "./shortcuts";
import { usePersonalLogin } from "./personal";
import { appLocked, bootstrap, watchAppLock, workspaceActive } from "./store";

// Keep the coordinator and lock alive without loading the library UI on a shortcut launch.
const Workspace = defineAsyncComponent({
  loader: () => import("./App.vue"),
  errorComponent: () => h("button", { class: "pill", onClick: () => location.reload() }, t("重试")),
});

usePersonalLogin();

onMounted(() => {
  void bootstrap(watchAppLock());
  installShortcuts();
});
</script>

<template>
  <Workspace v-if="workspaceActive" />
  <LockScreen v-if="appLocked" />
</template>
