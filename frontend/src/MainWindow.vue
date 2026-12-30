<script setup lang="ts">
import { onMounted } from "vue";
import { lazyView } from "./lazyView";
import LockScreen from "./components/LockScreen.vue";
import { installShortcuts } from "./shortcuts";
import { appLocked, bootstrap, watchAppLock, workspaceActive } from "./store";

// Keep the coordinator and lock alive without loading the library UI on a shortcut launch.
const Workspace = lazyView(() => import("./App.vue"));

onMounted(() => {
  void watchAppLock();
  void bootstrap();
  installShortcuts();
});
</script>

<template>
  <Workspace v-if="workspaceActive" />
  <LockScreen v-if="appLocked" />
</template>
