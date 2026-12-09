package daemon

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGoogleDriveRunArchives(t *testing.T) {
	outputDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(outputDir, "reports"), 0700); err != nil {
		t.Fatal(err)
	}
	const report = "url,visibility\nexample.test,10\n"
	if err := os.WriteFile(filepath.Join(outputDir, "reports", "seo.csv"), []byte(report), 0600); err != nil {
		t.Fatal(err)
	}
	output, err := os.OpenRoot(outputDir)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	var uploaded bytes.Buffer
	if err := packDriveOutputs(context.Background(), output, &uploaded); err != nil {
		t.Fatal(err)
	}
	// The server retains relative names and writes published artifacts under the
	// upstream run directory in the receiver's input archive.
	var downloaded bytes.Buffer
	writer := tar.NewWriter(&downloaded)
	reader := tar.NewReader(&uploaded)
	for {
		entry, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if entry.Name != protocol.GoogleDriveArchiveEnd {
			entry.Name = "upstream/producer/" + entry.Name
		}
		if err := writer.WriteHeader(entry); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(writer, reader); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	receiverDir := t.TempDir()
	receiver, err := os.OpenRoot(receiverDir)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	if err := unpackDriveInputs(receiver, &downloaded); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(receiverDir, "upstream", "producer", "reports", "seo.csv"))
	if err != nil || string(got) != report {
		t.Fatalf("received %q, %v", got, err)
	}
}

func TestGoogleDriveInputRejectsTraversalAndInterruptedStreams(t *testing.T) {
	for _, tc := range []struct {
		name        string
		path        string
		link        string
		interrupted bool
		checksum    string
	}{
		{name: "missing completion marker", path: "inputs/unpublished.csv", interrupted: true},
		{name: "parent traversal", path: "inputs/../../escape.csv"},
		{name: "absolute path", path: "/absolute.csv"},
		{name: "Windows reserved file", path: "inputs/CON.csv"},
		{name: "linked input", path: "inputs/linked.csv", link: "other.csv"},
		{name: "corrupted input", path: "inputs/corrupt.csv", checksum: strings.Repeat("0", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var archive bytes.Buffer
			writer := tar.NewWriter(&archive)
			header := tar.Header{Name: tc.path, Typeflag: tar.TypeReg}
			if tc.link != "" {
				header.Typeflag, header.Linkname = tar.TypeSymlink, tc.link
			}
			if tc.checksum != "" {
				header.PAXRecords = map[string]string{protocol.GoogleDriveSHA256: tc.checksum}
			}
			if err := writer.WriteHeader(&header); err != nil {
				t.Fatal(err)
			}
			if !tc.interrupted {
				if err := writer.WriteHeader(&tar.Header{Name: protocol.GoogleDriveArchiveEnd, Typeflag: tar.TypeReg}); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := unpackDriveInputs(root, &archive); err == nil {
				t.Fatal("invalid archive was accepted")
			}
		})
	}
}

func TestGoogleDriveOutputRejectsLinkedFiles(t *testing.T) {
	target := filepath.Join(t.TempDir(), "outside-output.txt")
	if err := os.WriteFile(target, []byte("outside the output directory"), 0600); err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	if err := os.Symlink(target, filepath.Join(output, "linked.txt")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("creating symbolic links requires a suitable Windows test environment: %v", err)
		}
		t.Fatal(err)
	}
	root, err := os.OpenRoot(output)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := packDriveOutputs(t.Context(), root, io.Discard); err == nil {
		t.Fatal("a symbolic link escaped the output boundary")
	}
}

