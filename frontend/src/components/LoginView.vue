<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from "vue";
import Icon from "./Icon.vue";
import { lazyView } from "../lazyView";
import Logo from "./Logo.vue";
import SignInForm from "./SignInForm.vue";
import { loadProxySettings, openSettings, openSignUp, proxySettings, ui } from "../store";
import { PROXY_MODES } from "../proxydraft";
import { t } from "../i18n";

// Only opening the login network dialog needs the proxy editor.
const LoginProxySheet = lazyView(() => import("./LoginProxySheet.vue"));
const form = ref<InstanceType<typeof SignInForm>>();
const netOpen = ref(false);
const netButton = ref<HTMLButtonElement>();
onMounted(() => void loadProxySettings());

// The route in force, in the words of Connection Method; a custom one names its server.
const netLabel = computed(() => {
  const s = proxySettings.value;
  if (!s) return "";
  if (s.mode === "custom") return `${s.scheme.toUpperCase()} ${s.host}:${s.port}`;
  return PROXY_MODES.find((m) => m.key === s.mode)?.label ?? "";
});

async function leaveLogin(target: "privacy" | "updates" | "lan") {
  if (form.value && !(await form.value.cancel())) return;
  if (target === "lan") ui.route = "lan";
  else openSettings(target);
}

async function closeNet() {
  netOpen.value = false;
  await nextTick();
  netButton.value?.focus();
}

</script>

<template>
  <div class="login-wrap">
    <section class="login glass glass-sheet">
      <header style="--wails-draggable: drag">
        <Logo :size="48" />
        <div>
          <h1>PKP</h1>
          <p>for PikPak</p>
        </div>
        <button
          ref="netButton"
          type="button"
          class="net-button"
          :class="{ on: proxySettings.value?.mode === 'custom' }"
          style="--wails-draggable: no-drag"
          :aria-label="t('网络与代理')"
          :title="t('网络与代理：选择 PKP 的联网方式')"
          @click="netOpen = true"
        >
          <Icon name="globe" :size="19" />
        </button>
      </header>

      <SignInForm ref="form" @network="netOpen = true" />

      <!-- PKP has no sign-up form: PikPak's own page opens in the browser. -->
      <p class="signup">
        {{ t("还没有 PikPak 账号？") }}
        <button type="button" class="signup-link" :title="t('在浏览器中打开 PikPak 注册页')" @click="openSignUp">
          {{ t("注册") }}<Icon name="arrowRight" :size="14" />
        </button>
      </p>

      <!-- The route in force, said where it is read; changing it is the globe above. -->
      <p v-if="netLabel" class="net">
        <Icon name="globe" :size="14" />
        {{ t("网络与代理") }} · {{ netLabel }}
      </p>
      <div class="settings-links">
        <button class="quiet" type="button" :disabled="form?.committing" @click="leaveLogin('privacy')">{{ t("tab|隐私与安全") }}</button>
        <button class="quiet" type="button" :disabled="form?.committing" @click="leaveLogin('updates')">{{ t("关于与更新") }}</button>
        <button class="quiet" type="button" :disabled="form?.committing" data-lan-entry @click="leaveLogin('lan')">{{ t("局域网共享") }}</button>
      </div>
    </section>

    <LoginProxySheet v-if="netOpen" @close="closeNet" @applied="form?.clearError(); closeNet()" />
  </div>
</template>

<style scoped>
.settings-links { display: flex; flex-wrap: wrap; justify-content: center; gap: 8px 16px; }
.login-wrap {
  position: relative;
  z-index: 1;
  height: 100%;
  overflow-y: auto;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  place-items: center;
  align-items: safe center;
  padding: clamp(16px, 5vw, 40px);
}

.login {
  width: 400px;
  max-width: 100%;
  padding: 26px;
  border-radius: var(--radius-sheet);
  display: flex;
  flex-direction: column;
  gap: 14px;
}

header {
  display: flex;
  align-items: center;
  gap: 12px;
  padding-bottom: 4px;
}

h1 {
  margin: 0;
  font-size: 21px;
  line-height: 1.2;
}

header p {
  margin: 0;
  font-size: 12px;
  color: var(--fg-dim);
}

.signup {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 4px;
  margin: -2px 0 0;
  font-size: 13px;
  color: var(--fg-dim);
}

/* A link in the sentence, not a pill: the global button chrome is undone. */
.signup-link {
  min-height: 0;
  padding: 2px 4px;
  gap: 3px;
  border: none;
  border-radius: 6px;
  background: none;
  color: var(--accent);
  font-size: 13px;
  font-weight: 600;
}

.signup-link:hover:not(:disabled) {
  background: var(--accent-soft);
  color: var(--accent);
}

/* Network & Proxy in the header's corner: a round glass button, tinted while a
   proxy of PKP's own is in force. */
.net-button {
  width: 38px;
  height: 38px;
  min-height: 38px;
  margin-left: auto;
  padding: 0;
  border-radius: 50%;
  color: var(--fg-dim);
}

.net-button:hover:not(:disabled) {
  color: var(--fg);
}

.net-button.on {
  border-color: color-mix(in srgb, var(--accent) 55%, transparent);
  background: var(--accent-soft);
  color: var(--accent);
}

/* The route in force: read-only, under everything else. */
.net {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  margin: -6px 0 0;
  color: var(--fg-dim);
  font-size: 12px;
  font-weight: 500;
  overflow-wrap: anywhere;
}

.net svg {
  flex: none;
}

.settings-links > .quiet { min-height: 28px; padding: 4px 10px; font-size: 12px; }

@media (max-height: 740px) {
  .login-wrap { padding: 16px; }
  .login { padding: 20px; gap: 10px; }
}
</style>
