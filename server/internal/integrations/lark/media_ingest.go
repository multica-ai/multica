package lark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"path"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const storedMediaFetchType = "stored"

type storedAttachmentQueries interface {
	ListAttachmentsByChatMessage(ctx context.Context, arg db.ListAttachmentsByChatMessageParams) ([]db.Attachment, error)
}

type mediaStorage interface {
	Upload(ctx context.Context, key string, data []byte, contentType string, filename string) (string, error)
	// ObjectURL is the URL a successful upload of key returns — a pure
	// function of configuration, so the intent ledger can persist it BEFORE
	// the PUT.
	ObjectURL(key string) string
}

type mediaStreamStorage interface {
	UploadStream(ctx context.Context, key string, data io.Reader, sizeBytes int64, contentType string, filename string) (string, error)
}

type messageResourceStreamer interface {
	DownloadMessageResourceStream(ctx context.Context, creds InstallationCredentials, p DownloadResourceParams) (DownloadedResourceStream, error)
}

type FeishuMediaResolver struct {
	api         APIClient
	creds       CredentialsResolver
	storage     mediaStorage
	ledger      engine.MediaIntentLedger
	attachments storedAttachmentQueries
	logger      *slog.Logger
}

func NewFeishuMediaResolver(api APIClient, creds CredentialsResolver, storage mediaStorage, ledger engine.MediaIntentLedger, logger *slog.Logger) *FeishuMediaResolver {
	if logger == nil {
		logger = slog.Default()
	}
	return &FeishuMediaResolver{api: api, creds: creds, storage: storage, ledger: ledger, logger: logger}
}

// SetStoredAttachments wires the attachment lookup used to re-bind Multica's
// own attachments when a user quotes or forwards a bot-authored interactive card.
func (r *FeishuMediaResolver) SetStoredAttachments(q storedAttachmentQueries) {
	r.attachments = q
}

// HasMedia reports whether the message carries downloadable Feishu resources
// (standalone image/video/file/audio or post-embedded img/media/file spans). Pure
// in-memory decode of the already-received payload — it runs on the connector
// ACK path.
func (r *FeishuMediaResolver) HasMedia(msg channel.InboundMessage) bool {
	lm, err := larkMsgFromRaw(msg)
	if err != nil {
		return false
	}
	return len(mediaResourcesFromMessage(lm)) > 0
}

