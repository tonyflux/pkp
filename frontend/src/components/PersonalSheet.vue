<script setup lang="ts">
import { computed, watch } from "vue";
import { t } from "../i18n";
import { accounts, ui } from "../store";
import { openPersonal, personal, personalAction, personalBusy, personalOwner, usePersonalLogin } from "../personal";
import AssistantSheet from "./AssistantSheet.vue";

const props = defineProps<{ blocked: boolean }>();
const available = usePersonalLogin();
const quiet = computed(() => available.value && ui.route !== "settings" && ui.route !== "lan" && ui.route !== "viewer");
const allowed = computed(() => !props.blocked && !accounts.dialog && !ui.accountsOpen && (quiet.value || ui.route === "settings"));

// Workspace sheets are teleported to body. Only watch for their dismissal while an
// unanswered invitation is waiting, without observing mutations inside the file list.
watch(() => allowed.value && quiet.value && personal.status?.choice === "ask" && !personalBusy.value && !personal.dialog && !personal.error,
  (ready, _, cleanup) => {
    if (!ready) return;
    if (!document.querySelector(".scrim, [aria-modal='true']")) return openPersonal("login");
    const observer = new MutationObserver(() => {
      if (allowed.value && quiet.value && !document.querySelector(".scrim, [aria-modal='true']")) openPersonal("login");
    });
    observer.observe(document.body, { childList: true });
    cleanup(() => observer.disconnect());
  }, { flush: "post", immediate: true });

const restoring = computed(() => personal.dialog === "restore");
function close() {
  if (personalBusy.value) return;
  if (restoring.value) personal.dialog = "";
  else void personalAction("logout");
}
</script>

<template>
  <AssistantSheet v-if="personal.dialog && personalOwner && allowed" :key="personal.status?.accountId"
    labelledby="personal-sheet-title" :wide="!restoring" :dismissable="!personalBusy" @close="close">
    <span class="sheet-eyebrow" :title="personalOwner">PikPak · <bdi>{{ personalOwner }}</bdi></span>
    <template v-if="restoring">
      <h2 id="personal-sheet-title">{{ t("恢复最新的偏好备份？") }}</h2>
      <p class="sheet-lede">{{ t("将用此云盘的最新备份覆盖本机所有账号共用的主题模式和文件视图（网格或列表），其他设置不变。") }}</p>
    </template>
    <template v-else>
      <h2 id="personal-sheet-title">{{ t("启用 PKP 免密登录？") }}</h2>
      <p class="sheet-lede">{{ t("可在不同设备间手动备份和恢复主题模式与文件视图（网格或列表），不会自动同步。跳过不影响正常使用。") }}</p>
      <div class="disclosure">
        <p>{{ t("PKP 将在云盘根目录创建或使用 /.pkp，在 /.pkp/login.json 中保存本机随机生成的凭据。PikPak 用户 ID 仅在本机用于绑定凭据。这是独立的 PKP 身份，不是 PikPak 官方登录，与许可证和使用统计无关。") }}</p>
        <strong>{{ t("请勿分享此文件或 /.pkp 文件夹。能读取凭据的人可以冒用你的 PKP 身份。") }}</strong>
        <p>{{ t("每次手动备份都会新增一个 /.pkp/preferences-*.json 文件。保留旧版本，仅支持恢复最新一份。") }}</p>
        <p>{{ t("PKP 登录服务（Cloudflare · personal.pkpapp.cc）验证签名，保留公钥、最新的随机备份编号及时间，用 IP 限流。会话有效期为 30 分钟。") }}</p>
        <p>{{ t("不会向该服务发送 PikPak 用户 ID、密码、令牌、文件名、路径、偏好内容或登录私钥。") }}</p>
      </div>
      <p class="sheet-small">{{ t("启用后，本机将为此账号自动登录 PKP。可在「设置 → 账号管理」中启用或停用，停用不会删除云盘文件或远端记录。") }}</p>
    </template>
    <p v-if="personal.error" class="sheet-error" role="alert">{{ personal.error }}</p>
    <div class="sheet-actions">
      <button type="button" class="sheet-btn" data-autofocus :disabled="personalBusy" @click="close">{{ restoring ? t("取消") : t("暂不登录") }}</button>
      <button v-if="restoring" type="button" class="sheet-btn primary" @click="personalAction('restore')">{{ t("恢复并覆盖") }}</button>
      <button v-else type="button" class="sheet-btn primary" :disabled="personalBusy" @click="personalAction('login')">
        {{ personalBusy ? t("正在登录…") : t("同意并登录") }}
      </button>
    </div>
  </AssistantSheet>
</template>

<style scoped>
.sheet-eyebrow { flex: none; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.sheet-btn { white-space: normal; }
.disclosure {
  margin-top: 14px;
  padding: 12px 0;
  border-block: 1px solid var(--line);
  color: var(--fg-dim);
  font-size: 12px;
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.disclosure p { margin: 0; }
.disclosure > :not(:first-child) { margin-top: 8px; }
.disclosure strong { display: block; color: var(--warning); font-weight: 600; }
</style>
