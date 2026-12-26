package agentsapiruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSelfHostedTaskAttachmentDelivery(t *testing.T) {
	png := testPNG(t, 3, 2)
	for _, source := range []string{"chat", "issue"} {
		for _, continued := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/continued=%t", source, continued), func(t *testing.T) {
				taskID := uuid.NewString()
				var files []attachment
				raw := map[string][]byte{}
				for _, f := range []struct {
					name, mime string
					data       []byte
				}{
					{"same.txt", "text/plain", []byte("901774")},
					{"same.txt", "text/plain", []byte("comment-only")},
					{"screen.png", "image/png", png},
					{"report.pdf", "application/pdf", []byte("%PDF-1.4\n")},
					{"archive.zip", "application/zip", nil},
					{"opaque.bin", "application/octet-stream", nil},
					{"huge.png", "image/png", nil},
				} {
					id := uuid.NewString()
					a := attachment{ID: id, Filename: f.name, ContentType: f.mime, SizeBytes: int64(len(f.data)), DownloadURL: "/storage/" + id}
					if f.data == nil {
						a.SizeBytes = 20 << 20
					} else {
						raw[a.DownloadURL] = f.data
					}
					files = append(files, a)
				}
				denied := uuid.NewString()
				var wire [][]byte
				var refreshed bool
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					path := r.URL.Path
					switch {
					case path == "/environments/env_a":
						fmt.Fprint(w, `{"id":"env_a","config":{"type":"self_hosted"}}`)
					case path == "/api/issues/issue":
						if r.Header.Get("Authorization") != "Bearer mat_current" {
							t.Error("wrong issue credential")
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"attachments": files})
					case path == "/api/attachments/"+denied:
						http.Error(w, "denied", http.StatusForbidden)
					case strings.HasPrefix(path, "/api/attachments/"):
						if r.Header.Get("Authorization") != "Bearer mat_current" {
							t.Error("wrong metadata credential")
						}
						for _, a := range files {
							if path == "/api/attachments/"+a.ID {
								_ = json.NewEncoder(w).Encode(a)
								return
							}
						}
						http.NotFound(w, r)
					case raw[path] != nil:
						if r.Header.Get("Authorization") != "Bearer mat_current" {
							t.Error("wrong download credential")
						}
						_, _ = w.Write(raw[path])
					case path == "/api/daemon/tasks/"+taskID+"/status":
						fmt.Fprint(w, `{"status":"running"}`)
					case r.Method == "GET" && path == "/sessions/original" && continued:
						fmt.Fprintf(w, `{"status":"idle","agent":{"id":"agent_a"},"environment_id":"env_a","metadata":{"multica_resources":"%x"}}`, sha256.Sum256([]byte("multica-agents-api-resources-v1\n")))
					case r.Method == "POST" && (path == "/sessions" && !continued || path == "/sessions/original" && continued):
						var req struct {
							Resources []json.RawMessage
							Env       map[string]string `json:"environment_variables"`
						}
						if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Resources) != 0 || req.Env["MULTICA_TOKEN"] != "mat_current" {
							t.Error("incorrect session resources or task credential")
						}
						refreshed = true
						fmt.Fprint(w, `{"id":"original"}`)
					case path == "/api/daemon/tasks/"+taskID+"/session":
						fmt.Fprint(w, "{}")
					case path == "/sessions/original/events" && r.Method == "POST":
						body, _ := io.ReadAll(r.Body)
						wire = append(wire, body)
						if !refreshed || r.Header.Get("Idempotency-Key") != "multica:"+taskID {
							t.Error("input sent before task environment or without its key")
						}
						if len(wire) == 1 {
							w.WriteHeader(503)
							return
						}
						fmt.Fprint(w, `{"data":[{"type":"user.message","id":"input"}]}`)
					default:
						t.Errorf("unexpected %s %s", r.Method, path)
						http.NotFound(w, r)
					}
				}))
				defer server.Close()
				api := &api{base: server.URL, client: server.Client(), token: "bridge"}
				b := &Bridge{remote: api, multica: api, cfg: Config{WorkspaceID: "ws", RunTimeout: time.Minute, SubmissionTimeout: time.Minute, PassTokenViaEnvironment: true, SaveState: func(context.Context, []byte) error { return nil }}, state: &journal{RuntimeID: "runtime"}}
				task := &claimedTask{ID: taskID, RuntimeID: "runtime", WorkspaceID: "ws", AuthToken: "mat_current", Agent: &claimedAgent{RuntimeConfig: json.RawMessage(`{"agent_id":"agent_a","environment_id":"env_a"}`)}}
				if continued {
					task.PriorSessionID = "original"
				}
				if source == "chat" {
					task.ChatSessionID = "chat"
					task.ChatAttachments = append(task.ChatAttachments, claimedAttachment{ID: denied, Filename: "denied.txt"})
					for _, a := range files {
						task.ChatAttachments = append(task.ChatAttachments, claimedAttachment{ID: a.ID, Filename: a.Filename})
					}
				} else {
					task.IssueID = "issue"
					task.TriggerCommentContent = "review attached files"
				}
				r, err := b.prepare(t.Context(), task)
				if err != nil {
					t.Fatal(err)
				}
				if len(r.Files) != 0 || len(r.Previews) != 4 || strings.Contains(r.Prompt, denied) {
					t.Fatal("incorrect originals or previews")
				}
				for _, a := range files {
					if !strings.Contains(r.Prompt, "multica attachment download "+a.ID+" -o ") || !strings.Contains(r.Prompt, "/"+taskID+"/"+a.ID+"\"") || !strings.Contains(r.Prompt, a.Filename) {
						t.Errorf("missing original %q", a.Filename)
					}
				}
				b.state.Runs = []*run{r}
				if err := b.stepRun(t.Context(), r); err == nil || r.Phase != "sending" || r.Continued != continued {
					t.Fatalf("unconfirmed input: phase %s, continued %v, error %v", r.Phase, r.Continued, err)
				}
				journal, err := json.Marshal(r)
				if err != nil || bytes.Contains(journal, []byte("mat_current")) || bytes.Contains(journal, []byte("/storage/")) {
					t.Fatal("unexpected persisted credential or storage URL")
				}
				var resumed run
				if err := json.Unmarshal(journal, &resumed); err != nil {
					t.Fatal(err)
				}
				if err := b.sendInput(t.Context(), &resumed); err != nil {
					t.Fatal(err)
				}
				if resumed.Phase != "running" || len(resumed.Previews) != 0 || len(wire) != 2 || !bytes.Equal(wire[0], wire[1]) {
					t.Fatal("acknowledgement or replay lost attachment state")
				}
				var body struct {
					Events []struct{ Content []steerContentBlock }
				}
				if err := json.Unmarshal(wire[1], &body); err != nil || len(body.Events) != 1 || len(body.Events[0].Content) != 5 {
					t.Fatal("invalid input blocks")
				}
				content := body.Events[0].Content
				if content[1].Type != "document" || string(content[1].Source.Data) != "901774" || string(content[2].Source.Data) != "comment-only" || content[3].Source.URL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png) || content[4].Source.MediaType != "application/pdf" {
					t.Fatal("incorrect inline content")
				}
			})
		}
	}
}

