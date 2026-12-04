<script setup lang="ts">
import { computed } from "vue";
import AssistantSheet from "./AssistantSheet.vue";
import { t } from "../i18n";
import { answerExternalTool, assistant } from "../store";

const formattedArguments = computed(() => {
  const raw = assistant.externalApproval?.arguments ?? "";
  try { return JSON.stringify(JSON.parse(raw), null, 2); }
  catch { return raw; }
});
</script>

<template>
  <AssistantSheet v-if="assistant.externalApproval" labelledby="ai-mcp-title" @close="answerExternalTool(false)">
    <span class="sheet-eyebrow">MCP</span>
    <h2 id="ai-mcp-title">{{ t("确认第三方工具调用") }}</h2>
    <p class="sheet-lede">{{ t("此工具可能访问或修改数据，或将数据发送到外部。请核对服务器、工具和完整参数；批准仅适用于本次调用。") }}</p>
    <dl class="call-details">
      <dt>{{ t("服务器名称") }}</dt>
      <dd>{{ assistant.externalApproval.server }}</dd>
      <dt>{{ t("工具") }}</dt>
      <dd>{{ assistant.externalApproval.tool }}</dd>
      <dt>{{ t("参数") }}</dt>
      <dd><pre>{{ formattedArguments }}</pre></dd>
    </dl>
    <p class="sheet-small">{{ t("工具的结果会发送给模型，请勿批准包含敏感信息的不可信调用。") }}</p>
    <div class="sheet-actions">
      <button class="sheet-btn" type="button" data-autofocus @click="answerExternalTool(false)">{{ t("拒绝") }}</button>
      <button class="sheet-btn primary" type="button" @click="answerExternalTool(true)">{{ t("批准本次调用") }}</button>
    </div>
  </AssistantSheet>
</template>

<style scoped>
.call-details { margin: 18px 0; display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 8px 16px; font-size: 12px; }
.call-details dt { color: var(--fg-dim); }
.call-details dd { min-width: 0; margin: 0; overflow-wrap: anywhere; }
.call-details pre { margin: 0; max-height: 220px; overflow: auto; padding: 8px 10px; border: 1px solid var(--line); border-radius: 8px; background: var(--glass-inset); font: 12px/1.55 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; white-space: pre-wrap; word-break: break-word; }
</style>
