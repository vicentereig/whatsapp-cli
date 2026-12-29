package commands

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vicentereig/whatsapp-cli/internal/client"
	"github.com/vicentereig/whatsapp-cli/internal/output"
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"github.com/vicentereig/whatsapp-cli/internal/types"
	"go.mau.fi/whatsmeow/types/events"
)

type App struct {
	client          WAClient
	store           MessageStore
	version         string
	storeDir        string
	mediaDownloader func(ctx context.Context, info store.MessageDownloadInfo, targetPath string) (int64, error)
	mediaWorker     *mediaDownloadWorker
}

// NewApp creates a new App with production dependencies.
func NewApp(storeDir, version string) (*App, error) {
	app, err := NewArchiveApp(storeDir)
	if err != nil {
		return nil, err
	}
	app.client, err = client.NewWAClient(storeDir)
	if err != nil {
		app.store.Close()
		return nil, err
	}
	app.version = resolveVersion(version, gitDescribe)
	app.mediaDownloader = app.downloadMediaWithClient
	return app, nil
}

// NewArchiveApp opens the local archive without initializing a WhatsApp
// client. The optional alias lookup uses a read-only session connection.
func NewArchiveApp(storeDir string) (*App, error) {
	st, err := store.NewMessageStore(filepath.Join(storeDir, "messages.db"))
	if err != nil {
		return nil, err
	}
	if resolver, err := store.NewLIDResolver(filepath.Join(storeDir, "whatsapp.db")); err == nil {
		st.SetLIDResolver(resolver)
	}
	return &App{store: st, storeDir: storeDir}, nil
}

// NewAppWithDeps creates a new App with injected dependencies for testing.
func NewAppWithDeps(client WAClient, store MessageStore, storeDir, version string) *App {
	app := &App{
		client:   client,
		store:    store,
		version:  version,
		storeDir: storeDir,
	}
	return app
}

func (a *App) Close() {
	if a.mediaWorker != nil {
		a.mediaWorker.Stop()
	}
	if a.client != nil {
		a.client.Disconnect()
	}
	if a.store != nil {
		a.store.Close()
	}
}

func (a *App) Auth(ctx context.Context) string {
	if a.client.IsAuthenticated() {
		return output.Success(map[string]interface{}{
			"authenticated": true,
			"message":       "Already authenticated",
		})
	}

	if err := a.client.Authenticate(ctx); err != nil {
		return output.Error(err)
	}

	return output.Success(map[string]interface{}{
		"authenticated": true,
		"message":       "Successfully authenticated",
	})
}

func (a *App) ListMessages(chatJID *string, query *string, limit, page int) string {
	messages, err := a.store.ListMessages(store.ListMessagesParams{
		ChatJID: chatJID,
		Query:   query,
		Limit:   limit,
		Page:    page,
	})
	if err != nil {
		return output.Error(err)
	}

	return output.Success(messages)
}

// Keep the original sent time. Render scheduled times in the local zone
// with each instant's own offset, including across daylight-saving changes.
func (a *App) ListStructured(params store.ListStructuredParams) string {
	rows, err := a.store.ListStructured(params)
	if err != nil {
		return output.Error(err)
	}
	local := func(t *time.Time) {
		if t != nil {
			*t = t.Local()
		}
	}
	for _, row := range rows {
		if row.Event != nil {
			local(row.Event.Start)
			local(row.Event.End)
		}
		if row.Poll != nil {
			local(row.Poll.End)
			for _, option := range row.Poll.Options {
				local(option.DateTime)
			}
		}
	}
	return output.Success(rows)
}

func (a *App) SearchContacts(query string) string {
	contacts, err := a.store.SearchContacts(query)
	if err != nil {
		return output.Error(err)
	}

	return output.Success(contacts)
}

func (a *App) ListChats(query *string, limit, page int) string {
	chats, err := a.store.ListChats(store.ListChatsParams{
		Query: query,
		Limit: limit,
		Page:  page,
	})
	if err != nil {
		return output.Error(err)
	}

	return output.Success(chats)
}

// recipientToJID normalizes a recipient string to a full JID.
func recipientToJID(recipient string) string {
	if strings.Contains(recipient, "@") {
		return recipient
	}
	return recipient + "@s.whatsapp.net"
}

