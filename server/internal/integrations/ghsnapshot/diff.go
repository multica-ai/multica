package ghsnapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// GitHub serves at most 3,000 files. Keep each request small since the REST
// endpoint bundles patches with file metadata.
const (
	diffPageSize  = 20
	MaxDiffPage   = 3000 / diffPageSize
	maxPatchBytes = 256 << 10
)

var (
	ErrDiffAccess  = errors.New("repository access required")
	ErrDiffChanged = errors.New("pull request changed")
)

type DiffFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename,omitempty"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Patch            string `json:"patch,omitempty"`
}

type DiffPage struct {
	BaseSHA   string     `json:"base_sha"`
	BaseRef   string     `json:"base_ref"`
	HeadSHA   string     `json:"head_sha"`
	HeadRef   string     `json:"head_ref"`
	Files     []DiffFile `json:"files"`
	NextPage  int        `json:"next_page,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
}

type DiffRequest struct {
	InstallationID   int64
	Owner, Repo      string
	Number           int32
	HeadSHA, BaseSHA string
	Page             int
	ViewerID         int64
	ViewerLogin      string
}

type diffRef struct {
	SHA  string `json:"sha"`
	Ref  string `json:"ref"`
	Repo struct {
		Visibility string `json:"visibility"`
		FullName   string `json:"full_name"`
	} `json:"repo"`
}

type diffSource struct {
	Base         diffRef `json:"base"`
	Head         diffRef `json:"head"`
	ChangedFiles int     `json:"changed_files"`
}

// PullRequestFiles uses only the installation and PR resolved by the issue
// handler. The installation's access alone does not authorize a viewer.
func (m *Manager) PullRequestFiles(ctx context.Context, req DiffRequest) (DiffPage, error) {
	repo := "/repos/" + url.PathEscape(req.Owner) + "/" + url.PathEscape(req.Repo)
	pr := fmt.Sprintf("%s/pulls/%d", repo, req.Number)
	source := func() (diffSource, error) {
		raw, err := m.client.restGet(ctx, req.InstallationID, pr)
		if err != nil {
			return diffSource{}, err
		}
		var s diffSource
		if err := json.Unmarshal(raw, &s); err != nil {
			return diffSource{}, err
		}
		if !strings.EqualFold(s.Base.Repo.FullName, req.Owner+"/"+req.Repo) || s.Base.SHA == "" || s.Head.SHA == "" {
			return diffSource{}, ErrDiffAccess
		}
		if s.Head.SHA != req.HeadSHA || (req.BaseSHA != "" && s.Base.SHA != req.BaseSHA) {
			return diffSource{}, ErrDiffChanged
		}
		return s, nil
	}
	before, err := source()
	if err != nil {
		return DiffPage{}, err
	}
	if before.Base.Repo.Visibility != "public" {
		if err := m.checkDiffAccess(ctx, req, repo); err != nil {
			return DiffPage{}, err
		}
	}
	path := fmt.Sprintf("%s/files?per_page=%d&page=%d", pr, diffPageSize, req.Page)
	raw, err := m.client.restGet(ctx, req.InstallationID, path)
	if err != nil {
		return DiffPage{}, err
	}
	var files []DiffFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return DiffPage{}, err
	}
	// The files endpoint takes a PR number, not a revision. Discard a page
	// if either side moved or the repository changed visibility mid-read.
	after, err := source()
	if err != nil {
		return DiffPage{}, err
	}
	if before.Base != after.Base || before.Head.SHA != after.Head.SHA {
		return DiffPage{}, ErrDiffChanged
	}
	for i := range files {
		if len(files[i].Patch) > maxPatchBytes {
			files[i].Patch = ""
		}
	}
	page := DiffPage{
		BaseSHA: before.Base.SHA, BaseRef: before.Base.Ref,
		HeadSHA: before.Head.SHA, HeadRef: before.Head.Ref, Files: files,
	}
	if req.Page*diffPageSize < before.ChangedFiles {
		if req.Page < MaxDiffPage {
			page.NextPage = req.Page + 1
		} else {
			page.Truncated = true
		}
	}
	return page, nil
}

func (m *Manager) checkDiffAccess(ctx context.Context, req DiffRequest, repo string) error {
	if req.ViewerID <= 0 || req.ViewerLogin == "" {
		return ErrDiffAccess
	}
	path := repo + "/collaborators/" + url.PathEscape(req.ViewerLogin) + "/permission"
	raw, err := m.client.restGet(ctx, req.InstallationID, path)
	if err != nil {
		var limited *RateLimitError
		if errors.As(err, &limited) {
			return err
		}
		return ErrDiffAccess
	}
	var grant struct {
		Permission string `json:"permission"`
		User       struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	// A GitHub login can be renamed and reused. Match the immutable ID from
	// the viewer's OAuth link as well as the current repository permission.
	if json.Unmarshal(raw, &grant) != nil || grant.User.ID != req.ViewerID {
		return ErrDiffAccess
	}
	switch grant.Permission {
	case "read", "write", "admin":
		return nil
	default:
		return ErrDiffAccess
	}
}
