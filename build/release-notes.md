# PKP 1.0.6

## English

- Customize the player's seek interval from 1 to 999 seconds; it defaults to 15 seconds and applies to player controls and arrow keys. Hover over the video seek buttons to see the current interval.
- Choose whether to remember playback speed and how to resume watched files. The music player now has its own speed control. On automatic sequential or shuffle playback, the default “Ask every time” policy resumes existing progress without an extra prompt; “Play from start” starts over, and repeat-one always starts over.
- Fix playback state and speed races when switching files, resume questions in detached windows, dialog keyboard handling, continued playback across account switches and history lookups after clearing history.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.6 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.6/docs/INSTALL.en.md) · [Changes since 1.0.5](https://github.com/tonyflux/pkp/compare/v1.0.5...v1.0.6)

---

## 简体中文

- 播放器快进／后退间隔可设为 1–999 秒，默认 15 秒；设置适用于播放器按钮和方向键，悬停视频跳转按钮可查看当前秒数。
- 可选择记住播放速度及再次播放时如何续播；音乐播放器也可调整倍速。顺序和随机自动切换时，默认的「每次询问」会直接继续已有进度，「从头播放」则从头开始；单集循环始终从头开始。
- 修复切换文件时播放状态与倍速的竞争、独立窗口续播提示、对话框键盘操作、跨账号连续播放，以及清除历史后的进度查询。

**从 macOS 1.0.1 升级：** 现有更新助手仍可能误报其他实例。遇到此问题时，请退出 PKP，再用 1.0.6 DMG 中的应用手动替换已安装的应用；账号和设置会保留。

macOS 安装包为临时签名，未经过 Apple 公证；Windows 安装器未使用 Authenticode 签名。Windows 升级、授权及回滚的真机验收仍待完成。Linux 安装包通过验证后需手动安装，或退出 PKP 后替换 AppImage。

[安装指南](https://github.com/tonyflux/pkp/blob/v1.0.6/docs/INSTALL.md) · [相对 1.0.5 的变更](https://github.com/tonyflux/pkp/compare/v1.0.5...v1.0.6)
