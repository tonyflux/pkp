<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { Events } from "@wailsio/runtime";
import { DriveService, type SavedSignIn } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { keychainName } from "../dom";
import { t } from "../i18n";
import { accountById, accounts, cancelSignIn, drive, nextSignIn, submitSignIn } from "../store";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";
import DeviceSignIn from "./DeviceSignIn.vue";

// No account prop: first sign-in. Empty account: add. Otherwise renew just that owner.
const props = defineProps<{ account?: string; keepCurrent?: boolean }>();
const emit = defineEmits<{ cancel: []; network: [] }>();
const initial = props.account === undefined;
const prefix = initial ? "login" : "account";
const login = props.account === undefined ? drive.status?.account : accountById(props.account)?.login;
const form = reactive({ login: login ?? "", password: "", label: "", remember: false, autoSignIn: false });
const saved = ref<SavedSignIn | null>(); // undefined while loading, null on failure
const usesSaved = computed(() => saved.value?.hasPassword && form.login.trim() === saved.value.account);
const tabs = ["qr", "password", "social"] as const;
type Mode = typeof tabs[number];
const mode = ref<Mode>("qr");
const device = ref<InstanceType<typeof DeviceSignIn>>();
const saving = ref(false);
const committing = computed(() => saving.value || !!device.value?.committing);
const loginField = ref<HTMLInputElement>();
const passwordField = ref<HTMLInputElement>();
const shown = ref(false);
const pending = ref(0);
const error = ref("");
const network = ref(false);
let changing = false;
const offCommit = Events.On("drive:password-committing", ({ data }) => {
  if (data === pending.value) saving.value = true;
});

onMounted(async () => {
  const s = await DriveService.SavedSignIn(props.account ?? "").catch(() => null);
  saved.value = s;
  if (!s) return;
  if ((initial || props.account) && s.account && (!form.login || form.login === login)) form.login = s.account;
  form.remember = s.remember;
  form.autoSignIn = s.autoSignIn;
});
onBeforeUnmount(() => {
  offCommit();
  if (pending.value && !saving.value) void cancelSignIn(pending.value);
  pending.value = 0;
});

async function cancel() {
  if (changing || committing.value) return false;
  device.value?.stop();
  const seq = pending.value;
  if (!seq) return true;
  changing = true;
  const outcome = await cancelSignIn(seq);
  changing = false;
  if (pending.value !== seq) return outcome === "cancelled" || outcome === "ended";
  // The native claim can precede its event. On a lost cancel reply keep
  // waiting for the original request rather than discarding its receipt.
  if (saving.value || outcome === "committing" || !outcome) {
    saving.value = true;
    return false;
  }
  pending.value = 0;
  form.password = "";
  return true;
}
function clearError() {
  error.value = "";
  network.value = false;
}
defineExpose({ cancel, clearError, committing });

function moveTab(step: number) {
  void setMode(tabs[(tabs.indexOf(mode.value) + step + tabs.length) % tabs.length]);
}

async function setMode(value: Mode) {
  if (mode.value === value || changing || committing.value) return;
  if (pending.value && !(await cancel())) return;
  device.value?.stop();
  clearError();
  shown.value = false;
  mode.value = value;
  await nextTick();
  document.getElementById(`${prefix}-${value}-tab`)?.focus();
}

async function submit() {
  if (saved.value === undefined || pending.value || changing || mode.value !== "password") return;
  const login = form.login.trim(), label = form.label.trim();
  if (!login || (!form.password && !usesSaved.value)) {
    error.value = t("请填写账号和密码");
    (login ? passwordField : loginField).value?.focus();
    return;
  }
  if ([...label].length > 24) { error.value = t("本机备注最多 {n} 个字", { n: 24 }); return; }
  const seq = nextSignIn();
  clearError();
  shown.value = false;
  pending.value = seq;
  const result = await submitSignIn({ ...form, seq, epoch: accounts.signInEpoch, login, label, account: props.account ?? "", keepCurrent: props.keepCurrent });
  if (pending.value !== seq) return;
  pending.value = 0;
  saving.value = false;
  form.password = "";
  if (!result.failure || result.failure === "cancelled") return;
  // A failed commit can already have revoked the saved password.
  if (!form.remember && saved.value) saved.value.hasPassword = false;
  error.value = result.message || t("登录失败，请稍后再试");
  network.value = result.failure === "network";
  await nextTick();
  passwordField.value?.focus();
}
</script>

