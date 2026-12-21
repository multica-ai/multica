package agentsapiruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func steerFile(name, mime string, data []byte) SteerAttachment {
	return SteerAttachment{
		Filename: name, ContentType: mime, SizeBytes: int64(len(data)),
		Open: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(data)), nil
		},
	}
}

func cloudSteerMediaClient(t *testing.T, serve func(*http.Request) (int, string)) *SteerClient {
	t.Helper()
	return steerTestClient(t, func(r *http.Request) (int, string) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agents-api/sessions/s":
			return 200, `{"id":"s","environment_id":"env"}`
		case "GET /v1/agents-api/environments/env":
			return 200, `{"id":"env","config":{"type":"cloud"}}`
		default:
			return serve(r)
		}
	})
}

func TestSteerMediaWireFormatAndOrder(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var jpg, gifData bytes.Buffer
	if err := jpeg.Encode(&jpg, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifData, img, nil); err != nil {
		t.Fatal(err)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRjAAAABXRUJQVlA4ICQAAABQAQCdASoBAAEAAUAmJQBOgC6gAP77LkvF3YjjJ4dVU9ffoAA=")
	if err != nil {
		t.Fatal(err)
	}
	const pdf = "%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n" +
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n" +
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 10 10] /Resources << >> >>\nendobj\n" +
		"xref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \n" +
		"trailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n201\n%%EOF\n"
	var files []SteerAttachment
	var want []map[string]any
	for _, f := range []struct {
		name, declared, mime string
		data                 []byte
	}{
		{"notes.log", "text/plain; charset=utf-8", "text/plain", []byte("résumé\n")},
		{"preview.unusual", "IMAGE/PNG", "image/png", testPNG(t, 2, 2)},
		{"README.MD", "text/plain", "text/markdown", []byte("# résumé")},
		{"photo.jpeg", "", "image/jpeg", jpg.Bytes()},
		{"costs.csv", "text/plain; charset=utf-8", "text/csv", []byte("item,cost\na,1")},
		{"pixel.webp", "application/octet-stream", "image/webp", webp},
		{"report.bin", "application/pdf", "application/pdf", []byte(pdf)},
		{"pixel.png", "image/gif", "image/gif", gifData.Bytes()},
	} {
		files = append(files, steerFile(f.name, f.declared, f.data))
		encoded := base64.StdEncoding.EncodeToString(f.data)
		if strings.HasPrefix(f.mime, "image/") {
			want = append(want, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "data:" + f.mime + ";base64," + encoded}})
		} else {
			want = append(want, map[string]any{"type": "document", "title": f.name, "source": map[string]any{"type": "base64", "media_type": f.mime, "data": encoded}})
		}
	}
	for _, text := range []string{"", "  read these 📎\n"} {
		expected := want
		if text != "" {
			expected = append([]map[string]any{{"type": "text", "text": text}}, want...)
		}
		var first []byte
		c := cloudSteerMediaClient(t, func(r *http.Request) (int, string) {
			if r.Method != "POST" || r.URL.RequestURI() != steerTestPath || r.Header.Get("Idempotency-Key") != "multica:steer:msg" || r.GetBody != nil {
				t.Fatalf("unexpected media request %s %v", r.Method, r.URL)
			}
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			var req struct {
				Events []struct {
					Content []map[string]any `json:"content"`
				} `json:"events"`
			}
			if err := json.Unmarshal(raw, &req); err != nil || len(req.Events) != 1 || !reflect.DeepEqual(req.Events[0].Content, expected) {
				t.Fatalf("unexpected native media blocks: %s", raw)
			}
			if first != nil && !bytes.Equal(first, raw) {
				t.Fatal("identical attachments changed the request bytes")
			}
			first = raw
			return 200, steerPage(steerTestEcho)
		})
		for range 2 {
			if id, err := c.Send(t.Context(), "s", "primary", "turn", "msg", "task", text, files...); err != nil || id != "input" {
				t.Fatalf("send = %q, %v", id, err)
			}
		}
	}
}

func TestSteerMediaPreflightRejectsWholeBatch(t *testing.T) {
	c := cloudSteerMediaClient(t, func(*http.Request) (int, string) { t.Fatal("unexpected HTTP"); return 500, "" })
	file := func(name, mime string, size int64) SteerAttachment {
		return SteerAttachment{Filename: name, ContentType: mime, SizeBytes: size, Open: func(context.Context) (io.ReadCloser, error) {
			t.Fatal("opened an attachment before checking all metadata")
			return nil, nil
		}}
	}
	repeat := func(n int, a SteerAttachment) []SteerAttachment {
		files := make([]SteerAttachment, n)
		for i := range files {
			files[i] = a
		}
		return files
	}
	for _, tc := range []struct {
		name string
		bad  []SteerAttachment
	}{
		{"unsupported despite suffix", []SteerAttachment{file("looks.txt", "application/zip", 12)}},
		{"untyped with unknown suffix", []SteerAttachment{file("file.bin", "application/octet-stream", 12)}},
		{"missing opener", []SteerAttachment{{Filename: "absent.txt", SizeBytes: 1}}},
		{"empty", []SteerAttachment{file("empty.txt", "", 0)}},
		{"negative size", []SteerAttachment{file("bad.pdf", "", -1)}},
		{"image count", repeat(9, file("a.png", "", 1))},
		{"image batch size", repeat(2, file("a.png", "", (1<<20)+1))},
		{"single image size", []SteerAttachment{file("a.png", "", (2<<20)+1)}},
		{"document size", []SteerAttachment{file("a.pdf", "", (2<<20)+1)}},
		{"text document size", []SteerAttachment{file("a.csv", "", (256<<10)+4)}},
		{"document count", repeat(65, file("a.txt", "", 1))},
		{"document aggregate", repeat(3, file("a.pdf", "", 1500000))},
		{"base64 exceeds JSON limit", repeat(2, file("a.pdf", "", 1600000))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := append([]SteerAttachment{file("first.png", "image/png", 1)}, tc.bad...)
			if id, err := c.Send(t.Context(), "s", "primary", "turn", "msg", "task", "text", files...); id != "" || !IsSteerRejected(err) {
				t.Fatalf("invalid batch = %q, %v", id, err)
			}
		})
	}
}

