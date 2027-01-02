package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

const (
	maxSkillManifestBytes   = 1 << 20
	maxSkillManifestEntries = 100
)

type skillManifestEntry struct {
	Source string
	URL    string
}

func readSkillManifest(path string) ([]skillManifestEntry, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("--manifest requires a readable local JSON file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open --manifest file")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSkillManifestBytes+1))
	if err != nil {
		return nil, errors.New("cannot read --manifest file")
	}
	if len(data) > maxSkillManifestBytes {
		return nil, errors.New("--manifest exceeds 1 MiB")
	}
	return parseSkillManifest(data)
}

func parseSkillManifest(data []byte) ([]skillManifestEntry, error) {
	if !utf8.Valid(data) || !json.Valid(data) {
		return nil, errors.New("--manifest must contain one UTF-8 JSON object")
	}
	// Match exact keys, including repeats. Unmarshalling into structs would
	// silently take the last URL and accept case variants such as "URL".
	dec := json.NewDecoder(bytes.NewReader(data))
	expect := func(want json.Token) bool {
		tok, err := dec.Token()
		return err == nil && tok == want
	}
	badShape := errors.New("--manifest must contain only a skills array")
	if !expect(json.Delim('{')) || !expect("skills") || !expect(json.Delim('[')) {
		return nil, badShape
	}
	var entries []skillManifestEntry
	for dec.More() {
		if len(entries) == maxSkillManifestEntries {
			return nil, fmt.Errorf("--manifest allows at most %d skills", maxSkillManifestEntries)
		}
		index := len(entries) + 1
		var entry skillManifestEntry
		if !expect(json.Delim('{')) {
			return nil, fmt.Errorf("--manifest entry %d must be an object", index)
		}
		for dec.More() {
			key, err := dec.Token()
			var value string
			if err != nil || dec.Decode(&value) != nil || strings.TrimSpace(value) == "" {
				return nil, fmt.Errorf("--manifest entry %d requires non-empty strings", index)
			}
			switch {
			case key == "source" && entry.Source == "":
				entry.Source = value
			case key == "url" && entry.URL == "":
				entry.URL = value
			default:
				return nil, fmt.Errorf("--manifest entry %d allows only source and url, each once", index)
			}
		}
		if !expect(json.Delim('}')) || !entry.validURL() {
			return nil, fmt.Errorf("--manifest entry %d requires a matching source and HTTPS URL (see skill import --help)", index)
		}
		entries = append(entries, entry)
	}
	if !expect(json.Delim(']')) || !expect(json.Delim('}')) {
		return nil, badShape
	}
	if len(entries) == 0 {
		return nil, errors.New("--manifest skills must not be empty")
	}
	return entries, nil
}

var manifestIdentifier = regexp.MustCompile(`^[a-zA-Z0-9._~-]+$`)

// Accept a narrow subset of the hosted forms supported by POST /api/skills/import.
// Never interpret a bare slug, a file reference or a URL with credentials.
func (entry skillManifestEntry) validURL() bool {
	u, err := url.Parse(entry.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.ContainsAny(entry.URL, "?#%") {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	path := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if part == "." || part == ".." || !manifestIdentifier.MatchString(part) {
			return false
		}
	}
	switch entry.Source {
	case "github":
		if host != "github.com" || len(parts) < 2 || parts[1] == ".git" {
			return false
		}
		return len(parts) == 2 ||
			(len(parts) >= 4 && parts[2] == "tree") ||
			(len(parts) >= 5 && parts[2] == "blob" && strings.EqualFold(parts[len(parts)-1], "SKILL.md"))
	case "skills_sh":
		return host == "skills.sh" && len(parts) == 3
	case "clawhub":
		return host == "clawhub.ai" && len(parts) <= 2
	}
	return false
}

// Keep only identities. A single response can include megabytes of files,
// untrusted content and source URLs in config.origin.
type manifestSkill struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Names come from the imported content. Keep URLs and terminal controls out
// of both the JSON receipt and the table, including on the error path.
func (s *manifestSkill) identity() *manifestSkill {
	if s == nil || !manifestIdentifier.MatchString(s.ID) {
		return nil
	}
	if strings.ContainsAny(s.Name, "/?#@") || strings.IndexFunc(s.Name, unicode.IsControl) >= 0 {
		s.Name = "[redacted]"
	}
	return s
}

type manifestResult struct {
	Index      int            `json:"index"`
	Source     string         `json:"source"`
	Status     string         `json:"status"`
	Skill      *manifestSkill `json:"skill,omitempty"`
	Existing   *manifestSkill `json:"existing_skill,omitempty"`
	HTTPStatus int            `json:"http_status,omitempty"`
	Reason     string         `json:"reason,omitempty"`
}

func runSkillManifest(cmd *cobra.Command, onConflict string) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "json" && output != "table" {
		return errors.New("--output must be json or table")
	}
	path, _ := cmd.Flags().GetString("manifest")
	entries, err := readSkillManifest(path)
	if err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	// A 307/308 redirect would replay a POST whose outcome is unknown.
	client.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("refusing to redirect skill import")
	}
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	results := make([]manifestResult, len(entries))
	for i, entry := range entries {
		r := &results[i]
		r.Index, r.Source, r.Status = i+1, entry.Source, "not_attempted"
		if err != nil {
			continue
		}
		if err = ctx.Err(); err != nil {
			continue
		}
		if err = r.importURL(ctx, client, entry.URL, onConflict); err != nil {
			err = cli.WithUserMessage(fmt.Sprintf("Skill import stopped at entry %d: %s", r.Index, r.Reason), err)
		}
	}
	if printErr := printManifestResults(cmd.OutOrStdout(), output, results); printErr != nil {
		return printErr
	}
	return err
}

