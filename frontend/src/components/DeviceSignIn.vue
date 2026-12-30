<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import qrcode from "qrcode-generator";
import { DriveService } from "../../bindings/github.com/tonyflux/pkp/internal/services";
import { accounts, cancelSignIn, finishDeviceSignIn, nextSignIn } from "../store";
import ConfirmInline from "./ConfirmInline.vue";
import Icon from "./Icon.vue";
import Orbit from "./Orbit.vue";
import { t } from "../i18n";

const props = withDefaults(defineProps<{ account?: string; networkLink?: boolean; keepCurrent?: boolean; browser?: boolean }>(), { account: "" });
const emit = defineEmits<{ network: [] }>();
const providers = ["Google", "Apple", "Facebook"] as const;
type Provider = typeof providers[number];
const state = ref(props.browser ? "idle" : "loading");
const grant = ref<{ provider: Provider; opened: boolean; launch: "idle" | "opening" | "failed" | "unknown" }>();
const confirmOpen = ref<Provider>();
const launching = computed(() => state.value === "loading" || grant.value?.launch === "opening");
const committing = computed(() => state.value === "committing" || state.value === "complete");
const image = ref("");
const message = ref("");
const deadline = ref(0);
const now = ref(Date.now());
const remaining = computed(() => Math.max(0, Math.ceil((deadline.value - now.value) / 1000)));
const timeLeft = computed(() => `${Math.floor(remaining.value / 60).toString().padStart(2, "0")}:${(remaining.value % 60).toString().padStart(2, "0")}`);
const terminal = computed(() => ["expired", "denied", "error", "cancelled"].includes(state.value));
const status = computed(() => {
  if (grant.value?.launch === "failed") return t("无法打开系统浏览器进行授权，请检查系统默认浏览器设置。");
  if (grant.value?.launch === "unknown") return t("无法确认浏览器是否已打开。请先关闭旧登录标签页，再重试。");
  if (message.value) return message.value;
  switch (state.value) {
    case "idle": return "";
    case "scanned": return props.browser ? t("请在浏览器中确认登录") : t("已扫码，请在手机上确认");
    case "expired": return props.browser ? t("登录链接已过期，请重试") : t("二维码已失效");
    case "cancelled":
    case "denied": return t("已取消授权");
    case "network": return image.value || grant.value ? t("网络连接中断，正在重试") : t("网络连接失败，请重试");
    case "committing": return t("正在完成登录…");
    case "error": return props.browser ? t("登录失败，请稍后再试") : t("暂时无法生成二维码");
    case "complete": return t("登录成功");
    case "loading": return props.browser ? t("登录中…") : t("正在生成二维码…");
    default: return grant.value ? t("等待 {provider} 登录", { provider: grant.value.provider }) : t("等待扫码");
  }
});
let request = 0;
let session = "";
let interval = 2;
let pollTimer: ReturnType<typeof setTimeout> | undefined;
let clock: ReturnType<typeof setInterval> | undefined;
let polling = false;
function stopTimers() {
  clearTimeout(pollTimer);
  clearInterval(clock);
}
function schedule(serial: number) {
  clearTimeout(pollTimer);
  pollTimer = setTimeout(() => void poll(serial), interval * 1000);
}
// Invalidate every continuation before releasing this grant. Remote terminal
// states have already been released by Go; only local stops need a cancel RPC.
function reset(next: string, reason = "") {
  request = 0;
  stopTimers();
  session = "";
  grant.value = undefined;
  confirmOpen.value = undefined;
  polling = false;
  deadline.value = 0;
  image.value = "";
  message.value = reason;
  state.value = next;
}
function stop(next = "idle") {
  if (request) void cancelSignIn(request);
  reset(next);
}
defineExpose({ committing, stop });

