package dingtalk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

var (
	zipBytes = append([]byte("PK\x03\x04"), make([]byte, 60)...)
	pdfBytes = []byte("%PDF-1.7\n1 0 obj\n")
	oggBytes = append([]byte("OggS\x00\x02"), make([]byte, 60)...)
	mp4Bytes = append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}, make([]byte, 52)...)
)

// sized returns n bytes that start with prefix.
func sized(prefix []byte, n int) []byte {
	out := make([]byte, n)
	copy(out, prefix)
	return out
}

func audioRes(ref string) dingtalkMediaResource {
	return dingtalkMediaResource{Ref: ref, Kind: channel.MsgTypeAudio}
}

func videoRes(ref string) dingtalkMediaResource {
	return dingtalkMediaResource{Ref: ref, Kind: channel.MsgTypeVideo}
}

func (f *fakeStorage) stored(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uploads[key]
}

func (f *fakeStorage) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.uploads)
}

func (f *fakeLedger) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.records)
}

// Every advertised kind of file is served the way DingTalk's object storage
// serves it (application/octet-stream) and must still be stored with a usable
// type, its own name and its exact bytes.
func TestMediaResolver_FileFormats(t *testing.T) {
	for _, tc := range []struct {
		name string
		body []byte
		mime string
	}{
		{"report.docx", zipBytes, "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		{"budget.xlsx", zipBytes, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
		{"deck.pptx", zipBytes, "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
		{"manual.pdf", pdfBytes, "application/pdf"},
		{"notes.txt", []byte("plain notes"), "text/plain"},
		{"data.csv", []byte("a,b\n1,2\n"), "text/csv"},
		{"archive.zip", zipBytes, "application/zip"},
		{"speech.mp3", []byte("ID3\x03\x00\x00\x00\x00\x00\x21"), "audio/mpeg"},
		{"photo.png", pngBytes, "image/png"},
		{"vector.svg", svgBytes, "image/svg+xml"},
		{"blob.bin", []byte{0, 1, 2, 3, 0xFF, 0xFE}, "application/octet-stream"},
		{"中文文件名-测试报告.txt", []byte("内容"), "text/plain"},
		{"manual", pdfBytes, "application/pdf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMediaTestEnvWith(t, map[string]mediaTestFile{"code": {body: tc.body}})
			inst, messageID, msg := mediaFixture(fileRes("code", tc.name))
			got := env.resolve(context.Background(), inst, messageID, msg)
			if len(got.MediaRefs) != 1 || got.Text != "[File]" {
				t.Fatalf("refs = %+v, text = %q", got.MediaRefs, got.Text)
			}
			ref := got.MediaRefs[0]
			if ref.Type != channel.MsgTypeFile || ref.MimeType != tc.mime || ref.Filename != tc.name ||
				ref.SizeBytes != int64(len(tc.body)) || ref.InlinePlaceholder != "[File]" || ref.InlineIndex != 0 || ref.InlineIDOnly {
				t.Fatalf("media ref = %+v, want file %q of type %q", ref, tc.name, tc.mime)
			}
			if sha256.Sum256(env.store.stored(ref.StorageKey)) != sha256.Sum256(tc.body) {
				t.Fatal("stored bytes differ from the downloaded file")
			}
			if env.ledger.count() != 1 || len(env.sentNotices()) != 0 {
				t.Fatalf("ledger records/notices = %d/%d, want 1/0", env.ledger.count(), len(env.sentNotices()))
			}
		})
	}
}

func TestMediaResolver_AudioAndVideo(t *testing.T) {
	for _, tc := range []struct {
		name     string
		res      dingtalkMediaResource
		file     mediaTestFile
		mime     string
		filename string
		marker   string
	}{
		{"voice with audio header", audioRes("c"), mediaTestFile{body: oggBytes, contentType: "audio/ogg"}, "audio/ogg", "dingtalk-voice-1.ogg", "[Audio]"},
		{"voice sniffed from bytes", audioRes("c"), mediaTestFile{body: oggBytes}, "audio/ogg", "dingtalk-voice-1.ogg", "[Audio]"},
		{"video with video header", videoRes("c"), mediaTestFile{body: mp4Bytes, contentType: "video/mp4"}, "video/mp4", "dingtalk-video-1.mp4", "[Video]"},
		{"video sniffed from bytes", videoRes("c"), mediaTestFile{body: mp4Bytes}, "video/mp4", "dingtalk-video-1.mp4", "[Video]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMediaTestEnvWith(t, map[string]mediaTestFile{"c": tc.file})
			inst, messageID, msg := mediaFixture(tc.res)
			got := env.resolve(context.Background(), inst, messageID, msg)
			if len(got.MediaRefs) != 1 {
				t.Fatalf("refs = %+v", got.MediaRefs)
			}
			ref := got.MediaRefs[0]
			if ref.Type != tc.res.kind() || ref.MimeType != tc.mime || ref.Filename != tc.filename || ref.InlinePlaceholder != tc.marker {
				t.Fatalf("media ref = %+v", ref)
			}
			if !bytes.Equal(env.store.stored(ref.StorageKey), tc.file.body) {
				t.Fatal("stored bytes differ")
			}
		})
	}
}