func printManifestResults(w io.Writer, output string, results []manifestResult) error {
	if output == "json" {
		return cli.PrintJSON(w, map[string]any{"results": results})
	}
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		var name, id string
		if r.Skill != nil {
			name, id = r.Skill.Name, r.Skill.ID
		} else if r.Existing != nil {
			name, id = r.Existing.Name, r.Existing.ID
		}
		rows = append(rows, []string{strconv.Itoa(r.Index), r.Source, r.Status, name, id, r.Reason})
	}
	cli.PrintTable(w, []string{"#", "SOURCE", "STATUS", "NAME", "ID", "REASON"}, rows)
	return nil
}

func (r *manifestResult) importURL(ctx context.Context, client *cli.APIClient, rawURL, strategy string) error {
	var resp struct {
		manifestSkill                // legacy success
		Status        string         `json:"status"`
		Skill         *manifestSkill `json:"skill"`
		Existing      *manifestSkill `json:"existing_skill"`
	}
	err := postSkillURL(ctx, client, rawURL, strategy, &resp)
	r.Status = "failed"
	if err != nil {
		// Never echo raw server bodies or transport URLs, even with --debug.
		var httpErr *cli.HTTPError
		var networkErr *cli.NetworkError
		switch {
		case errors.As(err, &httpErr):
			r.HTTPStatus = httpErr.StatusCode
			if json.Unmarshal([]byte(httpErr.Body), &resp) == nil {
				r.Existing = resp.Existing.identity()
			}
			if httpErr.StatusCode == http.StatusConflict && resp.Status != "failed" {
				r.Status = "conflict"
			}
			r.Reason = fmt.Sprintf("HTTP %d %s", r.HTTPStatus, http.StatusText(r.HTTPStatus))
			safe := *httpErr
			safe.Body = ""
			return &safe
		case ctx.Err() != nil:
			r.Reason = "import canceled, check the workspace before retrying"
			return ctx.Err()
		case errors.As(err, &networkErr):
			r.Reason = "request failed, check the workspace before retrying"
			return &cli.NetworkError{Kind: networkErr.Kind, Err: errors.New(r.Reason)}
		default:
			r.Reason = "invalid response, check the workspace before retrying"
			return errors.New(r.Reason)
		}
	}

	if resp.Status == "" && resp.ID != "" {
		resp.Status, resp.Skill = "created", &resp.manifestSkill
	}
	r.Existing = resp.Existing.identity()
	switch resp.Status {
	case "created", "updated":
		if r.Skill = resp.Skill.identity(); r.Skill != nil {
			r.Status = resp.Status
			return nil
		}
	case "skipped":
		if r.Existing != nil {
			r.Status = "skipped"
			return nil
		}
	case "failed", "conflict":
		r.Status = resp.Status
		r.Reason = "skill import " + resp.Status
		return errors.New(r.Reason)
	}
	r.Reason = "invalid response, check the workspace before retrying"
	return errors.New(r.Reason)
}