async function poll(serial: number) {
  if (serial !== request || polling) return;
  if (deadline.value <= Date.now()) return stop("expired");
  polling = true;
  try {
    const result = await DriveService.PollQRSignIn(session);
    if (serial !== request) return;
    if (result.state === "authorized") {
      // A poll accepted before expiry still counts. No other callback or new
      // form can request a commit for this grant once we consume its id.
      const id = session;
      if (grant.value) accounts.needsBrowserTabConfirmation = false;
      reset("committing");
      const receipt = await finishDeviceSignIn(id, serial).catch(() => null);
      if (!receipt) return reset("error");
      state.value = !receipt.failure ? "complete" : receipt.failure === "cancelled" ? "cancelled" : "error";
      message.value = receipt.message;
      return;
    }
    interval = Math.max(1, result.interval || interval);
    state.value = result.state;
    message.value = result.message;
    if (terminal.value) return reset(result.state, result.message);
  } catch {
    if (serial !== request) return;
    message.value = "";
    state.value = "network";
  }
  polling = false;
  if (deadline.value <= Date.now()) return stop("expired");
  schedule(serial);
}

async function openBrowser() {
  const current = grant.value!;
  if (deadline.value <= Date.now()) { if (!polling) stop("expired"); return; }
  current.launch = "opening";
  accounts.needsBrowserTabConfirmation = true;
  const result = await DriveService.OpenQRSignIn(session).catch(() => "unknown");
  if (grant.value !== current) return;
  if (result !== "opened") {
    current.launch = result === "failed" ? "failed" : "unknown";
    accounts.needsBrowserTabConfirmation = current.opened || current.launch === "unknown";
    return;
  }
  current.launch = "idle";
  if (current.opened) return;
  if (deadline.value <= Date.now()) return stop("expired");
  current.opened = true;
  schedule(request);
}

function disabled(provider: Provider) {
  return launching.value || committing.value || !!confirmOpen.value || (!!grant.value?.opened && grant.value.provider !== provider);
}
function choose(provider: Provider) {
  if (disabled(provider)) return;
  if (accounts.needsBrowserTabConfirmation) {
    confirmOpen.value = provider;
    return;
  }
  void begin(provider);
}

async function begin(provider?: Provider) {
  confirmOpen.value = undefined;
  if (provider) accounts.needsBrowserTabConfirmation = false;
  if (provider && provider === grant.value?.provider) return openBrowser();
  stop("loading");
  if (provider) grant.value = { provider, opened: false, launch: "idle" };
  const serial = request = nextSignIn();
  try {
    const result = await DriveService.BeginQRSignIn({ seq: serial, epoch: accounts.signInEpoch, provider, account: props.account, label: "", keepCurrent: props.keepCurrent });
    if (serial !== request) return;
    if (result.state !== "waiting") return reset(result.state, result.message);
    session = result.id;
    interval = Math.max(1, result.interval || 2);
    deadline.value = Date.parse(result.expiresAt);
    if (!session || !Number.isFinite(deadline.value)) return stop("error");
    now.value = Date.now();
    if (deadline.value <= now.value) return stop("expired");
    state.value = "waiting";
    clock = setInterval(() => {
      now.value = Date.now();
      if (remaining.value === 0) {
        stopTimers();
        if (!polling) stop("expired");
      }
    }, 1000);
    if (provider) return openBrowser();
    if (!result.url) return stop("error");
    const code = qrcode(0, "M");
    code.addData(result.url, "Byte");
    code.make();
    image.value = code.createDataURL(4, 16);
    schedule(serial);
  } catch {
    if (serial === request) stop("error");
  }
}
function retry() {
  if (polling) return;
  if (session && deadline.value > Date.now() && state.value === "network") {
    // Retry still observes the server's minimum polling interval.
    schedule(request);
  } else void begin();
}
watch(() => accounts.signInEpoch, () => {
  if (request) reset("cancelled");
}, { flush: "sync" });
onMounted(() => { if (!props.browser) void begin(); });
onBeforeUnmount(() => stop());
</script>

