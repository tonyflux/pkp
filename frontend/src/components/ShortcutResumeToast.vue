<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import { Events } from "@wailsio/runtime";
import { clock } from "../format";
import { t } from "../i18n";
import { nowPlaying, player, playerCommands } from "../store";

const pending = ref<{ id: string; position: number } | null>(null);
const shown = ref<{ id: string; position: number } | null>(null);
let timer: ReturnType<typeof setTimeout> | undefined;
let unsubscribe: (() => void) | undefined;

function clear() {
  pending.value = null;
  shown.value = null;
  clearTimeout(timer);
}

onMounted(() => {
  unsubscribe = Events.On("player:shortcut-resume", ({ data }: { data: { id: string; position: number } }) => {
    clear();
    if (data.position > 0) pending.value = data;
  });
});
onBeforeUnmount(() => { unsubscribe?.(); clear(); });

watch([pending, nowPlaying, () => player.state.loading, () => player.state.seeking, () => player.state.error, () => player.state.position], ([resume, track, loading, seeking, error, position]) => {
  if (shown.value && track?.id !== shown.value.id) clear();
  if (!resume || track?.id !== resume.id || loading || seeking || error || Math.abs(position - resume.position) > 3) return;
  shown.value = resume;
  pending.value = null;
  timer = setTimeout(clear, 6000);
});

function restart() {
  if (shown.value && nowPlaying.value?.id === shown.value.id) void playerCommands.seekTo(0);
  clear();
}
</script>

<template>
  <div v-if="shown" class="resume-toast" role="status" style="--wails-draggable: no-drag">
    <span>{{ t("已从 {time} 继续播放", { time: clock(shown.position) }) }}</span>
    <button type="button" @click="restart">{{ t("从头播放") }}</button>
  </div>
</template>

<style scoped>
.resume-toast {
  position: absolute;
  z-index: 10;
  bottom: 150px;
  left: 50%;
  transform: translateX(-50%);
  display: flex;
  align-items: center;
  gap: 14px;
  max-width: calc(100% - 32px);
  padding: 10px 14px;
  border: 1px solid rgba(255, 255, 255, 0.18);
  border-radius: 12px;
  background: rgba(28, 28, 30, 0.94);
  color: #eef6ff;
  font-size: 13px;
}
.resume-toast button { flex: none; color: #8ebcff; font-weight: 600; }
</style>