<template>
  <form class="signin" :class="{ initial }" novalidate @submit.prevent="submit">
    <div class="signin-tabs" role="tablist" :aria-label="t('登录方式')" @keydown.left.prevent="moveTab(-1)" @keydown.right.prevent="moveTab(1)">
      <button v-for="tab in tabs" :id="`${prefix}-${tab}-tab`" :key="tab" type="button" role="tab"
        :disabled="committing" :aria-selected="mode === tab" :aria-controls="`${prefix}-${tab}-panel`" :tabindex="mode === tab ? 0 : -1" @click="setMode(tab)">
        {{ tab === 'qr' ? t('扫码登录') : tab === 'password' ? t('密码登录') : t('第三方登录') }}
      </button>
    </div>
    <div v-if="mode !== 'password'" :id="`${prefix}-${mode}-panel`" role="tabpanel" :aria-labelledby="`${prefix}-${mode}-tab`">
      <DeviceSignIn ref="device" :key="mode" :browser="mode === 'social'" :account="account" :keep-current="keepCurrent" :network-link="initial" @network="emit('network')" />
      <p v-if="!initial && !account" class="foot">{{ t("登录后可在账号菜单中添加本机备注") }}</p>
      <div v-if="!initial" class="actions"><button type="button" :disabled="committing" @click="emit('cancel')">{{ t("取消") }}</button></div>
    </div>
    <div v-else :id="`${prefix}-password-panel`" class="password-panel" role="tabpanel" :aria-labelledby="`${prefix}-password-tab`">
      <p v-if="initial && error" class="notice" role="alert">
        {{ error }} <button v-if="network" type="button" class="notice-link" @click="emit('network')">{{ t("检查网络与代理") }}</button>
      </p>
      <label class="field">
        <span>{{ t("账号（邮箱或手机号）") }}</span>
        <input ref="loginField" v-model="form.login" :disabled="!!pending" autocomplete="username" spellcheck="false" placeholder="you@example.com" />
      </label>
      <div class="field">
        <label :for="`${prefix}-password`">{{ t("密码") }}</label>
        <div class="pw-field">
          <input :id="`${prefix}-password`" ref="passwordField" v-model="form.password" :disabled="!!pending" :type="shown ? 'text' : 'password'" autocomplete="current-password" autocapitalize="off" spellcheck="false" :placeholder="usesSaved ? t('已记住密码，可直接登录') : ''" />
          <button type="button" class="pw-eye" :disabled="!!pending" :aria-label="shown ? t('隐藏密码') : t('显示密码')" :aria-pressed="shown" @mousedown.prevent @click="shown = !shown">
            <Icon :name="shown ? 'eyeOff' : 'eye'" :size="18" />
          </button>
        </div>
      </div>
      <label v-if="!initial && !account" class="field">
        <span>{{ t("本机备注") }} <small>{{ t("可选") }}</small></span>
        <input v-model="form.label" :disabled="!!pending" maxlength="24" :placeholder="t('例如：影视收藏')" />
      </label>
      <div v-if="saved?.supported" class="choices">
        <button type="button" class="choice" :disabled="!!pending" :class="{ on: form.remember }" role="checkbox" :aria-checked="form.remember"
          :title="t('账号信息仅保存在本地，密码将加密存入系统{keychain}', { keychain: keychainName })" @click="form.remember = !form.remember; if (!form.remember) form.autoSignIn = false">
          <i class="box"><Icon v-if="form.remember" name="check" :size="12" /></i>{{ t("记住账号密码") }}
        </button>
        <button type="button" class="choice" :disabled="!!pending" :class="{ on: form.autoSignIn }" role="checkbox" :aria-checked="form.autoSignIn"
          :title="initial ? t('登录过期时自动重新登录，无需手动干预') : t('登录失效时用记住的密码自动登录')" @click="form.autoSignIn = !form.autoSignIn; if (form.autoSignIn) form.remember = true">
          <i class="box"><Icon v-if="form.autoSignIn" name="check" :size="12" /></i>{{ t("自动登录") }}
        </button>
      </div>
      <button v-if="initial" type="submit" class="primary submit" :class="{ working: pending }" :disabled="saved === undefined || !form.login.trim() || (!form.password && !usesSaved) || !!pending">
        <Orbit v-if="pending" :size="16" :label="t('登录中')" />{{ saving ? t("正在完成登录…") : pending ? t("登录中…") : t("登录") }}
      </button>
      <template v-else>
        <p class="notice" role="alert">{{ error }}</p>
        <div class="actions">
          <button type="button" :disabled="committing" @click="emit('cancel')">{{ t("取消") }}</button>
          <button type="submit" class="primary" :class="{ working: pending }" :disabled="saved === undefined || !!pending">
            <Orbit v-if="pending" :size="15" :label="t('正在登录')" />{{ saving ? t("正在完成登录…") : pending ? t("正在登录…") : account ? t("重新登录") : t("登录并添加") }}
          </button>
        </div>
      </template>
    </div>
    <p v-if="drive.status?.identityEndpoint" class="foot">{{ t("PKP 身份和偏好服务仅在你同意后启用。请勿分享云盘中的 /.pkp 文件夹。") }}</p>
  </form>
