<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import SceneBackdrop from "./components/SceneBackdrop.vue";
import FloatingNav from "./components/FloatingNav.vue";
import FloatingToolbar from "./components/FloatingToolbar.vue";
import FilesView from "./components/FilesView.vue";
import { fileTasks } from "./filetasks";
import { lazyView } from "./lazyView";
import SavedHistoryDialogs from "./components/SavedHistoryDialogs.vue";
import { sync, syncDialog, watchSync } from "./syncstore";
import FileViewer from "./components/FileViewer.vue";
import PlayerView from "./components/PlayerView.vue";
import MusicPlayer from "./components/MusicPlayer.vue";
import ContextPanel from "./components/ContextPanel.vue";
import CompactPlaybackBar from "./components/CompactPlaybackBar.vue";
import CloudAddSheet from "./components/CloudAddSheet.vue";
import ShareImportSheet from "./components/ShareImportSheet.vue";
import NewFolderSheet from "./components/NewFolderSheet.vue";
import CreateShareSheet from "./components/CreateShareSheet.vue";
import RelocateSheet from "./components/RelocateSheet.vue";
import ExtractSheet from "./components/ExtractSheet.vue";
import RenameRulesSheet from "./components/RenameRulesSheet.vue";
import { vSlide } from "./slide";
import StatusPill from "./components/StatusPill.vue";
import LoginView from "./components/LoginView.vue";
import BootSplash from "./components/BootSplash.vue";
import AccountDialogs from "./components/AccountDialogs.vue";
import AccountScreen from "./components/AccountScreen.vue";
import AppLockPasswordSheet from "./components/AppLockPasswordSheet.vue";
import TelemetryNoticeSheet from "./components/TelemetryNoticeSheet.vue";
import PersonalSheet from "./components/PersonalSheet.vue";
import CrashFeedbackSheet from "./components/CrashFeedbackSheet.vue";
import ConnectivityNotice from "./components/ConnectivityNotice.vue";
import UpdateNotice from "./components/UpdateNotice.vue";
import PlaybackResumePrompt from "./components/PlaybackResumePrompt.vue";
import { updates, watchUpdates } from "./updatestore";
import { watchConnectivity } from "./connectivity";
import { WORKSPACE_QUERY, onMac, onWindows, useMedia } from "./dom";
import { t } from "./i18n";
import { accountById, accounts, appLocked, assistant, drive, notify, nowPlaying, openSettings, player, resumePromptInPlayer, settingsFocus, shortcutReview, telemetry, ui, useBackgroundCleanup, useTelemetryActivity, videoWorksShown } from "./store";
import AccountIdentity from "./components/AccountIdentity.vue";
import AssistantConfirmSheet from "./components/AssistantConfirmSheet.vue";
import AssistantConnectSheet from "./components/AssistantConnectSheet.vue";
import AssistantConsentSheet from "./components/AssistantConsentSheet.vue";
import AssistantExtensionFailure from "./components/AssistantExtensionFailure.vue";
import AssistantMCPApproval from "./components/AssistantMCPApproval.vue";

// The native player and viewer require synchronous mounting for handoff.
// These branches instead open independently on explicit user actions.
const FileTasks = lazyView(() => import("./components/FileTasks.vue"));
const SyncDraft = lazyView(() => import("./components/SyncDraft.vue"));
const SyncDialogs = lazyView(() => import("./components/SyncDialogs.vue"));
const UpdateSettings = lazyView(() => import("./components/UpdateSettings.vue"));
const PrivacySettings = lazyView(() => import("./components/PrivacySettings.vue"));
const TransfersView = lazyView(() => import("./components/TransfersView.vue"));
const SharesView = lazyView(() => import("./components/SharesView.vue"));
const SettingsView = lazyView(() => import("./components/SettingsView.vue"));
const AssistantView = lazyView(() => import("./components/AssistantView.vue"));
const CleanupView = lazyView(() => import("./components/CleanupView.vue"));
const PlayHistoryView = lazyView(() => import("./components/PlayHistoryView.vue"));
const SyncView = lazyView(() => import("./components/SyncView.vue"));
const LANView = lazyView(() => import("./components/LANView.vue"));
const AssistantCopilotDrawer = lazyView(() => import("./components/AssistantCopilotDrawer.vue"));

