# PKP 1.0.5

## English

- Open AI Assistant in a resizable sidebar, use slash commands and folder scopes, search across accounts, and review plans and tool steps in the conversation. Local suggestions and rules work without a model.
- Choose an assistant execution mode. Local Only does not call a model. Full Auto runs skill scripts, MCP tools and organization actions without step-by-step approval; permanent deletion remains prohibited. Review permissions and enable only trusted extensions.
- Check installed skills for updates, preview file changes and confirm replacement. The assistant can run scripts inside a selected skill directory. Individual approval is required by default; scripts run with your user permissions and are not sandboxed.
- Assistant replies containing magnet or `ed2k://` links automatically request metadata and screenshots from the third-party service `whatslink.link`. Magnet requests send only the info hash; ed2k links are sent as-is. See the [privacy notice](https://github.com/tonyflux/pkp/blob/v1.0.5/PRIVACY.en.md).
- On macOS and Windows, use the desktop edge notch to view storage, transfers and tasks, access quick actions, or drop files to upload. Its position and auto-collapse are configurable.
- Clean up all duplicate scan results, not just the current page. Confirmation fixes the list before execution; starred and retained copies are protected. Stop remaining batches if needed.
- Improve initial playback loading and nearby seeks; fix update-installer locking, Windows WebView2 warnings and daily active installation reporting after unlocking or a failed send.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.5 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.5/docs/INSTALL.en.md) · [Changes since 1.0.4](https://github.com/tonyflux/pkp/compare/v1.0.4...v1.0.5)

---

## 简体中文

- AI 助手支持可调整宽度的侧边栏、快捷指令、文件夹范围和跨账号搜索，可在对话中审阅计划及工具步骤。本地建议和规则无需配置模型。
- 可选择助手执行模式：「仅本地」不请求模型；「全自动」会免逐步确认运行技能脚本、MCP 工具和整理操作，仍禁止永久删除。请先核对权限，只启用可信扩展。
- 已安装技能可检查更新、预览文件变化并确认替换。助手可运行所选技能目录内的脚本；默认逐次批准，脚本以当前用户权限运行，不受沙箱隔离。
- 助手回复中包含磁力链接或 `ed2k://` 链接时，会自动向第三方 `whatslink.link` 请求元数据和截图。磁力链接仅发送信息哈希，ed2k 链接原样发送；详见[隐私说明](https://github.com/tonyflux/pkp/blob/v1.0.5/PRIVACY.md)。
- macOS 和 Windows 新增桌面侧边浮窗，可查看容量、传输与任务、使用快捷操作或拖入文件上传；停靠位置及自动收起可调整。
- 重复文件清理支持全部扫描结果，不再局限于当前页。确认时固定处理清单，保护星标及保留副本，并可停止尚未提交的批次。
- 改善播放初始加载和相近位置跳转；修复更新安装锁、Windows WebView2 提示，以及解锁跨天或发送失败时每日活跃安装统计可能遗漏的问题。

**从 macOS 1.0.1 升级：** 现有更新助手仍可能误报其他实例。遇到此问题时，请退出 PKP，再用 1.0.5 DMG 中的应用手动替换已安装的应用；账号和设置会保留。

macOS 安装包为临时签名，未经过 Apple 公证；Windows 安装器未使用 Authenticode 签名。Windows 升级、授权及回滚的真机验收仍待完成。Linux 安装包通过验证后需手动安装，或退出 PKP 后替换 AppImage。

[安装指南](https://github.com/tonyflux/pkp/blob/v1.0.5/docs/INSTALL.md) · [相对 1.0.4 的变更](https://github.com/tonyflux/pkp/compare/v1.0.4...v1.0.5)
