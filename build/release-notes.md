# PKP 1.0.8

## English

- Sign in to PikPak with Google, Apple or Facebook in your browser, including when adding an account or signing in again. Confirm the device in PikPak to complete sign-in.
- Optional PKP sign-in can sync interface and player preferences and the latest 50 playback records across devices. New consent covers automatic sync; previously signed-in accounts must enable it in Settings → Accounts. Cleared history also syncs without deleting official PikPak history. [Privacy and data handling](https://github.com/tonyflux/pkp/blob/v1.0.8/PRIVACY.en.md#optional-passwordless-pkp-sign-in-and-preference-backups)
- Fix `/.pkp` discovery on large drives and distinguish connection failures, conflicting files and invalid credentials. After resolving an identity conflict, recheck it in Accounts without restarting. Keep credential files private; retrying does not require deleting them.
- Improve playback resume, shortcut playback, track and subtitle preferences, cross-device progress and final save on normal quit. Protect existing progress when a cloud read cannot be confirmed.
- Protect PKP credentials from sharing and folder sync, and make interrupted sync operations reviewable. Preserve the previous verified license during an interrupted cloud replacement; standard builds do not require activation.
- Improve slow-start recovery and external-open handling. A native recovery dialog can retry, restart, show redacted diagnostics or quit if the main window fails to start. Improve performance for startup, large folders, transfers, readers and playback.
- Keep App Lock engaged and preserve existing settings or credentials when local storage cannot be read or account cleanup fails.

**Upgrading from macOS 1.0.1:** If the old updater reports another instance, quit PKP and manually replace the installed app with the app from the 1.0.8 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.8/docs/INSTALL.en.md) · [Changes since 1.0.7](https://github.com/tonyflux/pkp/compare/v1.0.7...v1.0.8)

---

## 简体中文

- 支持通过浏览器使用 Google、Apple 或 Facebook 登录 PikPak，添加账号和重新登录时同样可用。登录后在 PikPak 中确认设备即可。
- 可选的 PKP 登录支持跨设备同步界面与播放器偏好，以及最近 50 条播放记录和进度。新版授权包含自动同步；旧版已登录账号需在「设置 → 账号管理」手动开启。清除记录也会同步，不删除 PikPak 官方历史。[隐私与数据说明](https://github.com/tonyflux/pkp/blob/v1.0.8/PRIVACY.md#可选的-pkp-免密登录与偏好备份)
- 修复大云盘中找不到 `/.pkp` 的问题，区分网络请求失败、同名冲突和凭据异常。解决身份冲突后可在账号管理重新检查，无需重启；请保护凭据文件，重试无需删除文件。
- 改进续播、快捷方式播放、音轨及字幕偏好、跨设备播放进度和正常退出时的最终保存；无法确认云端记录时保护已有进度。
- 局域网共享与文件夹同步排除 PKP 凭据目录，可核对中断的同步操作。云端许可证替换中断时保留已验证的旧副本；标准构建无需激活。
- 改善慢启动恢复与外部打开请求处理。主窗口启动失败时，可从原生恢复对话框重试、重启、查看脱敏诊断信息或退出。优化启动、大目录浏览、传输、阅读器与播放器性能。
- 本机存储不可读或账号清理失败时保持应用锁定，并保护已有设置与凭据。

**从 macOS 1.0.1 升级：** 若旧更新助手误报其他实例，请退出 PKP，用 1.0.8 DMG 中的应用手动替换已安装的应用；账号和设置会保留。

macOS 安装包为临时签名，未经过 Apple 公证；Windows 安装器未使用 Authenticode 签名。Windows 升级、授权及回滚的真机验收仍待完成。Linux 安装包通过验证后需手动安装，或退出 PKP 后替换 AppImage。

[安装指南](https://github.com/tonyflux/pkp/blob/v1.0.8/docs/INSTALL.md) · [相对 1.0.7 的变更](https://github.com/tonyflux/pkp/compare/v1.0.7...v1.0.8)
