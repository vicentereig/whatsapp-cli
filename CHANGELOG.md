# Changelog

All notable changes to this project will be documented in this file.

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