func (r *FeishuMediaResolver) ResolveMedia(ctx context.Context, inst engine.ResolvedInstallation, _ engine.ResolvedIdentity, _ pgtype.UUID, chatMessageID pgtype.UUID, msg channel.InboundMessage) channel.InboundMessage {
	lm, err := larkMsgFromRaw(msg)
	if err != nil {
		r.logMediaWarn("lark media ingest skipped: raw decode failed", InboundMessage{MessageID: msg.MessageID}, err)
		return msg
	}
	resources := mediaResourcesFromMessage(lm)
	if len(resources) == 0 {
		return msg
	}
	if r.storage == nil || r.ledger == nil {
		r.logMediaWarn("lark media ingest skipped: missing dependency", lm, nil)
		return msg
	}
	var creds InstallationCredentials
	var credsReady bool
	var credsErr error
	ensureCreds := func() (InstallationCredentials, error) {
		if credsReady {
			return creds, credsErr
		}
		credsReady = true
		if r.api == nil || r.creds == nil {
			credsErr = errors.New("missing feishu api dependency")
			return InstallationCredentials{}, credsErr
		}
		larkInst, ok := inst.Platform.(Installation)
		if !ok {
			credsErr = errors.New("installation payload unavailable")
			return InstallationCredentials{}, credsErr
		}
		creds, credsErr = installationCredentialsFor(larkInst, r.creds)
		return creds, credsErr
	}
	for resIndex, res := range resources {
		key := mediaObjectKey(inst, chatMessageID, res)
		link := r.storage.ObjectURL(key)
		// Persist the upload intent BEFORE any write can happen. Every
		// failure from here on — download error, upload error (even one the
		// store may still be processing), resolve deadline, crash — simply
		// leaves this row for the reconciler; nothing is ever deleted inline.
		ok, err := r.ledger.RecordPendingMediaObject(ctx, engine.RecordPendingMediaObjectParams{
			StorageKey:     key,
			WorkspaceID:    inst.WorkspaceID,
			ChatMessageID:  chatMessageID,
			StorageURL:     link,
			InstallationID: inst.ID,
		})
		if err != nil {
			// No durable intent, no upload — fail-safe direction.
			r.logMediaWarn("lark media ingest skipped: intent record failed", lm, err)
			continue
		}
		if !ok {
			// The reconciler owns this key ('deleting'); never resurrect it.
			r.logMediaWarn("lark media ingest skipped: key owned by reconciler", lm, nil)
			continue
		}
		var got DownloadedResourceStream
		if res.fetchType == storedMediaFetchType {
			got, err = r.downloadStoredResource(ctx, inst, res)
		} else {
			var resolvedCreds InstallationCredentials
			resolvedCreds, err = ensureCreds()
			if err == nil {
				got, err = r.downloadResource(ctx, resolvedCreds, DownloadResourceParams{
					MessageID: res.messageID,
					FileKey:   res.key,
					Type:      res.fetchType,
				})
			}
		}
		if err != nil {
			r.logMediaWarn("lark media download failed", lm, err)
			continue
		}
		contentType := mediaContentType(res, got)
		source := lm
		source.MessageID = res.messageID
		filename := mediaFilename(source, res, got, contentType, resIndex)
		uploadedBytes, err := r.uploadResource(ctx, key, got.Body, got.SizeBytes, contentType, filename)
		if err != nil {
			// The store may still be processing the PUT — deleting here
			// could reorder with it. The intent row (written above) covers
			// the object either way; the reconciler settles it.
			r.logMediaWarn("lark media upload failed", lm, err)
			continue
		}
		sizeBytes := got.SizeBytes
		if sizeBytes == 0 {
			sizeBytes = uploadedBytes
		}
		msg.MediaRefs = append(msg.MediaRefs, channel.MediaRef{
			Type:              res.kind,
			StorageKey:        key,
			StorageURL:        link,
			Filename:          filename,
			MimeType:          contentType,
			SizeBytes:         sizeBytes,
			InlinePlaceholder: res.placeholder,
			InlineCount:       res.occurrences,
			InlineIDOnly:      res.placeholder != "",
		})
	}
	return msg
}

// mediaObjectKey derives the object key from the CHAT message the object will
// be attached to, not from the platform message alone: a platform message can
// be ingested twice (the inbound dedup row is reclaimable once its claim is 60s
// stale, and vacuumed after 24h), and a shared key would run the second ingest
// into the first one's ledger row. That row may be a tombstone — the intent
// upsert refuses anything that has left 'pending', so the second ingest would
// silently drop its media for as long as the re-delete schedule runs. A key
// per chat message keeps the ingests independent; nothing leaks, because each
// one's objects are covered by its own ledger row.
func mediaObjectKey(inst engine.ResolvedInstallation, chatMessageID pgtype.UUID, res larkMediaResource) string {
	sum := sha256.Sum256([]byte(uuidString(chatMessageID) + "\x00" + res.messageID + "\x00" + res.fetchType + "\x00" + res.key))
	return path.Join(
		"workspaces",
		uuidString(inst.WorkspaceID),
		"lark",
		uuidString(inst.ID),
		hex.EncodeToString(sum[:]),
	)
}