func TestGoogleDrivePreparesInputsBeforeTaskStarts(t *testing.T) {
	for _, tc := range []struct {
		name      string
		available bool
	}{
		{name: "inputs on disk", available: true},
		{name: "download rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const brief = "Check the crawl metrics."
			const input = "inputs/brief.txt"
			root := t.TempDir()
			task := Task{
				ID: uuid.NewString(), WorkspaceID: "seo-workspace", RuntimeID: "runtime-a",
				IssueID: "audit-issue", AgentID: "researcher",
				Agent:            &AgentData{ID: "researcher", Name: "Researcher"},
				ProjectResources: []ProjectResourceData{{ResourceType: "google_drive_folder"}},
			}
			workDir := filepath.Join(execenv.PredictRootDir(execenv.RootDirParams{
				WorkspacesRoot: root, WorkspaceID: task.WorkspaceID, TaskID: task.ID,
			}), "workdir")
			var archive bytes.Buffer
			writer := tar.NewWriter(&archive)
			if err := writer.WriteHeader(&tar.Header{Name: input, Mode: 0600, Size: int64(len(brief))}); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(writer, brief); err != nil {
				t.Fatal(err)
			}
			if err := writer.WriteHeader(&tar.Header{Name: protocol.GoogleDriveArchiveEnd, Mode: 0600}); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			var prepared, started atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/google-drive/inputs"):
					prepared.Store(true)
					if !tc.available {
						http.Error(w, "Drive is unavailable", http.StatusBadGateway)
						return
					}
					_, _ = w.Write(archive.Bytes())
				case strings.HasSuffix(r.URL.Path, "/start"):
					started.Store(true)
					got, err := os.ReadFile(filepath.Join(workDir, driveRunDirectory(task), input))
					if err != nil || string(got) != brief {
						t.Errorf("agent started without prepared input: %q, %v", got, err)
					}
					_, _ = io.WriteString(w, "{}")
				default:
					_, _ = io.WriteString(w, "{}")
				}
			}))
			t.Cleanup(server.Close)
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			d := &Daemon{
				client: NewClient(server.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex: map[string]Runtime{"runtime-a": {ID: "runtime-a", Provider: "claude"}},
				cfg: Config{
					WorkspacesRoot: root,
					Agents:         map[string]AgentEntry{"claude": {Path: filepath.Join(t.TempDir(), "missing-claude")}},
				},
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			_, err := d.runTask(ctx, task, "claude", 0, logger)
			if !prepared.Load() || started.Load() != tc.available {
				t.Fatalf("prepared = %v, started = %v, task error = %v", prepared.Load(), started.Load(), err)
			}
			if !tc.available && (err == nil || !strings.Contains(err.Error(), "prepare Google Drive files")) {
				t.Fatalf("download error was not reported during preparation: %v", err)
			}
		})
	}
}

func TestGoogleDrivePublishesBeforeReportingCompletion(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   []string
	}{
		{name: "published", status: http.StatusOK, want: []string{"publish", "complete"}},
		{name: "failed", status: http.StatusBadRequest, want: []string{"publish", "publication-failure", "complete"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const report = "url,status\nexample.test,200\n"
			workDir := t.TempDir()
			task := Task{
				ID: uuid.NewString(), WorkspaceID: "seo-workspace", RuntimeID: "runtime-a",
				IssueID: "audit-issue", Agent: &AgentData{Name: "Researcher"},
				ProjectResources: []ProjectResourceData{{ResourceType: "google_drive_folder"}},
			}
			output := filepath.Join(workDir, driveRunDirectory(task), "output")
			if err := os.MkdirAll(output, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(output, "report.csv"), []byte(report), 0600); err != nil {
				t.Fatal(err)
			}
			events := make(chan string, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/google-drive/publication"):
					reader := tar.NewReader(r.Body)
					header, err := reader.Next()
					if err != nil || header.Name != "report.csv" {
						t.Errorf("publication archive had an unexpected entry: %v, %v", header, err)
					} else if got, err := io.ReadAll(reader); err != nil || string(got) != report {
						t.Errorf("publication archive received %q, %v", got, err)
					}
					events <- "publish"
					w.WriteHeader(tc.status)
				case strings.HasSuffix(r.URL.Path, "/google-drive/publication-failure"):
					events <- "publication-failure"
				case strings.HasSuffix(r.URL.Path, "/status"):
					_, _ = io.WriteString(w, `{"status":"running"}`)
					return
				case strings.HasSuffix(r.URL.Path, "/complete"):
					events <- "complete"
				}
				_, _ = io.WriteString(w, "{}")
			}))
			t.Cleanup(server.Close)
			d := &Daemon{
				client: NewClient(server.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex:       map[string]Runtime{"runtime-a": {ID: "runtime-a", Provider: "claude"}},
				cancelPollInterval: time.Hour,
				runner: taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
					return TaskResult{Status: "completed", WorkDir: workDir}, nil
				}),
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			d.handleTask(ctx, task, newTestTaskSlot(0))
			got := make([]string, 0, len(events))
			for len(events) > 0 {
				got = append(got, <-events)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("callbacks in order = %v, want %v", got, tc.want)
			}
		})
	}
}
