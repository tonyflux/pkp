# PKP 1.0.7

[简体中文 / Bilingual release notes](release-notes.md)

- Create desktop shortcuts for cloud files and folders, individually or in batches, without downloading the originals. Rename shortcuts in place without changing their target. Windows uses native `.lnk` files; macOS and Linux use `.pkp` files.
- Open folders, previews, music and videos in separate windows. Closing a shortcut player saves progress and stops playback. A player detached manually still returns to the playback bar.
- Improve sign-in, file context menus, startup recovery and playback queues. Fix upload cancellation and folder sync recovery after interruptions.
- Usage statistics now include daily and monthly hashes of the signed-in user ID to deduplicate across devices. No raw user ID is sent in usage reports. Turn statistics off in Settings → Privacy & Security, including before sign-in. [Privacy notice](https://github.com/tonyflux/pkp/blob/v1.0.7/PRIVACY.en.md)
- The previous cloud configuration panel has been removed. License controls are hidden unless the service and verification key are configured. No activation is required to use this release.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.7 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.7/docs/INSTALL.en.md) · [Changes since 1.0.6](https://github.com/tonyflux/pkp/compare/v1.0.6...v1.0.7)
