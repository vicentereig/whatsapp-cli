package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstalledCommands(t *testing.T) {
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", bin, ".", "./cmd/whatsapp")
	output, err := build.CombinedOutput()
	require.NoError(t, err, "%s", output)

	for _, name := range []string{"whatsapp", "whatsapp-cli"} {
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			path := filepath.Join(bin, name)
			output, err := exec.Command(path, "version").CombinedOutput()
			require.NoError(t, err)
			require.JSONEq(t, `{"success":true,"data":{"version":"`+version+`"},"error":null}`, string(output))

			help, err := exec.Command(path, "--help").CombinedOutput()
			require.NoError(t, err)
			require.Contains(t, string(help), "Usage:\n  whatsapp <command>")
			require.Contains(t, string(help), "events list")
			require.Contains(t, string(help), "polls list")
			t.Run("WA7Discovery", func(t *testing.T) { testDiscovery(t, path) })
		})
	}
}
