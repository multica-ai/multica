package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func testPNG(t testing.TB, w, h int, noise bool) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(1, 1))
	for i := range img.Pix {
		switch {
		case i%4 == 3:
			img.Pix[i] = 0xff
		case noise:
			img.Pix[i] = byte(rng.IntN(256))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func decodePreview(t *testing.T, preview string) (blocks []toolContentBlock, cfg image.Config) {
	t.Helper()
	if err := json.Unmarshal([]byte(preview), &blocks); err != nil {
		t.Fatalf("preview is not a block list: %v", err)
	}
	source := blocks[0].Source
	if blocks[0].Type != "image" || source == nil || source.Type != "base64" {
		t.Fatalf("preview does not lead with an image block: %.120s", preview)
	}
	if len(source.Data) > toolImagePreviewBudget {
		t.Fatalf("image is %d base64 bytes, budget %d", len(source.Data), toolImagePreviewBudget)
	}
	raw, err := base64.StdEncoding.DecodeString(source.Data)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("stored image does not decode: %v", err)
	}
	if source.MediaType != "image/"+format {
		t.Fatalf("media type %q for %s bytes", source.MediaType, format)
	}
	return blocks, cfg
}

func TestToolImagePreviewShapes(t *testing.T) {
	t.Parallel()
	data := testPNG(t, 40, 30, false)
	for name, raw := range map[string]string{
		"omp result":       `{"content":[{"type":"text","text":"Read image file"},{"type":"image","data":"` + data + `","mimeType":"image/png"}]}`,
		"mcp block list":   `[{"type":"text","text":"Read image file"},{"type":"image","data":"` + data + `","mimeType":"image/png"}]`,
		"anthropic":        `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}},{"type":"text","text":"Read image file"}]`,
		"wrong media type": `[{"type":"image","data":"` + data + `","mimeType":"image/svg+xml"},{"type":"text","text":"Read image file"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			preview, truncated, ok := toolImagePreview(raw, maxToolImageAttempts)
			if !ok || truncated {
				t.Fatalf("ok=%v truncated=%v, want an image kept whole", ok, truncated)
			}
			blocks, _ := decodePreview(t, preview)
			if blocks[0].Source.Data != data {
				t.Fatal("an image within budget must be kept as it is")
			}
			if len(blocks) != 2 || blocks[1].Text != "Read image file" {
				t.Fatalf("text beside the image was lost: %+v", blocks[1:])
			}
		})
	}

	preview, _, ok := toolImagePreview(`{"type":"image","data":"`+data+`","mimeType":"image/png"}`, maxToolImageAttempts)
	if !ok {
		t.Fatal("single image block not recognised")
	}
	if blocks, _ := decodePreview(t, preview); len(blocks) != 1 {
		t.Fatalf("got %d blocks for a lone image", len(blocks))
	}
}

func TestToolImagePreviewReducesLargeImages(t *testing.T) {
	t.Parallel()
	// Noise is the worst case for the encoder, so this needs several steps.
	raw := `{"content":[{"type":"image","data":"` + testPNG(t, 1600, 1200, true) + `","mimeType":"image/png"}]}`
	preview, truncated, ok := toolImagePreview(raw, maxToolImageAttempts)
	if !ok || !truncated {
		t.Fatalf("ok=%v truncated=%v, want a reduced image", ok, truncated)
	}
	_, cfg := decodePreview(t, preview)
	if ratio := float64(cfg.Width) / float64(cfg.Height); ratio < 1.3 || ratio > 1.37 {
		t.Fatalf("reduced to %dx%d, aspect ratio changed", cfg.Width, cfg.Height)
	}
}

func TestToolImagePreviewDropsAreReported(t *testing.T) {
	t.Parallel()
	block := `{"type":"image","data":"` + testPNG(t, 8, 8, false) + `","mimeType":"image/png"}`
	if _, truncated, ok := toolImagePreview(`[`+block+`,`+block+`]`, maxToolImageAttempts); !ok || !truncated {
		t.Fatalf("second image: ok=%v truncated=%v", ok, truncated)
	}
	preview, truncated, ok := toolImagePreview(`[`+block+`,{"type":"text","text":"`+strings.Repeat("a", 9000)+`"}]`, maxToolImageAttempts)
	if !ok || !truncated {
		t.Fatalf("long text: ok=%v truncated=%v", ok, truncated)
	}
	if blocks, _ := decodePreview(t, preview); len(blocks[1].Text) != toolOutputPreviewBudget {
		t.Fatalf("text kept %d bytes", len(blocks[1].Text))
	}
}

func TestToolImagePreviewKeepsEverythingElseAsText(t *testing.T) {
	t.Parallel()
	preview, truncated, ok := toolImagePreview(`{"content":[{"type":"text","text":"Read image file"},`+
		`{"type":"image","data":"`+testPNG(t, 8, 8, false)+`"},{"type":"resource_link","uri":"file:///a"}],"details":{"fileSize":7}}`, maxToolImageAttempts)
	if !ok || truncated {
		t.Fatalf("ok=%v truncated=%v, want nothing left out", ok, truncated)
	}
	blocks, _ := decodePreview(t, preview)
	want := "Read image file\n" + `{"type":"resource_link","uri":"file:///a"}` + "\n" + `{"details":{"fileSize":7}}`
	if len(blocks) != 2 || blocks[1].Text != want {
		t.Fatalf("blocks after the image = %+v, want text %q", blocks[1:], want)
	}
}

func TestToolImagePreviewTriesLaterImages(t *testing.T) {
	t.Parallel()
	bad, good := `{"type":"image","data":"aGVsbG8="},`, `{"type":"image","data":"`+testPNG(t, 8, 8, false)+`"}`
	preview, truncated, ok := toolImagePreview(`[`+bad+good+`]`, maxToolImageAttempts)
	if !ok || !truncated {
		t.Fatalf("ok=%v truncated=%v, want the second image and a dropped first", ok, truncated)
	}
	decodePreview(t, preview)

	// Only so many over-budget images are tried, and none without attempts. An
	// image within the budget costs next to nothing and is still shown.
	broken := `{"type":"image","data":"` + strings.Repeat("aGVs", toolImagePreviewBudget) + `"},`
	large := `{"type":"image","data":"` + testPNG(t, 400, 300, true) + `"}`
	for name, tc := range map[string]struct {
		raw      string
		attempts int
		shown    bool
	}{
		"within the limit": {broken + large, 2, true},
		"past the limit":   {broken + broken + large, 2, false},
		"no attempts":      {large, 0, false},
		"small image":      {broken + good, 0, true},
	} {
		preview, truncated, ok := toolImagePreview(`[`+tc.raw+`]`, tc.attempts)
		if omitted := preview == `[{"type":"image","omitted":true}]`; !ok || !truncated || omitted == tc.shown {
			t.Errorf("%s: ok=%v truncated=%v preview=%.80s", name, ok, truncated, preview)
		}
	}
}

// A result small enough to keep as it is must still not hand the reader's
// browser a picture of tens of megapixels.
func TestToolImagePreviewOmitsSmallFileWithTooManyPixels(t *testing.T) {
	t.Parallel()
	var huge bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&huge, image.NewPaletted(image.Rect(0, 0, 6400, 6252), color.Palette{color.Black})); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(huge.Bytes())
	for name, block := range map[string]string{
		"anthropic": `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}}`,
		"mcp":       `{"type":"image","data":"` + data + `","mimeType":"image/png"}`,
	} {
		raw := `[` + block + `,{"type":"text","text":"Read image file"}]`
		if len(raw) > toolOutputPreviewBudget {
			t.Fatalf("result is %d bytes, want it within the text budget", len(raw))
		}
		for _, attempts := range []int{maxToolImageAttempts, 0} {
			preview, truncated, ok := toolImagePreview(raw, attempts)
			if want := `[{"type":"image","omitted":true},{"type":"text","text":"Read image file"}]`; !ok || !truncated || preview != want {
				t.Errorf("%s, %d attempts: ok=%v truncated=%v preview=%.120s", name, attempts, ok, truncated, preview)
			}
		}
	}
}

// Base64 beside the image must not fill the text budget ahead of the caption.
func TestToolImagePreviewDropsBinaryFields(t *testing.T) {
	t.Parallel()
	blob := strings.Repeat("aGVs", 5000)
	preview, truncated, ok := toolImagePreview(`{"content":[`+
		`{"type":"resource","resource":{"uri":"file:///a.pdf","mimeType":"application/pdf","blob":"`+blob+`"}},`+
		`{"type":"audio","mimeType":"audio/wav","data":"`+blob+`"},`+
		`{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"`+blob+`"}},`+
		`{"type":"image","data":"`+testPNG(t, 8, 8, false)+`"},`+
		`{"type":"text","text":"Read image file"}],`+
		`"details":{"id":12345678901234567890,"data":"kept","attachments":[{"mimeType":"image/png","data":"`+blob+`"}]}}`, maxToolImageAttempts)
	if !ok || !truncated {
		t.Fatalf("ok=%v truncated=%v, want the binary data reported as left out", ok, truncated)
	}
	blocks, _ := decodePreview(t, preview)
	want := strings.Join([]string{
		"Read image file",
		`{"resource":{"mimeType":"application/pdf","uri":"file:///a.pdf"},"type":"resource"}`,
		`{"mimeType":"audio/wav","type":"audio"}`,
		`{"source":{"media_type":"application/pdf","type":"base64"},"type":"document"}`,
		`{"details":{"attachments":[{"mimeType":"image/png"}],"data":"kept","id":12345678901234567890}}`,
	}, "\n")
	if len(blocks) != 2 || blocks[1].Text != want {
		t.Fatalf("text = %.600s\nwant %s", blocks[1].Text, want)
	}
}

// Base64 that cannot be previewed must not come back as 8 KB of cut text.
func TestToolImagePreviewOmitsWhatItCannotShow(t *testing.T) {
	t.Parallel()
	frame := image.NewPaletted(image.Rect(0, 0, 400, 400), color.Palette{color.Black, color.White})
	rng := rand.New(rand.NewPCG(1, 1))
	for i := range frame.Pix {
		frame.Pix[i] = byte(rng.IntN(2))
	}
	var animated bytes.Buffer
	if err := gif.EncodeAll(&animated, &gif.GIF{Image: []*image.Paletted{frame, frame, frame, frame}, Delay: []int{1, 1, 1, 1}}); err != nil {
		t.Fatal(err)
	}
	largeGIF := base64.StdEncoding.EncodeToString(animated.Bytes())
	if len(largeGIF) <= toolImagePreviewBudget {
		t.Fatalf("GIF is only %d bytes", len(largeGIF))
	}

	// 42 megapixels of one colour: few bytes, far too many pixels to display.
	var huge bytes.Buffer
	if err := png.Encode(&huge, image.NewPaletted(image.Rect(0, 0, 7000, 6000), color.Palette{color.Black})); err != nil {
		t.Fatal(err)
	}
	hugePNG := base64.StdEncoding.EncodeToString(huge.Bytes())
	if len(hugePNG) > toolImagePreviewBudget {
		t.Fatalf("PNG is %d bytes, over the image budget", len(hugePNG))
	}

	caption := "Read image file " + strings.Repeat("a", 4000)
	for name, data := range map[string]string{
		"GIF over budget":        largeGIF,
		"too many pixels":        hugePNG,
		"undecodable":            strings.Repeat("aGVs", toolImagePreviewBudget),
		"undecodable, in budget": strings.Repeat("aGVs", 3000),
	} {
		preview, truncated, ok := toolImagePreview(`{"content":[{"type":"text","text":"`+caption+`"},{"type":"image","data":"`+data+`"}]}`, maxToolImageAttempts)
		if !ok || !truncated {
			t.Errorf("%s: ok=%v truncated=%v", name, ok, truncated)
		}
		if want := `[{"type":"image","omitted":true},{"type":"text","text":"` + caption + `"}]`; preview != want {
			t.Errorf("%s: preview = %.120s", name, preview)
		}
	}
}

func TestToolImagePreviewLeavesOtherOutputAlone(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"empty":          "",
		"plain":          `the "image" build finished`,
		"json":           `{"kind":"image","tag":"v1"}`,
		"list":           `["image", 1]`,
		"text blocks":    `{"content":[{"type":"text","text":"\"image\""}]}`,
		"cut json":       `{"content":[{"type":"image","data":"iVBORw0K`,
		"not base64":     `[{"type":"image","data":"%%%"}]`,
		"not an image":   `[{"type":"image","data":"aGVsbG8="}]`,
		"image url":      `[{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}]`,
		"content string": `{"type":"note","content":"an \"image\""}`,
	} {
		if preview, _, ok := toolImagePreview(raw, maxToolImageAttempts); ok {
			t.Errorf("%s: treated as an image: %.80s", name, preview)
		}
	}
}

func TestToolImagePreviewSmallGIF(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := gif.Encode(&buf, image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	preview, truncated, ok := toolImagePreview(`[{"type":"image","data":"`+base64.StdEncoding.EncodeToString(buf.Bytes())+`"}]`, maxToolImageAttempts)
	if !ok || truncated {
		t.Fatalf("ok=%v truncated=%v", ok, truncated)
	}
	decodePreview(t, preview)
}

// The report path must carry the whole image: a clipped one cannot be parsed.
func TestExecuteAndDrain_ToolImageOutput(t *testing.T) {
	t.Parallel()
	d, rec := newTranscriptRecorder(t)
	messages := make(chan agent.Message, 1)
	messages <- agent.Message{
		Type: agent.MessageToolResult, Tool: "read",
		Output: `{"content":[{"type":"image","data":"` + testPNG(t, 800, 600, true) + `","mimeType":"image/png"}]}`,
	}
	close(messages)
	results := make(chan agent.Result, 1)
	results <- agent.Result{Status: "completed"}
	close(results)
	backend := sessionBackend{session: &agent.Session{Messages: messages, Result: results}}

	if _, _, err := d.executeAndDrain(context.Background(), backend, "p", agent.ExecOptions{},
		slog.Default(), "task-image-preview", "", new(atomic.Int32)); err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}
	reported := rec.snapshot()
	if len(reported) != 1 {
		t.Fatalf("reported %d messages, want 1", len(reported))
	}
	decodePreview(t, reported[0].Output)
	if reported[0].OutputTruncated == nil || !*reported[0].OutputTruncated {
		t.Fatal("a reduced image must be reported as truncated")
	}
}

// The drain loop reduces images while the backend keeps sending, and the end of
// a run waits only so long for it. Every step and the reply after a burst of
// screenshots still has to arrive, even when some images are given up for it.
// Not parallel: the wait is wall-clock time.
func TestExecuteAndDrain_LastMessageAfterLargeImages(t *testing.T) {
	d, rec := newTranscriptRecorder(t)
	const images = 8
	output := `{"content":[{"type":"text","text":"Read image file"},{"type":"image","data":"` + testPNG(t, 600, 400, true) + `"}]}`
	messages := make(chan agent.Message, 256) // as the backends size it
	for range images {
		messages <- agent.Message{Type: agent.MessageToolResult, Tool: "read", Output: output}
	}
	messages <- agent.Message{Type: agent.MessageText, Content: "Both pages match."}
	close(messages)
	results := make(chan agent.Result, 1)
	results <- agent.Result{Status: "completed"}
	close(results)
	backend := sessionBackend{session: &agent.Session{Messages: messages, Result: results}}

	if _, _, err := d.executeAndDrain(context.Background(), backend, "p", agent.ExecOptions{},
		slog.Default(), "task-large-images", "", new(atomic.Int32)); err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}
	reported := rec.snapshot()
	if len(reported) != images+1 {
		t.Fatalf("reported %d messages, want %d", len(reported), images+1)
	}
	decodePreview(t, reported[0].Output)
	for i, msg := range reported[:images] {
		var blocks []toolContentBlock
		if err := json.Unmarshal([]byte(msg.Output), &blocks); err != nil {
			t.Fatalf("image %d: %v", i, err)
		}
		if len(blocks) != 2 || blocks[0].Omitted == (blocks[0].Source != nil) || blocks[1].Text != "Read image file" {
			t.Fatalf("image %d is neither shown nor omitted with its text: %.120s", i, msg.Output)
		}
	}
	if last := reported[images]; last.Type != "text" || last.Content != "Both pages match." {
		t.Fatalf("last message = %s %q", last.Type, last.Content)
	}
}