// The real direct-message callbacks for a voice message and a video resolve
// through the same path as a synthetic resource.
func TestMediaResolver_CapturedVoiceAndVideo(t *testing.T) {
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{
		"<downloadCode-12>": {body: oggBytes, contentType: "audio/ogg"},
		"<downloadCode-1>":  {body: mp4Bytes, contentType: "video/mp4"},
	})
	inst, messageID, _ := mediaFixture()
	for capture, want := range map[string]string{"020-095743-audio": "dingtalk-voice-1.ogg", "002-095454-video": "dingtalk-video-1.mp4"} {
		msg, ok := inboundFromCallback(loadCapture(t, capture), "app-key")
		if !ok || !env.resolver.HasMedia(msg) {
			t.Fatalf("%s has no media", capture)
		}
		got := env.resolve(context.Background(), inst, messageID, msg)
		if len(got.MediaRefs) != 1 || got.MediaRefs[0].Filename != want || got.Text != msg.Text {
			t.Fatalf("%s: refs = %+v, text = %q", capture, got.MediaRefs, got.Text)
		}
	}
}

// The limit is enforced from the Content-Length header alone: the handler
// never sends a body, so a resolver that waited to read one would hang.
func TestMediaResolver_SizeLimitFromContentLength(t *testing.T) {
	for _, tc := range []struct {
		name  string
		res   dingtalkMediaResource
		limit int64
		want  string
	}{
		{"image", imageRes("c"), maxInboundImageBytes, "[Image] (not attached: larger than the 10 MB limit)"},
		{"file", fileRes("c", "big.bin"), maxInboundFileBytes, "[File] (not attached: big.bin, larger than the 20 MB limit)"},
		{"audio", audioRes("c"), maxInboundFileBytes, "[Audio] (not attached: larger than the 20 MB limit)"},
		{"video", videoRes("c"), maxInboundFileBytes, "[Video] (not attached: larger than the 20 MB limit)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMediaTestEnvWith(t, map[string]mediaTestFile{"c": {declareLength: tc.limit + 1}})
			inst, messageID, msg := mediaFixture(tc.res)
			started := time.Now()
			got := env.resolve(context.Background(), inst, messageID, msg)
			if elapsed := time.Since(started); elapsed > 5*time.Second {
				t.Fatalf("resolver waited %s for a body it must not read", elapsed)
			}
			if len(got.MediaRefs) != 0 || got.Text != tc.want {
				t.Fatalf("refs = %+v, text = %q, want %q", got.MediaRefs, got.Text, tc.want)
			}
			// The intent row stays for the reconciler; nothing was uploaded.
			if env.store.count() != 0 || env.ledger.count() != 1 {
				t.Fatalf("uploads/intents = %d/%d, want 0/1", env.store.count(), env.ledger.count())
			}
		})
	}
}