func (r *FeishuMediaResolver) downloadStoredResource(ctx context.Context, inst engine.ResolvedInstallation, res larkMediaResource) (DownloadedResourceStream, error) {
	if r.attachments == nil {
		return DownloadedResourceStream{}, errors.New("stored attachment resolver not configured")
	}
	objects, ok := r.storage.(mediaObjectStore)
	if !ok {
		return DownloadedResourceStream{}, errors.New("storage does not support reading stored attachments")
	}
	sourceChatMsgID, err := util.ParseUUID(res.messageID)
	if err != nil || !sourceChatMsgID.Valid {
		return DownloadedResourceStream{}, errors.New("invalid source chat message id")
	}
	attID, err := util.ParseUUID(res.key)
	if err != nil || !attID.Valid {
		return DownloadedResourceStream{}, errors.New("invalid stored attachment id")
	}
	rows, err := r.attachments.ListAttachmentsByChatMessage(ctx, db.ListAttachmentsByChatMessageParams{
		ChatMessageID: sourceChatMsgID,
		WorkspaceID:   inst.WorkspaceID,
	})
	if err != nil {
		return DownloadedResourceStream{}, err
	}
	var matched *db.Attachment
	for i := range rows {
		if rows[i].ID == attID && rows[i].WorkspaceID == inst.WorkspaceID {
			matched = &rows[i]
			break
		}
	}
	if matched == nil {
		return DownloadedResourceStream{}, errors.New("stored attachment not found on source message")
	}
	if matched.SizeBytes > maxMessageResourceBytes {
		return DownloadedResourceStream{}, errors.New("stored attachment exceeds size limit")
	}
	objKey := objects.KeyFromURL(strings.TrimSpace(matched.Url))
	if objKey == "" {
		return DownloadedResourceStream{}, errors.New("stored attachment is not hosted by this deployment")
	}
	rc, err := objects.GetReader(ctx, objKey)
	if err != nil {
		return DownloadedResourceStream{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = rc.Close() })
	sizeBytes := matched.SizeBytes
	if sizeBytes < 0 {
		sizeBytes = 0
	}
	return DownloadedResourceStream{
		Body:        cancelOnClose(&maxBytesReadCloser{r: rc, remaining: maxMessageResourceBytes}, func() { stop() }),
		ContentType: matched.ContentType,
		Filename:    matched.Filename,
		SizeBytes:   sizeBytes,
	}, nil
}

func (r *FeishuMediaResolver) downloadResource(ctx context.Context, creds InstallationCredentials, p DownloadResourceParams) (DownloadedResourceStream, error) {
	if streamer, ok := r.api.(messageResourceStreamer); ok {
		return streamer.DownloadMessageResourceStream(ctx, creds, p)
	}
	got, err := r.api.DownloadMessageResource(ctx, creds, p)
	if err != nil {
		return DownloadedResourceStream{}, err
	}
	return DownloadedResourceStream{
		Body:        io.NopCloser(bytes.NewReader(got.Data)),
		ContentType: got.ContentType,
		Filename:    got.Filename,
		SizeBytes:   got.SizeBytes,
	}, nil
}

func (r *FeishuMediaResolver) uploadResource(ctx context.Context, key string, body io.ReadCloser, sizeBytes int64, contentType string, filename string) (int64, error) {
	defer body.Close()
	counter := &countingReader{r: body}
	if streamStorage, ok := r.storage.(mediaStreamStorage); ok && sizeBytes > 0 {
		_, err := streamStorage.UploadStream(ctx, key, counter, sizeBytes, contentType, filename)
		return counter.n, err
	}
	// Unknown-length HTTP bodies cannot be sent through S3 PutObject as a
	// non-seekable stream. The transport already enforces the 100 MiB resource
	// cap, so buffer this uncommon fallback and use the seekable Upload path.
	data, err := io.ReadAll(counter)
	if err != nil {
		return counter.n, err
	}
	_, err = r.storage.Upload(ctx, key, data, contentType, filename)
	return int64(len(data)), err
}

type countingReader struct {
	r io.Reader
	n int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.n += int64(n)
	return n, err
}

func (r *FeishuMediaResolver) logMediaWarn(msg string, lm InboundMessage, err error) {
	if r.logger == nil {
		return
	}
	args := []any{"message_id", lm.MessageID, "message_type", lm.MessageType}
	if err != nil {
		args = append(args, "err", err)
	}
	r.logger.Warn(msg, args...)
}

type larkMediaResource struct {
	key         string
	kind        channel.MsgType
	fetchType   string
	filename    string
	mimeType    string
	sizeBytes   int64
	messageID   string
	placeholder string
	occurrences int
}

