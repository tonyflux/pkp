<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { Browser } from "@wailsio/runtime";
import Icon from "./Icon.vue";
import Logo from "./Logo.vue";
import Orbit from "./Orbit.vue";
import Toggle from "./Toggle.vue";
import UpdateNotes from "./UpdateNotes.vue";
import UpdateDownload from "./UpdateDownload.vue";
import { bytes } from "../format";
import { onLinux, systemName } from "../dom";
import { N_, t, intlTag } from "../i18n";
import { updatePageOpen, useUpdatePresentation } from "../updatePresentation";
import { watchUpdates, checkUpdates, downloadUpdate, cancelUpdate, ignoreUpdate, remindUpdateLater, setAutomaticUpdates } from "../updatestore";

onMounted(() => { updatePageOpen.value = true; void watchUpdates(); });
onBeforeUnmount(() => { updatePageOpen.value = false; });
const {
  state, busy, pending, error, status, installReady, installLabel, installNote, restartAndInstall,
} = useUpdatePresentation();
const checkedAt = computed(() => {
  const value = state.value?.lastChecked;
  return value ? new Date(value).toLocaleString(intlTag()) : "";
});

const communityLinks = [
  { href: "https://github.com/tonyflux/pkp/issues/new?template=feature_request.yml", label: N_("意见反馈"), description: N_("在 GitHub 公开提交建议，需要 GitHub 账号"), icon: "text" },
  { href: "https://t.me/+JKfP8XaSayg5OTU1", label: N_("Telegram 交流群"), description: N_("交流使用问题、建议与更新动态"), icon: "shares" },
  { href: "https://github.com/tonyflux/pkp", label: N_("GitHub 项目"), description: N_("查看源码与发布版本"), icon: "terminal" },
];
const communityError = ref("");

async function openCommunity(href: string) {
  communityError.value = "";
  try {
    await Browser.OpenURL(href);
  } catch (err) {
    communityError.value = t("无法打开链接：{error}", { error: err instanceof Error ? err.message : String(err) });
  }
}
</script>

<template>
  <section class="update-settings" :aria-label="t('关于与更新')">
    <h2>{{ t("关于与更新") }}</h2>
    <p class="lead">{{ t("检查新版本、查看更新说明，或下载官方安装包。") }}</p>
    <div class="update-card glass-well version-card">
      <div class="version-row">
        <Logo :size="38" />
        <div class="version"><strong>PKP</strong><span>{{ t("当前版本 {version}", { version: state?.current || "—" }) }}</span></div>
        <button class="pill check" :class="{ working: state?.phase === 'checking' }" :disabled="!state?.supported || busy" @click="checkUpdates">{{ t("检查更新") }}</button>
      </div>
      <div class="result-head">
        <p class="status" :class="{ available: state?.phase === 'available' }" role="status"><Orbit v-if="busy" :size="15" :label="status" /><span v-else-if="state?.phase === 'available'" class="status-dot" aria-hidden="true" />{{ status }}</p>
        <p v-if="checkedAt" class="muted checked-at">{{ t("上次检查：{time}", { time: checkedAt }) }}</p>
      </div>
      <template v-if="state?.info">
        <h3 class="release-version">PKP {{ state.info.version }}</h3>
        <p class="muted release-meta">{{ state.info.publishedAt.slice(0, 10) }} · {{ bytes(state.info.size) }}</p>
        <p v-if="!state.info.compatible" class="error">{{ onLinux ? t("此更新需要 glibc {version} 或更新版本（Ubuntu 24.04 或兼容发行版）。", { version: state.info.minOS }) : t("此更新需要 {system} {version} 或更新版本。", { system: systemName, version: state.info.minOS }) }}</p>
      </template>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <template v-if="state?.info">
        <UpdateDownload v-if="state.phase === 'downloading'" :received="state.received" :size="state.info.size" :pending="pending" @cancel="cancelUpdate" />
        <div v-else class="actions">
          <button v-if="installReady" class="pill primary" :class="{ working: busy }" :disabled="!state.supported || busy" @click="restartAndInstall"><Icon name="restore" :size="17" />{{ installLabel }}</button>
          <button v-else class="pill primary" :disabled="!state.supported || busy || !state.info.compatible" @click="downloadUpdate"><Icon name="download" :size="17" />{{ t("下载更新") }}</button>
          <button class="pill" :disabled="busy" @click="remindUpdateLater">{{ t("稍后提醒") }}</button>
          <button class="quiet" :disabled="busy" @click="ignoreUpdate">{{ t("忽略此版本") }}</button>
        </div>
        <p class="muted safety"><Icon name="shield" :size="13" />{{ t("不会自动安装，账号与本地设置均会保留。") }}</p>
      </template>
    </div>

    <div v-if="state?.info" class="release">
      <UpdateNotes :key="state.info.version" :notes="state.info.notes" />
      <p class="muted install-note">{{ installNote }}</p>
    </div>

    <div class="update-card glass-well automatic">
      <div><strong>{{ t("自动检查更新") }}</strong><p class="muted">{{ t("启动时及每隔 24 小时检查一次新版本；不会在后台自动下载或安装，也不会上传账号、文件信息或统计标识符。") }}</p></div>
      <Toggle :model-value="!!state?.automatic" :label="t('自动检查更新')" :disabled="!state?.supported || busy" @update:model-value="setAutomaticUpdates" />
    </div>

    <section class="community" aria-labelledby="community-title">
      <h3 id="community-title">{{ t("社区与反馈") }}</h3>
      <div class="community-links">
        <a v-for="link in communityLinks" :key="link.href" class="community-link" :href="link.href" target="_blank" rel="noopener noreferrer" @click.prevent="openCommunity(link.href)">
          <span class="community-icon"><Icon :name="link.icon" :size="20" /></span>
          <span class="community-copy"><strong>{{ t(link.label) }}</strong><span>{{ t(link.description) }}</span></span>
          <Icon class="external" name="popout" :size="16" />
        </a>
      </div>
      <p class="community-note">{{ t("反馈公开可见，请勿填写密码、令牌等敏感信息。") }}</p>
      <p v-if="communityError" class="error" role="alert">{{ communityError }}</p>
    </section>
  </section>