// Without a Content-Length the limit is enforced from the bytes read.
func TestMediaResolver_SizeLimitFromBytesRead(t *testing.T) {
	for _, tc := range []struct {
		name     string
		res      dingtalkMediaResource
		size     int
		attached bool
	}{
		{"image at the limit", imageRes("c"), maxInboundImageBytes, true},
		{"image one byte over", imageRes("c"), maxInboundImageBytes + 1, false},
		{"file one byte over the image limit", fileRes("c", "a.bin"), maxInboundImageBytes + 1, true},
		{"file at the limit", fileRes("c", "a.bin"), maxInboundFileBytes, true},
		{"file one byte over", fileRes("c", "a.bin"), maxInboundFileBytes + 1, false},
		{"audio one byte over", audioRes("c"), maxInboundFileBytes + 1, false},
		{"video one byte over", videoRes("c"), maxInboundFileBytes + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMediaTestEnvWith(t, map[string]mediaTestFile{"c": {body: sized(pngBytes, tc.size), chunked: true}})
			inst, messageID, msg := mediaFixture(tc.res)
			got := env.resolve(context.Background(), inst, messageID, msg)
			if tc.attached {
				if len(got.MediaRefs) != 1 || got.MediaRefs[0].SizeBytes != int64(tc.size) || got.Text != msg.Text {
					t.Fatalf("refs = %+v, text = %q", got.MediaRefs, got.Text)
				}
				return
			}
			if len(got.MediaRefs) != 0 || env.store.count() != 0 || !strings.Contains(got.Text, "(not attached: ") || !strings.Contains(got.Text, "larger than the") {
				t.Fatalf("refs = %+v, uploads = %d, text = %q", got.MediaRefs, env.store.count(), got.Text)
			}
		})
	}
}

func TestMediaResolver_EmptyDownload(t *testing.T) {
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{"c": {}})
	inst, messageID, msg := mediaFixture(fileRes("c", "empty.txt"))
	got := env.resolve(context.Background(), inst, messageID, msg)
	if len(got.MediaRefs) != 0 || env.store.count() != 0 || got.Text != "[File] (not attached: empty.txt, the download was empty)" {
		t.Fatalf("refs = %+v, text = %q", got.MediaRefs, got.Text)
	}
}

func TestMediaResolver_RejectsPartialContent(t *testing.T) {
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{"c": {body: pdfBytes, status: http.StatusPartialContent}})
	inst, messageID, msg := mediaFixture(fileRes("c", "manual.pdf"))
	got := env.resolve(context.Background(), inst, messageID, msg)
	if len(got.MediaRefs) != 0 || env.store.count() != 0 || got.Text != "[File] (not attached: manual.pdf, DingTalk download failed)" {
		t.Fatalf("refs = %+v, text = %q", got.MediaRefs, got.Text)
	}
}

// When nothing can be attached the agent still learns that, and the sender
// gets exactly one notice that names the file and never the code or URL.
func TestMediaResolver_NothingAttached(t *testing.T) {
	msgFromCapture, ok := inboundFromCallback(loadCapture(t, "028-095914-file"), "app-key")
	if !ok {
		t.Fatal("capture rejected")
	}
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{"<downloadCode-16>": {declareLength: 25 << 20}})
	inst, messageID, _ := mediaFixture()
	got := env.resolve(context.Background(), inst, messageID, msgFromCapture)
	if len(got.MediaRefs) != 0 || got.Text != "[File] (not attached: random-25MB.bin, larger than the 20 MB limit)" {
		t.Fatalf("refs = %+v, text = %q", got.MediaRefs, got.Text)
	}
	notices := env.sentNotices()
	if len(notices) != 1 || notices[0] != "⚠️ Not passed to the agent:\n- random-25MB.bin: larger than the 20 MB limit" {
		t.Fatalf("notices = %q", notices)
	}
	if strings.Contains(notices[0], "downloadCode") || strings.Contains(notices[0], env.fileHost.URL) || strings.Contains(notices[0], "/f/") {
		t.Fatalf("notice leaks the download reference: %q", notices[0])
	}
}

