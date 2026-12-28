<script setup lang="ts">
import { computed } from "vue";
import { bytes } from "../format";
import { t } from "../i18n";

const props = defineProps<{ received: number; size: number; pending: boolean }>();
const emit = defineEmits<{ (e: "cancel"): void }>();
const progress = computed(() => props.size ? Math.min(100, Math.round(props.received / props.size * 100)) : 0);
</script>

<template>
  <div class="download">
    <progress :value="received" :max="size" :aria-label="t('更新下载进度')" />
    <div class="download-row">
      <span>{{ bytes(received, '0 B') }} / {{ bytes(size) }} · {{ progress }}%</span>
      <button class="pill" :disabled="pending" @click="emit('cancel')">{{ t("取消下载") }}</button>
      <slot />
    </div>
  </div>
</template>

<style scoped>
progress { display: block; width: 100%; height: 7px; accent-color: var(--accent); }
.download-row { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
.download-row > span { margin-right: auto; font-size: 12px; color: var(--fg-dim); line-height: 1.6; font-variant-numeric: tabular-nums; }
button { max-width: 100%; white-space: normal; overflow-wrap: anywhere; font-size: 12px; }
</style>