func (a *App) SendMessage(ctx context.Context, recipient, message string) string {
	if err := a.client.Connect(ctx); err != nil {
		return output.Error(err)
	}

	msgID, err := a.client.SendMessage(ctx, recipient, message)
	if err != nil {
		return output.Error(err)
	}

	if err := a.archiveSent(ctx, msgID, recipient, message, nil); err != nil {
		return output.Error(err)
	}

	return output.Success(map[string]interface{}{
		"sent":      true,
		"id":        msgID,
		"recipient": recipient,
		"message":   message,
	})
}

func (a *App) SendImage(ctx context.Context, recipient, imagePath, caption string) string {
	if err := a.client.Connect(ctx); err != nil {
		return output.Error(err)
	}

	msgID, err := a.client.SendImageMessage(ctx, recipient, imagePath, caption)
	if err != nil {
		return output.Error(err)
	}

	content := caption
	if content == "" {
		content = "[Image]"
	}
	media := &types.MediaInfo{Type: "image", Filename: filepath.Base(imagePath)}
	if err := a.archiveSent(ctx, msgID, recipient, content, media); err != nil {
		return output.Error(err)
	}

	return output.Success(map[string]interface{}{
		"sent":      true,
		"id":        msgID,
		"recipient": recipient,
		"image":     imagePath,
		"caption":   caption,
	})
}

func (a *App) archiveSent(ctx context.Context, id, recipient, content string, media *types.MediaInfo) error {
	d := types.MessageDetails{
		ID: id, SourceID: id, ChatJID: recipientToJID(recipient), Sender: "me",
		IsFromMe: true, Timestamp: time.Now(), Content: content, Media: media,
	}
	name := a.client.ResolveChatName(ctx, d.ChatJID, nil)
	if name == "" {
		name = recipient
	}
	if _, err := a.store.IngestMessage(name, d); err != nil {
		return fmt.Errorf("message sent but failed to save locally: %w", err)
	}
	return nil
}

func (a *App) DownloadMedia(ctx context.Context, messageID string, chatJID *string, outputPath string) string {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return output.Error(fmt.Errorf("message ID is required"))
	}

	info, err := a.store.GetMessageForDownload(messageID, chatJID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return output.Error(fmt.Errorf("message %s not found", messageID))
		}
		return output.Error(err)
	}

	if strings.TrimSpace(info.MediaType) == "" || strings.TrimSpace(info.DirectPath) == "" || len(info.MediaKey) == 0 {
		return output.Error(fmt.Errorf("message %s has no downloadable media", messageID))
	}

	targetPath, bytesWritten, downloadedAt, err := a.downloadMediaAndPersist(ctx, info, outputPath)
	if err != nil {
		return output.Error(err)
	}

	response := map[string]interface{}{
		"message_id":    messageID,
		"chat_jid":      info.ChatJID,
		"path":          targetPath,
		"bytes":         bytesWritten,
		"media_type":    info.MediaType,
		"mime_type":     info.MimeType,
		"downloaded_at": downloadedAt.Format(time.RFC3339Nano),
	}
	if info.ChatName != nil && *info.ChatName != "" {
		response["chat_name"] = *info.ChatName
	}
	return output.Success(response)
}

func (a *App) resolveOutputPath(info store.MessageDownloadInfo, requested string) (string, error) {
	filename := sanitizeFilename(filenameFor(info))
	if filename == "" {
		filename = "file"
	}

	if strings.TrimSpace(requested) != "" {
		cleaned := requested
		if !filepath.IsAbs(cleaned) {
			if abs, err := filepath.Abs(cleaned); err == nil {
				cleaned = abs
			}
		}
		if info, err := os.Stat(cleaned); err == nil && info.IsDir() {
			return filepath.Join(cleaned, filename), nil
		}
		if strings.HasSuffix(cleaned, string(os.PathSeparator)) {
			return filepath.Join(cleaned, filename), nil
		}
		return cleaned, nil
	}

	baseDir := filepath.Join(a.storeDir, "media", sanitizeSegment(info.ChatJID), sanitizeSegment(info.ID))
	if info.MediaType != "" {
		baseDir = filepath.Join(baseDir, sanitizeSegment(info.MediaType))
	}
	if abs, err := filepath.Abs(baseDir); err == nil {
		baseDir = abs
	}
	return filepath.Join(baseDir, filename), nil
}

var pathReplacer = strings.NewReplacer(
	"/", "_",
	"\\", "_",
	":", "_",
	"@", "_",
	"?", "_",
	"*", "_",
	"<", "_",
	">", "_",
	"|", "_",
)

