package agentsapiruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAttachFilesUsesCurrentAgentsAPIImageSource(t *testing.T) {
	raw := testPNG(t, 2, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/environments/env" {
			_, _ = w.Write([]byte(`{"id":"env","config":{"type":"cloud"}}`))
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/uploads/image" {
			t.Errorf("unexpected attachment request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(raw)
	}))
	defer server.Close()

	taskAPI := &api{base: server.URL, token: "multica-test", client: server.Client()}
	bridge := &Bridge{remote: taskAPI}
	current := &run{EnvironmentID: "env"}
	var prompt strings.Builder
	err := bridge.attachFiles(context.Background(), taskAPI, "Attachments", attachmentMountDir, []attachment{{
		Filename:    "image.png",
		ContentType: "image/png",
		SizeBytes:   int64(len(raw)),
		DownloadURL: "/uploads/image",
	}}, current, &prompt)
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Images) != 1 {
		t.Fatalf("got %d images, want 1", len(current.Images))
	}
	source := current.Images[0]
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
	if source["type"] != "url" || source["url"] != wantURL {
		t.Fatalf("unexpected image source: %#v", source)
	}
	if !strings.Contains(prompt.String(), "- image.png (image attached to this message)") {
		t.Fatalf("prompt does not describe the image: %q", prompt.String())
	}
}

func TestAttachFilesEnforcesAgentsAPIImageLimits(t *testing.T) {
	raw := testPNG(t, 2, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/environments/env" {
			_, _ = w.Write([]byte(`{"id":"env","config":{"type":"cloud"}}`))
			return
		}
		_, _ = w.Write(raw)
	}))
	defer server.Close()

	taskAPI := &api{base: server.URL, token: "multica-test", client: server.Client()}
	bridge := &Bridge{remote: taskAPI}
	current := &run{EnvironmentID: "env"}
	var prompt strings.Builder
	attachments := make([]attachment, 9)
	for i := range attachments {
		attachments[i] = attachment{
			Filename:    "image.png",
			ContentType: "image/png",
			SizeBytes:   int64(len(raw)),
			DownloadURL: "/uploads/image",
		}
	}
	if err := bridge.attachFiles(context.Background(), taskAPI, "Attachments", attachmentMountDir, attachments, current, &prompt); err != nil {
		t.Fatal(err)
	}
	if len(current.Images) != maxAttachmentImages {
		t.Fatalf("got %d images, want %d", len(current.Images), maxAttachmentImages)
	}
	if !strings.Contains(prompt.String(), "image-9.png (image count limit reached)") {
		t.Fatalf("prompt does not report the rejected image: %q", prompt.String())
	}
}

func TestSendInputMigratesLegacyImageSource(t *testing.T) {
	const encoded = "iVBORw0KGgo="
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/sessions/sess_a/events" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body struct {
			Events []struct {
				Content []struct {
					Type   string            `json:"type"`
					Source map[string]string `json:"source"`
				} `json:"content"`
			} `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(body.Events) != 1 || len(body.Events[0].Content) != 2 {
			t.Fatalf("unexpected message content: %#v", body)
		}
		source := body.Events[0].Content[1].Source
		if source["type"] != "url" || source["url"] != "data:image/png;base64,"+encoded {
			t.Errorf("unexpected image source: %#v", source)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"input","type":"user.message","session_thread_id":"thread_a"}]}`))
	}))
	defer server.Close()

	bridge := &Bridge{
		cfg: Config{SaveState: func(context.Context, []byte) error { return nil }},
		remote: &api{
			base:   server.URL,
			token:  "agents-test",
			client: server.Client(),
		},
		state: &journal{},
	}
	current := &run{
		TaskID:    "task-a",
		SessionID: "sess_a",
		Phase:     "sending",
		Prompt:    "look",
		Images: []map[string]string{{
			"type":       "base64",
			"media_type": "image/png",
			"data":       encoded,
		}},
	}
	if err := bridge.sendInput(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if current.Phase != "running" || current.Cursor != "input" {
		t.Fatalf("input was not acknowledged: phase=%s cursor=%s", current.Phase, current.Cursor)
	}
}

func TestAttachmentMountRequiresVerifiedCloudEnvironment(t *testing.T) {
	for _, typ := range []string{"cloud", "", "unknown"} {
		t.Run(typ, func(t *testing.T) {
			uploaded := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /environments/env":
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "env", "config": map[string]string{"type": typ}})
				case "GET /original":
					_, _ = w.Write([]byte("zip"))
				case "POST /files":
					uploaded = true
					_, _ = w.Write([]byte(`{"id":"file_a"}`))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			api := &api{base: server.URL, client: server.Client()}
			b := &Bridge{remote: api}
			r := &run{EnvironmentID: "env"}
			var p strings.Builder
			err := b.attachFiles(t.Context(), api, "Attachments", "/data/", []attachment{{Filename: "archive.zip", ContentType: "application/zip", SizeBytes: 3, DownloadURL: "/original"}}, r, &p)
			if typ != "cloud" {
				if err == nil || uploaded {
					t.Fatal("unknown environment allowed a file upload")
				}
				return
			}
			if err != nil || !uploaded || len(r.Files) != 1 || r.Files[0]["mount_path"] != "/data/archive.zip" || len(r.Previews) != 0 || strings.Contains(p.String(), "multica attachment download") {
				t.Fatalf("cloud attachment: %+v, %v", r.Files, err)
			}
		})
	}
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