// The shell stays up while there is an account on screen, signed in or not:
// an account whose session ended shows Log In Again in place, and
// only a computer without any account gets the sign-in page.
const signedIn = computed(() => !!drive.status?.accountId);
// The immersive player fills the window and only the floating chrome stays.
const immersive = computed(() => ui.route === "player");
// Music has nothing to watch: its queue gets the music page instead
// on the same session.
const music = computed(() => nowPlaying.value?.category === "audio");
// The playback session is independent of the page: while it exists and the
// picture is not up on the immersive page, the bar under the page carries
// it, on every page. While the separate player window has the picture, the
// same bar shows the session and brings it back.
const bar = computed(() => !immersive.value && !!nowPlaying.value && (player.presentation === "bar" || player.presentation === "window"));
// Nothing is known until the first Status() answers: no account, no theme
// of content. The scene alone would be a blank window on a slow link.
const booting = computed(() => drive.status === null);
const bootSplashShown = ref(true);
const bootHandoff = ref(false);
const bootContentReady = computed(() => !signedIn.value || !drive.status?.configured || ui.route !== "files" || (!drive.listLoading && (drive.total >= 0 || drive.live || drive.listError)));
const showTelemetryNotice = computed(() => !!telemetry.state?.needsNotice && !booting.value && !appLocked.value);
watch(
  () => appLocked.value || (!booting.value && (showTelemetryNotice.value || ui.route === "player" || !!shortcutReview.value || !!accounts.dialog)),
  (urgent) => { if (urgent) { bootSplashShown.value = false; bootHandoff.value = false; } },
  { immediate: true, flush: "sync" },
);
const crashSheetOpen = ref(false);
const updateNoticeOpen = ref(false);
const noticesReady = computed(() => !booting.value && !bootSplashShown.value && !appLocked.value && !showTelemetryNotice.value && !accounts.switching && !immersive.value);
const crashSheetActive = computed(() => noticesReady.value && !!telemetry.state);

// File browsing — the list, or the viewer on top of it — has the context
// column on its right. Under 960px the files and the column take
// turns as two pages of one workspace instead of squeezing side by side.
const browsing = computed(() => ui.route === "viewer" || (ui.route === "files" && !videoWorksShown.value));
const narrow = useMedia(WORKSPACE_QUERY);
const infoPage = computed(() => browsing.value && narrow.value && ui.workspace === "info");
const showPanel = computed(() => browsing.value && !covered.value && (narrow.value ? infoPage.value : ui.panelOpen));
const showCopilotDrawer = computed(
  () =>
    !browsing.value &&
    !covered.value &&
    !immersive.value &&
    ui.route !== "assistant" &&
    ui.route !== "settings" &&
    ui.route !== "lan" &&
    ui.copilotOpen,
);
const inlineMCPApprovalActive = computed(
  () =>
    (ui.route === "assistant" && !covered.value && assistant.screen === "chat" && !!assistant.live) ||
    (showPanel.value && ui.panelTab === "assistant") ||
    showCopilotDrawer.value,
);

// The account states that take the page's place: a switch
// on its way, or the account on screen needing Log In Again where its files
// would be. Transfer Center and Settings stay usable while it is signed out.
const switching = computed(() => !!accounts.switching && ui.route !== "player" && ui.route !== "lan");
const expired = computed(
  () =>
    !!drive.status?.needsPassword &&
    (ui.route === "files" || ui.route === "viewer" || ui.route === "shares" || ui.route === "assistant" || ui.route === "cleanup" || ui.route === "history"),
);
const covered = computed(() => switching.value || expired.value);

// The page the immersive player came from stays mounted, hidden, beneath
// it: Collapse and Continue Playing returns to the same folder, filter, scroll and
// selection rather than to a fresh list.
const below = computed(() => (ui.route === "player" ? player.returnRoute : ui.route));
const filesMounted = computed(() => below.value === "files" || below.value === "viewer");

// At a large zoom the whole workspace scrolls (see the styles); Files and Info
// each keep their own place in narrow windows and at high zoom.
const stack = ref<HTMLElement>();
const workspaceTop = { files: 0, info: 0 };
watch(
  infoPage,
  async (info, was) => {
    if (!stack.value) return;
    workspaceTop[was ? "info" : "files"] = stack.value.scrollTop;
    await nextTick();
    stack.value.scrollTop = workspaceTop[info ? "info" : "files"];
  },
  { flush: "pre" },
);

const signedOutSettings = ref<HTMLElement>();
watch(() => settingsFocus.request, () => {
  if (settingsFocus.tab === "updates" && signedOutSettings.value) signedOutSettings.value.scrollTop = 0;
}, { flush: "post" });

