# PKP 1.0.4

## English

- Discover skills from skills.sh or GitHub, review their contents and install them without overwriting local files. Choose the skills root folder and inspect installed skills' sources and local changes.
- Remove installed skills to the system trash after reviewing their actual path, shared folders and local changes.
- Test MCP connections, inspect available tools and preview JSON configurations before importing. Desktop HTTP MCP servers can use system-browser OAuth, with refresh tokens stored in the system credential store.
- Choose skills and MCP servers for each assistant turn; retry or explicitly skip unavailable extensions. Server startup is disclosed, and each tool call still requires separate approval.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.4 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.4/docs/INSTALL.en.md) · [Changes since 1.0.3](https://github.com/tonyflux/pkp/compare/v1.0.3...v1.0.4)

---

## 简体中文

- 支持从 skills.sh 或 GitHub 发现技能，审阅内容后安装，不覆盖已有文件；可选择技能根目录，查看已安装技能的来源及本地变化。
- 移除技能前可核对实际路径、共享目录及本地修改，确认后移入系统回收站。
- 支持测试 MCP 连接、查看工具和预览 JSON 配置后导入。桌面版 HTTP MCP 支持系统浏览器 OAuth 授权，刷新令牌保存在系统凭据库中。
- 可为每轮助手对话选择技能和 MCP 服务器；扩展不可用时可重试或明确跳过。服务器启动会事先说明，每次工具调用仍须单独批准。

**从 macOS 1.0.1 升级：** 现有更新助手仍可能误报其他实例。遇到此问题时，请退出 PKP，再用 1.0.4 DMG 中的应用手动替换已安装的应用；账号和设置会保留。

macOS 安装包为临时签名，未经过 Apple 公证；Windows 安装器未使用 Authenticode 签名。Windows 升级、授权及回滚的真机验收仍待完成。Linux 安装包通过验证后需手动安装，或退出 PKP 后替换 AppImage。

[安装指南](https://github.com/tonyflux/pkp/blob/v1.0.4/docs/INSTALL.md) · [相对 1.0.3 的变更](https://github.com/tonyflux/pkp/compare/v1.0.3...v1.0.4)