func mediaResourcesFromMessage(lm InboundMessage) []larkMediaResource {
	out := currentMediaResources(lm)
	for _, media := range lm.ContextMedia {
		if media.MessageID == "" || media.ResourceKey == "" || media.Placeholder == "" || media.Occurrences < 1 {
			continue
		}
		if media.FetchType != storedMediaFetchType &&
			((media.Type == channel.MsgTypeImage && media.FetchType != "image") ||
				((media.Type == channel.MsgTypeFile || media.Type == channel.MsgTypeAudio || media.Type == channel.MsgTypeVideo) && media.FetchType != "file")) {
			continue
		}
		switch media.Type {
		case channel.MsgTypeImage, channel.MsgTypeFile, channel.MsgTypeAudio, channel.MsgTypeVideo:
			out = append(out, larkMediaResource{key: media.ResourceKey, kind: media.Type,
				fetchType: media.FetchType, messageID: media.MessageID, filename: media.Filename,
				mimeType: media.MimeType, placeholder: media.Placeholder, occurrences: media.Occurrences})
		}
	}
	return out
}

func currentMediaResources(lm InboundMessage) []larkMediaResource {
	var payload struct {
		ImageKey    string `json:"image_key"`
		FileKey     string `json:"file_key"`
		FileName    string `json:"file_name"`
		Name        string `json:"name"`
		MimeType    string `json:"mime_type"`
		ContentType string `json:"content_type"`
		Size        int64  `json:"size"`
		SizeBytes   int64  `json:"size_bytes"`
	}
	if lm.Content == "" || json.Unmarshal([]byte(lm.Content), &payload) != nil {
		return nil
	}
	filename := firstNonEmpty(payload.FileName, payload.Name)
	mimeType := firstNonEmpty(payload.MimeType, payload.ContentType)
	sizeBytes := payload.SizeBytes
	if sizeBytes == 0 {
		sizeBytes = payload.Size
	}
	switch lm.MessageType {
	case "image":
		if payload.ImageKey == "" {
			return nil
		}
		return []larkMediaResource{{
			key:       payload.ImageKey,
			kind:      channel.MsgTypeImage,
			fetchType: "image",
			filename:  filename,
			mimeType:  mimeType,
			sizeBytes: sizeBytes,
			messageID: lm.MessageID,
		}}
	case "post":
		return mediaResourcesFromPost(lm)
	case "media", "video":
		if payload.FileKey == "" {
			return nil
		}
		return []larkMediaResource{{
			key:       payload.FileKey,
			kind:      channel.MsgTypeVideo,
			fetchType: "file",
			filename:  filename,
			mimeType:  mimeType,
			sizeBytes: sizeBytes,
			messageID: lm.MessageID,
		}}
	case "file", "audio":
		if payload.FileKey == "" {
			return nil
		}
		kind := channel.MsgTypeFile
		if lm.MessageType == "audio" {
			kind = channel.MsgTypeAudio
		}
		return []larkMediaResource{{
			key:       payload.FileKey,
			kind:      kind,
			fetchType: "file",
			filename:  filename,
			mimeType:  mimeType,
			sizeBytes: sizeBytes,
			messageID: lm.MessageID,
		}}
	default:
		return nil
	}
}

func mediaResourcesFromPost(lm InboundMessage) []larkMediaResource {
	if lm.Content == "" {
		return nil
	}
	doc, err := decodePostContent(lm.Content)
	if err != nil {
		return nil
	}
	var out []larkMediaResource
	// A post may reference the same image_key/file_key in more than one span.
	// The object key is derived from (message, type, key), so duplicates would
	// upload to the SAME key twice: a later failed attempt could destroy the
	// object an earlier success already produced (dangling attachment), and a
	// later success would yield two attachment rows for one object. Collapse
	// them here, before any upload.
	seen := make(map[string]bool)
	for _, para := range doc.Content {
		for _, span := range para {
			res, ok := postSpanMediaResource(span, lm.MessageID)
			if !ok || seen[res.fetchType+"\x00"+res.key] {
				continue
			}
			seen[res.fetchType+"\x00"+res.key] = true
			out = append(out, res)
		}
	}
	return out
}

