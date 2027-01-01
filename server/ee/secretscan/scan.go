// Package secretscan finds API keys, access tokens and private keys pasted
// into comments (MUL-10283), a Business plan EE feature.
//
// Every comment written through the comment endpoints, question answers,
// quick actions, steering messages added to a running turn, or plugin public
// API is checked as it is saved, against the high-confidence rules in
// pkg/redact. By default a hit is recorded and shown to the comment's author
// and the workspace admins, who can redact it or mark it as not a secret; a
// workspace can instead have hits replaced with a placeholder before the
// comment is stored, which always happens to a comment an agent writes. A
// finding keeps the kind of secret, a masked preview and a salted fingerprint,
// never the secret itself.
package secretscan

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/ee/secretscan/scandb"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/extension"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// EventChanged tells clients to refetch findings. Its payload names the
// issue when the change is about one, which also keeps it to the people who
// can see that issue.
const EventChanged = "secret_scan:changed"

const (
	ModeNotify = "notify"
	ModeRedact = "redact"

	StatusOpen      = "open"
	StatusRedacted  = "redacted"
	StatusDismissed = "dismissed"
	StatusResolved  = "resolved"

	// maxScanBytes bounds synchronous request-path scanning to the maximum
	// UTF-8 byte size of a new comment (65,536 runes = 256 KiB). New comments
	// are always scanned in full; grandfathered multi-megabyte comment edits
	// cannot stall an API worker.
	maxScanBytes = fieldlimit.CommentContentMaxBytes
)

func init() {
	extension.RegisterWorkspaceRoutes(Mount)
}

// Mount registers the routes on r and starts scanning comments.
func Mount(r chi.Router, h *handler.Handler) {
	s := New(h)
	h.SetCommentScanner(s)
	s.subscribe(h.Bus)
	r.Route("/api/secret-scan", func(r chi.Router) {
		r.Get("/settings", s.GetSettings)
		r.Put("/settings", s.UpdateSettings)
		r.Get("/findings", s.ListFindings)
		r.Post("/findings/redact", s.Redact)
		r.Post("/findings/dismiss", s.Dismiss)
		r.Get("/issues/{issueId}/findings", s.ListIssueFindings)
	})
}

type inboxStripper func(ctx context.Context, issueID, commentID pgtype.UUID, rewrite func(text string, maxRunes int) string) (bool, error)

type Service struct {
	h          *handler.Handler
	q          *scandb.Queries
	cleanInbox inboxStripper
	// scanSetting reads the setting a comment is scanned under as it is
	// saved; tests replace it to make the read fail.
	scanSetting  func(ctx context.Context, workspaceID pgtype.UUID) (scandb.SecretScanSetting, error)
	beforeSettle func(commentID pgtype.UUID) // test hook invoked between inbox cleanup and settlement
}

func New(h *handler.Handler) *Service {
	s := &Service{h: h, q: scandb.New(h.DB)}
	s.cleanInbox = s.stripInbox
	s.scanSetting = s.q.EnsureSetting
	return s
}

type finding struct {
	rule        string
	masked      string
	fingerprint string
}

// fingerprint tells two findings of the same secret apart from findings of
// different ones without keeping anything that leads back to the secret.
func fingerprint(salt []byte, m redact.Match) string {
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(m.Rule))
	mac.Write([]byte{0})
	mac.Write([]byte(m.Value))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

func findingsOf(salt []byte, ms []redact.Match) []finding {
	seen := make(map[string]bool, len(ms))
	out := make([]finding, 0, len(ms))
	for _, m := range ms {
		fp := fingerprint(salt, m)
		if seen[fp] {
			continue
		}
		seen[fp] = true
		out = append(out, finding{rule: m.Rule, masked: redact.Mask(m), fingerprint: fp})
	}
	return out
}