func TestMediaResolver_PartialFailureKeepsPositions(t *testing.T) {
	quotedFile := func(code string) *botCallbackData {
		cb := textCallback(convTypeP2P, false)
		cb.Msgtype = "richText"
		cb.Text = botCallbackText{}
		cb.Content = []byte(`{
			"richText":[{"text":"typed [File] and [Image]"},{"type":"picture","downloadCode":"own-image"}],
			"isReplyMsg":true,
			"repliedMsg":{"msgType":"file","senderNick":"Bob","content":{"downloadCode":"` + code + `","fileName":"plan.pdf"}}
		}`)
		return cb
	}
	const body = "> **Bob:**\n>\n> [File]\n\ntyped [File] and [Image]\n[Image]"
	for _, tc := range []struct {
		name  string
		files map[string]mediaTestFile
		want  string
		kind  channel.MsgType
	}{
		{
			name:  "quoted file fails, own image attaches",
			files: map[string]mediaTestFile{"own-image": {body: pngBytes}},
			want:  "> **Bob:**\n>\n> [File] (not attached: plan.pdf, DingTalk download failed)\n\ntyped [File] and [Image]\n<ref>",
			kind:  channel.MsgTypeImage,
		},
		{
			name:  "quoted file attaches, own image fails",
			files: map[string]mediaTestFile{"quoted-file": {body: pdfBytes}},
			want:  "> **Bob:**\n>\n> <ref>\n\ntyped [File] and [Image]\n[Image] (not attached: DingTalk download failed)",
			kind:  channel.MsgTypeFile,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMediaTestEnvWith(t, tc.files)
			msg, ok := inboundFromCallback(quotedFile("quoted-file"), "app-key")
			if !ok || msg.Text != body {
				t.Fatalf("body = %q, want %q", msg.Text, body)
			}
			inst, messageID, _ := mediaFixture()
			got := env.resolve(context.Background(), inst, messageID, msg)
			if len(got.MediaRefs) != 1 || got.MediaRefs[0].Type != tc.kind {
				t.Fatalf("refs = %+v", got.MediaRefs)
			}
			ref := got.MediaRefs[0]
			at := nthMarkerIndex(got.Text, ref.InlinePlaceholder, ref.InlineIndex)
			if at < 0 {
				t.Fatalf("surviving ref %+v addresses nothing in %q", ref, got.Text)
			}
			if replaced := got.Text[:at] + "<ref>" + got.Text[at+len(ref.InlinePlaceholder):]; replaced != tc.want {
				t.Fatalf("annotated body = %q, want %q", replaced, tc.want)
			}
			if notices := env.sentNotices(); len(notices) != 1 {
				t.Fatalf("notices = %q", notices)
			}
		})
	}
}

// An /issue turn's description is composed by locating the command line in the
// stored body, so the resolver leaves that body alone and only notifies.
func TestMediaResolver_IssueCommandBodyNotAnnotated(t *testing.T) {
	env := newMediaTestEnvWith(t, nil)
	inst, messageID, msg := mediaFixture(fileRes("missing", "plan.pdf"))
	msg.Text = "> [File]\n\n/issue t"
	msg.CommandText = "/issue t"
	got := env.resolve(context.Background(), inst, messageID, msg)
	if got.Text != msg.Text || len(got.MediaRefs) != 0 {
		t.Fatalf("issue body = %q, refs = %+v", got.Text, got.MediaRefs)
	}
	if notices := env.sentNotices(); len(notices) != 1 || !strings.Contains(notices[0], "plan.pdf: DingTalk download failed") {
		t.Fatalf("notices = %q", notices)
	}
}

func TestMediaResolver_FifthImageNotFetched(t *testing.T) {
	files := map[string]mediaTestFile{}
	var resources []dingtalkMediaResource
	for _, code := range []string{"c1", "c2", "c3", "c4", "c5"} {
		files[code] = mediaTestFile{body: pngBytes}
		resources = append(resources, imageRes(code))
	}
	env := newMediaTestEnvWith(t, files)
	inst, messageID, msg := mediaFixture(resources...)
	got := env.resolve(context.Background(), inst, messageID, msg)
	if len(got.MediaRefs) != maxImagesPerMessage || env.resolves.Load() != maxImagesPerMessage || env.ledger.count() != maxImagesPerMessage {
		t.Fatalf("refs/resolves/intents = %d/%d/%d, want 4 each", len(got.MediaRefs), env.resolves.Load(), env.ledger.count())
	}
	for _, code := range env.requestedCodes() {
		if code == "c5" {
			t.Fatal("the fifth image was requested")
		}
	}
	want := "[Image]\n\n[Image]\n\n[Image]\n\n[Image]\n\n[Image] (not attached: over the limit of 4 images per message)"
	if got.Text != want {
		t.Fatalf("text = %q, want %q", got.Text, want)
	}
	if notices := env.sentNotices(); len(notices) != 1 || notices[0] != "⚠️ Not passed to the agent:\n- Image: over the limit of 4 images per message" {
		t.Fatalf("notices = %q", notices)
	}
}

// A file never takes one of the four image slots.
func TestMediaResolver_ImageLimitCountsImagesOnly(t *testing.T) {
	files := map[string]mediaTestFile{"f": {body: pdfBytes}}
	resources := []dingtalkMediaResource{fileRes("f", "plan.pdf")}
	for _, code := range []string{"c1", "c2", "c3", "c4"} {
		files[code] = mediaTestFile{body: pngBytes}
		resources = append(resources, imageRes(code))
	}
	env := newMediaTestEnvWith(t, files)
	inst, messageID, msg := mediaFixture(resources...)
	got := env.resolve(context.Background(), inst, messageID, msg)
	if len(got.MediaRefs) != 5 || got.Text != msg.Text || got.MediaRefs[0].Type != channel.MsgTypeFile {
		t.Fatalf("refs = %+v, text = %q", got.MediaRefs, got.Text)
	}
}

