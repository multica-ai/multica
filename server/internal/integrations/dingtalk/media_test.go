package dingtalk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var (
	pngBytes  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x50\x00\x00\x00\x28\x08\x02\x00\x00\x00\xe6\x02\xea\x56") // 80x40
	jpegBytes = append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 64)...)
	svgBytes  = []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
)

type fakeStorage struct {
	mu      sync.Mutex
	uploads map[string][]byte
}

func newFakeStorage() *fakeStorage { return &fakeStorage{uploads: map[string][]byte{}} }

func (f *fakeStorage) Upload(_ context.Context, key string, data []byte, _ string, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads[key] = append([]byte(nil), data...)
	return f.ObjectURL(key), nil
}
func (f *fakeStorage) UploadStream(ctx context.Context, key string, r io.Reader, _ int64, contentType, filename string) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	return f.Upload(ctx, key, data, contentType, filename)
}
func (f *fakeStorage) Delete(context.Context, string)             {}
func (f *fakeStorage) DeleteObject(context.Context, string) error { return nil }
func (f *fakeStorage) DeleteKeys(context.Context, []string)       {}
func (f *fakeStorage) KeyFromURL(string) string                   { return "" }
func (f *fakeStorage) ObjectURL(key string) string                { return "https://cdn.example/" + key }
func (f *fakeStorage) CdnDomain() string                          { return "" }
func (f *fakeStorage) GetReader(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not implemented")
}

type fakeLedger struct {
	mu      sync.Mutex
	records []engine.RecordPendingMediaObjectParams
}

func (f *fakeLedger) RecordPendingMediaObject(_ context.Context, p engine.RecordPendingMediaObjectParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, p)
	return true, nil
}

// mediaTestFile is one object on the fake file host.
type mediaTestFile struct {
	body        []byte
	contentType string // "" serves application/octet-stream
	status      int    // 0 serves 200
	// chunked sends the body without a Content-Length.
	chunked bool
	// declareLength sends only headers with this Content-Length, then holds
	// the response open until the client goes away.
	declareLength int64
	// block never answers; it waits for the client to go away.
	block bool
	// delay holds each request this long, so overlap can be observed.
	delay time.Duration
}

type mediaTestEnv struct {
	resolver *mediaResolver
	store    *fakeStorage
	ledger   *fakeLedger
	resolves *atomic.Int32
	fileHost *httptest.Server
	// urlFor overrides the download URL the fake API returns for a code.
	urlFor func(code string) string

	mu            sync.Mutex
	codes         []string
	notices       []string
	queries       []string
	inFlight      int
	maxConcurrent int
}

func (e *mediaTestEnv) requestedCodes() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.codes...)
}

// sentNotices waits for every notice ResolveMedia started, then returns the
// texts the fake API received.
func (e *mediaTestEnv) sentNotices() []string {
	e.resolver.DrainMediaNotices()
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.notices...)
}

func (e *mediaTestEnv) resolve(ctx context.Context, inst engine.ResolvedInstallation, messageID pgtype.UUID, msg channel.InboundMessage) channel.InboundMessage {
	return e.resolver.ResolveMedia(ctx, inst, engine.ResolvedIdentity{}, pgtype.UUID{}, messageID, msg)
}

func newMediaTestEnv(t *testing.T, files map[string][]byte) *mediaTestEnv {
	t.Helper()
	described := make(map[string]mediaTestFile, len(files))
	for code, body := range files {
		described[code] = mediaTestFile{body: body}
	}
	return newMediaTestEnvWith(t, described)
}

