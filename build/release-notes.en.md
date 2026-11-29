# PKP 1.0.3

[简体中文 / Bilingual release notes](release-notes.md)

- Browse recently added files in the sidebar, ordered by creation time, with filtering, preview and folder location. The page refreshes after index sync, and a per-account badge tracks newly discovered unviewed files.
- AI Assistant supports on-demand Agent Skills and user-configured stdio or Streamable HTTP MCP servers. Each MCP call requires confirmation, and credentials use the system vault.
- Check and explicitly enable PKP cloud configuration for each account without uploading credentials or local settings; this does not grant paid access.
- Windows: Choose a new download folder even if the previous folder is unavailable; folder-picker errors are shown.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.3 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.3/docs/INSTALL.en.md) · [Changes since 1.0.2](https://github.com/tonyflux/pkp/compare/v1.0.2...v1.0.3)