useTelemetryActivity();
useBackgroundCleanup();
onBeforeUnmount(() => ui.shortcutExport?.discard());

onMounted(() => {
  void watchConnectivity();
  void watchUpdates();
  watchSync();
});
</script>

<template>
  <!-- The scene paints the whole window and cuts the stage hole out of
       itself wherever the native video surface is showing through. -->
  <SceneBackdrop />

  <!-- Unlock can skip the animation, never the first Status request or its retry. -->
  <BootSplash v-if="!appLocked && (booting || bootSplashShown)" :skip-animation="!bootSplashShown" :ready="!booting" :content-ready="bootContentReady" @handoff="bootHandoff = $event" @done="bootSplashShown = false; bootHandoff = false" />

  <div v-if="!booting && !signedIn && ui.route === 'settings'" class="signedout-settings glass glass-sheet" :inert="bootSplashShown">
    <div ref="signedOutSettings" class="signedout-settings-body">
      <div class="signedout-settings-head">
        <button class="pill" @click="ui.route = 'files'">{{ t("返回登录") }}</button>
        <nav :aria-label="t('设置分组')">
          <button class="pill" :aria-pressed="settingsFocus.tab === 'privacy'" @click="openSettings('privacy')">{{ t("tab|隐私与安全") }}</button>
          <button class="pill" :aria-pressed="settingsFocus.tab !== 'privacy'" @click="openSettings('updates')">{{ t("关于与更新") }}</button>
        </nav>
      </div>
      <PrivacySettings v-if="settingsFocus.tab === 'privacy'" />
      <UpdateSettings v-else />
    </div>
  </div>
  <div v-else-if="!booting && !signedIn && ui.route === 'lan'" class="signedout-lan" :inert="bootSplashShown">
    <button class="pill" @click="ui.route = 'files'">{{ t("返回登录") }}</button>
    <LANView />
    <Teleport to="body"><StatusPill style="position: fixed" /></Teleport>
  </div>
  <template v-else-if="!booting && !signedIn">
    <LoginView :inert="bootSplashShown" />
    <StatusPill v-if="ui.message && !appLocked && !bootSplashShown" />
  </template>

  <div v-else-if="!booting" class="shell" :inert="bootSplashShown" :class="{ 'boot-handoff': bootHandoff, immersive, fullscreen: immersive && ui.fullscreen, unified: !immersive && ui.route !== 'viewer', mac: onMac, windows: onWindows }">
    <FloatingNav v-if="!immersive" />

    <main ref="stack" class="stack">
      <FloatingToolbar v-if="!immersive && ui.route !== 'lan'" />
      <aside v-if="shortcutReview && !appLocked" class="shortcut-review" role="region" aria-labelledby="shortcut-review-title" @keydown.stop @keydown.esc="shortcutReview.resolve(false)">
        <AccountIdentity :account="accountById(shortcutReview.account)" dense :size="28" />
        <div aria-live="polite">
          <strong id="shortcut-review-title">{{ shortcutReview.canRemember ? t('请核对旧快捷方式的账号、路径和目标：') : t('打开来自其他位置的快捷方式？') }} <bdi>{{ shortcutReview.name }}</bdi></strong>
          <small dir="ltr" :title="shortcutReview.path">{{ shortcutReview.path }}</small>
        </div>
        <button @click="shortcutReview.resolve(false)">{{ t('取消') }}</button>
        <button v-if="shortcutReview.canRemember" :disabled="!!accounts.dialog || switching" @click="shortcutReview.resolve('remember')">{{ t('设为原件并打开') }}</button>
        <button class="primary" :disabled="!!accounts.dialog || switching" @click="shortcutReview.resolve(true)">{{ t('打开') }}</button>
      </aside>

      <div v-if="browsing && narrow && !covered" v-slide class="workspace glass-well" role="tablist" :aria-label="t('工作区')">
        <button
          role="tab"
          :aria-selected="!infoPage"
          :class="{ on: !infoPage }"
          @click="ui.workspace = 'files'"
        >
          {{ ui.route === "viewer" ? t("预览") : t("文件") }}
        </button>
        <button role="tab" :aria-selected="infoPage" :class="{ on: infoPage }" @click="ui.workspace = 'info'">
          {{ t("信息") }}
        </button>
      </div>

      <div class="content" :class="{ 'has-panel': showPanel || showCopilotDrawer }">
        <!-- The file page stays mounted under the viewer, the Info page, the
             immersive player and the account states, so going back lands on
             the same folder, filter, scroll and selection. -->
        <AccountScreen v-if="switching" state="switching" />
        <AccountScreen v-else-if="expired" state="expired" />
        <FilesView v-if="filesMounted" v-show="ui.route === 'files' && !infoPage && !covered" />
        <FileViewer v-if="below === 'viewer'" v-show="ui.route === 'viewer' && !infoPage && !covered" />
        <PlayHistoryView v-if="below === 'history'" v-show="ui.route === 'history' && !covered" />
        <TransfersView v-if="ui.route === 'transfers' && !switching" />
        <SharesView v-if="ui.route === 'shares' && !covered" />
        <AssistantView v-if="ui.route === 'assistant' && !covered" />
        <CleanupView v-if="ui.route === 'cleanup' && !covered" />
        <SyncView v-if="ui.route === 'sync' && !switching" />
        <LANView v-if="ui.route === 'lan'" />
        <SettingsView v-if="ui.route === 'settings' && !switching" />
        <MusicPlayer v-if="ui.route === 'player' && music" />
        <PlayerView v-else-if="ui.route === 'player'" />

        <!-- The one right-hand slot of file browsing; picking never adds,
             removes or resizes it. -->
        <ContextPanel v-if="showPanel" :page="narrow" />
        <AssistantCopilotDrawer v-if="showCopilotDrawer" docked />
      </div>

      <FileTasks v-if="!immersive && !appLocked && fileTasks.items.length" />
      <CompactPlaybackBar v-if="bar" />
    </main>

    <StatusPill v-if="!immersive" :above-bar="bar" />
    <ConnectivityNotice v-if="!immersive && ui.route !== 'settings'" />
    <CloudAddSheet />
    <ShareImportSheet />
    <NewFolderSheet />
    <CreateShareSheet />
    <RenameRulesSheet />
    <RelocateSheet />
    <ExtractSheet />
    <SyncDraft v-if="sync.draftOpen" />
    <SyncDialogs v-if="syncDialog.kind" />
    <SavedHistoryDialogs />
    <AssistantConsentSheet />
    <AssistantConnectSheet />
    <AssistantConfirmSheet />
    <AssistantExtensionFailure />
    <AssistantMCPApproval v-if="!inlineMCPApprovalActive" />
    <AppLockPasswordSheet />
    <!-- Last: its questions come up over any of these sheets. -->
    <AccountDialogs />
    <PlaybackResumePrompt v-if="!resumePromptInPlayer && !appLocked" />
  </div>
  <AppLockPasswordSheet v-if="!signedIn" />
  <TelemetryNoticeSheet v-if="showTelemetryNotice" />
  <CrashFeedbackSheet :active="crashSheetActive" @open-change="crashSheetOpen = $event" @sent="notify(t('崩溃报告已发送'), 'success')" />
  <UpdateNotice :active="noticesReady && !crashSheetOpen && !shortcutReview && !nowPlaying" @open-change="updateNoticeOpen = $event" />
  <PersonalSheet :blocked="bootSplashShown || showTelemetryNotice || crashSheetOpen || updateNoticeOpen || (ui.route !== 'settings' && (!crashSheetActive || updates.pending))" />

