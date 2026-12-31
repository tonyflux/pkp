# PKP 1.0.8

[简体中文 / Bilingual release notes](release-notes.md)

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
