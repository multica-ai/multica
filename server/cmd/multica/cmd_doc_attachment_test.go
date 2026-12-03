package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func runDocAttachmentArgv(t *testing.T, server, dir string, args ...string) (string, string, error) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(binary, append([]string{"-test.run=^TestIssueAttachmentArgvProcess$", "--", "doc"}, args...)...)
	command.Dir = dir
	command.Env = append(os.Environ(), "MULTICA_TEST_ATTACHMENT_ARGV=1", "MULTICA_TEST_ATTACHMENT_SERVER="+server)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	return stdout.String(), stderr.String(), err
}

func TestDocCreateUploadsBeforeWritingAndRewritesLinks(t *testing.T) {
	var mu sync.Mutex
	var filenames []string
	var created map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/docs/attachments":
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			file.Close()
			filenames = append(filenames, header.Filename)
			kind := "application/pdf"
			if strings.HasSuffix(header.Filename, ".png") {
				kind = "image/png"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": fmt.Sprintf("file-%d", len(filenames)), "content_type": kind})
		case "/api/docs":
			_ = json.NewDecoder(r.Body).Decode(&created)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "11111111-1111-4111-8111-111111111111", "title": "Guide", "revision": 1})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	for _, name := range []string{"pic.png", "report,final.pdf"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, stderr, err := runDocAttachmentArgv(t, server.URL, dir, "create", "--title", "Guide", "--content", "Before\n\n![Diagram](./pic.png)\n\nAfter", "--attachment", "pic.png", "--attachment", "report,final.pdf")
	if err != nil {
		t.Fatalf("doc create: %v\n%s", err, stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(filenames, []string{"pic.png", "report,final.pdf"}) {
		t.Fatalf("uploads = %q", filenames)
	}
	content, _ := created["content"].(string)
	if !strings.Contains(content, "![Diagram](/api/attachments/file-1/download)") || !strings.Contains(content, "!file[report,final.pdf](/api/attachments/file-2/download)") || strings.Count(content, "file-1/download") != 1 {
		t.Fatalf("doc content = %q", content)
	}
	ids, _ := created["attachment_ids"].([]any)
	if len(ids) != 2 || ids[0] != "file-1" || ids[1] != "file-2" {
		t.Fatalf("adoption IDs = %v", ids)
	}
}

func TestDocInvalidLaterAttachmentMakesNoRequests(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mu.Lock(); requests++; mu.Unlock(); w.WriteHeader(500) }))
	defer server.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "first.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runDocAttachmentArgv(t, server.URL, dir, "create", "--title", "Guide", "--attachment", "first.txt", "--attachment", "missing.txt")
	if err == nil || !strings.Contains(stdout+stderr, "missing.txt") {
		t.Fatalf("invalid path result: %v %s %s", err, stdout, stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 0 {
		t.Fatalf("invalid local file caused %d requests", requests)
	}
}

func TestDocUpdateKeepsRevisionAndOwnedUploadsOnConflict(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprint(conflict), func(t *testing.T) {
			var mu sync.Mutex
			reads, uploads, writes := 0, 0, 0
			var body map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == "GET" && r.URL.Path == "/api/docs/"+id:
					reads++
					if r.URL.Query().Get("flush") != "true" {
						t.Error("attachment append did not flush current doc")
					}
					fmt.Fprint(w, `{"content":"Existing content","revision":7}`)
				case r.Method == "POST" && r.URL.Path == "/api/docs/"+id+"/attachments":
					uploads++
					fmt.Fprint(w, `{"id":"file-1","filename":"notes.txt","content_type":"text/plain","markdown_url":"/api/attachments/file-1/download"}`)
				case r.Method == "PATCH" && r.URL.Path == "/api/docs/"+id:
					writes++
					_ = json.NewDecoder(r.Body).Decode(&body)
					if conflict {
						w.WriteHeader(409)
						fmt.Fprint(w, `{"code":"doc_merge_conflict"}`)
						return
					}
					fmt.Fprintf(w, `{"id":%q,"title":"Guide","revision":8}`, id)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			_, stderr, err := runDocAttachmentArgv(t, server.URL, dir, "update", id, "--base-revision", "7", "--attachment", "notes.txt")
			if (err != nil) != conflict {
				t.Fatalf("update result %v: %s", err, stderr)
			}
			mu.Lock()
			defer mu.Unlock()
			if reads != 1 || uploads != 1 || writes != 1 {
				t.Fatalf("requests: read=%d upload=%d write=%d", reads, uploads, writes)
			}
			if body["base_revision"] != float64(7) || !strings.Contains(fmt.Sprint(body["content"]), "Existing content\n\n!file[notes.txt](/api/attachments/file-1/download)") {
				t.Fatalf("doc update body = %v", body)
			}
			if conflict && (!strings.Contains(stderr, "Files remain attached") || !strings.Contains(stderr, "/api/attachments/file-1/download")) {
				t.Fatalf("conflict lost upload recovery: %s", stderr)
			}
		})
	}
}

func TestDocAttachmentFlagsAreLiteralAndRepeatable(t *testing.T) {
	for _, cmd := range []*cobra.Command{docCreateCmd, docUpdateCmd} {
		flag := cmd.Flags().Lookup("attachment")
		if flag == nil {
			t.Errorf("doc %s has no --attachment flag", cmd.Name())
			continue
		}
		paths, ok := flag.Value.(pflag.SliceValue)
		if !ok {
			t.Fatalf("doc %s --attachment cannot hold repeated paths", cmd.Name())
		}
		previous := append([]string(nil), paths.GetSlice()...)
		changed := flag.Changed
		t.Cleanup(func() { _ = paths.Replace(previous); flag.Changed = changed })
		_ = paths.Replace(nil)
		if err := cmd.Flags().Parse([]string{"--attachment", "report,final.csv", "--attachment", "next.png"}); err != nil {
			t.Fatal(err)
		}
		if got := paths.GetSlice(); !slices.Equal(got, []string{"report,final.csv", "next.png"}) {
			t.Errorf("doc %s attachment paths = %q", cmd.Name(), got)
		}
	}
}
