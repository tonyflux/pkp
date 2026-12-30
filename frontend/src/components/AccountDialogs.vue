<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from "vue";
import AssistantSheet from "./AssistantSheet.vue";
import SignInForm from "./SignInForm.vue";
import AccountIdentity from "./AccountIdentity.vue";
import { WORKSPACE_QUERY } from "../dom";
import { maskLogin } from "../format";
import {
  accountById,
  accountLabel,
  accountName,
  accounts,
  closeAccountDialog,
  cloudOf,
  currentAccount,
  drive,
  loadTasks,
  removeAccount,
  renameAccount,
  uploadActive,
} from "../store";
import { t } from "../i18n";

const LABEL_MAX = 24;

const dialog = computed(() => accounts.dialog);
const signin = ref<InstanceType<typeof SignInForm>>();
const renameField = ref<HTMLInputElement>();

// The account the dialog is about.
const subject = computed(() => {
  const d = dialog.value;
  if (!d) return null;
  return accountById(d.kind === "replace" ? d.owner : d.kind === "leave" ? d.target : d.account);
});

const currentLabel = computed(() => accountLabel(currentAccount.value) || t("当前账号"));

const title = computed(() => {
  const d = dialog.value;
  switch (d?.kind) {
    case "signin":
      return d.account ? t("重新登录「{name}」", { name: accountName(d.account) }) : t("添加 PikPak 账号");
    case "rename":
      return t("修改本机备注");
    case "remove":
      return t("退出并移除此账号？");
    case "leave":
      return t("尚有未提交的内容");
    case "replace":
      return t("播放此账号的视频？");
  }
  return "";
});

/* ---------- Local note ---------- */

const rename = reactive({ name: "", error: "", saving: false });

async function saveRename() {
  const d = accounts.dialog;
  if (d?.kind !== "rename" || rename.saving) return;
  const name = rename.name.trim();
  if (!name) {
    rename.error = t("请填写本机备注");
    renameField.value?.focus();
    return;
  }
  if ([...name].length > LABEL_MAX) {
    rename.error = t("本机备注最多 {n} 个字", { n: LABEL_MAX });
    renameField.value?.focus();
    return;
  }
  rename.error = "";
  rename.saving = true;
  const ok = await renameAccount(d.account, name);
  rename.saving = false;
  if (ok && accounts.dialog === d) closeAccountDialog();
}

/* ---------- Sign out and remove ---------- */

const removal = reactive({ removing: false, checking: false });

// Uploads on this computer that removing the account stops.
const localCount = computed(() => {
  const d = dialog.value;
  if (d?.kind !== "remove") return 0;
  return drive.uploads.filter((task) => task.account === d.account && uploadActive(task)).length;
});

const localText = computed(() =>
  localCount.value
    ? t("将停止此账号在本机的 {n} 个传输任务，并清除登录状态与缓存，已下载的文件将保留。", { n: localCount.value })
    : t("将清除此账号在本机的登录状态和缓存，已下载的文件将保留。"),
);

// Cloud-add tasks carry on on the server whatever happens here.
const cloudNote = computed(() => {
  const d = dialog.value;
  if (d?.kind !== "remove") return "";
  if (subject.value?.needsPassword) return t("暂无法获取云添加任务列表；移除账号不会取消云端任务。");
  if (removal.checking) return t("正在检查云添加任务…");
  const running = cloudOf(d.account).tasks.filter(
    (task) => task.phase !== "PHASE_TYPE_COMPLETE" && task.phase !== "PHASE_TYPE_ERROR",
  ).length;
  return running ? t("仍有 {n} 个云添加任务可能正在云端运行；移除账号仅停止本地追踪，不会取消云端任务。", { n: running }) : "";
});

async function confirmRemove() {
  const d = accounts.dialog;
  if (d?.kind !== "remove" || removal.removing) return;
  removal.removing = true;
  const ok = await removeAccount(d.account);
  removal.removing = false;
  if (ok && accounts.dialog === d) closeAccountDialog();
}

/* ---------- confirmation ---------- */

const leaveText = computed(() => {
  const d = dialog.value;
  if (d?.kind !== "leave") return "";
  return d.target
    ? t("「{what}」属于「{owner}」，不会转到「{target}」执行。", {
        what: d.what,
        owner: currentLabel.value,
        target: accountName(d.target),
      })
    : t("「{what}」属于「{owner}」，不会转到新账号执行。", { what: d.what, owner: currentLabel.value });
});

async function dismiss() {
  const d = dialog.value;
  if (signin.value && !(await signin.value.cancel())) return;
  if (dialog.value === d) closeAccountDialog();
}

watch(dialog, async (d) => {
  if (d?.kind === "rename") {
    Object.assign(rename, { name: subject.value?.label || accountLabel(subject.value), error: "", saving: false });
    await nextTick();
    renameField.value?.select();
  } else if (d?.kind === "remove") {
    Object.assign(removal, { removing: false, checking: false });
    if (!subject.value || subject.value.needsPassword) return;
    removal.checking = true;
    await loadTasks(false, d.account).catch(() => undefined);
    if (accounts.dialog === d) removal.checking = false;
  }
}, { immediate: true });

// The visible Switch account trigger, for when what opened the dialog is gone (a
// row of the panel, or a page the dialog's answer replaced).
function triggerFallback(): HTMLElement | null {
  const shown = Array.from(document.querySelectorAll<HTMLElement>("[data-account-trigger]")).filter((el) => el.offsetParent);
  return (window.matchMedia(WORKSPACE_QUERY).matches ? shown.at(-1) : shown[0]) ?? null;
}

</script>

