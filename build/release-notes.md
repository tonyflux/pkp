# PKP 1.0.3

## English

- Browse recently added files in the sidebar, ordered by creation time, with filtering, preview and folder location. The page refreshes after index sync, and a per-account badge tracks newly discovered unviewed files.
- AI Assistant supports on-demand Agent Skills and user-configured stdio or Streamable HTTP MCP servers. Each MCP call requires confirmation, and credentials use the system vault.
- Check and explicitly enable PKP cloud configuration for each account without uploading credentials or local settings; this does not grant paid access.
- Windows: Choose a new download folder even if the previous folder is unavailable; folder-picker errors are shown.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.3 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.3/docs/INSTALL.en.md) · [Changes since 1.0.2](https://github.com/tonyflux/pkp/compare/v1.0.2...v1.0.3)

---

## 简体中文

- 侧栏新增「最近添加」，按创建时间浏览文件，支持筛选、预览和定位；索引同步后自动刷新，按账号显示新发现文件的未读角标。
- AI 助手支持按需读取 Agent Skills，并连接用户配置的 stdio 或 Streamable HTTP MCP 服务器；每次 MCP 调用均需确认，凭据使用系统安全存储。
- 支持逐账号检查并手动启用 PKP 云端配置，不上传凭据或本机设置；此功能不代表付费授权。
- Windows：原下载目录失效时仍可选择新目录，目录选择失败时显示错误。

**从 macOS 1.0.1 升级：** 现有更新助手仍可能误报其他实例。遇到此问题时，请退出 PKP，再用 1.0.3 DMG 中的应用手动替换已安装的应用；账号和设置会保留。

macOS 安装包为临时签名，未经过 Apple 公证；Windows 安装器未使用 Authenticode 签名。Windows 升级、授权及回滚的真机验收仍待完成。Linux 安装包通过验证后需手动安装，或退出 PKP 后替换 AppImage。

[安装指南](https://github.com/tonyflux/pkp/blob/v1.0.3/docs/INSTALL.md) · [相对 1.0.2 的变更](https://github.com/tonyflux/pkp/compare/v1.0.2...v1.0.3)
