package client

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

func TestRegistrationPayloadAvoidsOutdatedClient405(t *testing.T) {
	wa, err := NewWAClient(t.TempDir())
	require.NoError(t, err)
	device := wa.client.Store
	t.Cleanup(func() { require.NoError(t, device.Container.(*sqlstore.Container).Close()) })

	// Inspect the pairing request without connecting to WhatsApp.
	payload := device.GetClientPayload()
	require.NotNil(t, payload.GetDevicePairingData())
	version := payload.GetUserAgent().GetAppVersion()
	actual := store.WAVersionContainer{version.GetPrimary(), version.GetSecondary(), version.GetTertiary()}
	rejected := store.WAVersionContainer{2, 3000, 1043423438}
	require.True(t, rejected.LessThan(actual), "WhatsApp rejected %s with 405, got %s", rejected, actual)
}

func TestWA3SessionUsesLiteralStorePath(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "archive#fixture%20")
	wa, err := NewWAClient(dir)
	require.NoError(t, err)
	require.NoError(t, wa.client.Store.Container.(*sqlstore.Container).Close())
	require.FileExists(t, filepath.Join(dir, "whatsapp.db"))
	require.NoFileExists(t, filepath.Join(parent, "archive"))
}