</template>

<style scoped>
.signin, .password-panel { display: flex; flex-direction: column; gap: 14px; }
.signin-tabs { display: flex; padding: 3px; border-radius: 10px; background: var(--accent-soft); }
.initial .signin-tabs { margin-bottom: 5px; }
.signin-tabs button { flex: 1; min-width: 0; padding: 9px 4px; border: 0; border-radius: 8px; background: transparent; color: var(--fg-dim); font-size: 13px; white-space: normal; }
.signin-tabs button[aria-selected="true"] { background: var(--primary); color: var(--on-primary); box-shadow: none; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field > span, .field > label { font-size: 13px; font-weight: 600; color: var(--fg); }
.initial .field > span, .initial .field > label { font-size: 12px; font-weight: inherit; color: var(--fg-dim); }
.signin:not(.initial) .field input { height: 44px; font-size: 15px; }
.field small, .foot { font-size: 12px; font-weight: 400; color: var(--fg-dim); margin: 0; }
.pw-field { position: relative; display: flex; }
.pw-field input { flex: 1; min-width: 0; padding-right: 44px; }
.pw-eye { position: absolute; right: 2px; top: 50%; transform: translateY(-50%); width: 36px; min-height: 34px; padding: 0; border-color: transparent; background: transparent; color: var(--fg-dim); }
.pw-eye:active:not(:disabled) { transform: translateY(-50%); }
.choices { display: flex; flex-wrap: wrap; gap: 18px; }
.initial .choices { row-gap: 8px; margin-top: -2px; }
.choice { min-height: 0; padding: 0; gap: 8px; border: none; border-radius: 6px; background: none; color: var(--fg-dim); font-size: 13px; font-weight: 500; }
.initial .choice { padding: 2px 0; }
.choice:hover:not(:disabled), .choice.on { background: none; color: var(--fg); }
.box { display: grid; place-items: center; width: 16px; height: 16px; border-radius: 5px; border: 1.5px solid var(--line-strong); color: var(--on-primary); transition: background var(--dur) var(--ease), border-color var(--dur) var(--ease); }
.choice.on .box { border-color: transparent; background: var(--primary) border-box; }
.submit { min-height: 44px; font-size: 15px; }
.actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 10px; margin-top: 4px; }
.actions button { min-width: 96px; min-height: 40px; padding: 0 18px; font-size: 14px; font-weight: 600; }
.notice { margin: 0; padding: 10px 13px; border-radius: 12px; font-size: 13px; background: color-mix(in srgb, var(--danger) 14%, transparent); border: 1px solid color-mix(in srgb, var(--danger) 40%, transparent); color: var(--danger); text-wrap: pretty; }
.notice:empty { margin-top: -14px; padding: 0; border: 0; background: none; }
.notice-link { min-height: 0; margin-left: 4px; padding: 0; border: none; background: none; color: inherit; font-size: 13px; font-weight: 600; text-decoration: underline; }
.notice-link:hover:not(:disabled) { background: none; }
@media (max-height: 740px) { .initial { gap: 10px; } }
</style>
