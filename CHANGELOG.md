# Changelog

All notable changes to **OpenLapwing** are documented in this file.

## [v0.1.21] - 2027-01-02

### Highlights
- **Strict Per-Account Cloud Isolation**: Cloud-synced providers and Vault keys are now strictly partitioned per FreeLLM account (`owner_uid`). Switching accounts or signing out immediately isolates cloud-managed providers, clears active routing affinity/freeze state for the previous account, restores any Coding Agents that were in Direct Mode against cloud-managed providers, excludes cloud-managed providers from local backup export/import, and prompts for confirmation before signing out.
- **Expanded Local CLI Usage Sync (Orca & OpenCode SQLite)**: Automatically discovers and deduplicates Antigravity, Claude Code, and Codex (including archived `.jsonl.zst` transcripts and Antigravity chunk logs) across standard paths, env overrides, and Orca session directories; adds strictly read-only incremental reading for modern OpenCode SQLite (`opencode.db`) without creating `-wal`/`-shm` sidecars; and runs an initial background sync shortly after startup with clean shutdown cancellation.
- **Refined FreeLLM BYOK Sync & Plus Experience**:
  - **Plus Auto-Sync Enabled by Default**: Automatically enables daily background directory sync on new Plus sign-in and Free-to-Plus upgrade while preserving manual opt-out preferences and disabling automatically on downgrade/expiry.
  - **Clearer BYOK Value & 2-Step Sync Flow**: Clarified that all providers can always be added manually for free with your own API keys, and that Free accounts include initial directory sync plus free encrypted sync for up to 5 Vault keys (no Plus required). Added the account's last synced date in the sync modal header, unified the 2-step catalog-to-Vault modal footer layout, added quiet rate-limit fallback guidance on the frozen-provider banner, and refined free-tier update cues (7-day dismissal cooldown, capped daily retries) with full 13-language localization parity.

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
