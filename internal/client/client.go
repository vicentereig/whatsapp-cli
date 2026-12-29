package client

import (
	"context"
	"database/sql"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/mattn/go-sqlite3"
	"github.com/mdp/qrterminal"
	"github.com/vicentereig/whatsapp-cli/internal/sqliteuri"
	"github.com/vicentereig/whatsapp-cli/internal/types"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

type WAClient struct {
	client          *whatsmeow.Client
	storeDir        string
	eventHandler    func(interface{})
	contactLookup   func(ctx context.Context, user waTypes.JID) (waTypes.ContactInfo, error)
	groupInfoLookup func(ctx context.Context, jid waTypes.JID) (*waTypes.GroupInfo, error)
}

func NewWAClient(storeDir string) (*WAClient, error) {
	// 0700: this directory holds whatsapp.db, which contains the linked-device
	// session keys. Anyone who can read it can impersonate the account on
	// WhatsApp, so it must not be world-readable.
	if err := os.MkdirAll(storeDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create store directory: %v", err)
	}

	dbLog := waLog.Stdout("Database", "ERROR", true)
	ctx := context.Background()
	container, err := sqlstore.New(ctx, "sqlite3", sqliteuri.File(filepath.Join(storeDir, "whatsapp.db"))+"?_foreign_keys=on", dbLog)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %v", err)
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		if err == sql.ErrNoRows {
			deviceStore = container.NewDevice()
		} else {
			return nil, fmt.Errorf("failed to get device: %v", err)
		}
	}

	logger := waLog.Stdout("Client", "ERROR", true)
	client := whatsmeow.NewClient(deviceStore, logger)

	return &WAClient{
		client:          client,
		storeDir:        storeDir,
		contactLookup:   contactLookupFunc(client),
		groupInfoLookup: groupInfoLookupFunc(client),
	}, nil
}

func (w *WAClient) IsAuthenticated() bool {
	return w.client.Store.ID != nil
}

func (w *WAClient) Authenticate(ctx context.Context) error {
	if w.IsAuthenticated() {
		return nil
	}

	qrChan, _ := w.client.GetQRChannel(ctx)
	if err := w.client.Connect(); err != nil {
		return fmt.Errorf("failed to connect: %v", err)
	}

	for evt := range qrChan {
		if evt.Event == "code" {
			fmt.Fprintln(os.Stderr, "\nScan this QR code with your WhatsApp app:")
			qrterminal.GenerateHalfBlock(evt.Code, qrterminal.M, os.Stderr)
		} else if evt.Event == "success" {
			fmt.Fprintln(os.Stderr, "\n✓ Successfully authenticated!")
			return nil
		}
	}

	return fmt.Errorf("authentication failed")
}

func (w *WAClient) Connect(ctx context.Context) error {
	if !w.IsAuthenticated() {
		return w.Authenticate(ctx)
	}

	if w.client.IsConnected() {
		return nil
	}

	if err := w.client.Connect(); err != nil {
		return fmt.Errorf("failed to connect: %v", err)
	}

	return nil
}

func (w *WAClient) Disconnect() {
	if w.client != nil {
		w.client.Disconnect()
	}
}

