package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vicentereig/whatsapp-cli/internal/commands"
	"github.com/vicentereig/whatsapp-cli/internal/output"
)

const Version = "1.3.5"

const (
	// defaultTimeout is the maximum duration for non-sync commands
	defaultTimeout = 5 * time.Minute
)

// optionalStr returns nil for empty strings, otherwise a pointer to the string.
// Used to convert flag values to optional parameters.
func optionalStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

const usage = `WhatsApp CLI - Command line interface for WhatsApp

Usage:
  whatsapp <command> [options]
  whatsapp-cli <command> [options] (compatibility alias)

Commands:
  auth                              Authenticate with WhatsApp (scan QR code)
  sync                              Sync messages continuously (run until Ctrl+C)
  messages list [--chat JID]        List messages
  messages search --query TEXT [--chat JID]  Search messages
  events list [--chat JID] [--after TIME] [--before TIME]  List events by start
  polls list [--chat JID]           List polls, newest first
  contacts search --query TEXT      Search contacts
  chats list                        List chats
  send --to RECIPIENT --message TEXT                     Send a text message
  send --to RECIPIENT --image PATH [--caption TEXT]      Send an image
  media download --message-id ID [--chat JID] [--output PATH]   Download media for a message
  version                           Print CLI version information

Message, event and poll options:
  --limit N      Results per page (default 20)
  --page N       Zero-based page number (default 0)
  Event starts use RFC 3339 times with an offset or Z. --after is inclusive
  and --before is exclusive. Unknown starts appear last only without bounds.
  Scheduled times use the local UTC offset. Canceled events remain visible.

Global Options:
  --store DIR    Storage directory (default: ./store)

Examples:
  whatsapp auth
  whatsapp sync                    # Keep running to sync messages
  whatsapp messages list --chat 1234567890@s.whatsapp.net --limit 20
  whatsapp messages search --query "meeting"
  whatsapp contacts search --query "John"
  whatsapp send --to 1234567890 --message "Hello"
  whatsapp send --to 1234567890@g.us --message "Hello group"
`

// extractGlobalFlags pulls --store from anywhere in the arg list,
// returning the store directory and remaining args.
func extractGlobalFlags(args []string) (string, []string) {
	storeDir := "./store"
	var remaining []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--store" && i+1 < len(args):
			storeDir = args[i+1]
			i++ // skip value
		case strings.HasPrefix(args[i], "--store="):
			storeDir = strings.TrimPrefix(args[i], "--store=")
		default:
			remaining = append(remaining, args[i])
		}
	}
	return storeDir, remaining
}

// checkStorePresence rejects commands that would otherwise silently create a
// second, empty store.
//
// --store defaults to "./store", resolved against the CURRENT WORKING
// DIRECTORY, and the store/client constructors create it unconditionally. So
// running any command from the wrong directory creates an empty store rather
// than reporting the mistake — and every later command run from there reads
// that empty store and reports zero messages, which is indistinguishable from
// data loss. An `auth` against such a directory is worse still: it leaves real
// session keys somewhere nobody is tracking.
//
// `auth` is exempt because first-time setup legitimately has nothing to point
// at yet.
func checkStorePresence(command, absStoreDir string) error {
	if command == "auth" {
		return nil
	}
	if _, err := os.Stat(absStoreDir); os.IsNotExist(err) {
		return fmt.Errorf("store does not exist: %s (run 'auth' to create it, or pass --store)", absStoreDir)
	}
	return nil
}

func exitJSON(msg string) {
	fmt.Fprintf(os.Stderr, `{"success":false,"data":null,"error":"%s"}`+"\n", msg)
	os.Exit(1)
}

func requireSubcommand(args []string, command string, valid []string) string {
	if len(args) < 2 {
		exitJSON(fmt.Sprintf("%s requires a subcommand: %s", command, strings.Join(valid, ", ")))
	}
	sub := args[1]
	for _, v := range valid {
		if sub == v {
			return sub
		}
	}
	exitJSON(fmt.Sprintf("unknown %s subcommand: %s (valid: %s)", command, sub, strings.Join(valid, ", ")))
	return "" // unreachable
}

