<script setup lang="ts">
import AssistantSheet from "./AssistantSheet.vue";
import { t } from "../i18n";
import { answerExtensionFailure, assistant, manageAssistantExtensions } from "../store";
</script>

<template>
  <AssistantSheet v-if="assistant.extensionFailure" labelledby="ai-extension-failure" @close="answerExtensionFailure('cancel')">
    <span class="sheet-eyebrow">{{ t("发送前 · 扩展不可用") }}</span>
    <h2 id="ai-extension-failure">{{ assistant.extensionFailure.name ? t("无法加载扩展「{name}」", { name: assistant.extensionFailure.name }) : t("无法加载 AI 扩展") }}</h2>
    <p class="sheet-lede">{{ t("本轮尚未发送给模型，你的输入会保留。") }}</p>
    <p class="failure" role="alert">{{ assistant.extensionFailure.error }}</p>
    <p class="sheet-small">{{ t("可以重试，或本轮不使用此扩展；不会更改全局设置。") }}</p>
    <div class="sheet-actions">
      <button class="sheet-btn" type="button" @click="answerExtensionFailure('cancel')">{{ t("取消") }}</button>
      <button class="sheet-btn" type="button" @click="manageAssistantExtensions()">{{ t("前往设置") }}</button>
      <button class="sheet-btn" type="button" @click="answerExtensionFailure('retry')">{{ t("重试") }}</button>
      <button class="sheet-btn primary" type="button" @click="answerExtensionFailure('skip')">{{ t("本次跳过并继续") }}</button>
    </div>
  </AssistantSheet>
</template>

<style scoped>
.failure { overflow-wrap: anywhere; padding: 12px; border: 1px solid var(--line-strong); border-radius: 10px; color: var(--fg); }
.sheet-actions { flex-wrap: wrap; }
</style>
