# Quick Start Guide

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

## 4. Try other commands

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

## 5. Use with Scripts

All output is JSON:

```bash
# Extract JID from search
JID=$(./whatsapp contacts search --query "Alice" | jq -r '.data[0].jid')

# Send message
./whatsapp send --to "$JID" --message "Hi Alice!"
```

## 6. Use with AI/Codex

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
- **JSON parsing**: Every command returns JSON. Use `jq`, or parse the output in your own code.

## Next Steps

See [README.md](README.md) for complete documentation.