// Once the loop has caught up, a new batch gets its images again: time spent on
// an earlier burst must not count against it.
func TestExecuteAndDrain_ImageTimeResetsWhenIdle(t *testing.T) {
	d, rec := newTranscriptRecorder(t)
	// Few bytes to read, many pixels to resize.
	img := image.NewRGBA(image.Rect(0, 0, 1600, 1200))
	rng := rand.New(rand.NewPCG(1, 1))
	for i := range img.Pix {
		if i%4 == 3 {
			img.Pix[i] = 0xff
		} else if i < 4*1600*20 {
			img.Pix[i] = byte(rng.IntN(256))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	picture := agent.Message{Type: agent.MessageToolResult, Tool: "read",
		Output: `[{"type":"image","data":"` + base64.StdEncoding.EncodeToString(buf.Bytes()) + `"}]`}

	messages := make(chan agent.Message, 256)
	results := make(chan agent.Result, 1)
	backend := sessionBackend{session: &agent.Session{Messages: messages, Result: results}}
	done := make(chan error, 1)
	const burst = 120
	for range burst {
		messages <- picture
	}
	messages <- agent.Message{Type: agent.MessageText, Content: "First batch."}
	go func() {
		_, _, err := d.executeAndDrain(context.Background(), backend, "p", agent.ExecOptions{},
			slog.Default(), "task-two-batches", "", new(atomic.Int32))
		done <- err
	}()
	deadline := time.Now().Add(time.Minute)
	for len(rec.snapshot()) < burst+1 {
		if time.Now().After(deadline) {
			t.Fatalf("first batch: %d of %d messages arrived", len(rec.snapshot()), burst+1)
		}
		time.Sleep(10 * time.Millisecond)
	}
	messages <- picture
	messages <- agent.Message{Type: agent.MessageStatus, Status: "running"}
	messages <- agent.Message{Type: agent.MessageStatus, Status: "running"}
	close(messages)
	results <- agent.Result{Status: "completed"}
	close(results)
	if err := <-done; err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}

	reported := rec.snapshot()
	if len(reported) != burst+2 {
		t.Fatalf("reported %d messages, want %d", len(reported), burst+2)
	}
	if !strings.Contains(reported[burst-1].Output, `"omitted":true`) {
		t.Skip("the first batch did not use up the image time on this machine")
	}
	decodePreview(t, reported[burst+1].Output)
}

func BenchmarkToolImagePreview(b *testing.B) {
	raw := `{"content":[{"type":"image","data":"` + testPNG(b, 1568, 1000, true) + `","mimeType":"image/png"}]}`
	b.ReportAllocs()
	for b.Loop() {
		if _, _, ok := toolImagePreview(raw, maxToolImageAttempts); !ok {
			b.Fatal("not an image")
		}
	}
}