</template>

<style scoped>
.signedout-settings { position: fixed; z-index: 1; inset: 44px 20px 20px; max-width: 780px; margin: 0 auto; display: flex; flex-direction: column; overflow: hidden; border-radius: 26px; }
/* Keep the glass rim outside the scrolling content. */
.signedout-settings-body { flex: 1; min-height: 0; padding: 24px; overflow-y: auto; }
.signedout-settings-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 24px; }
.signedout-settings-head nav { display: flex; flex-wrap: wrap; gap: 8px; }
.signedout-settings-head [aria-pressed="true"] { color: var(--accent); border-color: var(--accent); }
.signedout-lan { position: fixed; inset: 48px 20px 20px; overflow: auto; }
.signedout-lan > button { margin-bottom: 12px; }
/* Flush edge-to-edge workspace; nav keeps top clearance for macOS traffic lights. */
.shell {
  position: relative;
  z-index: 1;
  height: 100%;
  display: flex;
  gap: 0;
  padding: 0;
}

.shortcut-review {
  display: flex; align-items: center; gap: 12px; padding: 10px 16px;
  background: var(--glass-panel); border-bottom: 1px solid var(--line); font-size: 13px;
}
.shortcut-review .account-identity { max-width: 22%; }
.shortcut-review > div { flex: 1; min-width: 0; overflow-wrap: anywhere; max-height: 18vh; overflow: auto; }
.shortcut-review small { display: block; color: var(--fg-dim); user-select: text; -webkit-user-select: text; }

