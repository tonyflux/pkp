import { computed, onBeforeUnmount, ref } from "vue";
import { onLinux, onWindows } from "./dom";
import { N_, t } from "./i18n";
import { restartRipple } from "./restartRipple";
import { installUpdate, updates } from "./updatestore";

const errors: Record<string, string> = {
  network: N_("无法连接更新源，请检查网络与代理后重试。"),
  download: N_("更新下载失败，请检查网络后重新下载。"),
  signature: N_("更新签名无效，已停止更新。"),
  integrity: N_("安装包校验失败，请重新下载。"),
  manifest: N_("更新信息不完整或格式不正确，已停止更新。"),
  noRelease: N_("暂无可用的正式版本，请稍后重试。"),
  rateLimit: N_("GitHub 暂时限制了请求，请稍后再试。"),
  storage: N_("无法保存更新文件或设置，请检查磁盘空间与目录权限。"),
  installLocation: onWindows ? N_("请从已安装的 PKP 运行更新；便携版或非标准安装请从官方 Release 手动安装。") : N_("请将 PKP 安装到「应用程序」后再更新，不要从磁盘镜像、只读位置或临时隔离路径运行。"),
  userPackage: N_("此版本没有用户级 Windows 更新包，请从官方 Release 手动安装适用版本。"),
  installPermission: N_("未获得替换应用的权限，请重试并在 macOS 弹窗中允许授权。"),
  installBusy: N_("检测到另一个 PKP 窗口或进程正在运行，请先关闭后重试。"),
  install: onLinux ? N_("未能显示安装包，当前应用继续运行。请重试或从官方 Release 下载。") : N_("更新安装失败，请检查磁盘空间与权限后重试，或前往官方 Release 重新下载安装。"),
  installRollback: N_("更新失败且原应用未能恢复，请前往官方 Release 重新安装 PKP（账号与本地设置均会保留）。"),
};

export const updatePageOpen = ref(false);

export function useUpdatePresentation() {
  const state = computed(() => updates.state);
  const pending = computed(() => updates.pending);
  const manualInstall = computed(() => onWindows && state.value?.info?.manualInstall === true);
  const installReady = computed(() => ["ready", "preparing", "confirming", "installing"].includes(state.value?.phase ?? ""));
  const installLabel = computed(() => onLinux ? t("显示安装包") : manualInstall.value ? t("退出并运行安装程序") : t("重启并更新"));
  const installNote = computed(() => {
    if (onLinux) return t("安装包校验后将保存至主目录的 PKP Updates 文件夹。请退出 PKP 后手动安装（deb/rpm 使用包管理器，AppImage 替换原文件）；不会自动写入系统目录或替换正在运行的应用，账号与本地设置会保留。");
    if (onWindows) return manualInstall.value
      ? t("此版本的安装程序需要手动完成安装向导。请先退出其他 PKP 实例，确认退出后运行安装程序，并按提示完成安装及授权。账号与本地设置均会保留。")
      : t("请先退出其他 PKP 窗口。确认退出并完成授权后，将自动更新并重启；账号与本地设置会保留。");
    return t("退出后将替换为新版本并自动重启，账号与设置均会保留。替换时 macOS 可能会请求权限，新版本启动时也将按系统安全策略进行验证。");
  });
  const error = computed(() => updates.error || (state.value?.error ? t(errors[state.value.error] ?? errors.network) : ""));
  const status = computed(() => {
    if (!state.value) return t("正在读取…");
    if (!state.value.supported) return t("当前为开发版，或此平台暂不支持应用内更新。");
    switch (state.value.phase) {
      case "checking": return t("正在检查更新…");
      case "current": return t("已是最新正式版本");
      case "updated": return t("已更新至 {version}", { version: state.value.current });
      case "downloading": return t("正在下载并校验更新…");
      case "ready": return t("更新已下载，签名与安装包校验通过。");
      case "preparing":
      case "installing": return onLinux ? t("正在显示安装包…") : t("正在准备安装…");
      case "confirming": return t("正在等待退出确认…");
      case "available": return t("发现新版本");
      default: return t("从 GitHub Releases 获取正式版本。");
    }
  });
  let ripple: AbortController | undefined;
  const cancelRestart = () => ripple?.abort();
  onBeforeUnmount(cancelRestart);
  const restarting = ref(false);
  const busy = computed(() => restarting.value || pending.value || ["checking", "downloading", "preparing", "confirming", "installing"].includes(state.value?.phase ?? ""));

  async function restartAndInstall(event: MouseEvent) {
    const version = state.value?.info?.version;
    if (busy.value || !version || state.value?.phase !== "ready") return;
    restarting.value = true;
    try {
      if (!onLinux && !manualInstall.value) {
        ripple = new AbortController();
        window.addEventListener("pagehide", cancelRestart);
        try {
          const completed = await restartRipple(event.currentTarget as HTMLElement, ripple.signal);
          if (!completed || ripple.signal.aborted || state.value?.phase !== "ready" || state.value.info?.version !== version) return;
        } finally {
          window.removeEventListener("pagehide", cancelRestart);
          ripple = undefined;
        }
      }
      await installUpdate();
    } finally {
      restarting.value = false;
    }
  }

  return { state, busy, pending, error, status, installReady, installLabel, installNote, restartAndInstall };
}