<template>
  <div v-if="browser" class="qr-signin browser-signin">
    <div class="providers">
      <button v-for="provider in providers" :key="provider" type="button" class="provider"
        :class="{ active: grant?.provider === provider, working: grant?.provider === provider && launching }"
        :disabled="disabled(provider)" @click="choose(provider)">
        <svg v-if="provider === 'Google'" class="brand" viewBox="0 0 18 18" aria-hidden="true">
          <path fill="#4285F4" d="M17.64 9.2q0-.96-.16-1.84H9v3.48h4.84a4.14 4.14 0 0 1-1.8 2.72v2.26h2.91c1.7-1.57 2.69-3.88 2.69-6.62Z"/>
          <path fill="#34A853" d="M9 18c2.43 0 4.47-.81 5.95-2.18l-2.91-2.26c-.81.54-1.84.86-3.04.86a5.4 5.4 0 0 1-5.08-3.73H.91v2.33A9 9 0 0 0 9 18Z"/>
          <path fill="#FBBC05" d="M3.92 10.69a5.4 5.4 0 0 1 0-3.38V4.98H.91a9 9 0 0 0 0 8.04Z"/>
          <path fill="#EA4335" d="M9 3.58c1.32 0 2.51.45 3.44 1.35l2.58-2.58A8.64 8.64 0 0 0 9 0 9 9 0 0 0 .91 4.98l3.01 2.33A5.4 5.4 0 0 1 9 3.58Z"/>
        </svg>
        <svg v-else-if="provider === 'Apple'" class="brand" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
          <path d="M17.3 1c.1 1.4-.49 2.86-1.32 3.85-.9 1.05-2.3 1.83-3.66 1.72-.17-1.35.52-2.84 1.33-3.76C14.57 1.75 16.1 1.05 17.3 1Zm3.81 16.2c-.43 1.25-1.04 2.44-1.82 3.55-1.03 1.45-1.98 2.3-3.24 2.25-1.24-.02-1.77-.74-3.47-.74-1.7 0-2.34.72-3.47.78-1.26.05-2.24-.98-3.28-2.48-2.1-3-3.63-8.39-1.46-11.54a5.3 5.3 0 0 1 4.54-2.65c1.42-.03 2.78.95 3.65.95.86 0 2.48-1.16 4.17-1a5.15 5.15 0 0 1 4.03 2.17 5.04 5.04 0 0 0 .35 8.71Z"/>
        </svg>
        <svg v-else class="brand" viewBox="0 0 24 24" aria-hidden="true">
          <circle cx="12" cy="12" r="12" fill="#0866ff"/>
          <path fill="white" d="M13.86 23.86v-8.43h2.79l.56-3.43h-3.35V9.77c0-.96.47-1.87 1.97-1.87h1.53V4.98a18 18 0 0 0-2.71-.24c-2.77 0-4.65 1.66-4.65 4.79V12H6.92v3.43H10v8.4a12 12 0 0 0 3.86.03Z"/>
        </svg>
        <span>{{ grant?.provider === provider && deadline ? t('重新打开 {provider} 登录', { provider }) : t('使用 {provider} 登录', { provider }) }}</span>
        <Orbit v-if="grant?.provider === provider && launching" :size="16" />
        <Icon v-else-if="grant?.provider === provider" name="popout" :size="16" />
      </button>
    </div>
    <ConfirmInline v-if="confirmOpen" class="close-tab" :message="t('请先关闭之前的登录标签页，以免授权冲突。')"
      :confirm-label="t('已关闭，继续使用 {provider}', { provider: confirmOpen })" :cancel-label="t('返回')"
      @confirm="begin(confirmOpen)" @cancel="confirmOpen = undefined" />
    <div v-else class="browser-status" :class="{ failed: grant?.launch === 'failed' || grant?.launch === 'unknown' || state === 'error' }" role="status" aria-live="polite">
      <span v-if="state === 'idle'">{{ t("在浏览器中登录后，请在 PikPak 确认设备。") }}</span>
      <span v-else>{{ status }}</span>
      <small v-if="deadline" aria-live="off" :aria-label="t('{n} 秒后失效', { n: remaining })"><Icon name="clock" :size="12" />{{ timeLeft }}</small>
    </div>
    <div v-if="!confirmOpen && ((networkLink && state === 'network') || grant)" class="network-actions">
      <button v-if="networkLink && state === 'network'" type="button" @click="emit('network')">{{ t("检查网络与代理") }}</button>
      <button v-if="grant" type="button" @click="stop()">{{ networkLink ? t('取消') : t('切换平台') }}</button>
    </div>
  </div>
  <div v-else class="qr-signin">
    <div class="instruction"><strong>{{ t("打开 PikPak App 扫一扫") }}</strong><p>{{ t("在手机上确认后，自动完成登录") }}</p></div>
    <div class="qr-square" :aria-busy="state === 'loading'">
      <img v-if="image && state !== 'scanned'" :src="image" :alt="t('PikPak 登录二维码')" />
      <div v-if="state === 'scanned'" class="qr-content scanned"><Icon name="check" :size="44" /><strong>{{ t("扫码成功") }}</strong><span>{{ t("请在 PikPak App 中确认登录") }}</span></div>
      <div v-else-if="terminal || (state === 'network' && !image)" class="qr-content mask"><span>{{ status }}</span><button type="button" class="primary" @click="retry">{{ t("刷新二维码") }}</button></div>
      <Orbit v-else-if="state === 'loading' || committing" :size="26" :label="status" />
    </div>
    <div class="qr-status"><span class="status-label" role="status" aria-live="polite"><i v-if="state === 'waiting'" class="waiting-dot" />{{ status }}</span><small v-if="deadline && !terminal && state !== 'complete'" :aria-label="t('{n} 秒后失效', { n: remaining })"><Icon name="clock" :size="12" />{{ timeLeft }}</small></div>
    <div v-if="state === 'network'" class="network-actions"><button type="button" @click="retry">{{ t("重试连接") }}</button><button v-if="networkLink" type="button" @click="emit('network')">{{ t("检查网络与代理") }}</button></div>
    <p class="privacy"><Icon name="lock" :size="13" />{{ t("无需在此输入账号密码") }}</p>
  </div>
