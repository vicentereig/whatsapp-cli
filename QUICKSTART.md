# Quick Start Guide

**Already using the CLI?** [Back up and upgrade your store](README.md#upgrade-an-existing-store) before opening it with v1.4.0. Even a search can migrate the archive.

## 1. Build

Building from source requires Go 1.26 or later and a C compiler for SQLite.

```bash
go build -o whatsapp ./cmd/whatsapp
```

## 2. First Run - Authenticate

```bash
./whatsapp auth
```

Scan the QR code with your WhatsApp mobile app (Settings → Linked Devices → Link a Device).

## 3. Sync and verify your store

Run sync from the same directory as `auth` and leave it running.

```bash
./whatsapp sync
```

Sync saves incoming messages and any history WhatsApp supplies. Some earlier messages may be missing.

In a second terminal, open the same directory and check for recent messages.

```bash
./whatsapp messages list --limit 10
```

If you used `--store` for `auth`, pass the same absolute store path to each command in both terminals. If the list is empty, check the store path and try again after a new text message arrives.

Choose a distinctive word from a message’s `content`. Replace `meeting` with that word and look for the same `id` in the search results.

```bash
./whatsapp messages search --query "meeting"
```

Search matches substrings in local message content. SQLite treats `%` as zero or more characters and `_` as one character. ASCII letters match regardless of case. Pages start at `--page 0`. A successful empty page has `"data": null`. [Message search reference](README.md#command-messages-search)

Press Ctrl+C in the first terminal when you want to stop receiving messages.

## 4. Find an invitation or poll

Replace “East Gate” with a venue, event title or poll choice from your chats. These commands work offline and never send a vote or RSVP.

```bash
./whatsapp messages search --query "East Gate"
./whatsapp events list
./whatsapp polls list
```

Match the search result’s `chat_jid` and `id` in the lists. Add `--chat JID` to narrow the results. Events appear earliest first by `event.start`. The message `timestamp` records when the invitation was sent. Check for `event.canceled: true`. Polls appear newest first.

Check [response coverage](README.md#read-response-counts) before relying on counts. A `null` total means unknown. Encrypted live RSVPs require readable history. A successful empty event or poll page returns `[]`. Try page zero with no filters. Older blank rows need the original details from WhatsApp before they can appear here.

## 5. Try other commands

### List your chats
```bash
./whatsapp chats list
```

### Search for a contact
```bash
./whatsapp contacts search --query "John"
```

### View messages from a chat
```bash
# Get the JID from chats list or contacts search first
./whatsapp messages list --chat 1234567890@s.whatsapp.net --limit 20
```

### Send a message
```bash
# To individual (phone number works)
./whatsapp send --to 1234567890 --message "Hello!"

# To group (need full JID)
./whatsapp send --to 1234567890@g.us --message "Hello group!"
```

## 6. Use with Scripts

Use `jq` to read command results. Confirm the recipient before sending.

```bash
# Extract JID from search
JID=$(./whatsapp contacts search --query "Alice" | jq -r '.data[0].jid')

# Send message
./whatsapp send --to "$JID" --message "Hi Alice!"
```

## 7. Use with AI/Codex

```javascript
const { execSync } = require('child_process');

// Search contacts
const result = JSON.parse(
  execSync('./whatsapp contacts search --query "Team"').toString()
);

if (result.success) {
  console.log('Found contacts:', result.data);
}
```

## Storage

The default store is `./store/` in your current directory. Keep it private.

- `whatsapp.db` holds the WhatsApp session.
- `messages.db` holds messages saved locally.
- `media/` holds attachments that downloaded successfully. Sync queues attachments when it receives the required media path and key. To request a file manually, see [media download](README.md#command-media-download).

## Tips

- **Authentication lasts about 20 days.** You do not need to scan the QR code each time.
- **Phone numbers**: For an individual contact, you can use the number alone, for example `1234567890`.
- **Groups**: You must use the full JID, for example `123456789@g.us`. Get the JID from the chat list.
- **JSON parsing**: Check `success` before using `data`. Use `jq`, or parse the output in your own code.

## Next Steps

See [README.md](README.md) for complete documentation.