func findInWrite(write handler.CommentWrite) []redact.Match {
	var ms []redact.Match
	collect := func(text string) {
		if sub := redact.FindBounded(text, maxScanBytes); len(sub) > 0 {
			ms = append(ms, sub...)
		}
	}
	switch {
	case len(write.Question) > 0:
		agentquestion.VisitPayloadTexts(write.Question, collect)
		if len(ms) == 0 {
			ms = append(ms, redact.FindBoundedMarkdownEscaped(write.Content, maxScanBytes)...)
		}
	case len(write.QuestionAnswer) > 0:
		agentquestion.VisitAnswerRenderedTexts(write.QuestionContext, write.QuestionAnswer, collect)
		if len(write.QuestionContext) == 0 {
			ms = append(ms, redact.FindBoundedMarkdownEscaped(write.Content, maxScanBytes)...)
		}
	default:
		// The web editor stores a plain-text underscore as \_, so a token such
		// as ghp_... typed into a comment is saved as ghp\_.... Match the
		// Markdown-unescaped view too, as the redact rewrite below does.
		ms = redact.FindBoundedMarkdownEscaped(write.Content, maxScanBytes)
	}
	return ms
}

// legacyAWSSecretKeyLen is the fixed prefix length RuleAWSSecretKey captured
// before it matched 40+ characters; older findings store that prefix's hash.
const legacyAWSSecretKeyLen = 40

func matchesFingerprint(salt []byte, m redact.Match, fps map[string]bool) bool {
	if fps[fingerprint(salt, m)] {
		return true
	}
	if m.Rule == redact.RuleAWSSecretKey && len(m.Value) > legacyAWSSecretKeyLen {
		legacy := m
		legacy.Value = m.Value[:legacyAWSSecretKeyLen]
		return fps[fingerprint(salt, legacy)]
	}
	return false
}

func stripByFingerprints(salt []byte, fps map[string]bool) func(text string, maxRunes int) string {
	return func(text string, maxRunes int) string {
		var hits []redact.Match
		for _, m := range redact.FindBoundedMarkdownEscaped(text, maxScanBytes) {
			if matchesFingerprint(salt, m, fps) {
				hits = append(hits, m)
			}
		}
		return redact.ReplaceFitting(text, hits, maxRunes)
	}
}

// redactWrite replaces every hit in write with its placeholder, keeping a
// question card's or answer's structured JSON in step with its text.
func redactWrite(write handler.CommentWrite) handler.CommentWrite {
	maxRunes := write.MaxRunes
	if maxRunes <= 0 {
		maxRunes = fieldlimit.CommentContentMaxChars
	}
	rewrite := func(text string, limit int) string {
		return redact.ReplaceFitting(text, redact.FindBoundedMarkdownEscaped(text, maxScanBytes), limit)
	}
	switch {
	case len(write.Question) > 0:
		content, nextQ, _, ok := agentquestion.RewriteQuestionComment(write.Content, write.Question, rewrite, maxRunes)
		if ok {
			write.Content = content
			write.Question = nextQ
		} else {
			write.Content = rewrite(write.Content, maxRunes)
		}
	case len(write.QuestionAnswer) > 0:
		content, nextA, _, renderedOK := agentquestion.RewriteAnswerComment(write.Content, write.QuestionContext, write.QuestionAnswer, rewrite, maxRunes)
		write.QuestionAnswer = nextA
		if renderedOK {
			write.Content = content
		} else {
			write.Content = rewrite(write.Content, maxRunes)
		}
	default:
		write.Content = rewrite(write.Content, maxRunes)
	}
	return write
}