type steerTestStream struct {
	io.Reader
	closed bool
}

func (s *steerTestStream) Close() error { s.closed = true; return nil }

func TestSteerMediaVerifiesBytesBeforePOST(t *testing.T) {
	c := cloudSteerMediaClient(t, func(*http.Request) (int, string) { t.Fatal("unexpected HTTP"); return 500, "" })
	png := testPNG(t, 2, 2)
	for _, tc := range []struct {
		name, mime string
		data       []byte
		delta      int64
	}{
		{"short", "text/plain", []byte("ab"), 1},
		{"long", "text/plain", []byte("abcd"), -2},
		{"mislabeled PNG", "image/jpeg", png, 0},
		{"invalid image", "image/webp", []byte("not webp"), 0},
		{"dimensions", "image/png", testPNG(t, 8001, 1), 0},
		{"invalid PDF", "application/pdf", []byte("not pdf"), 0},
		{"invalid UTF-8", "text/csv", []byte{0xff}, 0},
		{"NUL", "text/plain", []byte{'a', 0, 'b'}, 0},
		{"text exceeds decoded limit without BOM", "text/markdown", bytes.Repeat([]byte{'m'}, (256<<10)+1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bytes.NewReader(tc.data)
			stream := &steerTestStream{Reader: reader}
			a := SteerAttachment{ContentType: tc.mime, SizeBytes: int64(len(tc.data)) + tc.delta, Open: func(context.Context) (io.ReadCloser, error) {
				return stream, nil
			}}
			id, err := c.Send(t.Context(), "s", "primary", "turn", "msg", "task", "text", steerFile("valid.txt", "", []byte("first")), a)
			if id != "" || !IsSteerRejected(err) || !stream.closed || int64(len(tc.data)-reader.Len()) > a.SizeBytes+1 {
				t.Fatalf("invalid bytes = %q, %v; closed %v, unread %d", id, err, stream.closed, reader.Len())
			}
		})
	}
	for _, open := range []func(context.Context) (io.ReadCloser, error){
		func(context.Context) (io.ReadCloser, error) { return nil, errors.New("private storage detail") },
		func(context.Context) (io.ReadCloser, error) { return nil, nil },
	} {
		a := SteerAttachment{Filename: "gone.txt", SizeBytes: 1, Open: open}
		if _, err := c.Send(t.Context(), "s", "primary", "turn", "msg", "task", "", a); !IsSteerRejected(err) || strings.Contains(err.Error(), "private storage detail") {
			t.Fatalf("missing stream = %v", err)
		}
	}
}

func TestSteerMediaExactRequestLimit(t *testing.T) {
	// The title and text both require JSON escaping; the attachment needs base64 padding.
	a := steerFile("A&B.txt", "text/plain", []byte("p"))
	text := "\n<&"
	var sizes []int
	c := cloudSteerMediaClient(t, func(r *http.Request) (int, string) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, len(raw))
		return 200, steerPage(steerTestEcho)
	})
	send := func(text string) error {
		_, err := c.Send(t.Context(), "s", "primary", "turn", "msg", "task", text, a)
		return err
	}
	if err := send(text); err != nil {
		t.Fatal(err)
	}
	const capBytes = 4 << 20
	atLimit := text + strings.Repeat("x", capBytes-sizes[0])
	if err := send(atLimit); err != nil || sizes[1] != capBytes {
		t.Fatalf("exact limit: %v, sizes %v", err, sizes)
	}
	for _, over := range []string{atLimit + "x", strings.Repeat("<", capBytes/5), strings.Repeat("x", capBytes+1)} {
		if err := send(over); !IsSteerRejected(err) || len(sizes) != 2 {
			t.Fatalf("oversized wire request: %v, sizes %v", err, sizes)
		}
	}
}

func TestSteerTextDocumentAllowsBOMAtLimit(t *testing.T) {
	data := append([]byte("\xef\xbb\xbf"), bytes.Repeat([]byte{'x'}, 256<<10)...)
	a := steerFile("a.md", "text/markdown", data)
	body, err := steerBody(t.Context(), "primary", "turn", "msg", "", []SteerAttachment{a})
	if err != nil || !bytes.Contains(body, []byte(base64.StdEncoding.EncodeToString(data))) {
		t.Fatalf("UTF-8 BOM document at decoded byte limit: %v", err)
	}
}
