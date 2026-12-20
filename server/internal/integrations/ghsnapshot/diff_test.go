package ghsnapshot

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	diffTestPR         = "/repos/o/r/pulls/5"
	diffTestFiles      = diffTestPR + "/files"
	diffTestPermission = "/repos/o/r/collaborators/viewer/permission"
)

func diffTestRequest(page int) DiffRequest {
	return DiffRequest{InstallationID: 1, Owner: "o", Repo: "r", Number: 5, HeadSHA: "head", Page: page}
}

func diffTestSource(visibility string, changedFiles int) diffSource {
	var source diffSource
	source.Base.SHA, source.Base.Ref = "base", "main"
	source.Base.Repo.FullName, source.Base.Repo.Visibility = "o/r", visibility
	source.Head.SHA, source.Head.Ref = "head", "feature"
	source.Head.Repo.FullName = "external/fork"
	source.ChangedFiles = changedFiles
	return source
}

func TestDiffPublicPagination(t *testing.T) {
	file := DiffFile{Filename: "new.go", PreviousFilename: "old.go", Status: "renamed", Additions: 2, Deletions: 1}
	oversize := file
	oversize.Patch = strings.Repeat("x", maxPatchBytes+1)
	small := DiffFile{Filename: "small.go", Status: "modified", Additions: 1, Patch: "@@ -0,0 +1 @@\n+package sample"}
	srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case diffTestPR:
			_ = json.NewEncoder(w).Encode(diffTestSource("public", 21))
		case diffTestFiles:
			if r.URL.Query().Get("per_page") != "20" {
				t.Errorf("unexpected page size: %s", r.URL.RawQuery)
			}
			switch r.URL.Query().Get("page") {
			case "1":
				_ = json.NewEncoder(w).Encode([]DiffFile{oversize})
			case "2":
				_ = json.NewEncoder(w).Encode([]DiffFile{small})
			default:
				t.Errorf("unexpected page: %s", r.URL.RawQuery)
				http.NotFound(w, r)
			}
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	t.Cleanup(srv.Close)
	manager := &Manager{client: newTestClient(t, srv.URL)}

	first, err := manager.PullRequestFiles(t.Context(), diffTestRequest(1))
	wantFirst := DiffPage{
		BaseSHA: "base", BaseRef: "main", HeadSHA: "head", HeadRef: "feature",
		Files: []DiffFile{file}, NextPage: 2,
	}
	if err != nil || !reflect.DeepEqual(first, wantFirst) {
		t.Fatalf("first page = %+v, error = %v", first, err)
	}

	req := diffTestRequest(first.NextPage)
	req.BaseSHA = first.BaseSHA
	second, err := manager.PullRequestFiles(t.Context(), req)
	wantSecond := wantFirst
	wantSecond.Files, wantSecond.NextPage = []DiffFile{small}, 0
	if err != nil || !reflect.DeepEqual(second, wantSecond) {
		t.Fatalf("second page = %+v, error = %v", second, err)
	}
}

func TestDiffPrivateAccess(t *testing.T) {
	for _, test := range []struct {
		name       string
		viewerID   int64
		grant      string
		wantAccess bool
	}{
		{name: "unlinked viewer"},
		{name: "missing permission", viewerID: 42, grant: `{"user":{"id":42}}`},
		{name: "mismatched identity", viewerID: 42, grant: `{"permission":"read","user":{"id":43}}`},
		{name: "matching read permission", viewerID: 42, grant: `{"permission":"read","user":{"id":42}}`, wantAccess: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var grantChecked atomic.Bool
			srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case diffTestPR:
					_ = json.NewEncoder(w).Encode(diffTestSource("private", 1))
				case diffTestPermission:
					grantChecked.Store(true)
					_, _ = w.Write([]byte(test.grant))
				case diffTestFiles:
					if !test.wantAccess || !grantChecked.Load() {
						t.Error("files requested without verified access")
					}
					_ = json.NewEncoder(w).Encode([]DiffFile{{Filename: "private.go"}})
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			t.Cleanup(srv.Close)
			manager := &Manager{client: newTestClient(t, srv.URL)}
			req := diffTestRequest(1)
			req.ViewerID, req.ViewerLogin = test.viewerID, "viewer"

			page, err := manager.PullRequestFiles(t.Context(), req)
			if test.wantAccess {
				if err != nil || len(page.Files) != 1 || page.Files[0].Filename != "private.go" {
					t.Fatalf("page = %+v, error = %v", page, err)
				}
			} else if !errors.Is(err, ErrDiffAccess) || len(page.Files) != 0 {
				t.Fatalf("page = %+v, error = %v, want ErrDiffAccess with no files", page, err)
			}
			if grantChecked.Load() != (test.viewerID != 0) {
				t.Errorf("permission checked = %v for viewer %d", grantChecked.Load(), test.viewerID)
			}
		})
	}
}

func TestDiffDiscardsPageOnRevisionChange(t *testing.T) {
	for _, revision := range []string{"head", "base"} {
		t.Run(revision, func(t *testing.T) {
			var filesRead atomic.Bool
			srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case diffTestPR:
					source := diffTestSource("public", 1)
					if filesRead.Load() {
						if revision == "head" {
							source.Head.SHA = "new-head"
						} else {
							source.Base.SHA = "new-base"
						}
					}
					_ = json.NewEncoder(w).Encode(source)
				case diffTestFiles:
					filesRead.Store(true)
					_ = json.NewEncoder(w).Encode([]DiffFile{{Filename: "changed.go"}})
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			t.Cleanup(srv.Close)
			manager := &Manager{client: newTestClient(t, srv.URL)}
			page, err := manager.PullRequestFiles(t.Context(), diffTestRequest(1))
			if !filesRead.Load() || !errors.Is(err, ErrDiffChanged) || len(page.Files) != 0 {
				t.Fatalf("files read = %v, page = %+v, error = %v, want discarded page", filesRead.Load(), page, err)
			}
		})
	}
}

func TestDiffLastPageLimit(t *testing.T) {
	srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case diffTestPR:
			_ = json.NewEncoder(w).Encode(diffTestSource("public", 3001))
		case diffTestFiles:
			if r.URL.Query().Get("page") != "150" {
				t.Errorf("unexpected page: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode([]DiffFile{{Filename: "last.go"}})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	t.Cleanup(srv.Close)
	manager := &Manager{client: newTestClient(t, srv.URL)}
	page, err := manager.PullRequestFiles(t.Context(), diffTestRequest(MaxDiffPage))
	if err != nil || !page.Truncated || page.NextPage != 0 || len(page.Files) != 1 {
		t.Fatalf("page = %+v, error = %v, want truncated last page", page, err)
	}
}