func newMediaTestEnvWith(t *testing.T, files map[string]mediaTestFile) *mediaTestEnv {
	t.Helper()
	env := &mediaTestEnv{resolves: &atomic.Int32{}}
	env.fileHost = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, ok := files[strings.TrimPrefix(r.URL.Path, "/f/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		env.mu.Lock()
		env.queries = append(env.queries, r.URL.RawQuery)
		env.inFlight++
		env.maxConcurrent = max(env.maxConcurrent, env.inFlight)
		env.mu.Unlock()
		defer func() {
			env.mu.Lock()
			env.inFlight--
			env.mu.Unlock()
		}()
		if file.delay > 0 {
			time.Sleep(file.delay)
		}
		if file.block {
			<-r.Context().Done()
			// Returning would make net/http send an empty 200. A canceled
			// client sends its TLS close_notify before it closes the socket,
			// so that 200 can reach it and its transport returns a response
			// that races the cancel. Abort so the object never answers.
			panic(http.ErrAbortHandler)
		}
		contentType := file.contentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		w.Header().Set("Content-Type", contentType)
		if file.declareLength > 0 {
			w.Header().Set("Content-Length", fmt.Sprint(file.declareLength))
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if file.status != 0 {
			w.WriteHeader(file.status)
		}
		if file.chunked {
			w.(http.Flusher).Flush()
		}
		_, _ = w.Write(file.body)
	}))
	t.Cleanup(env.fileHost.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case accessTokenPath:
			_, _ = w.Write([]byte(`{"accessToken":"tok","expireIn":7200}`))
		case messageFilesDownloadPath:
			env.resolves.Add(1)
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			code := body["downloadCode"]
			env.mu.Lock()
			env.codes = append(env.codes, code)
			env.mu.Unlock()
			if env.urlFor != nil {
				_, _ = fmt.Fprintf(w, `{"downloadUrl":%q}`, env.urlFor(code))
				return
			}
			if _, ok := files[code]; !ok {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = fmt.Fprintf(w, `{"downloadUrl":%q}`, env.fileHost.URL+"/f/"+url.PathEscape(code))
		case pathSendP2P, pathSendGroup:
			var body struct {
				MsgParam string `json:"msgParam"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			var param markdownParam
			_ = json.Unmarshal([]byte(body.MsgParam), &param)
			env.mu.Lock()
			env.notices = append(env.notices, param.Text)
			env.mu.Unlock()
			_, _ = w.Write([]byte(`{"processQueryKey":"k"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)
	env.store = newFakeStorage()
	env.ledger = &fakeLedger{}
	env.resolver = NewMediaResolver(NewClient(nil, api.URL), nil, env.store, env.ledger, nil).(*mediaResolver)
	env.resolver.fetch.Transport = env.fileHost.Client().Transport
	// Notices still in flight must not outlive the fake API.
	t.Cleanup(env.resolver.DrainMediaNotices)
	return env
}

// mediaFixture builds a direct message whose body is one marker line per
// resource, with each resource addressing its own line.
func mediaFixture(resources ...dingtalkMediaResource) (engine.ResolvedInstallation, pgtype.UUID, channel.InboundMessage) {
	cfg, _ := json.Marshal(installConfig{
		AppID:              "app-key",
		RobotCode:          "robot-1",
		AppSecretEncrypted: base64.StdEncoding.EncodeToString([]byte("secret")),
	})
	var ws, instID, messageID pgtype.UUID
	ws.Bytes[0], instID.Bytes[0], messageID.Bytes[0] = 0xAB, 0xCD, 0xEF
	ws.Valid, instID.Valid, messageID.Valid = true, true, true
	var body dingtalkBody
	for _, resource := range resources {
		body.writeMarker(resource.kind(), resource.Ref, resource.Name)
	}
	text, media := body.result()
	raw, _ := json.Marshal(dingtalkRawEvent{AppID: "app-key", Media: media, CurrentText: text})
	inst := engine.ResolvedInstallation{
		ID: instID, WorkspaceID: ws,
		Platform: db.ChannelInstallation{Config: cfg},
	}
	msgType := channel.MsgTypeImage
	if len(media) > 0 {
		msgType = media[0].kind()
	}
	return inst, messageID, channel.InboundMessage{
		MessageID: "dt-msg", Type: msgType, Text: text, CommandText: text, Raw: raw,
		Source: channel.Source{ChannelType: TypeDingTalk, ChatID: "cid-123", ChatType: channel.ChatTypeP2P, SenderID: "staff-9"},
	}
}

func imageRes(ref string) dingtalkMediaResource { return dingtalkMediaResource{Ref: ref} }

func fileRes(ref, name string) dingtalkMediaResource {
	return dingtalkMediaResource{Ref: ref, Kind: channel.MsgTypeFile, Name: name}
}

func TestMediaResolver_HappyPathAndIntentLedger(t *testing.T) {
	env := newMediaTestEnv(t, map[string][]byte{"c1": pngBytes, "c2": jpegBytes})
	inst, messageID, msg := mediaFixture(
		imageRes("c1"),
		imageRes("c2"),
	)
	if !env.resolver.HasMedia(msg) {
		t.Fatal("HasMedia=false")
	}
	got := env.resolver.ResolveMedia(context.Background(), inst, engine.ResolvedIdentity{}, pgtype.UUID{}, messageID, msg)
	if len(got.MediaRefs) != 2 {
		t.Fatalf("media refs = %+v", got.MediaRefs)
	}
	if got.MediaRefs[0].MimeType != "image/png" || got.MediaRefs[1].MimeType != "image/jpeg" {
		t.Fatalf("mime types = %q/%q", got.MediaRefs[0].MimeType, got.MediaRefs[1].MimeType)
	}
	if size := got.MediaRefs[0].ImageSize; size.Width != 80 || size.Height != 40 {
		t.Fatalf("image size = %+v, want 80x40", size)
	}
	if got.MediaRefs[0].InlinePlaceholder != "[Image]" || got.MediaRefs[0].InlineIndex != 0 ||
		got.MediaRefs[1].InlinePlaceholder != "[Image]" || got.MediaRefs[1].InlineIndex != 1 {
		t.Fatalf("inline positions = %+v", got.MediaRefs)
	}
	if len(env.ledger.records) != 2 || len(env.store.uploads) != 2 {
		t.Fatalf("intents/uploads = %d/%d", len(env.ledger.records), len(env.store.uploads))
	}
	for _, ref := range got.MediaRefs {
		if !strings.HasPrefix(ref.StorageKey, "workspaces/ab000000-0000-0000-0000-000000000000/dingtalk/") {
			t.Fatalf("unexpected storage key %q", ref.StorageKey)
		}
	}
}

func TestMediaResolver_PreservesInboundPositionPastUserPlaceholder(t *testing.T) {
	env := newMediaTestEnv(t, map[string][]byte{"c1": pngBytes})
	cb := textCallback(convTypeP2P, false)
	cb.Msgtype = "richText"
	cb.Content = json.RawMessage(`{"richText":[
		{"text":"Use [Image] literally"},
		{"type":"picture","downloadCode":"c1"}
	]}`)
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok {
		t.Fatal("expected richText message")
	}
	inst, messageID, _ := mediaFixture()
	got := env.resolver.ResolveMedia(context.Background(), inst, engine.ResolvedIdentity{}, pgtype.UUID{}, messageID, msg)
	if len(got.MediaRefs) != 1 {
		t.Fatalf("media refs = %+v", got.MediaRefs)
	}
	if ref := got.MediaRefs[0]; ref.InlinePlaceholder != dingtalkImagePlaceholder || ref.InlineIndex != 1 {
		t.Fatalf("inline position = %+v, want generated marker occurrence 1", ref)
	}
}

func TestMediaResolver_DownloadsQuotedPictureFromNestedCallback(t *testing.T) {
	env := newMediaTestEnv(t, map[string][]byte{"quoted-code": pngBytes})
	cb := textCallback(convTypeP2P, false)
	cb.Text.Content = "inspect this"
	cb.Text.IsReplyMsg = true
	cb.Text.RepliedMsg = &botCallbackRepliedMessage{
		MsgType: "picture", MsgId: "quoted-message", SenderNick: "Alice",
		Content: botCallbackRepliedContent{DownloadCode: "quoted-code"},
	}
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok || !env.resolver.HasMedia(msg) {
		t.Fatalf("quoted picture media unavailable: ok=%v msg=%+v", ok, msg)
	}

	inst, messageID, _ := mediaFixture()
	got := env.resolver.ResolveMedia(context.Background(), inst, engine.ResolvedIdentity{}, pgtype.UUID{}, messageID, msg)
	if len(got.MediaRefs) != 1 || env.resolves.Load() != 1 {
		t.Fatalf("quoted picture refs/resolves = %d/%d", len(got.MediaRefs), env.resolves.Load())
	}
	if ref := got.MediaRefs[0]; ref.MimeType != "image/png" || ref.InlinePlaceholder != dingtalkImagePlaceholder || ref.InlineIndex != 0 {
		t.Fatalf("quoted picture media ref = %+v", ref)
	}
}

func TestMediaResolver_DownloadsQuotedAndCurrentRichTextPictures(t *testing.T) {
	env := newMediaTestEnv(t, map[string][]byte{
		"quoted-picture":  pngBytes,
		"current-picture": jpegBytes,
	})
	cb := textCallback(convTypeP2P, false)
	cb.Msgtype = "richText"
	cb.Text = botCallbackText{}
	cb.Content = json.RawMessage(`{
		"richText":[
			{"type":"picture","downloadCode":"current-picture"},
			{"text":"Compare both images"}
		],
		"isReplyMsg":true,
		"repliedMsg":{
			"msgType":"picture",
			"msgId":"quoted-picture",
			"senderNick":"Alice",
			"content":{"downloadCode":"quoted-picture"}
		}
	}`)
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok || !env.resolver.HasMedia(msg) {
		t.Fatalf("combined picture media unavailable: ok=%v msg=%+v", ok, msg)
	}

	inst, messageID, _ := mediaFixture()
	got := env.resolver.ResolveMedia(context.Background(), inst, engine.ResolvedIdentity{}, pgtype.UUID{}, messageID, msg)
	if len(got.MediaRefs) != 2 || env.resolves.Load() != 2 {
		t.Fatalf("combined refs/resolves = %d/%d", len(got.MediaRefs), env.resolves.Load())
	}
	if got.MediaRefs[0].MimeType != "image/png" || got.MediaRefs[0].InlineIndex != 0 ||
		got.MediaRefs[1].MimeType != "image/jpeg" || got.MediaRefs[1].InlineIndex != 1 {
		t.Fatalf("combined resolved media order/indexes = %+v", got.MediaRefs)
	}
}

func TestMediaResolver_QuotedAndCurrentIndexesUseCanonicalBody(t *testing.T) {
	env := newMediaTestEnv(t, map[string][]byte{
		"quoted-picture": pngBytes, "current-picture": jpegBytes,
	})
	var callback botCallbackData
	if err := json.Unmarshal([]byte(`{
		"msgId":"current-message", "msgtype":"richText",
		"conversationId":"cid-123", "conversationType":"1", "senderStaffId":"staff-9",
		"content":{
			"richText":[
				{"text":"current literal [Image]"},
				{"type":"picture","downloadCode":"current-picture"}
			],
			"isReplyMsg":true,
			"repliedMsg":{
				"msgType":"richText", "msgId":"quoted-message", "senderNick":"Alice [Image]",
				"content":{"richText":[
					{"text":"quoted literal [Image]"},
					{"type":"picture","downloadCode":"quoted-picture"}
				]}
			}
		}
	}`), &callback); err != nil {
		t.Fatal(err)
	}
	msg, ok := inboundFromCallback(&callback, "app-key")
	if !ok {
		t.Fatal("callback rejected")
	}
	wantBody := "> **Alice \\[Image\\]:**\n>\n> quoted literal [Image]\n> [Image]\n\ncurrent literal [Image]\n[Image]"
	if msg.Text != wantBody {
		t.Fatalf("canonical quoted/current body = %q, want %q", msg.Text, wantBody)
	}
	inst, messageID, _ := mediaFixture()
	resolved := env.resolver.ResolveMedia(context.Background(), inst, engine.ResolvedIdentity{}, pgtype.UUID{}, messageID, msg)
	if len(resolved.MediaRefs) != 2 || env.resolves.Load() != 2 {
		t.Fatalf("resolved media = %+v, download calls=%d", resolved.MediaRefs, env.resolves.Load())
	}
	if first, second := resolved.MediaRefs[0], resolved.MediaRefs[1]; first.InlineIndex != 1 || first.MimeType != "image/png" || second.InlineIndex != 3 || second.MimeType != "image/jpeg" {
		t.Fatalf("canonical quote/current image positions = %+v", resolved.MediaRefs)
	}
	// The canonical body is handed unchanged to the Router. Resolved resources
	// must address generated placeholders in that body, never the escaped name
	// or the literal markers the user typed around the images.
	parts := strings.Split(msg.Text, dingtalkImagePlaceholder)
	if !strings.HasSuffix(parts[resolved.MediaRefs[0].InlineIndex], "\n> ") ||
		!strings.HasSuffix(parts[resolved.MediaRefs[1].InlineIndex], "\n") {
		t.Fatalf("resolved resources did not target quote/current image lines: %+v", parts)
	}
}

func TestMediaResolver_RejectsSVGButLeavesIntentForReconciler(t *testing.T) {
	env := newMediaTestEnv(t, map[string][]byte{"svg": svgBytes})
	inst, messageID, msg := mediaFixture(dingtalkMediaResource{Ref: "svg"})
	got := env.resolver.ResolveMedia(context.Background(), inst, engine.ResolvedIdentity{}, pgtype.UUID{}, messageID, msg)
	if len(got.MediaRefs) != 0 || len(env.store.uploads) != 0 || len(env.ledger.records) != 1 {
		t.Fatalf("refs/uploads/intents = %d/%d/%d", len(got.MediaRefs), len(env.store.uploads), len(env.ledger.records))
	}
}

func TestMediaResolver_DownloadErrorDoesNotExposeSignedURL(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	client := server.Client()
	server.Close()
	resolver := &mediaResolver{fetch: client}
	_, _, err := resolver.fetchBytes(context.Background(), server.URL+"/image?token=supersecret", maxInboundImageBytes)
	if err == nil {
		t.Fatal("expected the closed server download to fail")
	}
	if strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), server.URL) {
		t.Fatalf("download error leaked signed URL: %v", err)
	}
}

func TestMediaResolver_RejectsUnsupportedDownloadURLScheme(t *testing.T) {
	resolver := &mediaResolver{fetch: http.DefaultClient}
	_, _, err := resolver.fetchBytes(context.Background(), "ftp://files.example/image?token=supersecret", maxInboundImageBytes)
	if err == nil || strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "files.example") {
		t.Fatalf("unsupported URL error = %v", err)
	}
}

