# Changelog

All notable changes to this project will be documented in this file.

## v1.4.0 (unreleased)

- Find invitations by title or venue and polls by question or option with `messages search`. Use `--chat` to narrow the results.
- Run `events list` to see scheduled starts and cancellations. Use `--after` (inclusive) and `--before` (exclusive) to filter by start time. Run `polls list` for questions and choices, newest first.
- Both lists show locally observed responses. Counts can be partial or unknown. Encrypted live RSVPs require readable history. These commands work offline and never send a vote or RSVP.
- **Before upgrading**, stop older CLI processes and back up the entire private store. The first command that opens `messages.db`, even a search, upgrades it automatically. Keep using the same `--store`. Existing blank rows need the original details from WhatsApp to become searchable.
- Sync reports archive write failures and counts committed changes. Replayed messages preserve newer edits and cancellations.

## v1.3.5 - 2026-12-28

- Fixed a `Client outdated (405)` error that prevented `whatsapp auth` from showing a QR code. The CLI now uses a newer WhatsApp Web version from `whatsmeow`.
- Homebrew users can run `brew upgrade vicentereig/tap/whatsapp-cli` and retry `whatsapp auth` from the same directory. Keep your existing store.
- Building from source now requires Go 1.26 or later.

## v1.3.4 - 2026-12-23

- Run `whatsapp` or keep using `whatsapp-cli`. Homebrew and release archives include both commands. Upgrade with `brew upgrade vicentereig/tap/whatsapp-cli`.
- Use `whatsapp --help` without opening a store.
- Message history now resolves linked identifiers to phone numbers. Commands report a missing store instead of silently creating another one. Run `auth` for first-time setup or pass `--store` to select an existing store.

## v1.3.3 - 2026-04-11

### Fixed

- Upgraded `whatsmeow` to fix the `Client outdated (405)` authentication failure in newer WhatsApp sessions.
- Corrected subcommand flag parsing so commands like `messages search` and `contacts search` parse flags reliably.
- Improved archive checksum parsing during release validation.

### Improved

- Added dependency injection and more reliable CLI command wiring to reduce runtime failures.
- Added image sending support to `send`.
- Added standard CI on pushes and pull requests so test coverage runs outside release tags.

### Thanks

- `@seannetlife` for shipping the `whatsmeow` compatibility fix in PR #14.
- `@rmorgans` for the CLI robustness and image sending work in PR #9.
- `@spamsch` for the flag parsing fix in PR #10.
