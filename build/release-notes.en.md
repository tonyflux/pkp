# PKP 1.0.4

[简体中文 / Bilingual release notes](release-notes.md)

- Discover skills from skills.sh or GitHub, review their contents and install them without overwriting local files. Choose the skills root folder and inspect installed skills' sources and local changes.
- Remove installed skills to the system trash after reviewing their actual path, shared folders and local changes.
- Test MCP connections, inspect available tools and preview JSON configurations before importing. Desktop HTTP MCP servers can use system-browser OAuth, with refresh tokens stored in the system credential store.
- Choose skills and MCP servers for each assistant turn; retry or explicitly skip unavailable extensions. Server startup is disclosed, and each tool call still requires separate approval.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.4 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.4/docs/INSTALL.en.md) · [Changes since 1.0.3](https://github.com/tonyflux/pkp/compare/v1.0.3...v1.0.4)