func TestMediaResolver_ProductionDialerBlocksLoopback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(pngBytes)
	}))
	defer server.Close()
	resolver := NewMediaResolver(nil, nil, nil, nil, nil).(*mediaResolver)
	_, _, err := resolver.fetchBytes(context.Background(), server.URL+"/image?token=supersecret", maxInboundImageBytes)
	if err == nil || !strings.Contains(err.Error(), "blocked non-public download target") || strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("loopback download error = %v", err)
	}
}

func TestMediaResolver_RejectsHTTPSDowngradeRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://files.example/image?token=supersecret", http.StatusFound)
	}))
	defer server.Close()
	resolver := NewMediaResolver(nil, nil, nil, nil, nil).(*mediaResolver)
	resolver.fetch.Transport = server.Client().Transport
	_, _, err := resolver.fetchBytes(context.Background(), server.URL+"/image", maxInboundImageBytes)
	if err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("downgrade redirect error = %v", err)
	}
}

func TestMediaResolver_SkipsObservedQuotedCardImage(t *testing.T) {
	env := newMediaTestEnv(t, map[string][]byte{"card-image": pngBytes})
	var cb botCallbackData
	wire := `{"senderStaffId":"sender","conversationType":"1","msgtype":"text","text":{"content":"inspect","repliedMsg":{"msgType":"interactiveCard","content":{"cardContent":[{"elementType":"RICHTEXT","children":[{"elementType":"UNKNOWN","value":"{}"},{"elementType":"TEXT","value":"before"},{"elementType":"IMAGE","downloadCode":"card-image"},{"elementType":"TEXT","value":"after"}]}]}}}}`
	if err := json.Unmarshal([]byte(wire), &cb); err != nil {
		t.Fatal(err)
	}
	msg, ok := inboundFromCallback(&cb, "app-key")
	if !ok {
		t.Fatal("card rejected")
	}
	inst, id, _ := mediaFixture()
	got := env.resolver.ResolveMedia(context.Background(), inst, engine.ResolvedIdentity{}, pgtype.UUID{}, id, msg)
	if len(got.MediaRefs) != 0 || env.resolves.Load() != 0 || len(env.store.uploads) != 0 || !strings.Contains(got.Text, "> before\n> [Image]\n> after") {
		t.Fatalf("card image must remain a placeholder without downloading: %+v", got.MediaRefs)
	}
}

func TestPublicDownloadDialerRejectsZonedLiterals(t *testing.T) {
	d := publicDownloadDialer{resolver: net.DefaultResolver, dialer: &net.Dialer{}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, addr := range []string{"[2606:4700:4700::1111%eth0]:443", "[::ffff:8.8.8.8%eth0]:443"} {
		if _, err := d.DialContext(ctx, "tcp", addr); err == nil || !strings.Contains(err.Error(), "blocked non-public") {
			t.Errorf("dial %s: got %v, want non-public error", addr, err)
		}
	}
}
