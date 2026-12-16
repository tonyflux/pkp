# PKP 1.0.6

[简体中文 / Bilingual release notes](release-notes.md)

- Customize the player's seek interval from 1 to 999 seconds; it defaults to 15 seconds and applies to player controls and arrow keys. Hover over the video seek buttons to see the current interval.
- Choose whether to remember playback speed and how to resume watched files. The music player now has its own speed control. On automatic sequential or shuffle playback, the default “Ask every time” policy resumes existing progress without an extra prompt; “Play from start” starts over, and repeat-one always starts over.
- Fix playback state and speed races when switching files, resume questions in detached windows, dialog keyboard handling, continued playback across account switches and history lookups after clearing history.

**Upgrading from macOS 1.0.1:** The existing updater may still report another instance because it uses the old helper. If this happens, quit PKP and manually replace the installed app with the app from the 1.0.6 DMG. Your accounts and settings are retained.

macOS builds are ad hoc signed and not notarized; Windows installers are not Authenticode-signed. Real-device validation of Windows upgrade, authorization and rollback remains outstanding. On Linux, install the verified package manually or replace the AppImage after exiting PKP.

[Installation](https://github.com/tonyflux/pkp/blob/v1.0.6/docs/INSTALL.en.md) · [Changes since 1.0.5](https://github.com/tonyflux/pkp/compare/v1.0.5...v1.0.6)