</template>

<style scoped>
.update-settings { min-width: 0; container: update-settings / inline-size; }
h2 { margin: 0; font-size: 24px; letter-spacing: -.6px; }
.lead { color: var(--fg-dim); margin: 6px 0 16px; line-height: 1.6; font-size: 13px; }
.update-card { padding: 18px 20px; border-radius: 20px; }
.version-card { margin-bottom: 20px; }
.version-row, .automatic { display: flex; align-items: center; gap: 12px; }
.version-row { padding-bottom: 14px; border-bottom: 1px solid var(--line); }
.version { display: grid; gap: 3px; flex: 1; min-width: 0; }
.version strong { font-size: 17px; }
.version span, .muted { font-size: 12px; color: var(--fg-dim); line-height: 1.6; }
.check { font-size: 12px; }
.result-head { display: flex; flex-wrap: wrap; align-items: baseline; justify-content: space-between; gap: 6px 14px; margin-top: 14px; }
.status { display: flex; align-items: center; gap: 7px; min-width: 0; margin: 0; font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; }
.status.available { color: var(--accent); }
.status-dot { flex: none; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.checked-at { margin: 0; font-size: 11px; }
.release-version { margin: 5px 0 2px; font-size: 28px; line-height: 1.25; letter-spacing: -.7px; overflow-wrap: anywhere; }
.release-meta { margin: 0; }
.error { color: var(--danger); font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; margin: 10px 0 0; }
.actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-top: 14px; }
.actions button { max-width: 100%; white-space: normal; overflow-wrap: anywhere; font-size: 12px; }
.actions .primary { min-height: 38px; padding: 8px 18px; font-size: 13px; }
.safety { display: flex; align-items: flex-start; gap: 5px; margin: 11px 0 0; font-size: 11px; }
.safety > svg { margin-top: 2px; color: var(--success); }
.release { margin: 0 2px 22px; }
h3 { margin: 0; font-size: 14px; }
.install-note { margin: 14px 0 0; font-size: 11px; }
.download { margin-top: 16px; }
.automatic { justify-content: space-between; padding: 15px 18px; margin-bottom: 22px; border-radius: 16px; }
.automatic > div { min-width: 0; }
.automatic strong { font-size: 13px; }
.automatic .muted { margin: 5px 0 0; font-size: 11px; }
.community { margin: 0 2px; }
.community h3 { margin-bottom: 4px; }
.community-links { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 20px; }
.community-link { display: flex; align-items: center; gap: 10px; padding: 12px 0; color: var(--fg); text-decoration: none; }
.community-icon { display: grid; place-items: center; flex: none; width: 30px; height: 30px; border-radius: 10px; color: var(--accent); background: var(--accent-soft); }
.community-copy { display: grid; gap: 3px; flex: 1; min-width: 0; overflow-wrap: anywhere; }
.community-copy strong { font-size: 12px; }
.community-copy > span { color: var(--fg-dim); font-size: 11px; line-height: 1.6; }
.community-link > .external { color: var(--fg-dim); }
.community-note { margin: 4px 0 0; color: var(--fg-dim); font-size: 11px; line-height: 1.6; }
.community-link:focus-visible { outline: 2px solid var(--accent); outline-offset: 4px; border-radius: 8px; }
@media (hover: hover) { .community-link:hover .community-copy strong { color: var(--accent); } }
@container update-settings (max-width: 460px) {
  .update-card { padding: 15px 16px; }
  .version-row { flex-wrap: wrap; gap: 10px; }
  .version { flex-basis: 120px; }
  .check { max-width: 100%; white-space: normal; }
  .community-links { grid-template-columns: minmax(0, 1fr); }
  .community-link + .community-link { border-top: 1px solid var(--line); }
}
</style>