// Share the post resource contract between current-message ingestion and
// context rendering so a rendered marker always refers to the same resource.
func postSpanMediaResource(span larkPostSpan, messageID string) (larkMediaResource, bool) {
	res := larkMediaResource{filename: firstNonEmpty(span.FileName, span.Name), mimeType: span.MimeType, messageID: messageID}
	switch span.Tag {
	case "img":
		res.key, res.kind, res.fetchType = span.ImageKey, channel.MsgTypeImage, "image"
	case "media", "file":
		if span.IsFolder {
			return larkMediaResource{}, false
		}
		res.key, res.kind, res.fetchType = span.FileKey, channel.MsgTypeVideo, "file"
		if span.Tag == "file" {
			res.kind = channel.MsgTypeFile
		}
	default:
		return larkMediaResource{}, false
	}
	return res, res.key != ""
}

// mediaFilename picks a name for the stored object. index disambiguates the
// generated form: every resource on one message shares a MessageID, so three
// photos in one send used to produce three objects all named
// "feishu-image-<msg>.jpg".
func mediaFilename(lm InboundMessage, res larkMediaResource, got DownloadedResourceStream, contentType string, index int) string {
	for _, candidate := range []string{got.Filename, res.filename} {
		if name := cleanFilename(candidate); name != "" {
			return ensureAudioFilenameExtension(name, res.kind, contentType)
		}
	}
	prefix := "feishu-file"
	switch res.kind {
	case channel.MsgTypeImage:
		prefix = "feishu-image"
	case channel.MsgTypeVideo:
		prefix = "feishu-video"
	case channel.MsgTypeAudio:
		prefix = "feishu-audio"
	}
	name := prefix + "-" + safePathSegment(lm.MessageID)
	if index > 0 {
		name += "-" + strconv.Itoa(index+1)
	}
	return name + mediaExtension(contentType)
}

func mediaContentType(res larkMediaResource, got DownloadedResourceStream) string {
	contentType := strings.TrimSpace(got.ContentType)
	if res.kind == channel.MsgTypeAudio && isGenericBinaryContentType(contentType) {
		if hinted := strings.TrimSpace(res.mimeType); !isGenericBinaryContentType(hinted) {
			return hinted
		}
		// Feishu audio messages are Opus. Its resource endpoint can return an
		// extensionless Content-Disposition filename together with the generic
		// audio/octet-stream type, so preserve the protocol-level format here.
		return "audio/opus"
	}
	if contentType == "" {
		contentType = strings.TrimSpace(res.mimeType)
	}
	if contentType == "" {
		return "application/octet-stream"
	}
	return contentType
}

func isGenericBinaryContentType(contentType string) bool {
	if semi := strings.IndexByte(contentType, ';'); semi >= 0 {
		contentType = contentType[:semi]
	}
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "", "application/octet-stream", "audio/octet-stream":
		return true
	default:
		return false
	}
}

func ensureAudioFilenameExtension(name string, kind channel.MsgType, contentType string) string {
	if kind != channel.MsgTypeAudio || path.Ext(name) != "" {
		return name
	}
	return name + mediaExtension(contentType)
}

func cleanFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	// path.Base resolves a path, but it hands back ".." and "..." unchanged.
	// A name made only of dots is not a filename; letting one through means
	// the object's display name is ".." wherever it is later rendered or
	// re-saved. Fall through to the generated name instead.
	if strings.Trim(name, ".") == "" || name == "/" {
		return ""
	}
	return name
}

func mediaExtension(contentType string) string {
	if semi := strings.IndexByte(contentType, ';'); semi >= 0 {
		contentType = strings.TrimSpace(contentType[:semi])
	}
	switch contentType {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "video/mp4":
		return ".mp4"
	case "audio/opus":
		return ".opus"
	case "audio/ogg":
		return ".ogg"
	case "audio/amr":
		return ".amr"
	case "audio/mpeg":
		return ".mp3"
	case "application/pdf":
		// mime.ExtensionsByType returns ExtensionsByType(".pdf") on most
		// systems, but it reads /etc/mime.types — which a slim container
		// image does not ship — so the common document type is pinned here
		// rather than left to the host.
		return ".pdf"
	}
	if exts, err := mime.ExtensionsByType(contentType); err == nil && len(exts) > 0 {
		return exts[0]
	}
	return ""
}

func safePathSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "unknown"
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