func sanitizeSegment(seg string) string {
	seg = strings.TrimSpace(seg)
	if seg == "" {
		return "unknown"
	}
	seg = pathReplacer.Replace(seg)
	seg = strings.ReplaceAll(seg, "..", "_")
	return seg
}

const maxFilenameLen = 200 // Leave room for directory path; most filesystems allow 255

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "file"
	}
	name = pathReplacer.Replace(name)
	name = strings.ReplaceAll(name, string(os.PathSeparator), "_")
	name = strings.ReplaceAll(name, "..", "_")
	// Truncate if too long (preserve extension if possible)
	if len(name) > maxFilenameLen {
		ext := filepath.Ext(name)
		if len(ext) < 20 && len(ext) > 0 {
			base := name[:maxFilenameLen-len(ext)]
			name = base + ext
		} else {
			name = name[:maxFilenameLen]
		}
	}
	return name
}

func filenameFor(info store.MessageDownloadInfo) string {
	if trimmed := strings.TrimSpace(info.Filename); trimmed != "" {
		return trimmed
	}
	if ext := extensionForMime(info.MimeType); ext != "" {
		return info.ID + ext
	}
	switch strings.ToLower(strings.TrimSpace(info.MediaType)) {
	case "image":
		return info.ID + ".jpg"
	case "video":
		return info.ID + ".mp4"
	case "audio":
		return info.ID + ".ogg"
	case "document":
		return info.ID
	default:
		return info.ID
	}
}

func extensionForMime(mimeType string) string {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	if mimeType == "" {
		return ""
	}
	if exts, err := mime.ExtensionsByType(mimeType); err == nil {
		for _, ext := range exts {
			switch ext {
			case ".jpe":
				return ".jpg"
			default:
				if ext != "" {
					return ext
				}
			}
		}
	}
	switch mimeType {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "video/mp4":
		return ".mp4"
	case "audio/ogg":
		return ".ogg"
	case "audio/mpeg":
		return ".mp3"
	case "application/pdf":
		return ".pdf"
	default:
		return ""
	}
}

func (a *App) downloadMediaWithClient(ctx context.Context, info store.MessageDownloadInfo, targetPath string) (int64, error) {
	if a.client == nil {
		return 0, fmt.Errorf("whatsapp client not initialized")
	}
	if err := a.client.Connect(ctx); err != nil {
		return 0, err
	}
	req := types.MediaDownloadRequest{
		DirectPath:    info.DirectPath,
		MediaKey:      info.MediaKey,
		FileSHA256:    info.FileSHA256,
		FileEncSHA256: info.FileEncSHA256,
		FileLength:    info.FileLength,
		MediaType:     info.MediaType,
		MimeType:      info.MimeType,
	}
	return a.client.DownloadMediaToFile(ctx, req, targetPath)
}

func (a *App) downloadMediaAndPersist(ctx context.Context, info store.MessageDownloadInfo, requestedPath string) (string, int64, time.Time, error) {
	finalPath, err := a.resolveOutputPath(info, requestedPath)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	// 0700 to match the store: by default this resolves under store/media, and
	// downloaded media is as private as the messages that carried it. The files
	// themselves are already created 0600 by CreateTemp+Rename; without this the
	// directory was the only part left world-readable.
	if err := os.MkdirAll(filepath.Dir(finalPath), 0700); err != nil {
		return "", 0, time.Time{}, fmt.Errorf("failed to create destination directory: %w", err)
	}

	downloader := a.mediaDownloader
	if downloader == nil {
		downloader = a.downloadMediaWithClient
	}

	bytesWritten, err := downloader(ctx, info, finalPath)
	if err != nil {
		return "", 0, time.Time{}, err
	}

	now := time.Now().UTC()
	if err := a.store.MarkMediaDownloaded(info.ID, info.ChatJID, finalPath, now); err != nil {
		return "", 0, time.Time{}, fmt.Errorf("failed to mark media downloaded: %w", err)
	}

	return finalPath, bytesWritten, now, nil
}