func TestMediaResolver_OneLargeDownloadAtATime(t *testing.T) {
	for _, tc := range []struct {
		name      string
		resources []dingtalkMediaResource
		want      int
	}{
		{"files", []dingtalkMediaResource{fileRes("a", "a.bin"), fileRes("b", "b.bin"), videoRes("c")}, 1},
		{"images", []dingtalkMediaResource{imageRes("a"), imageRes("b"), imageRes("c"), imageRes("d")}, mediaFetchConcurrency},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]mediaTestFile{}
			for _, res := range tc.resources {
				files[res.Ref] = mediaTestFile{body: pngBytes, delay: 60 * time.Millisecond}
			}
			env := newMediaTestEnvWith(t, files)
			inst, messageID, msg := mediaFixture(tc.resources...)
			got := env.resolve(context.Background(), inst, messageID, msg)
			if len(got.MediaRefs) != len(tc.resources) {
				t.Fatalf("refs = %d, want %d", len(got.MediaRefs), len(tc.resources))
			}
			env.mu.Lock()
			defer env.mu.Unlock()
			if env.maxConcurrent != tc.want {
				t.Fatalf("concurrent downloads = %d, want %d", env.maxConcurrent, tc.want)
			}
		})
	}
}

// Downloads stop before the caller's deadline, so what did finish is returned
// while the Router can still bind it.
func TestMediaResolver_ReturnsBeforeRouterDeadline(t *testing.T) {
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{
		"image": {body: pngBytes},
		"slow":  {block: true},
	})
	env.resolver.reserve = time.Second
	inst, messageID, msg := mediaFixture(imageRes("image"), fileRes("slow", "slow.bin"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got := env.resolve(ctx, inst, messageID, msg)
	if ctx.Err() != nil {
		t.Fatal("resolver returned after the caller's deadline")
	}
	if len(got.MediaRefs) != 1 || got.MediaRefs[0].Type != channel.MsgTypeImage {
		t.Fatalf("refs = %+v, want the finished image", got.MediaRefs)
	}
	if want := "[Image]\n\n[File] (not attached: slow.bin, DingTalk download failed)"; got.Text != want {
		t.Fatalf("text = %q, want %q", got.Text, want)
	}
}

// DingTalk issues http:// download URLs. The signed query must only ever
// travel over TLS, unchanged.
func TestMediaResolver_UpgradesHTTPToHTTPS(t *testing.T) {
	const query = "Expires=1&OSSAccessKeyId=k&Signature=a%2Fb%2Bc%3D"
	for _, tc := range []struct {
		name string
		res  dingtalkMediaResource
		body []byte
	}{
		{"image", imageRes("code"), pngBytes},
		{"file", fileRes("code", "manual.pdf"), pdfBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMediaTestEnvWith(t, map[string]mediaTestFile{"code": {body: tc.body}})
			env.urlFor = func(code string) string {
				return "http://" + strings.TrimPrefix(env.fileHost.URL, "https://") + "/f/" + code + "?" + query
			}
			inst, messageID, msg := mediaFixture(tc.res)
			got := env.resolve(context.Background(), inst, messageID, msg)
			if len(got.MediaRefs) != 1 || !bytes.Equal(env.store.stored(got.MediaRefs[0].StorageKey), tc.body) {
				t.Fatalf("refs = %+v", got.MediaRefs)
			}
			env.mu.Lock()
			defer env.mu.Unlock()
			if !reflect.DeepEqual(env.queries, []string{query}) {
				t.Fatalf("TLS host saw queries %q, want exactly %q", env.queries, query)
			}
		})
	}
}