// ScanComment implements handler.CommentScanner. Workspaces whose plan
// enforces a restriction on secret_scanning skip scanning entirely without
// refusing the comment. A comment is never refused by the scanner: when it
// holds a secret but the workspace's setting cannot be read, the secret is
// replaced with a placeholder instead of being stored as written, because
// the workspace may have asked for exactly that. Nothing is recorded for
// that secret, since a finding's fingerprint needs the setting's salt and
// the stored text no longer holds it.
func (s *Service) ScanComment(ctx context.Context, workspaceID pgtype.UUID, write handler.CommentWrite, edit bool) (handler.CommentWrite, func(context.Context, db.Comment)) {
	if s.h.FeatureRestricted(ctx, workspaceID, entitlement.FeatureSecretScanning) {
		return write, nil
	}
	ms := findInWrite(write)
	if len(ms) == 0 {
		if !edit {
			return write, nil
		}
		return write, func(ctx context.Context, c db.Comment) { s.record(ctx, c, nil, "", true, nil) }
	}
	setting, err := s.scanSetting(ctx, workspaceID)
	if err != nil {
		slog.Warn("secret scan: load setting; redacting the comment's secrets", "workspace_id", util.UUIDToString(workspaceID), "error", err)
		write = redactWrite(write)
		if !edit {
			return write, nil
		}
		// The edited text now holds no secret, so it settles like any such
		// edit: findings of the previous revision are resolved once their
		// notification copies are clean.
		return write, func(ctx context.Context, c db.Comment) { s.record(ctx, c, nil, "", true, nil) }
	}
	found := findingsOf(setting.Salt, ms)
	status := StatusOpen
	var inboxRewrite func(text string, maxRunes int) string
	if setting.Mode == ModeRedact || write.AgentWritten {
		write = redactWrite(write)
		status = StatusRedacted
		if edit {
			fps := make(map[string]bool, len(found))
			for _, f := range found {
				fps[f.fingerprint] = true
			}
			inboxRewrite = stripByFingerprints(setting.Salt, fps)
		}
	}
	return write, func(ctx context.Context, c db.Comment) { s.record(ctx, c, found, status, edit, inboxRewrite) }
}

func (s *Service) record(ctx context.Context, c db.Comment, found []finding, status string, edit bool, inboxRewrite func(text string, maxRunes int) string) {
	ctx = context.WithoutCancel(ctx)
	// When an edit auto-redacts a comment that may already have notification
	// copies in inbox_item, clean those copies before marking the finding
	// redacted. If cleanup fails, keep the finding open so an admin or author
	// can retry Redact.
	if edit && status == StatusRedacted && inboxRewrite != nil {
		if _, err := s.cleanInbox(ctx, c.IssueID, c.ID, inboxRewrite); err != nil {
			slog.Warn("secret scan: clean inbox copies on auto-redact edit", "comment_id", util.UUIDToString(c.ID), "error", err)
			status = StatusOpen
		}
	}
	changed := false
	for _, f := range found {
		n, err := s.q.RecordFinding(ctx, scandb.RecordFindingParams{
			WorkspaceID:     c.WorkspaceID,
			IssueID:         c.IssueID,
			CommentID:       c.ID,
			AuthorType:      c.AuthorType,
			AuthorID:        c.AuthorID,
			Rule:            f.rule,
			Masked:          f.masked,
			Fingerprint:     f.fingerprint,
			Status:          status,
			CommentRevision: c.Revision,
		})
		if err != nil {
			slog.Warn("secret scan: record finding", "comment_id", util.UUIDToString(c.ID), "error", err)
		}
		changed = changed || n > 0
	}
	if edit {
		keep := make([]string, len(found))
		keepSet := make(map[string]bool, len(found))
		for i, f := range found {
			keep[i] = f.fingerprint
			keepSet[f.fingerprint] = true
		}
		canResolve := true
		openFps, err := s.q.ListOpenCommentFingerprints(ctx, c.ID)
		if err != nil {
			slog.Warn("secret scan: list open comment fingerprints", "comment_id", util.UUIDToString(c.ID), "error", err)
			canResolve = false
		} else {
			missing := make(map[string]bool)
			for _, fp := range openFps {
				if !keepSet[fp] {
					missing[fp] = true
				}
			}
			if len(missing) > 0 {
				// Before closing open findings no longer present in the comment,
				// scrub any remaining notification copies in inbox_item. If
				// cleanup fails (e.g. after an earlier manual redact failed to
				// clean inbox), keep those findings open so they stay retryable.
				setting, err := s.q.EnsureSetting(ctx, c.WorkspaceID)
				if err != nil {
					slog.Warn("secret scan: load setting before resolve", "comment_id", util.UUIDToString(c.ID), "error", err)
					canResolve = false
				} else if _, err := s.cleanInbox(ctx, c.IssueID, c.ID, stripByFingerprints(setting.Salt, missing)); err != nil {
					slog.Warn("secret scan: clean inbox copies before resolve", "comment_id", util.UUIDToString(c.ID), "error", err)
					canResolve = false
				}
			}
		}
		if canResolve {
			n, err := s.q.ResolveMissingFindings(ctx, scandb.ResolveMissingFindingsParams{
				CommentID:       c.ID,
				Keep:            keep,
				CommentRevision: c.Revision,
			})
			if err != nil {
				slog.Warn("secret scan: resolve findings", "comment_id", util.UUIDToString(c.ID), "error", err)
			}
			changed = changed || n > 0
		}
	}
	if changed {
		s.publishIssue(util.UUIDToString(c.WorkspaceID), c.IssueID, "system", "")
	}
}

