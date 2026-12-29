package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/vicentereig/whatsapp-cli/internal/commands"
	"github.com/vicentereig/whatsapp-cli/internal/output"
	"github.com/vicentereig/whatsapp-cli/internal/store"
)

// time.Parse alone also accepts single-digit hours, commas and +24:00.
var eventTime = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func eventBound(target **time.Time) func(string) error {
	return func(value string) error {
		t, err := time.Parse(time.RFC3339, value)
		if err != nil || !eventTime.MatchString(value) {
			return errors.New("expected RFC 3339 time with an offset or Z")
		}
		*target = &t
		return nil
	}
}

func runDiscovery(dir string, args []string) string {
	command := args[0]
	if len(args) < 2 {
		return output.Error(fmt.Errorf("%s requires a subcommand", command))
	}
	search := command == "messages" && args[1] == "search"
	if !search && args[1] != "list" {
		return output.Error(fmt.Errorf("unknown %s subcommand: %s", command, args[1]))
	}

	var p store.ListStructuredParams
	var query *string
	flags := flag.NewFlagSet(command+" "+args[1], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.IntVar(&p.Limit, "limit", 20, "results per page")
	flags.IntVar(&p.Page, "page", 0, "zero-based page")
	flags.Func("chat", "chat JID", func(jid string) error {
		if strings.TrimSpace(jid) == "" {
			return errors.New("expected a chat JID")
		}
		p.ChatJID = &jid
		return nil
	})
	switch command {
	case "events":
		p.Kind = "event"
		flags.Func("after", "inclusive start", eventBound(&p.After))
		flags.Func("before", "exclusive start", eventBound(&p.Before))
	case "polls":
		p.Kind = "poll"
	case "messages":
		if search {
			query = flags.String("query", "", "search query")
		}
	}
	if err := flags.Parse(args[2:]); err != nil {
		return output.Error(err)
	}
	if flags.NArg() != 0 {
		return output.Error(fmt.Errorf("unexpected argument: %s", flags.Arg(0)))
	}
	if p.Limit <= 0 || p.Page < 0 || p.Page > math.MaxInt/p.Limit {
		return output.Error(errors.New("expected --limit > 0 and --page >= 0 with a valid offset"))
	}
	if p.After != nil && p.Before != nil && !p.After.Before(*p.Before) {
		return output.Error(errors.New("--after must be earlier than --before"))
	}
	if search && strings.TrimSpace(*query) == "" {
		return output.Error(errors.New("messages search requires --query"))
	}

	app, err := commands.NewArchiveApp(dir)
	if err != nil {
		return output.Error(fmt.Errorf("failed to initialize archive: %w", err))
	}
	defer app.Close()
	if command == "messages" {
		return app.ListMessages(p.ChatJID, query, p.Limit, p.Page)
	}
	return app.ListStructured(p)
}