func (w *WAClient) SendMessage(ctx context.Context, recipient, message string) (string, error) {
	if !w.client.IsConnected() {
		return "", fmt.Errorf("not connected to WhatsApp")
	}

	recipientJID, err := parseJID(recipient)
	if err != nil {
		return "", fmt.Errorf("parsing recipient: %w", err)
	}

	resp, err := w.client.SendMessage(ctx, recipientJID, &waProto.Message{
		Conversation: proto.String(message),
	})
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (w *WAClient) SendImageMessage(ctx context.Context, recipient, imagePath, caption string) (string, error) {
	if !w.client.IsConnected() {
		return "", fmt.Errorf("not connected to WhatsApp")
	}

	recipientJID, err := parseJID(recipient)
	if err != nil {
		return "", fmt.Errorf("parsing recipient: %w", err)
	}

	data, err := os.ReadFile(imagePath)
	if err != nil {
		return "", fmt.Errorf("reading image file: %w", err)
	}

	mimeType := mimeTypeFromExtension(imagePath)

	uploadResp, err := w.client.Upload(ctx, data, whatsmeow.MediaImage)
	if err != nil {
		return "", fmt.Errorf("uploading image: %w", err)
	}

	sendResp, err := w.client.SendMessage(ctx, recipientJID, &waProto.Message{
		ImageMessage: &waProto.ImageMessage{
			Caption:       proto.String(caption),
			Mimetype:      proto.String(mimeType),
			URL:           &uploadResp.URL,
			DirectPath:    &uploadResp.DirectPath,
			MediaKey:      uploadResp.MediaKey,
			FileEncSHA256: uploadResp.FileEncSHA256,
			FileSHA256:    uploadResp.FileSHA256,
			FileLength:    &uploadResp.FileLength,
		},
	})
	if err != nil {
		return "", fmt.Errorf("sending image message: %w", err)
	}
	return sendResp.ID, nil
}

func mimeTypeFromExtension(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if mtype := mime.TypeByExtension(ext); mtype != "" {
		return mtype
	}
	return "image/jpeg"
}

func (w *WAClient) AddEventHandler(handler func(interface{})) {
	w.client.AddEventHandler(handler)
}

func contactLookupFunc(cli *whatsmeow.Client) func(ctx context.Context, user waTypes.JID) (waTypes.ContactInfo, error) {
	if cli == nil || cli.Store == nil || cli.Store.Contacts == nil {
		return nil
	}
	return func(ctx context.Context, user waTypes.JID) (waTypes.ContactInfo, error) {
		return cli.Store.Contacts.GetContact(ctx, user)
	}
}

func groupInfoLookupFunc(cli *whatsmeow.Client) func(ctx context.Context, jid waTypes.JID) (*waTypes.GroupInfo, error) {
	if cli == nil {
		return nil
	}
	return func(ctx context.Context, jid waTypes.JID) (*waTypes.GroupInfo, error) {
		info, err := cli.GetGroupInfo(ctx, jid)
		return info, err
	}
}

func bestContactName(info waTypes.ContactInfo) string {
	if !info.Found {
		return ""
	}
	if name := strings.TrimSpace(info.FullName); name != "" {
		return name
	}
	if name := strings.TrimSpace(info.FirstName); name != "" {
		return name
	}
	if name := strings.TrimSpace(info.BusinessName); name != "" {
		return name
	}
	if name := strings.TrimSpace(info.PushName); name != "" && name != "-" {
		return name
	}
	if name := strings.TrimSpace(info.RedactedPhone); name != "" {
		return name
	}
	return ""
}

func (w *WAClient) ResolveChatName(ctx context.Context, chatJID string, evt interface{}) string {
	// Type assert to *events.Message if provided
	var msg *events.Message
	if evt != nil {
		msg, _ = evt.(*events.Message)
	}

	if chatJID == "" && msg != nil {
		chatJID = msg.Info.Chat.String()
	}
	fallback := chatJID

	parsed, err := waTypes.ParseJID(chatJID)
	if err == nil {
		// Group chats
		if parsed.Server == waTypes.GroupServer || parsed.IsBroadcastList() {
			if w.groupInfoLookup != nil {
				if info, err := w.groupInfoLookup(ctx, parsed); err == nil && info != nil {
					if name := strings.TrimSpace(info.GroupName.Name); name != "" {
						return name
					}
				}
			}
		} else {
			if w.contactLookup != nil {
				if info, err := w.contactLookup(ctx, parsed.ToNonAD()); err == nil {
					if name := bestContactName(info); name != "" {
						return name
					}
				}
			}
		}
	}

	if msg != nil {
		if name := strings.TrimSpace(msg.Info.PushName); name != "" && name != "-" {
			return name
		}
	}

	return fallback
}

// StartSync connects to WhatsApp and registers event handlers for syncing messages
func (w *WAClient) StartSync(ctx context.Context, eventHandler func(interface{})) error {
	// Add event handler before connecting
	w.client.AddEventHandler(eventHandler)

	// Connect to WhatsApp
	if err := w.Connect(ctx); err != nil {
		return err
	}

	return nil
}

func parseJID(recipient string) (waTypes.JID, error) {
	// If already a JID, parse it
	if strings.Contains(recipient, "@") {
		return waTypes.ParseJID(recipient)
	}

	// Otherwise, assume it's a phone number
	return waTypes.JID{
		User:   recipient,
		Server: "s.whatsapp.net",
	}, nil
}

func (w *WAClient) DownloadMediaToFile(ctx context.Context, req types.MediaDownloadRequest, targetPath string) (int64, error) {
	if w == nil || w.client == nil {
		return 0, fmt.Errorf("whatsapp client is not initialized")
	}
	if strings.TrimSpace(req.DirectPath) == "" {
		return 0, fmt.Errorf("media direct path is empty")
	}
	mediaType, err := mediaTypeFromString(req.MediaType)
	if err != nil {
		return 0, err
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".wa-download-*")
	if err != nil {
		return 0, fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpName := tmpFile.Name()
	success := false
	defer func() {
		tmpFile.Close()
		if !success {
			os.Remove(tmpName)
		}
	}()

	// whatsmeow dropped the fileLength parameter and added allowNoHash before file
	// (2026-07 API change). We always have hashes here, so allowNoHash stays false.
	if err := w.client.DownloadMediaWithPathToFile(ctx, req.DirectPath, req.FileEncSHA256, req.FileSHA256, req.MediaKey, mediaType, "", false, tmpFile); err != nil {
		return 0, err
	}

	if err := tmpFile.Sync(); err != nil {
		return 0, fmt.Errorf("failed to flush media file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return 0, fmt.Errorf("failed to close media file: %w", err)
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return 0, fmt.Errorf("failed to move downloaded media: %w", err)
	}
	success = true

	info, err := os.Stat(targetPath)
	if err != nil {
		return 0, fmt.Errorf("failed to stat downloaded media: %w", err)
	}
	return info.Size(), nil
}

func mediaTypeFromString(mediaType string) (whatsmeow.MediaType, error) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image":
		return whatsmeow.MediaImage, nil
	case "video":
		return whatsmeow.MediaVideo, nil
	case "audio":
		return whatsmeow.MediaAudio, nil
	case "document":
		return whatsmeow.MediaDocument, nil
	case "sticker":
		return whatsmeow.MediaImage, nil
	default:
		return "", fmt.Errorf("unsupported media type: %s", mediaType)
	}
}
