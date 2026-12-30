import { computed, onUnmounted, reactive, ref, watch } from "vue";
import { DriveService, type PersonalStatus } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { maskLogin } from "./format";
import { roaming, useRoaming } from "./roaming";
import { preferences, roamingEditKey } from "./preferences";
import { t } from "./i18n";
import {
  accountKey, accountLabel, accounts, appLock, currentAccount, drive, externalOpen, notify,
  nowPlaying, resumePrompt, setLayout, setThemeMode, shortcutReview, ui, workspaceActive,
} from "./store";

type Dialog = "login" | "restore" | "roaming";
type Action = "read" | "resume" | "login" | "logout" | "backup" | "restore" | "enableSync" | "disableSync";
const account = computed(() => {
  const a = currentAccount.value;
  return (workspaceActive.value || a?.roaming) && appLock.state && !appLock.state.locked && !accounts.switching &&
    drive.status?.configured && !drive.status.needsPassword && a && !a.needsPassword ? a.id : "";
});
export const personalOwner = computed(() => {
  const a = currentAccount.value;
  if (!account.value || !a) return "";
  const label = accountLabel(a), login = maskLogin(a.login);
  return login && login !== label ? `${label} · ${login}` : label;
});

export const personal = reactive({ status: null as PersonalStatus | null, dialog: "" as Dialog | "", error: "" });
// A quick switch back must wait for this account's previous write, then read its actual result.
const pending = reactive(new Set<string>());
export const personalBusy = computed(() => pending.has(account.value));
const generation = ref(0);

export function openPersonal(dialog: Dialog) {
  if (personalBusy.value || roaming.busy || !personal.status || !account.value) return;
  personal.error = "";
  personal.dialog = dialog;
}

export async function personalAction(action: Action, automatic = false) {
  const id = account.value;
  if (!id || personalBusy.value || (roaming.busy && action !== "disableSync" && action !== "logout")) return;
  if (action === "enableSync" && personal.dialog !== "roaming") return;
  if (action !== "read" && personal.status?.accountId !== id) return;
  if ((action === "login" || action === "restore") && personal.dialog !== action) return;
  if ((action === "backup" || action === "restore") && !personal.status?.signedIn) return;
  if (action === "resume" && personal.status?.choice !== "on") return;
  const screen = accountKey(), version = generation.value;
  const reportLogout = personal.status?.choice === "on" || !!personal.status?.disableWarning;
  const current = () => version === generation.value && screen === accountKey() && id === account.value;
  pending.add(id);
  personal.error = "";
  if (action === "restore" || action === "logout") personal.dialog = "";
  if (action === "disableSync" || action === "logout") {
    if (personal.status) personal.status.roaming = false;
    preferences.removeItem(roamingEditKey(id));
  }
  try {
    if (action === "restore") {
      const { theme, layout } = await DriveService.RestorePreferences(id);
      if (!current()) return;
      if ((theme !== "system" && theme !== "light" && theme !== "dark") || (layout !== "grid" && layout !== "list")) {
        throw new Error(t("偏好备份格式无效，未更改设置。"));
      }
      const themeSaved = setThemeMode(theme);
      const layoutSaved = setLayout(layout);
      if (!themeSaved || !layoutSaved) {
        personal.error = t("已应用偏好，但无法完整保存到本机，重启后可能丢失。");
        notify(personal.error, "error", screen);
      } else notify(t("已恢复主题模式和文件视图"), "success", screen);
      return;
    }
    let status: PersonalStatus;
    switch (action) {
      case "read": status = await DriveService.PersonalState(id); break;
      case "enableSync": case "disableSync": status = await DriveService.SetPersonalRoaming(id, action === "enableSync"); break;
      case "resume": status = await DriveService.ResumePersonalLogin(id); break;
      case "backup": status = await DriveService.BackupPreferences(id, { theme: ui.themeMode, layout: ui.layout }); break;
      default: status = await DriveService.SetPersonalLogin(id, action === "login");
    }
    if (!current()) return;
    if (status.accountId !== id) throw new Error(t("发生了意外错误"));
    if (action === "enableSync" || action === "login") preferences.removeItem(roamingEditKey(id));
    personal.status = status;
    if (action === "enableSync") personal.dialog = "";
    if (action === "login" || action === "resume") {
      if (!status.signedIn) throw new Error(t("未能登录 PKP，请重试。"));
      personal.dialog = "";
      if (!automatic) notify(t("偏好服务已登录"), "success", screen);
    } else if (action === "backup") notify(t("偏好已备份到 PikPak"), "success", screen);
    else if (action === "logout" && reportLogout) notify(t("已停用 PKP 免密登录"), "success", screen);
  } catch (err) {
    if (!current()) return;
    personal.error = err instanceof Error ? err.message : String(err);
    if (action === "logout" || action === "backup" || action === "restore") notify(personal.error, "error", screen);
  } finally {
    // Restore can discover a newer backup from another device. Failure may mean a
    // session ended during renewal; a local refresh mustn't mask the action error.
    if (current() && (action === "restore" || ((action === "backup" || action === "logout" || action === "disableSync") && personal.error))) {
      const state = await DriveService.PersonalState(id).catch(() => null);
      if (current() && state?.accountId === id) personal.status = state;
    }
    pending.delete(id);
  }
}

const visible = ref(false);
export const personalAvailable = computed(() => workspaceActive.value && !!account.value && visible.value && ui.route !== "player" &&
  !nowPlaying.value?.shortcut && !shortcutReview.value && !externalOpen.pending.length && !resumePrompt.value);

// MainWindow owns the scheduler even when a shortcut leaves App unmounted.
// Only the visible workspace may ask for consent or resume a manual login.
export function usePersonalLogin() {
  visible.value = document.visibilityState === "visible";
  const visibility = () => { visible.value = document.visibilityState === "visible"; };
  document.addEventListener("visibilitychange", visibility);
  function reset() {
    generation.value++;
    personal.status = null;
    personal.dialog = "";
    personal.error = "";
  }
  // Reset after the coordinator's watchers stop, or a departing account
  // could recover and resubmit its own still-unacknowledged batch.
  onUnmounted(() => {
    document.removeEventListener("visibilitychange", visibility);
    reset();
  });
  // A successful sign-in can replace the session without changing the account ID.
  watch([account, () => drive.status?.sessionGeneration], reset, { flush: "sync" });
  // Reflect expiry without polling or keeping a hidden workspace signed in.
  watch(() => personal.status, (status, _, cleanup) => {
    if (!status?.signedIn || !status.expiresAt) return;
    const timer = setTimeout(() => {
      if (personal.status !== status) return;
      status.signedIn = false;
      if (personal.dialog === "restore") personal.dialog = "";
    }, status.expiresAt * 1000 - Date.now());
    cleanup(() => clearTimeout(timer));
  });

  useRoaming(account, generation, personalBusy, visible, personal);
  // Sync renews its own session. Manual-only accounts resume when visible.
  watch([generation, personalAvailable, personalBusy, () => workspaceActive.value && ui.route === "settings" && visible.value], ([, ready, busy, settings]) => {
    if (!account.value || busy || personal.error || (!ready && !settings)) return;
    if (!personal.status) void personalAction("read");
    else if (ready && personal.status.choice === "on" && !personal.status.signedIn && !personal.status.roaming) void personalAction("resume", true);
  }, { immediate: true });
}
