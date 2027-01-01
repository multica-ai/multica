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
		"omp result":       `{"content":[{"type":"text","text":"Read image file"},{"type":"image","data":"` + data + `","mimeType":"image/png"}],"details":{"fileSize":1}}`,
		"mcp block list":   `[{"type":"text","text":"Read image file"},{"type":"image","data":"` + data + `","mimeType":"image/png"}]`,
		"anthropic":        `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}},{"type":"text","text":"Read image file"}]`,
		"wrong media type": `[{"type":"image","data":"` + data + `","mimeType":"image/svg+xml"},{"type":"text","text":"Read image file"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			preview, truncated, ok := toolImagePreview(raw)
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

	preview, _, ok := toolImagePreview(`{"type":"image","data":"` + data + `","mimeType":"image/png"}`)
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
	preview, truncated, ok := toolImagePreview(raw)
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
	if _, truncated, ok := toolImagePreview(`[` + block + `,` + block + `]`); !ok || !truncated {
		t.Fatalf("second image: ok=%v truncated=%v", ok, truncated)
	}
	preview, truncated, ok := toolImagePreview(`[` + block + `,{"type":"text","text":"` + strings.Repeat("a", 9000) + `"}]`)
	if !ok || !truncated {
		t.Fatalf("long text: ok=%v truncated=%v", ok, truncated)
	}
	if blocks, _ := decodePreview(t, preview); len(blocks[1].Text) != toolOutputPreviewBudget {
		t.Fatalf("text kept %d bytes", len(blocks[1].Text))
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
		"large non-imag": `[{"type":"image","data":"` + strings.Repeat("aGVs", toolImagePreviewBudget) + `"}]`,
	} {
		if preview, _, ok := toolImagePreview(raw); ok {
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
	preview, truncated, ok := toolImagePreview(`[{"type":"image","data":"` + base64.StdEncoding.EncodeToString(buf.Bytes()) + `"}]`)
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

func BenchmarkToolImagePreview(b *testing.B) {
	raw := `{"content":[{"type":"image","data":"` + testPNG(b, 1568, 1000, true) + `","mimeType":"image/png"}]}`
	b.ReportAllocs()
	for b.Loop() {
		if _, _, ok := toolImagePreview(raw); !ok {
			b.Fatal("not an image")
		}
	}
}