</template>

<style scoped>
.qr-signin { display: flex; flex-direction: column; align-items: center; gap: 16px; text-align: center; min-width: 0; }
.instruction strong { font-size: 19px; font-weight: 600; }
.instruction p { margin: 6px 0 0; font-size: 12px; color: var(--fg-dim); }
.browser-signin { padding: 6px 0; }
.close-tab { width: 100%; }
.close-tab :deep(button) { max-width: 100%; white-space: normal; }
.providers { display: grid; gap: 10px; width: 100%; }
.provider { display: grid; grid-template-columns: 20px 1fr 20px; min-height: 46px; font-size: 14px; font-weight: 600; white-space: normal; }
.provider .brand { width: 20px; height: 20px; }
.provider.active, .provider:hover:not(:disabled) { background: var(--accent-soft); border-color: var(--accent); }
.provider.active { color: var(--accent); }
.browser-status { display: flex; align-items: baseline; justify-content: center; gap: 10px; min-height: 20px; color: var(--fg-dim); font-size: 12px; line-height: 1.5; text-wrap: pretty; overflow-wrap: anywhere; }
.browser-status.failed { color: var(--danger); }
.browser-signin .network-actions { margin-top: -8px; }
.qr-square { position: relative; display: grid; place-items: center; width: 206px; height: 206px; max-width: 100%; background: #fff; border: 1px solid rgba(0,0,0,.07); border-radius: 14px; overflow: hidden; color: #192532; }
.qr-square img { width: 100%; height: 100%; image-rendering: pixelated; }
.qr-content { position: absolute; inset: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; padding: 14px; font-size: 13px; }
.scanned { color: #27865a; }
.scanned span { color: #66717d; font-size: 12px; }
.mask { background: rgba(255,255,255,.8); }
.mask button { border-radius: 8px; padding: 8px 14px; }
.qr-status { width: 206px; max-width: 100%; min-height: 37px; display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; font-size: 12px; text-align: left; }
.status-label { display: inline-flex; align-items: center; gap: 6px; min-width: 0; }
.waiting-dot { flex: none; width: 6px; height: 6px; border-radius: 50%; background: var(--accent); }
.qr-status small, .browser-status small { display: inline-flex; align-items: center; gap: 4px; white-space: nowrap; font-variant-numeric: tabular-nums; }
.qr-status small, .browser-status small, .privacy { color: var(--fg-dim); font-size: 11px; }
.privacy { display: flex; align-items: center; justify-content: center; gap: 5px; margin: 0; }
.network-actions { display: flex; flex-wrap: wrap; align-items: center; justify-content: center; gap: 4px 8px; max-width: 100%; }
.network-actions button { min-height: 32px; max-width: 100%; padding: 6px 10px; border: 0; border-radius: 6px; background: transparent; color: var(--accent); font-size: 12px; font-weight: 600; white-space: normal; overflow-wrap: anywhere; }
.network-actions button:hover:not(:disabled) { background: transparent; color: var(--accent); text-decoration: underline; text-underline-offset: 3px; }
@media (max-height: 740px) {
  .qr-signin { gap: 12px; }
  .qr-status { min-height: 22px; }
}
</style>
