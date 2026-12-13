# Changelog

All notable changes to **OpenLapwing** are documented in this file.

## [v0.1.12] - 2026-12-13

### Added
- **7-Language Native Localization**: Full localization across the embedded Web UI (1,498 keys per locale), native desktop system tray, macOS Settings menu, OS locale auto-detection, `/api/ui/settings`, and telemetry locale reporting for **English (`en`), 简体中文 (`zh`), Русский (`ru`), Français (`fr`), Português (`pt`), Español (`es`), and 日本語 (`ja`)**.
- **Idiomatic Developer Copy**: Reviewed and refined all 5 new locales for native regional developer terminology (e.g., Brazilian Portuguese conventions, LATAM/Spain `gateway` & `failover`, Japanese `一括テスト` / `auto プール` / `プロバイダー`, Russian `закреплённый кэш` / `прогретый кэш`, French `Playground` / `Round-robin`).
- **7-Language GitHub Documentation**: Added localized READMEs under `docs/i18n/README.{ru,fr,pt,es,ja}.md` and linked `https://openlapwing.org` official site, setup guides, and macOS/Linux/Windows one-line installers.
- **Strict 7-Language i18n CI Guard**: Updated `web/scripts/check-i18n.mjs` to enforce key parity, value types, mustache placeholders, and printf format verbs across all 7 Web and Desktop locale packs.

## [v0.1.11] - 2026-12-13

### Changed
- **Rebrand to OpenLapwing**: New brand visual identity, macOS / Windows / Linux app icons, dark & light logo lockups, refined sidebar version badge layout, and updated dashboard screenshots.
- **Unified Release Artifacts**: Renamed binaries and desktop bundles to `openlapwing-desktop-*` and `openlapwing-cli-*`.
- **Provider & Model UX**: Decoupled per-model disabled state, added inline model editing, and unified the provider/model selector across pages.