func TestSelfHostedSteerDeliversAllOriginalsAndFittingPreviews(t *testing.T) {
	task := uuid.NewString()
	var files []SteerAttachment
	for _, f := range []SteerAttachment{
		steerFile("readme.txt", "", []byte("steer-only")),
		steerFile("plot.png", "", testPNG(t, 2, 1)),
		steerFile("bad.png", "", []byte("invalid image")),
		steerFile("wide.png", "", testPNG(t, 8001, 1)),
		{Filename: "data.zip", ContentType: "application/zip", SizeBytes: 1000, Open: func(context.Context) (io.ReadCloser, error) {
			t.Fatal("opened a CLI-only original")
			return nil, nil
		}},
		steerFile("large-a.pdf", "", append([]byte("%PDF-"), bytes.Repeat([]byte("a"), 1800000)...)),
		steerFile("large-b.pdf", "", append([]byte("%PDF-"), bytes.Repeat([]byte("b"), 1800000)...)),
	} {
		f.ID = uuid.NewString()
		files = append(files, f)
	}
	inaccessible := uuid.NewString()
	c := steerTestClient(t, func(r *http.Request) (int, string) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agents-api/sessions/s":
			return 200, `{"id":"s","environment_id":"env"}`
		case "GET /v1/agents-api/environments/env":
			return 200, `{"id":"env","config":{"type":"self_hosted"}}`
		case "POST " + steerTestPath:
			raw, err := io.ReadAll(r.Body)
			var body struct {
				Events []struct{ Content []steerContentBlock }
			}
			if err != nil || len(raw) > maxSteerRequestBytes || json.Unmarshal(raw, &body) != nil || len(body.Events) != 1 {
				t.Fatal("invalid steer request")
			}
			blocks := body.Events[0].Content
			if len(blocks) != 4 || string(blocks[1].Source.Data) != "steer-only" || blocks[2].Type != "image" || blocks[3].Title != "large-a.pdf" {
				t.Fatalf("incorrect steer previews (%d blocks)", len(blocks))
			}
			for _, f := range files {
				if f.ID == inaccessible {
					continue
				}
				if !strings.Contains(blocks[0].Text, task+"/"+f.ID) || !strings.Contains(blocks[0].Text, f.Filename) {
					t.Fatalf("missing steer original %q", f.Filename)
				}
			}
			if strings.Contains(blocks[0].Text, inaccessible) || !strings.Contains(blocks[0].Text, "original unavailable") {
				t.Error("a storage-inaccessible original was offered for download")
			}
			for _, reason := range []string{"invalid image", "8001 x 1 px exceeds the 8000 px per-side limit", "unsupported media type", "message size limit"} {
				if !strings.Contains(blocks[0].Text, reason) {
					t.Errorf("missing preview reason %q", reason)
				}
			}
			return 200, steerPage(steerTestEcho)
		default:
			t.Fatalf("unexpected steer request %s", r.URL.Path)
			return 500, ""
		}
	})
	files = append(files, SteerAttachment{ID: inaccessible, Filename: "foreign.zip", ContentType: "application/zip"})
	if _, err := c.Send(t.Context(), "s", "primary", "turn", "msg", task, "", files...); err != nil {
		t.Fatal(err)
	}
}
