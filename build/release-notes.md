# PKP 1.0.7

## English

- Create desktop shortcuts for cloud files and folders, individually or in batches, without downloading the originals. Rename shortcuts in place without changing their target. Windows uses native `.lnk` files; macOS and Linux use `.pkp` files.
- Open folders, previews, music and videos in separate windows. Closing a shortcut player saves progress and stops playback. A player detached manually still returns to the playback bar.
- Improve sign-in, file context menus, startup recovery and playback queues. Fix upload cancellation and folder sync recovery after interruptions.
- Usage statistics now include daily and monthly hashes of the signed-in user ID to deduplicate across devices. No raw user ID is sent in usage reports. Turn statistics off in Settings → Privacy & Security, including before sign-in. [Privacy notice](https://github.com/tonyflux/pkp/blob/v1.0.7/PRIVACY.en.md)
- The previous cloud configuration panel has been removed. License controls are hidden unless the service and verification key are configured. No activation is required to use this release.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.7 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.7/docs/INSTALL.en.md) · [Changes since 1.0.6](https://github.com/tonyflux/pkp/compare/v1.0.6...v1.0.7)

---

## 简体中文

- 支持单个或批量为云盘文件、文件夹创建桌面快捷方式，无需下载原件。在原目录改名不影响打开目标。Windows 使用原生 `.lnk`，macOS 和 Linux 使用 `.pkp`。
- 文件夹、预览、音乐和视频可在独立窗口打开。关闭快捷方式启动的播放器会保存进度并停止播放；手动弹出的小窗关闭后仍回到底部播放条。
- 优化登录、文件右键菜单、启动恢复和播放队列；修复上传取消和文件夹同步中断后的恢复问题。
- 使用统计新增由已登录用户 ID 生成、按日和按月轮换的哈希值，用于跨设备去重，不发送原始用户 ID。登录前后均可在「设置 → 隐私与安全」关闭统计。[隐私说明](https://github.com/tonyflux/pkp/blob/v1.0.7/PRIVACY.md)
- 移除原云端配置面板。未配置许可证服务和验证公钥时隐藏授权入口，本版无需激活即可使用。

**从 macOS 1.0.1 升级：** 现有更新助手仍可能误报其他实例。遇到此问题时，请退出 PKP，再用 1.0.7 DMG 中的应用手动替换已安装的应用；账号和设置会保留。

macOS 安装包为临时签名，未经过 Apple 公证；Windows 安装器未使用 Authenticode 签名。Windows 升级、授权及回滚的真机验收仍待完成。Linux 安装包通过验证后需手动安装，或退出 PKP 后替换 AppImage。

[安装指南](https://github.com/tonyflux/pkp/blob/v1.0.7/docs/INSTALL.md) · [相对 1.0.6 的变更](https://github.com/tonyflux/pkp/compare/v1.0.6...v1.0.7)