<template>
  <AssistantSheet v-if="dialog" :key="dialog.kind + ':' + subject?.id" class="account-scrim"
    labelledby="account-dialog-title" :dismissable="!signin?.committing" :focus-fallback="triggerFallback" @close="dismiss">
    <h2 id="account-dialog-title">{{ title }}</h2>
    <div v-if="dialog.kind === 'signin'" class="body">
      <p class="lead">{{ dialog.account ? t("重新登录此账号即可恢复使用，原有任务仍归属该账号。") : t("添加更多 PikPak 账号，统一管理多个云盘空间。") }}</p>
      <SignInForm ref="signin" :account="dialog.account" :keep-current="!!dialog.shortcut" @cancel="dismiss" />
      <p class="foot">{{ dialog.shortcut ? t("登录后继续打开快捷方式，不切换浏览账号。") : t("登录成功后切换到此账号；同一账号不会重复添加。") }}</p>
    </div>

    <form v-else-if="dialog.kind === 'rename'" class="body" novalidate @submit.prevent="saveRename">
      <p class="lead">{{ t("仅修改在本机显示的名称，不影响 PikPak 账号昵称。") }}</p>
      <label class="field">
        <span>{{ t("本机备注") }}</span>
        <input ref="renameField" v-model="rename.name" :maxlength="LABEL_MAX" required data-autofocus />
      </label>
      <small v-if="subject" class="login">{{ maskLogin(subject.login) }}</small>
      <p class="error" :class="{ shown: !!rename.error }" role="alert">{{ rename.error }}</p>
      <div class="actions">
        <button type="button" @click="dismiss">{{ t("取消") }}</button>
        <button type="submit" class="primary" :class="{ working: rename.saving }" :disabled="rename.saving">{{ t("保存备注") }}</button>
      </div>
    </form>
    <div v-else-if="dialog.kind === 'remove'" class="body">
      <AccountIdentity class="owner" :account="subject" />
      <p class="lead">{{ localText }}</p>
      <p class="note">{{ t("该账号的同步任务也将一并取消，已同步完成的本地与云端文件均会保留。") }}</p>
      <p v-if="cloudNote" class="note" role="status">{{ cloudNote }}</p>
      <p class="foot">{{ t("仅在本机移除登录状态，不会删除云盘文件或取消已有分享。") }}</p>
      <div class="actions">
        <button type="button" data-autofocus @click="dismiss">{{ t("保留账号") }}</button>
        <button type="button" class="danger" :class="{ working: removal.removing }" :disabled="removal.removing" @click="confirmRemove">
          {{ removal.removing ? t("正在移除…") : t("退出并移除") }}
        </button>
      </div>
    </div>
    <div v-else class="body">
      <p v-if="dialog.kind === 'leave'" class="lead">{{ leaveText }}</p>
      <p v-else class="lead">{{ t("将停止「{from}」的播放并保存进度，再播放「{to}」的视频。", { from: accountLabel(subject) || t("原账号"), to: accountName(dialog.target) }) }}</p>
      <div class="actions">
        <button type="button" data-autofocus @click="dialog.resolve(false)">{{ dialog.kind === 'leave' ? t("留在当前账号") : t("继续原视频") }}</button>
        <button type="button" :class="dialog.kind === 'leave' ? 'danger' : 'primary'" @click="dialog.resolve(true)">{{ dialog.kind === 'leave' ? t("放弃并切换") : t("播放此视频") }}</button>
      </div>
    </div>
  </AssistantSheet>
</template>

<style>
.account-scrim.ai-scrim { z-index: 50; animation-duration: 0.16s; }
.account-scrim .ai-sheet { width: min(480px, calc(100vw - 32px)); gap: 14px; padding: 24px; border-radius: 28px; animation-duration: 0.16s; scrollbar-width: thin; }
.account-scrim #account-dialog-title { margin: 0; padding-right: 44px; font-size: 22px; font-weight: 700; overflow-wrap: anywhere; }
.account-scrim .ai-sheet-close { top: 18px; right: 16px; width: 40px; height: 40px; }
@media (prefers-reduced-motion: reduce) { .account-scrim.ai-scrim, .account-scrim .ai-sheet { animation: none; } }
</style>

<style scoped>
.body {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.lead {
  margin: 0;
  font-size: 14px;
  color: var(--fg-dim);
  overflow-wrap: anywhere;
  text-wrap: pretty;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.field > span,
.field > label {
  font-size: 13px;
  font-weight: 600;
  color: var(--fg);
}

.field input { height: 44px; font-size: 15px; }
.login {
  margin-top: -6px;
  font-size: 13px;
  color: var(--fg-dim);
}

.error {
  margin: 0;
  padding: 10px 13px;
  border-radius: 12px;
  font-size: 13px;
  background: color-mix(in srgb, var(--danger) 14%, transparent);
  border: 1px solid color-mix(in srgb, var(--danger) 40%, transparent);
  color: var(--danger);
  text-wrap: pretty;
}

/* Kept in the page while empty, so the alert is announced when words
   arrive; it takes no room then (the margin cancels the column's gap). */
.error:not(.shown) {
  margin-top: -14px;
  padding: 0;
  border: 0;
  background: none;
}

.note {
  margin: 0;
  padding: 12px 16px;
  border-radius: 14px;
  font-size: 14px;
  color: var(--fg);
  background: color-mix(in srgb, var(--fg) 6%, transparent);
  border: 1px solid var(--line);
  text-wrap: pretty;
}

.foot {
  margin: 0;
  overflow-wrap: anywhere;
  font-size: 12px;
  color: var(--fg-dim);
  text-wrap: pretty;
}

.actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 4px;
}

.actions button {
  min-width: 96px;
  min-height: 40px;
  padding: 0 18px;
  font-size: 14px;
  font-weight: 600;
}

</style>