func Run(version string) {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}

	// Extract --store from anywhere in args,
	// so "whatsapp contacts search --store /tmp" works.
	storeDir, args := extractGlobalFlags(os.Args[1:])

	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}

	command := args[0]

	if len(args) == 3 && (command == "events" || command == "polls" || command == "messages") &&
		(args[2] == "--help" || args[2] == "-h") {
		fmt.Print(usage)
		return
	}

	if command == "--help" || command == "-h" || command == "help" {
		fmt.Print(usage)
		return
	}

	if command == "version" {
		fmt.Printf(`{"success":true,"data":{"version":"%s"},"error":null}
`, version)
		return
	}

	if storeDir == "" {
		fmt.Println(output.Error(fmt.Errorf("--store requires a directory")))
		os.Exit(1)
	}

	// Create app
	absStoreDir, err := filepath.Abs(storeDir)
	if err != nil {
		fmt.Println(output.Error(fmt.Errorf("invalid store path: %w", err)))
		os.Exit(1)
	}

	if err := checkStorePresence(command, absStoreDir); err != nil {
		fmt.Println(output.Error(err))
		os.Exit(1)
	}

	switch command {
	case "events", "polls", "messages":
		if !printResult(runDiscovery(absStoreDir, args)) {
			os.Exit(1)
		}
		return
	}

	app, err := commands.NewApp(absStoreDir, version)
	if err != nil {
		fmt.Println(output.Error(fmt.Errorf("Failed to initialize: %w", err)))
		os.Exit(1)
	}
	if command == "sync" {
		if !runSync(app) {
			os.Exit(1)
		}
		return
	}
	defer app.Close()
	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()

	var result string

	switch command {
	case "auth":
		result = app.Auth(ctx)

	case "contacts":
		requireSubcommand(args, "contacts", []string{"search"})
		contactsCmd := flag.NewFlagSet("contacts", flag.ExitOnError)
		query := contactsCmd.String("query", "", "search query")
		// Parse from args[2:] to skip subcommand ("search") —
		// Go's flag parser stops at the first non-flag argument.
		if len(args) > 2 {
			contactsCmd.Parse(args[2:])
		}

		if *query == "" {
			exitJSON("contacts search requires --query")
		}
		result = app.SearchContacts(*query)

	case "chats":
		requireSubcommand(args, "chats", []string{"list"})
		chatsCmd := flag.NewFlagSet("chats", flag.ExitOnError)
		query := chatsCmd.String("query", "", "search query")
		limit := chatsCmd.Int("limit", 20, "limit")
		page := chatsCmd.Int("page", 0, "page")
		// Parse from args[2:] to skip subcommand ("list") —
		// Go's flag parser stops at the first non-flag argument.
		if len(args) > 2 {
			chatsCmd.Parse(args[2:])
		}

		result = app.ListChats(optionalStr(*query), *limit, *page)

	case "send":
		sendCmd := flag.NewFlagSet("send", flag.ExitOnError)
		to := sendCmd.String("to", "", "recipient")
		message := sendCmd.String("message", "", "message text")
		image := sendCmd.String("image", "", "image file path")
		caption := sendCmd.String("caption", "", "image caption")
		sendCmd.Parse(args[1:])

		if *to == "" {
			exitJSON(`--to is required`)
		}
		if *image != "" && *message != "" {
			exitJSON(`--message and --image are mutually exclusive`)
		}
		if *image != "" {
			result = app.SendImage(ctx, *to, *image, *caption)
		} else if *message != "" {
			result = app.SendMessage(ctx, *to, *message)
		} else {
			exitJSON(`--message or --image required`)
		}

	case "media":
		requireSubcommand(args, "media", []string{"download"})
		downCmd := flag.NewFlagSet("media download", flag.ExitOnError)
		messageID := downCmd.String("message-id", "", "message identifier")
		chatJID := downCmd.String("chat", "", "chat JID (optional)")
		outputPath := downCmd.String("output", "", "output file or directory")
		downCmd.Parse(args[2:])

		if *messageID == "" {
			exitJSON("--message-id required")
		}
		result = app.DownloadMedia(ctx, *messageID, optionalStr(*chatJID), *outputPath)

	default:
		fmt.Fprintf(os.Stderr, `{"success":false,"data":null,"error":"Unknown command: %s"}
`, command)
		os.Exit(1)
	}

	fmt.Println(result)
}

// Close the archive before Run exits nonzero. Keep the command's JSON
// envelope on stdout for scripts that inspect the failure.
func runSync(app *commands.App) bool {
	defer app.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return printResult(app.Sync(ctx))
}

func printResult(result string) bool {
	fmt.Println(result)
	var status struct{ Success bool }
	return json.Unmarshal([]byte(result), &status) == nil && status.Success
}