// When the HTTPS fetch fails there is no second attempt over plaintext.
func TestMediaResolver_NoPlaintextRetry(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  dingtalkMediaResource
	}{
		{"image", imageRes("code")},
		{"file", fileRes("code", "manual.pdf")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var plainHits atomic.Int32
			plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				plainHits.Add(1)
				_, _ = w.Write(pngBytes)
			}))
			defer plain.Close()
			env := newMediaTestEnvWith(t, nil)
			env.urlFor = func(code string) string { return plain.URL + "/f/" + code + "?Signature=supersecret" }
			inst, messageID, msg := mediaFixture(tc.res)
			got := env.resolve(context.Background(), inst, messageID, msg)
			if len(got.MediaRefs) != 0 || env.store.count() != 0 || !strings.Contains(got.Text, "DingTalk download failed") {
				t.Fatalf("refs = %+v, text = %q", got.MediaRefs, got.Text)
			}
			if plainHits.Load() != 0 {
				t.Fatalf("plaintext server served %d requests", plainHits.Load())
			}
			for _, notice := range env.sentNotices() {
				if strings.Contains(notice, "supersecret") {
					t.Fatalf("notice leaks the signed query: %q", notice)
				}
			}
		})
	}
}

func TestMediaResolver_Redirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write(pngBytes)
	}))
	defer target.Close()
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-http-same-origin":
			http.Redirect(w, r, "http://"+strings.TrimPrefix(server.URL, "https://")+"/image?token=supersecret", http.StatusFound)
		case "/to-http-cross-origin":
			http.Redirect(w, r, target.URL+"/image?token=supersecret", http.StatusFound)
		case "/to-https":
			http.Redirect(w, r, "/image", http.StatusFound)
		default:
			targetHits.Add(1)
			if got := r.Header.Get("Referer"); got != "" {
				t.Errorf("redirect leaked the signed URL through Referer: %q", got)
			}
			_, _ = w.Write(pngBytes)
		}
	}))
	defer server.Close()
	resolver := NewMediaResolver(nil, nil, nil, nil, nil).(*mediaResolver)
	resolver.fetch.Transport = server.Client().Transport

	for _, path := range []string{"/to-http-same-origin", "/to-http-cross-origin"} {
		_, _, err := resolver.fetchBytes(context.Background(), server.URL+path+"?token=supersecret", maxInboundFileBytes)
		if err == nil || !strings.Contains(err.Error(), "non-HTTPS") || strings.Contains(err.Error(), "supersecret") {
			t.Fatalf("%s: redirect error = %v", path, err)
		}
	}
	if targetHits.Load() != 0 {
		t.Fatalf("a non-HTTPS redirect target was requested %d times", targetHits.Load())
	}
	data, _, err := resolver.fetchBytes(context.Background(), server.URL+"/to-https?token=supersecret", maxInboundFileBytes)
	if err != nil || !bytes.Equal(data, pngBytes) || targetHits.Load() != 1 {
		t.Fatalf("https redirect: bytes=%d hits=%d err=%v", len(data), targetHits.Load(), err)
	}
}

func TestHTTPSDownloadURL(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"http://bucket.example.test/a/b.png?Expires=1&Signature=a%2Fb%2B", "https://bucket.example.test/a/b.png?Expires=1&Signature=a%2Fb%2B"},
		{"HTTP://bucket.example.test:8080/a%20b?x=%7E", "https://bucket.example.test:8080/a%20b?x=%7E"},
		{"https://bucket.example.test/a?x=1", "https://bucket.example.test/a?x=1"},
	} {
		if got, err := httpsDownloadURL(tc.in); err != nil || got != tc.want {
			t.Errorf("httpsDownloadURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{
		"ftp://bucket.example.test/a?token=supersecret",
		"//bucket.example.test/a?token=supersecret",
		"http://user:pass@bucket.example.test/a?token=supersecret",
		"http://bucket.example.test/a?token=supersecret#frag",
		"http:///a?token=supersecret",
		"/relative?token=supersecret",
	} {
		if got, err := httpsDownloadURL(in); err == nil || strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "bucket.example.test") {
			t.Errorf("httpsDownloadURL(%q) = %q, %v; want an error without the URL", in, got, err)
		}
	}
}