// stripInbox redacts the copies of a comment kept in notifications. Returns
// whether any copy was modified and any error encountered so callers can
// withhold success and allow retries.
func (s *Service) stripInbox(ctx context.Context, issueID, commentID pgtype.UUID, rewrite func(text string, maxRunes int) string) (bool, error) {
	items, err := s.q.ListCommentInboxBodies(ctx, scandb.ListCommentInboxBodiesParams{IssueID: issueID, CommentID: util.UUIDToString(commentID)})
	if err != nil {
		return false, err
	}
	changed := false
	for _, item := range items {
		body := rewrite(item.Body.String, 0)
		if body == item.Body.String {
			continue
		}
		if err := s.q.SetInboxBody(ctx, scandb.SetInboxBodyParams{ID: item.ID, Body: util.StrToText(body)}); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

func (s *Service) publishIssue(workspaceID string, issueID pgtype.UUID, actorType, actorID string) {
	s.h.Publish(EventChanged, workspaceID, actorType, actorID, map[string]any{"issue_id": util.UUIDToString(issueID)})
}

// subscribe drops the findings of deleted (or tombstoned) comments and issues,
// so a finding never outlives the text it was about.
func (s *Service) subscribe(bus *events.Bus) {
	if bus == nil {
		return
	}
	bus.Subscribe(protocol.EventCommentDeleted, func(e events.Event) {
		id, ok := payloadUUID(e.Payload, "comment_id")
		if !ok {
			return
		}
		if err := s.q.DeleteCommentFindings(context.Background(), []pgtype.UUID{id}); err != nil {
			slog.Warn("secret scan: drop comment findings", "comment_id", util.UUIDToString(id), "error", err)
		}
	})
	bus.Subscribe(protocol.EventCommentUpdated, func(e events.Event) {
		m, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		resp, ok := m["comment"].(handler.CommentResponse)
		if !ok || resp.DeletedAt == nil {
			return
		}
		commentID, err := util.ParseUUID(resp.ID)
		if err != nil {
			return
		}
		if err := s.q.DeleteCommentFindings(context.Background(), []pgtype.UUID{commentID}); err != nil {
			slog.Warn("secret scan: drop tombstoned comment findings", "comment_id", resp.ID, "error", err)
			return
		}
		if issueID, err := util.ParseUUID(resp.IssueID); err == nil && e.WorkspaceID != "" {
			s.publishIssue(e.WorkspaceID, issueID, "system", "")
		}
	})
	bus.Subscribe(protocol.EventIssueDeleted, func(e events.Event) {
		id, ok := payloadUUID(e.Payload, "issue_id")
		if !ok {
			return
		}
		if err := s.q.DeleteIssueFindings(context.Background(), id); err != nil {
			slog.Warn("secret scan: drop issue findings", "issue_id", util.UUIDToString(id), "error", err)
		}
	})
}

func payloadUUID(payload any, key string) (pgtype.UUID, bool) {
	m, ok := payload.(map[string]any)
	if !ok {
		return pgtype.UUID{}, false
	}
	s, ok := m[key].(string)
	if !ok {
		return pgtype.UUID{}, false
	}
	id, err := util.ParseUUID(s)
	return id, err == nil
}
