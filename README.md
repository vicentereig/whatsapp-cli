# WhatsApp CLI - Complete Reference

WhatsApp CLI syncs chats to a local SQLite archive. Search for a ride by venue, check when it starts and see which route people voted for. You can also send text and images or download attachments.

**Upgrading to v1.4.0?** [Back up your store](#upgrade-an-existing-store) before running a query. Even a search can upgrade the database.

---

## Table of Contents

- [Overview](#overview)
- [Installation](#installation)
- [Upgrade an existing store](#upgrade-an-existing-store)
- [Quick Start](#quick-start)
- [Complete Command Reference](#complete-command-reference)
  - [Search messages](#command-messages-search)
  - [Events](#command-events-list) and [polls](#command-polls-list)
  - [Read response counts](#read-response-counts)
- [JSON Response Format](#json-response-format)
- [Usage Examples](#usage-examples)
- [Integration with LLMs/AI Tools](#integration-with-llmsai-tools)
- [Data Model](#data-model)
- [Storage & Persistence](#storage--persistence)
- [Authentication & Security](#authentication--security)
- [Architecture](#architecture)
- [Error Handling](#error-handling)
- [Troubleshooting](#troubleshooting)
- [Development](#development)
- [FAQ](#faq)
- [Credits](#credits)

---

## Overview

The CLI uses `whatsmeow` and the unofficial WhatsApp Web protocol. Link your phone with a QR code. Keep `sync` running to save new messages and any history WhatsApp supplies. You can list and search saved messages, events and polls offline without sending anything.

Release archives support Linux and macOS on amd64 and arm64, and Windows on amd64. Building from source requires Go 1.26 or later and a C compiler for SQLite. You need a WhatsApp account and network access to link, sync, send or download media.

---

## Installation

Use `whatsapp` for new commands. Homebrew and release archives also provide `whatsapp-cli` for existing scripts. Both commands use the same store.

### Method 1: Homebrew (Recommended)

```bash
brew install vicentereig/tap/whatsapp-cli
```

Or tap first, then install:

```bash
brew tap vicentereig/tap
brew install whatsapp-cli
```

### Method 2: Download a release archive

Choose the archive for your OS and CPU from [GitHub Releases](https://github.com/vicentereig/whatsapp-cli/releases). [Verify the signatures and checksums](docs/RELEASE.md#verify-the-assets) before extracting it. On Linux and macOS, move `whatsapp` and its `whatsapp-cli` symlink together to a directory on your `PATH`. On Windows, put both `.exe` commands on your `PATH`.

### Method 3: Build from Source

```bash
# Clone repository
git clone https://github.com/vicentereig/whatsapp-cli.git
cd whatsapp-cli

# Install dependencies
go mod download

# Build
go build -o whatsapp ./cmd/whatsapp

# Install (optional)
sudo mv whatsapp /usr/local/bin/
sudo ln -s whatsapp /usr/local/bin/whatsapp-cli  # optional compatibility alias

# Verify installation
whatsapp --help
```

### Method 4: Install via Go

```bash
go install github.com/vicentereig/whatsapp-cli/cmd/whatsapp@latest
# Optional compatibility command
go install github.com/vicentereig/whatsapp-cli@latest
```

For a reproducible installation, replace `@latest` with a published version tag. See the [release guide](docs/RELEASE.md) for packaging and verification.

## Upgrade an existing store

1. Stop **all** CLI processes that use the store, including background sync jobs and older writers. Locate the directory containing `messages.db` and `whatsapp.db`. By default it’s `./store` relative to the directory where you ran `auth`.
2. Copy the whole directory, including media and SQLite side files, to a private backup outside the store. It contains messages and linked device credentials. Verify the copy before continuing.
3. Upgrade using your installation method. For Homebrew, once the new formula is available, run `brew upgrade vicentereig/tap/whatsapp-cli`. Run `whatsapp version` to check for `v1.4.0` (`1.4.0` for source builds). Help and version leave both databases untouched.
4. Use the same absolute `--store` path for every command. With the default store, run the following from the original directory. For a custom store, replace the first line with your absolute store path.

```bash
STORE="$PWD/store"
whatsapp --store "$STORE" messages list --limit 1 &&
  whatsapp --store "$STORE" sync
```

The first command to open `messages.db` upgrades its schema automatically, even if you only list or search messages. Check that the first command succeeds before restarting sync. The upgrade notice goes to stderr. Keep older binaries away from the upgraded store.

**Why are some invitations still blank?** Earlier versions sometimes saved empty message text without the invitation or poll details. The upgrade preserves those rows. Sync can fill them in if WhatsApp sends the originals again. Upgrading does not fetch missing history.

If the upgrade fails or you need to downgrade, follow [database recovery](#database-issues).

---

## Quick Start

Use the same directory throughout. If you built the binary locally, follow the [source quick start](QUICKSTART.md).

### Step 1: First-Time Authentication

```bash
whatsapp auth
```

**What happens:**
1. QR code appears in terminal
2. Open WhatsApp on your phone → Settings → Linked Devices → Link a Device
3. Scan the QR code
4. Session saved to `./store/whatsapp.db`

**Output:**
```json
{
  "success": true,
  "data": {
    "authenticated": true,
    "message": "Successfully authenticated"
  },
  "error": null
}
```

**Session Duration**: ~20 days before re-authentication required

### Step 2: Sync Messages

By default, the CLI uses `./store` in your current directory. Run this from the directory where you ran `whatsapp auth`. If you used `--store`, pass the same absolute store path to each command in both terminals.

```bash
whatsapp sync
```

Leave sync running. It saves incoming messages and any history WhatsApp supplies in `./store/messages.db` by default. You can use tmux or screen to keep it running.

### Step 3 — Verify your first sync

Open a second terminal and list recent messages from the same store.

```bash
whatsapp messages list --limit 10
```

Choose a distinctive word from a message’s `content`. Replace `meeting` below with that word and look for the same `id` in the results.

```bash
whatsapp messages search --query "meeting"
```

If the list is empty, check the store path and try again after a new text message arrives. Press Ctrl+C in the first terminal when you want to stop receiving messages.

### Step 4 — Find events and polls

Search for a venue or an answer option from a synced chat. Use the matching `chat_jid` and `id` to find the invitation or poll in the lists. Add `--chat JID` to narrow each command to one chat.

```bash
whatsapp messages search --query "East Gate"
whatsapp events list
whatsapp polls list
```

For the ride time, read `event.start`. The message’s `timestamp` tells you when someone sent the invitation. Check `event.canceled` before setting out. [Read response counts](#read-response-counts) to see how much of the vote or RSVP history is available.

---

## Complete Command Reference

### Global Options

All commands support these global flags:

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--store` | string | `./store` | Directory for session and message databases |

**Example:**
```bash
whatsapp --store /var/lib/whatsapp chats list
```

---

### Command: `version`

Run `whatsapp version` to read `data.version` without opening a store. Use `whatsapp --help` for plain-text usage.

### Command: `auth`

Authenticate with WhatsApp via QR code.

**Syntax:**
```bash
whatsapp auth
```

**Parameters:** None

**Returns:**
```json
{
  "success": true,
  "data": {
    "authenticated": true,
    "message": "Successfully authenticated"
  },
  "error": null
}
```

**Behavior:**
- If already authenticated: Returns success immediately
- If not authenticated: Displays QR code and waits for scan
- Timeout: 5 minutes
- Creates `store/whatsapp.db` with session data

**Example:**
```bash
whatsapp auth
# Scan QR code with phone
# ✓ Successfully authenticated!
```

---

### Command: `sync`

Sync messages from WhatsApp to the local database continuously. This command:
- Receives the history WhatsApp makes available
- Receives new messages in real time
- Saves received messages in the local SQLite database
- Runs until you press Ctrl+C

**Syntax:**
```bash
whatsapp sync
```

**Parameters:** None

**Returns:** (on exit via Ctrl+C)
```json
{
  "success": true,
  "data": {
    "synced": true,
    "messages_count": 1234
  },
  "error": null
}
```

Sync reports progress on stderr and returns JSON on stdout when it stops. `messages_count` counts committed message changes during this run, excluding duplicates and pending edits. An archive write failure stops sync and reports how many changes committed.

Sync queues attachments for download when it receives the required media path and key. It saves successful downloads under `media/` in your store directory. Older attachments may have expired.

---

### Command: `messages list`

List stored messages from all chats or a specific chat.

**Syntax:**
```bash
whatsapp messages list [OPTIONS]
```

**Parameters:**

| Flag | Type | Required | Default | Description |
|------|------|----------|---------|-------------|
| `--chat` | string | No | - | Filter by chat JID (e.g., `1234567890@s.whatsapp.net`) |
| `--limit` | int | No | 20 | Maximum number of messages to return |
| `--page` | int | No | 0 | Page number for pagination (0-indexed) |

**Returns:**
```json
{
  "success": true,
  "data": [
    {
      "id": "msg_unique_id",
      "chat_jid": "1234567890@s.whatsapp.net",
      "chat_name": "John Doe",
      "sender": "1234567890",
      "content": "Message text content",
      "timestamp": "2025-10-26T10:30:00Z",
      "is_from_me": false
    }
  ],
  "error": null
}
```

**Examples:**
```bash
# List 50 most recent messages across all chats
whatsapp messages list --limit 50

# List messages from specific chat
whatsapp messages list --chat 1234567890@s.whatsapp.net

# Pagination: Get second page of results
whatsapp messages list --limit 20 --page 1

# Get JID first, then list messages
JID=$(whatsapp contacts search --query "Alice" | jq -r '.data[0].jid')
whatsapp messages list --chat "$JID" --limit 100
```

**Sorting:** Messages returned in reverse chronological order (newest first)

A successful empty page has `"data": null`.

---

### Command: `messages search`

Search locally saved `content`, including event titles, descriptions, venues, poll questions and option names. Edits update the searchable text. Search returns the usual message fields. Use the lists below for structured details and response counts.

**Syntax:**
```bash
whatsapp messages search --query TEXT [OPTIONS]
```

**Parameters:**

| Flag | Type | Required | Default | Description |
|------|------|----------|---------|-------------|
| `--query` | string | Yes | - | Nonblank SQLite `LIKE` pattern within message content |
| `--chat` | string | No | - | Restrict matches to a chat JID |
| `--limit` | int | No | 20 | Maximum number of results |
| `--page` | int | No | 0 | Page number for pagination (0-indexed) |

On success, `data` contains an array of messages as in `messages list`, or `null` if this page has no matches. Check `success` before treating `null` as an empty page.

**Examples:**
```bash
# Search for messages containing "meeting"
whatsapp messages search --query "meeting"

# Search with more results
whatsapp messages search --query "project" --limit 100

# Case-insensitive search
whatsapp messages search --query "URGENT"  # Finds "urgent", "Urgent", etc.
```

**How search works**
- Searches the `content` field. The CLI adds `%` before and after the query to match substrings. SQLite treats `%` as zero or more characters and `_` as one character.
- ASCII letters match regardless of case. For accented letters, try the exact case in the message.
- Results start with the newest matches. Use `--page 1` for the second page.

---

### Command: `events list`

```text
whatsapp events list [--chat JID] [--after TIME] [--before TIME] [--limit N] [--page N]
```

Events appear in order of scheduled start, earliest first, including past events. For upcoming events, pass the current time to `--after`. Use RFC 3339 with seconds and a UTC offset or `Z`, such as `2027-01-10T09:00:00+01:00`. The range includes `--after` and excludes `--before`. If you give both, the first must be earlier. Events without a known start appear last and drop out when you set either bound.

Each row includes the [message fields](#message-object), `event` and `responses`. When available, `event` includes `title`, `description`, `location` (including `name` and `address`), `join_link`, `start`, `end` and `canceled`. Scheduled times use your computer’s local offset at that instant. Search text uses UTC. Canceled invitations remain visible with `event.canceled: true`. An omitted flag means the status is unknown.

### Command: `polls list`

```text
whatsapp polls list [--chat JID] [--limit N] [--page N]
```

Polls appear newest first by message time. Each row includes the message fields, `poll` and `responses`. Read `poll.question` and the ordered `poll.options`. An option can have a `name` or `datetime`. The poll may include `selectable_options_count` and `end`.

### Filters and empty pages

Both lists and the message commands default to `--limit 20 --page 0`. Use a positive limit and a nonnegative page. A chat filter matches the phone JID and its linked `@lid` identifier when the store knows the mapping. The row keeps its stored `chat_jid`.

**No results?** A successful empty event or poll page has `"data": []`. Check the store path, start at page zero and try removing chat and time filters. The lists only include invitations and polls whose details reached this archive. A text message mentioning a ride can match search without creating an event.

### Read response counts

The lists report aggregate counts without naming respondents. They never send a vote or RSVP. Check `responses.availability` before interpreting the numbers.

| Value | Meaning |
|-------|---------|
| `observed` | Counts reflect readable updates in this store. WhatsApp may have supplied only part of the chat history. |
| `partial` | Some updates could not be counted. Known counts can be lower than the actual totals. Unknown counts are `null`. |
| `unavailable` | No usable responses are available. The total and individual counts are `null`. |

`responses.total` counts observed respondents with an active response. One voter can choose several options, so adding the option counts can overstate the number of people. A numeric zero means the archive recorded no active responses for that count. A `null` count means unknown.

- For polls, `responses.option_counts` follows the order of `poll.options`.
- For events, `responses.rsvps` groups replies into `going`, `not_going` and `maybe`. The CLI needs readable history to count encrypted live RSVPs.
- When present, `responses.reasons` explains gaps in coverage. Replaying a vote does not count it twice.

---

### Command: `contacts search`

Search contacts by name or phone number.

**Syntax:**
```bash
whatsapp contacts search --query TEXT
```

**Parameters:**

| Flag | Type | Required | Default | Description |
|------|------|----------|---------|-------------|
| `--query` | string | Yes | - | Search term for name or phone number |

**Returns:**
```json
{
  "success": true,
  "data": [
    {
      "phone_number": "1234567890",
      "name": "John Doe",
      "jid": "1234567890@s.whatsapp.net"
    }
  ],
  "error": null
}
```

**Examples:**
```bash
# Search by name
whatsapp contacts search --query "John"

# Search by partial phone number
whatsapp contacts search --query "5551234"

# Extract JID for further operations
JID=$(whatsapp contacts search --query "Alice" | jq -r '.data[0].jid')
echo "Alice's JID: $JID"
```

**Behavior:**
- Returns maximum 50 results
- Excludes group chats (only individual contacts)
- Sorted alphabetically by name
- Partial matching on both name and JID

---

### Command: `chats list`

List all chats sorted by recent activity.

**Syntax:**
```bash
whatsapp chats list [OPTIONS]
```

**Parameters:**

| Flag | Type | Required | Default | Description |
|------|------|----------|---------|-------------|
| `--query` | string | No | - | Filter chats by name or JID |
| `--limit` | int | No | 20 | Maximum number of chats |
| `--page` | int | No | 0 | Page number for pagination |

**Returns:**
```json
{
  "success": true,
  "data": [
    {
      "jid": "1234567890@s.whatsapp.net",
      "name": "John Doe",
      "last_message_time": "2025-10-26T10:30:00Z"
    }
  ],
  "error": null
}
```

**Examples:**
```bash
# List 20 most recent chats
whatsapp chats list

# List all chats (with pagination)
whatsapp chats list --limit 100

# Filter chats by name
whatsapp chats list --query "Team"

# Get list of all group chats
whatsapp chats list | jq '.data[]? | select(.jid | endswith("@g.us"))'
```

**Sorting:** Chats ordered by `last_message_time` (most recent first)

**Chat Types:**
- Individual chats: JID ends with `@s.whatsapp.net`
- Group chats: JID ends with `@g.us`

---

### Command: `send`

Send text or an image to an individual or group.

**Syntax:**
```bash
whatsapp send --to RECIPIENT --message TEXT
whatsapp send --to RECIPIENT --image PATH [--caption TEXT]
```

**Parameters:**

| Flag | Type | Required | Default | Description |
|------|------|----------|---------|-------------|
| `--to` | string | Yes | - | Phone number or JID |
| `--message` | string | For text | - | Message text content |
| `--image` | string | For images | - | Local image file path |
| `--caption` | string | No | - | Caption for an image |

**Recipient Formats:**

| Format | Example | Use Case |
|--------|---------|----------|
| Phone number | `1234567890` | Individual chats (auto-converted to JID) |
| Individual JID | `1234567890@s.whatsapp.net` | Individual chats |
| Group JID | `123456789@g.us` | Group chats (must use JID) |

**Returns:**
```json
{
  "success": true,
  "data": {
    "sent": true,
    "id": "msg_unique_id",
    "recipient": "1234567890",
    "message": "Hello!"
  },
  "error": null
}
```

**Examples:**
```bash
# Send to individual (phone number)
whatsapp send --to 1234567890 --message "Hello from CLI!"

# Send to individual (full JID)
whatsapp send --to 1234567890@s.whatsapp.net --message "Hi there!"

# Send to group (requires JID)
whatsapp send --to 123456789@g.us --message "Hello everyone!"

# Send with special characters (use quotes)
whatsapp send --to 1234567890 --message "It's working! 🎉"

# Multi-line messages
whatsapp send --to 1234567890 --message "Line 1
Line 2
Line 3"

# Send result of command
whatsapp send --to 1234567890 --message "Server status: $(uptime)"
```

**Behavior:**
- Requires active connection (authenticates if needed)
- If the CLI reports that the message was sent but saving failed, check the chat before retrying to avoid a duplicate.
- Returns immediately after sending (does not wait for delivery)
- Supports Unicode (emojis, international characters)

**Limitations:**
- Choose either `--message` or `--image`. To download an attachment, use `media download`.
- No delivery/read receipt information returned
- Maximum message length: WhatsApp's standard limit (~65,536 characters)

---

### Command: `media download`

Download an image, video, audio file, or document using attachment metadata saved by sync.

**Syntax:**
```bash
whatsapp media download --message-id ID [--chat JID] [--output PATH]
```

**Parameters:**

| Flag | Type | Required | Description |
|------|------|----------|-------------|
| `--message-id` | string | Yes | Message identifier from `messages list/search` |
| `--chat` | string | No | Chat JID to disambiguate duplicate message IDs |
| `--output` | string | No | Destination file or directory (defaults to auto-structured path) |

**Default storage:**
- The CLI stores media next to the SQLite databases, under `STORE/media/{chat}/{message}/{media_type}/filename`
- The CLI sanitizes paths automatically
- If `--output` points to a directory, the CLI uses the original filename (or a name based on the message ID)

**Return value:**
```json
{
  "success": true,
  "data": {
    "message_id": "ABCD1234",
    "chat_jid": "1234567890@s.whatsapp.net",
    "path": "/path/to/media/1234567890_s.whatsapp.net/ABCD1234/image/ABCD1234.jpg",
    "bytes": 204800,
    "media_type": "image",
    "mime_type": "image/jpeg",
    "downloaded_at": "2025-02-01T12:34:56.789Z"
  },
  "error": null
}
```

**Examples:**
```bash
# Download image using auto-organised directory layout
whatsapp media download --message-id ABCD1234

# Save into a specific directory (filename auto-generated)
whatsapp media download --message-id ABCD1234 --output /tmp/media/

# Save using explicit path and disambiguate by chat JID
whatsapp media download --message-id XYZ987 --chat 1234567890@s.whatsapp.net --output ~/Downloads/report.pdf
```

**Notes:**
- Requires the attachment’s direct path and media key in the local message database
- Sync also downloads attachments in the background when it receives both fields
- If you run the command again, it overwrites the existing file with a fresh download
- Downloads can fail if the attachment has expired, metadata is missing, or the destination is unwritable

---

## JSON Response Format

Command results use a JSON envelope. Help is plain text. Check the exit status and `success` before reading `data`.

### Success Response

```json
{
  "success": true,
  "data": [],
  "error": null
}
```

### Error Response

```json
{
  "success": false,
  "data": null,
  "error": "Error message describing what went wrong"
}
```

### Data Types by Command

| Command | Data Type | Structure |
|---------|-----------|-----------|
| `auth` | object | `{"authenticated": bool, "message": string}` |
| `messages list` | array or null | `[Message, ...]` or `null` for an empty page |
| `messages search` | array or null | `[Message, ...]` or `null` for an empty page |
| `events list` | array | Messages with `event` and `responses`, or `[]` |
| `polls list` | array | Messages with `poll` and `responses`, or `[]` |
| `version` | object | `version` |
| `sync` | object | `synced` and `messages_count` on successful stop |
| `media download` | object | Message, saved file path and download metadata |
| `contacts search` | array or null | `[Contact, ...]` |
| `chats list` | array or null | `[Chat, ...]` |
| `send` | object | `sent`, `id`, `recipient` and either `message` or `image` and `caption` |

---

## Usage Examples

### Example 1: Send Daily Report via Cron

```bash
#!/bin/bash
# File: /usr/local/bin/daily-report.sh

RECIPIENT="1234567890"  # Your phone number

# Generate report
REPORT=$(cat <<EOF
📊 Daily Report - $(date +%Y-%m-%d)

Server Status: $(systemctl is-active nginx)
Disk Usage: $(df -h / | awk 'NR==2 {print $5}')
Memory: $(free -h | awk 'NR==2 {print $3 "/" $2}')
Uptime: $(uptime -p)
EOF
)

# Send via WhatsApp
whatsapp send --to "$RECIPIENT" --message "$REPORT"
```

**Cron entry:**
```cron
0 9 * * * /usr/local/bin/daily-report.sh
```

### Example 2: Search and Bulk Message

```bash
#!/bin/bash
# Send message to all contacts matching "Team"

CONTACTS=$(whatsapp contacts search --query "Team" | jq -r '.data[].jid')

for JID in $CONTACTS; do
  whatsapp send --to "$JID" --message "Team meeting at 3 PM today!"
  sleep 2  # Rate limiting
done
```

### Example 3: Export Chat History

```bash
#!/bin/bash
# Export specific chat to JSON file

JID="1234567890@s.whatsapp.net"
OUTPUT_FILE="chat_export_$(date +%Y%m%d).json"

# Get all messages (paginated)
PAGE=0
ALL_MESSAGES=[]

while true; do
  RESPONSE=$(whatsapp messages list --chat "$JID" --limit 100 --page $PAGE)
  MESSAGES=$(echo "$RESPONSE" | jq '.data')
  COUNT=$(echo "$MESSAGES" | jq 'length')

  if [ "$COUNT" -eq 0 ]; then
    break
  fi

  ALL_MESSAGES=$(echo "$ALL_MESSAGES" | jq ". + $MESSAGES")
  PAGE=$((PAGE + 1))
done

echo "$ALL_MESSAGES" | jq '.' > "$OUTPUT_FILE"
echo "Exported to $OUTPUT_FILE"
```

### Example 4: Monitor for Keywords

```bash
#!/bin/bash
# Alert when specific keywords appear in messages

set -o pipefail

ALERT_RECIPIENT="your_phone@s.whatsapp.net"
LAST_CHECK_FILE="/tmp/whatsapp_last_check"

# Get timestamp of last check
if [ -f "$LAST_CHECK_FILE" ]; then
  LAST_CHECK=$(cat "$LAST_CHECK_FILE")
else
  LAST_CHECK=$(date -u -d "1 hour ago" +%Y-%m-%dT%H:%M:%SZ)
fi

# Search for urgent messages since last check
MESSAGES=$(whatsapp messages search --query "URGENT" --limit 100 | \
  jq --arg since "$LAST_CHECK" 'if .success then .data[]? | select(.timestamp > $since) else error(.error) end') || exit 1

if [ -n "$MESSAGES" ]; then
  COUNT=$(echo "$MESSAGES" | jq -s 'length')
  whatsapp send --to "$ALERT_RECIPIENT" \
    --message "⚠️ $COUNT urgent messages found!"
fi

# Update last check timestamp
date -u +%Y-%m-%dT%H:%M:%SZ > "$LAST_CHECK_FILE"
```

---

## Integration with LLMs/AI Tools

### Parsing JSON with `jq`

```bash
# Extract specific fields
whatsapp contacts search --query "John" | jq '.data[0].jid'
# Output: "1234567890@s.whatsapp.net"

# Count results
whatsapp chats list | jq '.data | length'
# Output: 42

# Filter and transform
whatsapp messages list | jq '[.data[]? | {name: .chat_name, msg: .content}]'
```

### Python Integration

```python
#!/usr/bin/env python3
import subprocess
import shlex
import json

def whatsapp_cli(command):
    """Execute whatsapp command and return parsed JSON."""
    result = subprocess.run(
        ['whatsapp'] + shlex.split(command),
        capture_output=True,
        text=True
    )
    return json.loads(result.stdout)

# Search contacts
contacts = whatsapp_cli('contacts search --query "Team"')
if contacts['success']:
    for contact in contacts['data'] or []:
        print(f"{contact['name']}: {contact['jid']}")

# Send message
result = whatsapp_cli('send --to 1234567890 --message "Hello from Python!"')
print(f"Message sent: {result['success']}")
```

### Node.js/TypeScript Integration

```typescript
import { execSync } from 'child_process';

interface WhatsAppResponse<T> {
  success: boolean;
  data: T | null;
  error: string | null;
}

function whatsappCli<T>(command: string): WhatsAppResponse<T> {
  const output = execSync(`whatsapp ${command}`).toString();
  return JSON.parse(output);
}

// Usage
const contacts = whatsappCli<Contact[]>('contacts search --query "Alice"');
if (contacts.success && contacts.data) {
  const jid = contacts.data[0].jid;
  whatsappCli(`send --to ${jid} --message "Hi from Node!"`);
}
```

### Claude Code / Codex Integration

```typescript
// Example Claude Code MCP tool wrapper

import { execSync } from 'child_process';

export const whatsappTools = {
  sendMessage: async (to: string, message: string) => {
    const result = execSync(
      `whatsapp send --to "${to}" --message "${message}"`
    ).toString();
    return JSON.parse(result);
  },

  searchContacts: async (query: string) => {
    const result = execSync(
      `whatsapp contacts search --query "${query}"`
    ).toString();
    return JSON.parse(result);
  },

  getRecentMessages: async (chatJid: string, limit = 20) => {
    const result = execSync(
      `whatsapp messages list --chat "${chatJid}" --limit ${limit}`
    ).toString();
    return JSON.parse(result);
  }
};

// Use in Claude Code
const contacts = await whatsappTools.searchContacts("Alice");
if (contacts.success) {
  await whatsappTools.sendMessage(
    contacts.data[0].jid,
    "Automated message from Claude Code!"
  );
}
```

---

## Data Model

### Message Object

```typescript
interface Message {
  id: string;                    // Unique within this chat
  chat_jid: string;              // Chat identifier (JID)
  chat_name?: string;            // Display name of chat
  sender: string;                // Sender identifier
  content: string;               // Message text content
  timestamp: string;             // ISO 8601 timestamp
  is_from_me: boolean;           // true if sent by you
  media_type?: string;           // "image", "video", "audio", "document", or ""
}
```

**Example:**
```json
{
  "id": "3EB0F2A8B9C4D1E5F6A7",
  "chat_jid": "1234567890@s.whatsapp.net",
  "chat_name": "John Doe",
  "sender": "1234567890",
  "content": "See you at the meeting!",
  "timestamp": "2025-10-26T14:30:00Z",
  "is_from_me": false
}
```

### Contact Object

```typescript
interface Contact {
  phone_number: string;          // Part of the JID before @
  name: string;                  // Display name
  jid: string;                   // WhatsApp JID
}
```

**Example:**
```json
{
  "phone_number": "1234567890",
  "name": "John Doe",
  "jid": "1234567890@s.whatsapp.net"
}
```

### Chat Object

```typescript
interface Chat {
  jid: string;                   // Chat identifier
  name: string;                  // Display name
  last_message_time: string;     // ISO 8601 timestamp of last message
}
```

**Example:**
```json
{
  "jid": "123456789@g.us",
  "name": "Project Team",
  "last_message_time": "2025-10-26T16:45:00Z"
}
```

### JID (Jabber ID) Format

WhatsApp uses JIDs to identify chats:

| Type | Format | Example |
|------|--------|---------|
| Individual | `{phone}@s.whatsapp.net` | `1234567890@s.whatsapp.net` |
| Linked identifier | `{id}@lid` | `123@lid` |
| Group | `{group_id}@g.us` | `120363012345678901@g.us` |

**Extracting Components:**
```bash
# Get phone number from individual JID
echo "1234567890@s.whatsapp.net" | cut -d'@' -f1
# Output: 1234567890

# Check if JID is a group
echo "$JID" | grep -q "@g.us" && echo "Group" || echo "Individual"
```

---

## Storage & Persistence

### Database Location

Default storage directory: `./store/`

```
store/
├── whatsapp.db      # Session data (managed by whatsmeow)
├── messages.db      # Stored messages (managed by CLI)
└── media/           # Downloaded attachments, when present
```

**Custom Location:**
```bash
whatsapp --store /var/lib/whatsapp chats list
```

### Session Database (`whatsapp.db`)

- **Format**: SQLite3
- **Managed by**: whatsmeow library
- **Contents**:
  - Device ID and encryption keys
  - Contact information
  - Session tokens
- **Persistence**: ~20 days before re-authentication required
- **Security**: Contains sensitive data. Protect it with file permissions.

**Recommended Permissions:**
```bash
chmod 600 store/whatsapp.db
chmod 700 store/
```

### Message Database (`messages.db`)

The CLI stores messages by `id` and `chat_jid`. It keeps event and poll details, edits and response state alongside searchable message text. See [archive migrations](docs/architecture.md#archive-migrations) for schema versions. Keep the entire store private, including downloads and backups. Follow the [upgrade instructions](#upgrade-an-existing-store) before opening an older archive.

---

## Authentication & Security

### Authentication Flow

1. **First Run**: QR code displayed
2. **User Action**: Scan with WhatsApp mobile app
3. **Session Creation**: Credentials saved to `store/whatsapp.db`
4. **Subsequent Runs**: Auto-reconnect using saved session
5. **Expiration**: After ~20 days, re-authentication required

### Security Considerations

#### Session Protection

**The `store/whatsapp.db` file contains your WhatsApp session credentials.** Treat it like a password:

```bash
# Set proper permissions
chmod 600 store/whatsapp.db
chmod 700 store/

# Never commit to version control
echo "store/" >> .gitignore

# Use environment variable for custom location
export WHATSAPP_STORE="/secure/path/to/store"
whatsapp --store "$WHATSAPP_STORE" chats list
```

#### Multi-Device Limit

If WhatsApp says you’ve reached the device limit, free a slot before linking the CLI.

1. Open WhatsApp on phone
2. Go to Settings → Linked Devices
3. Remove an old device
4. Re-authenticate CLI

#### Network Security

- All communication with WhatsApp uses end-to-end encryption
- CLI communicates via WhatsApp Web protocol (WSS)
- No data sent to third parties
- Local storage only

### Privacy

- **Message Storage**: The CLI saves received messages in local SQLite storage.
- **Media**: Sync downloads available attachments in the background. You can also request a file with `media download`.
- **Deletion**: Delete `store/` directory to remove all data

---

## Architecture

The [architecture guide](docs/architecture.md) covers both entry points, local queries, WhatsApp sync and SQLite storage. For CGO cross-compilation, see the [release workflow](.github/workflows/release.yml).

---

## Error Handling

### Common Error Responses

#### Not Authenticated
```json
{
  "success": false,
  "data": null,
  "error": "not authenticated"
}
```
**Solution:** Run `whatsapp auth`

#### Connection Failed
```json
{
  "success": false,
  "data": null,
  "error": "failed to connect: connection refused"
}
```
**Solutions:**
- Check internet connection
- Verify WhatsApp is active on phone
- Check firewall rules

#### Invalid JID
```json
{
  "success": false,
  "data": null,
  "error": "invalid JID format"
}
```
**Solution:** Use the correct JID format (`phone@s.whatsapp.net` or `id@g.us`)

#### Database Locked
```json
{
  "success": false,
  "data": null,
  "error": "database is locked"
}
```
**Solution:** Close other instances of whatsapp-cli

### Exit Codes

Message, event and poll queries return exit code 0 on success and 1 on error, with JSON on stdout. Other commands can report usage errors on stderr. Check `success` even when the process exits with code 0.

---

## Troubleshooting

### Authentication Issues

**Problem**: QR code does not appear

```bash
# Check terminal supports UTF-8
echo $LANG
# Should output: en_US.UTF-8 or similar

whatsapp version
```

**Problem**: "Session expired" after a few days

- WhatsApp sessions expire after ~20 days
- Re-run `whatsapp auth`
- Sessions also expire if you unlink the device from the phone

### Connection Issues

**Problem**: "Connection timeout"

```bash
# Test network connectivity
ping -c 3 web.whatsapp.com

# Check DNS resolution
nslookup web.whatsapp.com
```

**Problem**: "WebSocket connection failed"

- Corporate firewalls can block WSS
- A VPN can interfere with the connection
- Try a different network

### WhatsApp Web Version Bumps (405 / close 1006)

WhatsApp can reject an outdated WhatsApp Web version before `whatsapp auth` displays a QR code. If you see `Client outdated (405)`, upgrade the CLI and retry from the same directory so the CLI uses your existing store.

Follow the [upgrade instructions](#upgrade-an-existing-store) first. Run `whatsapp version` to confirm the upgrade, then retry `whatsapp auth`.

If you build from source and the latest release still fails, try updating `whatsmeow` and rebuilding the CLI.

```bash
go get go.mau.fi/whatsmeow@latest
go mod tidy
go build -o whatsapp ./cmd/whatsapp
```

Run `./whatsapp auth` to check that the QR code appears. If you already have a linked session, run `./whatsapp sync` instead.

If the upstream library does not yet have a new version, watch the `tulir/whatsmeow` issues for `Client outdated (405)` reports. Once a fix lands, repeat the steps above to update your local binary.

### Database Issues

- **Locked database or failed migration.** Pending schema changes roll back together. Stop competing writers, check permissions and free space, and retry with the same `--store`. Keep SQLite’s `-wal` and `-shm` files with the databases.
- **Unsupported schema version.** If the archive is newer than the CLI supports, install a compatible release. Leave `PRAGMA user_version` unchanged.
- **Unexpected or incompatible archive object.** Custom tables or indexes can fail validation. Keep the original intact and inspect a copy. Avoid modifying the schema manually.
- **Downgrade.** Stop all writers. Set the upgraded store aside and restore the whole pre-upgrade backup into a separate empty directory. Point the older binary at the restored copy. It will lack changes made after the backup.

### Message Issues

**Problem**: Messages not appearing in searches

- Check that you’re using the same store as `whatsapp sync`. The default `./store` depends on your current directory.
- Run `whatsapp messages list --limit 20` to see recent local messages. Listing and searching use messages already in the store.
- Keep `whatsapp sync` running to receive new messages and any history WhatsApp sends. Some older messages may be missing.

**Problem**: Cannot send to a group

- Use the group JID (it ends in `@g.us`), not a phone number
- Get the group JID from the `chats list` command

### Performance Issues

For a large archive, narrow searches with `--chat` and use `--limit` to reduce the results per page. Adding indexes by hand can prevent the CLI from opening the archive.

---

## Development

### Setting Up Development Environment

```bash
# Clone repository
git clone https://github.com/vicentereig/whatsapp-cli.git
cd whatsapp-cli

# Install dependencies
go mod download

# Run tests
go test ./...

# Run with race detector
go test -race ./...

# Build development version
go build -o whatsapp-cli-dev .
```

### Building with a Local Module Cache

Some environments, for example sandboxes or CI systems, cannot write to the global Go module cache. If your environment has this limit, point `GOMODCACHE` to a writable directory in the repository before you build:

```bash
GOMODCACHE=$(pwd)/.gomodcache go build ./...
```

This command compiles the full project and stores downloaded modules under `.gomodcache`. The workspace then stays self-contained.

### Running Tests

```bash
# All tests
go test ./...

# Specific package
go test ./internal/store

# With coverage
go test -cover ./...
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out

# Verbose output
go test -v ./...

# Run specific test
go test -run TestStoreMessage ./internal/store
```

### Adding a command

Add routing in [internal/cli](internal/cli/run.go) and implement the operation on [App](internal/commands/commands.go). Parse flags after the subcommand. Keep local discovery independent of the WhatsApp client. Return a JSON result through [internal/output](internal/output/output.go).

Test both entry points with temporary stores. Use synthetic messages and injected clients for sync. See the [offline verification guide](docs/architecture.md#offline-verification).

### Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

---

## FAQ

### General

**Q: Is this an official WhatsApp tool?**
A: No. This is a third-party tool. It uses the unofficial WhatsApp Web protocol, through the whatsmeow library.

**Q: Can I use this with WhatsApp Business?**
A: Yes. It works with personal and business accounts.

**Q: Does this work on multiple devices simultaneously?**
A: Yes. Check Linked Devices on your phone to see which sessions are active.

### Features

**Q: Which attachments can I send?**
A: Use `whatsapp send` with `--image` to send an image. Add `--caption` to include a caption.

**Q: Can I create/manage groups?**
A: You can read and send group messages, but you cannot create groups or manage membership.

**Q: Can I see delivery/read receipts?**
A: The CLI does not report delivery or read receipts.

**Q: Can I receive real-time messages?**
A: Yes. Run `whatsapp sync` to receive and store messages continuously. Run it in the background or in a tmux session.

### Technical

**Q: Why Go instead of Python/Node.js?**
A: Go gives single-binary distribution and strong performance. Also, whatsmeow is written in Go.

**Q: Can I run this in Docker?**
A: Yes, but QR code authentication needs terminal access. Use the `-it` flags for interactive mode.

**Q: Does it support proxy/VPN?**
A: The CLI respects system proxy settings. Set the `HTTP_PROXY` and `HTTPS_PROXY` environment variables.

**Q: Can I access messages from before installing CLI?**
A: Sometimes. `whatsapp sync` saves the history WhatsApp supplies. Some earlier messages may be missing.

### Privacy & Security

**Q: Is my data safe?**
A: The CLI stores all data locally, with no cloud sync. Protect your `store/` directory.

**Q: Can WhatsApp detect/ban this?**
A: The CLI uses whatsmeow, an unofficial WhatsApp Web client. We can’t predict how WhatsApp will treat your account.

**Q: Is end-to-end encryption maintained?**
A: Yes. WhatsApp's protocol encrypts all messages end-to-end.

---

## Credits

### Authors

- **Vicente Reig** - Initial development
- Built with assistance from **Claude Code** (Anthropic)

### Dependencies

- [whatsmeow](https://github.com/tulir/whatsmeow) by Tulir Asokan - WhatsApp Web client library
- [go-sqlite3](https://github.com/mattn/go-sqlite3) - SQLite driver
- [qrterminal](https://github.com/mdp/qrterminal) - QR code generation

### License

MIT License

### Support

- **Issues**: https://github.com/vicentereig/whatsapp-cli/issues
- **Pull Requests**: Welcome! See [CONTRIBUTING.md](CONTRIBUTING.md)

### Acknowledgments

- WhatsApp for the multidevice protocol
- Tulir Asokan for the excellent whatsmeow library
- Go community for excellent tooling
- Anthropic for Claude Code

---

**Last Updated**: 2026-12-29
**Version**: 1.4.0
**Documentation**: https://github.com/vicentereig/whatsapp-cli/blob/main/README.md