// pictureDownloadCode is rejected by the download API, so it is never sent.
func TestMediaResolver_PictureDownloadCodeNeverSent(t *testing.T) {
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{
		"<downloadCode-11>": {body: pngBytes},
		// <downloadCode-2> is deliberately missing: a failed download must not
		// fall back to the picture code either.
	})
	inst, messageID, _ := mediaFixture()
	for _, capture := range []string{"018-095730-picture", "003-095454-richText"} {
		msg, ok := inboundFromCallback(loadCapture(t, capture), "app-key")
		if !ok || !env.resolver.HasMedia(msg) {
			t.Fatalf("%s has no media", capture)
		}
		env.resolve(context.Background(), inst, messageID, msg)
	}
	if got := env.requestedCodes(); !reflect.DeepEqual(got, []string{"<downloadCode-11>", "<downloadCode-2>"}) {
		t.Fatalf("requested codes = %q", got)
	}

	cb := textCallback(convTypeP2P, false)
	cb.Msgtype = "picture"
	cb.Content = []byte(`{"pictureDownloadCode":"only-picture-code"}`)
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok || env.resolver.HasMedia(msg) || msg.Text != "[Image unavailable]" {
		t.Fatalf("picture with only pictureDownloadCode = %q, has media %v", msg.Text, env.resolver.HasMedia(msg))
	}
}

// A raw event written before kind and name existed, including the removed
// alt field, still resolves as an image.
func TestMediaResolver_LegacyRawEvent(t *testing.T) {
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{"c": {body: pngBytes}, "p": {body: jpegBytes}})
	inst, messageID, msg := mediaFixture()
	msg.Raw = []byte(`{"app_id":"a","media":[{"ref":"c","alt":"p","inline_index":1}]}`)
	msg.Text = "typed [Image]\n[Image]"
	if !env.resolver.HasMedia(msg) {
		t.Fatal("legacy raw event has no media")
	}
	got := env.resolve(context.Background(), inst, messageID, msg)
	if len(got.MediaRefs) != 1 {
		t.Fatalf("refs = %+v", got.MediaRefs)
	}
	ref := got.MediaRefs[0]
	if ref.Type != channel.MsgTypeImage || ref.MimeType != "image/png" || ref.Filename != "dingtalk-image-1.png" ||
		ref.InlinePlaceholder != "[Image]" || ref.InlineIndex != 1 {
		t.Fatalf("legacy ref = %+v", ref)
	}
	if got := env.requestedCodes(); !reflect.DeepEqual(got, []string{"c"}) {
		t.Fatalf("requested codes = %q, want only the primary reference", got)
	}
}

func TestMediaResolver_NoticeIsAsyncAndDrained(t *testing.T) {
	env := newMediaTestEnvWith(t, nil)
	inst, messageID, msg := mediaFixture(fileRes("missing", "plan.pdf"))
	msg.Source.ChatType = channel.ChatTypeGroup
	got := env.resolve(context.Background(), inst, messageID, msg)
	if len(got.MediaRefs) != 0 {
		t.Fatalf("refs = %+v", got.MediaRefs)
	}
	// sentNotices drains first: after it returns the group notice was sent.
	notices := env.sentNotices()
	if len(notices) != 1 || !strings.Contains(notices[0], "⚠️ Not passed to the agent:\n- plan.pdf: DingTalk download failed") {
		t.Fatalf("group notices = %q", notices)
	}
}

func TestMediaResolver_NotifyMediaAbandoned(t *testing.T) {
	for _, tc := range []struct {
		name string
		a    engine.MediaAbandonment
		want int
	}{
		{"resolver never ran", engine.MediaAbandonment{Cause: context.DeadlineExceeded}, 1},
		{"resolver ran and reported its own failures", engine.MediaAbandonment{Cause: context.DeadlineExceeded, Started: true}, 0},
		{"returned refs were dropped", engine.MediaAbandonment{Cause: context.DeadlineExceeded, Started: true, Dropped: []channel.MediaRef{{Filename: "plan.pdf"}}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newMediaTestEnvWith(t, nil)
			inst, _, msg := mediaFixture(fileRes("c", "plan.pdf"))
			env.resolver.NotifyMediaAbandoned(context.Background(), inst, msg, tc.a)
			notices := env.sentNotices()
			if len(notices) != tc.want || (tc.want == 1 && notices[0] != mediaAbandonedNotice) {
				t.Fatalf("notices = %q, want %d", notices, tc.want)
			}
		})
	}
}

// The Router finds the optional notice interfaces by type assertion.
func TestMediaResolver_ImplementsOptionalNoticeInterfaces(t *testing.T) {
	resolver := NewMediaResolver(nil, nil, nil, nil, nil)
	if _, ok := resolver.(engine.MediaAbandonNotifier); !ok {
		t.Fatal("resolver does not implement MediaAbandonNotifier")
	}
	if _, ok := resolver.(engine.MediaNoticeDrainer); !ok {
		t.Fatal("resolver does not implement MediaNoticeDrainer")
	}
}