func (a *App) processMediaJob(ctx context.Context, job mediaJob) error {
	if a.store == nil {
		return fmt.Errorf("message store not initialized")
	}
	info, err := a.store.GetMessageForDownload(job.messageID, &job.chatJID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(info.DirectPath) == "" || len(info.MediaKey) == 0 {
		return nil
	}
	if info.LocalPath != nil {
		if _, err := os.Stat(*info.LocalPath); err == nil {
			return nil
		}
	}
	_, _, _, err = a.downloadMediaAndPersist(ctx, info, "")
	return err
}

type mediaJob struct {
	messageID string
	chatJID   string
}

type mediaDownloadWorker struct {
	app     *App
	workers int
	jobs    chan mediaJob
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	// Error tracking
	mu             sync.Mutex
	expiredCount   int // 403/404/410 errors (media expired/deleted)
	otherErrors    int
	otherErrorMsgs []string // Keep first few for debugging
}

func newMediaDownloadWorker(app *App, workers int) *mediaDownloadWorker {
	if workers <= 0 {
		workers = 2
	}
	return &mediaDownloadWorker{
		app:     app,
		workers: workers,
		jobs:    make(chan mediaJob, workers*4),
	}
}

func (w *mediaDownloadWorker) Start(ctx context.Context) {
	if w == nil {
		return
	}
	w.ctx, w.cancel = context.WithCancel(ctx)
	for i := 0; i < w.workers; i++ {
		w.wg.Add(1)
		go w.run()
	}
}

func (w *mediaDownloadWorker) run() {
	defer w.wg.Done()
	for {
		select {
		case <-w.ctx.Done():
			return
		case job := <-w.jobs:
			if err := w.app.processMediaJob(w.ctx, job); err != nil {
				w.trackError(err)
			}
		}
	}
}

func (w *mediaDownloadWorker) trackError(err error) {
	errStr := err.Error()
	// Check for expected expired/deleted media errors
	isExpired := strings.Contains(errStr, "status code 403") ||
		strings.Contains(errStr, "status code 404") ||
		strings.Contains(errStr, "status code 410")

	w.mu.Lock()
	defer w.mu.Unlock()

	if isExpired {
		w.expiredCount++
	} else {
		w.otherErrors++
		// Keep first 5 other errors for debugging
		if len(w.otherErrorMsgs) < 5 {
			w.otherErrorMsgs = append(w.otherErrorMsgs, errStr)
		}
	}
}

func (w *mediaDownloadWorker) PrintSummary() {
	if w == nil {
		return
	}
	w.mu.Lock()
	expiredCount := w.expiredCount
	otherErrors := w.otherErrors
	otherErrorMsgs := w.otherErrorMsgs
	w.mu.Unlock()

	if expiredCount > 0 {
		fmt.Fprintf(os.Stderr, "⚠️  Skipped %d expired/deleted media files (normal for old messages)\n", expiredCount)
	}
	if otherErrors > 0 {
		fmt.Fprintf(os.Stderr, "⚠️  %d media downloads failed:\n", otherErrors)
		for _, msg := range otherErrorMsgs {
			fmt.Fprintf(os.Stderr, "   - %s\n", msg)
		}
		if otherErrors > len(otherErrorMsgs) {
			fmt.Fprintf(os.Stderr, "   ... and %d more\n", otherErrors-len(otherErrorMsgs))
		}
	}
}

func (w *mediaDownloadWorker) Enqueue(job mediaJob) {
	if w == nil || w.ctx == nil {
		return
	}
	select {
	case w.jobs <- job:
	case <-w.ctx.Done():
	default:
		go func() {
			select {
			case w.jobs <- job:
			case <-w.ctx.Done():
			}
		}()
	}
}

func (w *mediaDownloadWorker) Stop() {
	if w == nil {
		return
	}
	if w.cancel != nil {
		w.cancel()
	}
	w.wg.Wait()
}

// Sync connects to WhatsApp and continuously syncs messages to the database
func (a *App) Sync(ctx context.Context) string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var handlers sync.RWMutex
	var messageCount atomic.Int64
	var firstFailure sync.Once
	var writeErr error
	failWrite := func(err error) {
		firstFailure.Do(func() {
			writeErr = err
			cancel()
		})
	}

	version := a.version
	if strings.TrimSpace(version) == "" {
		version = "unknown"
	}
	fmt.Fprintf(os.Stderr, "ℹ️  whatsapp version: %s\n", version)

	worker := newMediaDownloadWorker(a, 4)
	worker.Start(ctx)
	a.mediaWorker = worker
	defer func() {
		worker.Stop()
		worker.PrintSummary()
		if a.mediaWorker == worker {
			a.mediaWorker = nil
		}
	}()

	save := func(evt *events.Message, chatName string, d *types.MessageDetails) {
		if d == nil {
			return
		}
		if chatName == "" && (d.Responses == nil || !d.Responses.Only) {
			chatName = a.client.ResolveChatName(ctx, d.ChatJID, evt)
			if chatName == "" {
				chatName = d.ChatJID
			}
		}

		result, err := a.store.IngestMessage(chatName, *d)
		if err != nil {
			failWrite(err)
			return
		}
		if !result.Written {
			return
		}
		if result.QueueMedia {
			worker.Enqueue(mediaJob{messageID: d.ID, chatJID: result.ChatJID})
		}
		messageCount.Add(1)
	}
	// Keep the event (including SourceWebMsg) in scope only during ingestion.
	ingest := func(evt *events.Message, chatName string) {
		d, err := client.DecodeMessage(ctx, evt, a.client.DecryptSecretEncryptedMessage, a.client.IsChatAlias)
		if err != nil {
			if errors.Is(err, client.ErrEditUnavailable) {
				fmt.Fprintln(os.Stderr, "\nSkipping unavailable encrypted edit")
			}
			return
		}
		if d == nil {
			d = client.DecodeResponse(ctx, evt, a.client.DecryptPollVote, a.client.IsChatAlias)
		}
		if d == nil || d.Responses == nil {
			d = client.HistoryResponses(evt.Info.Chat.String(), evt.SourceWebMsg, d, a.client.IsChatAlias)
		}
		save(evt, chatName, d)
	}

	eventHandler := func(evt interface{}) {
		handlers.RLock()
		defer handlers.RUnlock()
		if ctx.Err() != nil {
			return
		}

		switch v := evt.(type) {
		case *events.Message:
			ingest(v, "")
			fmt.Fprintf(os.Stderr, "\r💬 Synced %d messages...", messageCount.Load())
		case *events.HistorySync:
			if v == nil {
				return
			}
			conversations := v.Data.GetConversations()
			fmt.Fprintf(os.Stderr, "\n📜 Processing history sync (%d conversations)...\n", len(conversations))
			for _, conv := range conversations {
				chatName := conv.GetName()
				for _, item := range conv.GetMessages() {
					if ctx.Err() != nil {
						return
					}
					web := item.GetMessage()
					if web.GetMessage() == nil {
						save(nil, chatName, client.HistoryResponses(conv.GetID(), web, nil, a.client.IsChatAlias))
						continue
					}
					msg, err := a.client.ParseWebMessage(conv.GetID(), web)
					if err != nil || msg == nil {
						continue
					}
					if chatName == "" {
						chatName = a.client.ResolveChatName(ctx, conv.GetID(), nil)
						if chatName == "" {
							chatName = conv.GetID()
						}
					}
					ingest(msg, chatName)
				}
			}
			fmt.Fprintf(os.Stderr, "\r💬 Synced %d messages...", messageCount.Load())

		case *events.Connected:
			fmt.Fprintln(os.Stderr, "\n✓ Connected to WhatsApp")
			fmt.Fprintln(os.Stderr, "🔄 Listening for messages... (Press Ctrl+C to stop)")

		case *events.Disconnected:
			fmt.Fprintln(os.Stderr, "\n⚠ Disconnected from WhatsApp")
		}
	}

	// Start syncing
	fmt.Fprintln(os.Stderr, "🚀 Starting WhatsApp sync...")
	startErr := a.client.StartSync(ctx, eventHandler)
	if startErr == nil {
		<-ctx.Done()
	} else {
		cancel()
	}

	// Wait for in-flight transactions and their post-commit work before
	// reporting the count or letting Close tear down the archive. Later
	// callbacks see the canceled context and return immediately.
	handlers.Lock()
	defer handlers.Unlock()
	if writeErr != nil {
		return output.Error(fmt.Errorf("sync failed (messages committed %d): %w", messageCount.Load(), writeErr))
	}
	if startErr != nil {
		return output.Error(startErr)
	}

	fmt.Fprintf(os.Stderr, "\n\n✓ Sync completed. Total messages synced: %d\n", messageCount.Load())

	return output.Success(map[string]interface{}{
		"synced":         true,
		"messages_count": messageCount.Load(),
	})
}

func resolveVersion(version string, describeFn func() (string, error)) string {
	if strings.TrimSpace(version) != "" && version != "dev" {
		return version
	}

	if describeFn != nil {
		if gitVersion, err := describeFn(); err == nil && strings.TrimSpace(gitVersion) != "" {
			return gitVersion
		}
	}

	if strings.TrimSpace(version) == "" {
		return "unknown"
	}
	return version
}

func gitDescribe() (string, error) {
	cmd := exec.Command("git", "describe", "--tags", "--dirty", "--always")
	cmd.Env = os.Environ()
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}