/* The real workspace follows the same camera as the departing startup drawing. */
.shell.boot-handoff {
  transform-origin: center;
  animation: boot-handoff 820ms cubic-bezier(.22,.61,.36,1) both;
}

@keyframes boot-handoff {
  from { transform: perspective(1600px) scale(.76) rotateX(12deg) rotateY(-12deg) rotateZ(1deg); }
  to { transform: perspective(1600px) scale(1) rotateX(0deg) rotateY(0deg) rotateZ(0deg); }
}

@media (prefers-reduced-motion: reduce) {
  .shell.boot-handoff { animation: none; }
}

.shell.immersive {
  padding: 36px 14px 14px;
}

.shell.fullscreen {
  padding: 0;
}

.stack {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 0;
}

/* Detail islands — the context column, the transfer and share details, the
   settings islands — are columns of this row beside the canvas, never
   layered over it: the canvas gives up their width.
   --inspector-w is the transfer, share and settings islands' width:
   280–300px once the window drops under 1280; the file page's column
   is 264px. */
.content {
  --inspector-w: 318px;
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  gap: 0;
}

.shell:not(.immersive) :deep(.nav) {
  border-top: 0;
  border-left: 0;
  border-bottom: 0;
  border-right: 1px solid var(--line);
  border-radius: 0;
  box-shadow: none;
}

.shell.mac:not(.immersive) :deep(.nav) {
  padding-top: 44px;
}

.shell:not(.immersive):not(.mac) :deep(.nav) {
  padding-top: 12px;
}

.shell:not(.immersive) :deep(.toolbar) {
  border-top: 0;
  border-left: 0;
  border-right: 0;
  border-bottom: 1px solid var(--line);
  border-radius: 0;
  box-shadow: none;
}

.shell:not(.immersive) .content > :deep(.canvas),
.shell:not(.immersive) .content > :deep(.viewer),
.shell:not(.immersive) .content > :deep(.sync-page),
.shell:not(.immersive) .content > :deep(.lan-page) {
  border: 0;
  border-radius: 0;
  box-shadow: none;
}

.shell:not(.immersive) .content > :deep(.panel),
.shell:not(.immersive) .content > :deep(.detail) {
  border-top: 0;
  border-right: 0;
  border-bottom: 0;
  border-left: 1px solid var(--line);
  border-radius: 0;
  box-shadow: none;
}

.shell:not(.immersive) .content > :deep(.panel.page),
.shell:not(.immersive) .content > :deep(.detail.page) {
  border-left: 0;
}

.shell:not(.immersive) .stack > :deep([data-file-tasks]),
.shell:not(.immersive) .stack > :deep([data-playback]) {
  margin-top: 0;
  border-radius: 0;
  border-left: 0;
  border-right: 0;
  border-bottom: 0;
  border-top: 1px solid var(--line);
  box-shadow: none;
}

@media (max-width: 1279px) {
  .content {
    --inspector-w: 284px;
  }
}

/* Files / Info: two pages of one workspace under 960px. */
.workspace {
  flex: none;
  align-self: flex-start;
  display: flex;
  gap: 2px;
  margin: 10px 12px 6px;
  padding: 3px;
  border-radius: var(--radius-pill);
}

.workspace button {
  min-width: 72px;
  min-height: 40px;
  border-color: transparent;
  background: transparent;
  color: var(--fg-dim);
  font-weight: 500;
}

.workspace::before {
  background: var(--glass-control);
  border: 1px solid var(--glass-edge);
  box-shadow: inset 0 1px 0 var(--glass-rim);
}

.workspace button.on {
  background: transparent;
  border-color: transparent;
  color: var(--fg);
  font-weight: 600;
}

/* A short window scrolls the workspace instead of crushing its reading area. */
@media (max-height: 620px) {
  .shell:not(.immersive) .stack {
    overflow-y: auto;
    scrollbar-width: thin;
  }

  .shell:not(.immersive) .stack > [data-playback] {
    position: sticky;
    bottom: 0;
    z-index: 2;
  }

  .shell:not(.immersive) .content {
    flex: 0 0 480px;
    min-height: 480px;
  }
}
</style>
