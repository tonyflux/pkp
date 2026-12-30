<script setup lang="ts">
import type { PlaybackResumeNotice } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { clock } from "../format";
import { t } from "../i18n";
import { restartResumedTrack } from "../store";

defineProps<{ notice: PlaybackResumeNotice }>();
</script>

<template>
  <div class="resume-toast" role="status">
    <span>{{ t("已从 {time} 继续播放", { time: clock(notice.position) }) }}</span>
    <button type="button" @keydown.space.stop @click="restartResumedTrack(notice.id)">{{ t("从头播放") }}</button>
  </div>
</template>

<style scoped>
.resume-toast {
  --wails-draggable: no-drag;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 5px 5px 5px 14px;
  border: 1px solid rgba(255, 255, 255, 0.16);
  border-radius: var(--radius-pill);
  color: #ededed;
  background: rgba(28, 28, 30, 0.94);
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
.resume-toast button {
  flex: none;
  min-height: 30px;
  padding: 4px 12px;
  border-radius: var(--radius-pill);
  border: none;
  background: rgba(255, 255, 255, 0.14);
  color: white;
  font-weight: 600;
}
.resume-toast button:hover:not(:disabled) { background: rgba(255, 255, 255, 0.24); }
.resume-toast button:focus-visible { outline-color: white; }
</style>
