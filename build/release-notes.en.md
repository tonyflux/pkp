# PKP 1.0.5

[简体中文 / Bilingual release notes](release-notes.md)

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
