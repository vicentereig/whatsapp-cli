# WhatsApp CLI architecture

[whatsapp](../cmd/whatsapp/main.go) and [whatsapp-cli](../main.go) share [internal/cli](../internal/cli/run.go). Go’s `flag` package parses options after each subcommand. The CLI extracts `--store` first and resolves it relative to the current directory. The default is `./store`. Only `auth` can create a missing store directory. Help and version bypass storage.

## Opening a store

[App](../internal/commands/commands.go) coordinates the [client and store interfaces](../internal/commands/interfaces.go). Tests inject dependencies through `NewAppWithDeps`.

- `NewArchiveApp` opens `messages.db` first. Message listing, message search, event listing and poll listing use this path without starting a WhatsApp client. An optional read-only connection to `whatsapp.db` lets chat filters match linked identifiers (`@lid`) and phone JIDs in either direction. Without a mapping the filter uses the supplied JID.
- `NewApp` then initializes `whatsmeow` for the other commands. The library manages the linked device session and its own `whatsmeow_version` in `whatsapp.db`. Authentication pairs the device via QR code. Sync uses the saved session to connect to WhatsApp.

## Archive migrations

[NewMessageStore](../internal/store/store.go) checks the schema on every open, including local queries. SQLite’s `PRAGMA user_version` records the last committed [migration](../internal/store/migrations.go) independently of the CLI release.

| Version | Meaning |
| --- | --- |
| 0 | New or unversioned archive |
| 1 | Create or validate the legacy `chats` and `messages` tables and adopt supported media columns |
| 2 | Add `message_details`, start and chat indexes, and `pending_edits` |
| 3 | Add `response_state` and `pending_responses` |

Append new migrations in order. Keep earlier definitions immutable. Current archives undergo schema checks without a migration transaction. Unsupported versions and unexpected schema objects fail before session initialization.

For pending upgrades, `BEGIN IMMEDIATE` reserves the writer. The opener rereads the version under the lock in case another process finished first. It applies and validates each step and sets the version inside one transaction. Failure rolls back the transaction. Only a successful upgrade prints a notice to stderr.

The CLI retains legacy messages and local media paths. Migration cannot infer structured details from an empty row. A later sync can enrich that row if WhatsApp supplies the original. The CLI does not request missing history or archive raw protocol messages. See [upgrade and recovery](../README.md#upgrade-an-existing-store).

## From WhatsApp to search results

1. `App.Sync` handles both live messages and history batches. The client parses historical messages into the same event type and [decodes](../internal/client/decode.go) shared `MessageDetails`. History can also supply [responses](../internal/client/responses.go) separately from a message body.
2. [IngestMessage](../internal/store/ingest.go) matches the message ID and chat JID, retaining an existing key when a phone and linked identifier resolve to the same chat. A transaction merges [revisions](../internal/store/revisions.go), preserving the original sender and sent time. Pending tables hold updates that arrive before their parent. A replay cannot undo a newer cancellation.
3. The same transaction saves normalized fields, response state and the searchable `messages.content`. Responses update the parent without adding a chat message for each voter. Only committed changes count toward `messages_count`. Archive write failures stop sync. Eligible attachments enter a background queue after commit and successful downloads go under `media/`.
4. Message search uses SQLite `LIKE` on `content`. It returns the existing message shape. [Structured queries](../internal/store/discovery.go) join details and response summaries. Events sort by start in microseconds, with unknown starts last unless a bound excludes them. Polls sort by original sent time, newest first. Message ID and chat JID break ties. Scheduled times render with the local offset for each instant.

## Response coverage

[Response state](../internal/store/responses.go) tracks the latest update per respondent, including withdrawals. Only aggregates reach the lists. `responses.total` counts active respondents. Poll counts follow option order, so one person can contribute to multiple choices. The pinned client can decode supported votes but needs readable history for encrypted live RSVPs.

`observed` describes locally readable responses. `partial` signals gaps and `unavailable` means no usable updates. Unknown counts are `null`. See the [JSON reference](../README.md#read-response-counts).

## Offline verification

Run `go test -count=1 ./...`. The [installed command tests](../main_test.go) exercise both entry points. [Discovery tests](../discovery_test.go) cover aliases, time windows across daylight saving changes and the JSON contract. [Archive integration tests](../ride_archive_test.go) feed synthetic live and history messages through sync against fresh and legacy SQLite stores. [Migration tests](../internal/store/migrations_test.go) cover invalid schemas, concurrency and rollback.
