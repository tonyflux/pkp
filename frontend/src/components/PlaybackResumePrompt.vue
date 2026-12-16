<script setup lang="ts">
import AssistantSheet from "./AssistantSheet.vue";
import { clock } from "../format";
import { t } from "../i18n";
import { resumePrompt, answerResumePrompt } from "../store";
</script>

<template>
  <AssistantSheet v-if="resumePrompt" labelledby="playback-resume-title" @close="answerResumePrompt('cancel')">
    <h2 id="playback-resume-title">{{ resumePrompt.error ? t("无法读取播放进度") : t("从上次位置继续？") }}</h2>
    <p class="name">{{ resumePrompt.name }}</p>
    <p v-if="resumePrompt.error" class="description">{{ t("云端播放记录未能完整读取，请重试或选择从头播放。") }}</p>
    <p v-if="resumePrompt.error && resumePrompt.position > 0" class="description">{{ t("本机记录停在 {time}，可能不是最新进度。", { time: clock(resumePrompt.position) }) }}</p>
    <p v-if="!resumePrompt.error" class="description">{{ t("上次播放至 {time}", { time: clock(resumePrompt.position) }) }}</p>
    <div class="sheet-actions">
      <button type="button" data-autofocus @click="answerResumePrompt('cancel')">{{ t("取消") }}</button>
      <button type="button" @click="answerResumePrompt('start')">{{ t("从头播放") }}</button>
      <button v-if="resumePrompt.error && resumePrompt.position > 0" type="button" @click="answerResumePrompt('resume')">{{ t("使用本机进度") }}</button>
      <button v-if="resumePrompt.error" type="button" class="primary" @click="answerResumePrompt('retry')">{{ t("重试") }}</button>
      <button v-else type="button" class="primary" @click="answerResumePrompt('resume')">{{ t("继续播放") }}</button>
    </div>
  </AssistantSheet>
</template>

<style scoped>
.name { margin: 10px 0 4px; overflow-wrap: anywhere; font-weight: 600; }
.description { color: var(--fg-dim); line-height: 1.5; }
.sheet-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; margin-top: 20px; }
</style>
