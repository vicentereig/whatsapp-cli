package main

import "github.com/vicentereig/whatsapp-cli/internal/cli"

// Release builds override this with -ldflags "-X main.version=...".
var version = cli.Version

func main() {
	cli.Run(version)
}
