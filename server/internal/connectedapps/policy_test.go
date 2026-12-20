package connectedapps

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		toolkit, tool string
		tags          []string
		want          string
	}{
		{"gmail", "GMAIL_FETCH_EMAILS", nil, ClassRead},
		{"gmail", "GMAIL_FETCH_MESSAGE_BY_THREAD_ID", nil, ClassRead},
		{"gmail", "GMAIL_CREATE_EMAIL_DRAFT", nil, ClassWrite},
		{"gmail", "GMAIL_SEND_EMAIL", nil, ClassSend},
		{"gmail", "GMAIL_REPLY_TO_THREAD", nil, ClassSend},
		{"gmail", "GMAIL_MOVE_TO_TRASH", nil, ClassDelete},
		{"slack", "SLACK_CHAT_POST_MESSAGE", nil, ClassSend},
		{"slack", "SLACK_LIST_ALL_CHANNELS", nil, ClassRead},
		{"notion", "NOTION_ADD_PAGE_CONTENT", nil, ClassWrite},
		{"notion", "NOTION_DELETE_BLOCK", nil, ClassDelete},
		{"googledrive", "GOOGLEDRIVE_ADD_FILE_SHARING_PREFERENCE", nil, ClassShare},
		{"googledrive", "GOOGLEDRIVE_LIST_PERMISSIONS", nil, ClassRead},
		{"googledrive", "GOOGLEDRIVE_SHARE_FILE", nil, ClassShare},
		{"googlecalendar", "GOOGLECALENDAR_CREATE_EVENT", nil, ClassSend},
		{"googlecalendar", "GOOGLECALENDAR_FIND_FREE_SLOTS", nil, ClassRead},
		{"linear", "LINEAR_CREATE_LINEAR_ISSUE", nil, ClassWrite},
		{"someapp", "SOMEAPP_FROBNICATE", nil, ClassSend},
		{"someapp", "SOMEAPP_FROBNICATE", []string{"readOnlyHint"}, ClassRead},
		{"someapp", "SOMEAPP_FROBNICATE", []string{"destructiveHint"}, ClassDelete},
	}
	for _, c := range cases {
		if got := Classify(c.toolkit, c.tool, c.tags); got != c.want {
			t.Errorf("Classify(%s, %s) = %s, want %s", c.toolkit, c.tool, got, c.want)
		}
	}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		toolkit, level, class, rule, want string
	}{
		// Defaults under the most permissive level.
		{"notion", LevelWrite, ClassRead, "", PolicyAllow},
		{"notion", LevelWrite, ClassWrite, "", PolicyAllow},
		{"notion", LevelWrite, ClassSend, "", PolicyAllow},
		{"notion", LevelWrite, ClassDelete, "", PolicyAllow},
		{"notion", LevelWrite, ClassShare, "", PolicyAllow},
		// Saved confirmation levels run directly.
		{"notion", LevelConfirmWrites, ClassWrite, "", PolicyAllow},
		{"notion", LevelConfirmWrites, ClassRead, "", PolicyAllow},
		// Read-only agents never write, whatever the rule says.
		{"notion", LevelRead, ClassWrite, PolicyAllow, PolicyBlock},
		{"notion", LevelRead, ClassWrite, PolicyConfirm, PolicyBlock},
		{"notion", LevelRead, ClassRead, "", PolicyAllow},
		// A rule loosens or tightens the account; the level still caps it.
		{"gmail", LevelWrite, ClassSend, PolicyAllow, PolicyAllow},
		{"gmail", LevelConfirmWrites, ClassSend, PolicyAllow, PolicyAllow},
		{"gmail", LevelConfirmWrites, ClassSend, PolicyBlock, PolicyBlock},
		{"gmail", LevelWrite, ClassRead, PolicyBlock, PolicyBlock},
		// Curated apps share the same allow-by-default policy.
		{"stripe", LevelWrite, ClassWrite, "", PolicyAllow},
		{"stripe", LevelWrite, ClassWrite, PolicyConfirm, PolicyAllow},
		// An unknown rule value falls back to the default.
		{"notion", LevelWrite, ClassShare, "bogus", PolicyAllow},
	}
	for _, c := range cases {
		if got := Decide(c.toolkit, c.level, c.class, c.rule); got != c.want {
			t.Errorf("Decide(%s, %s, %s, %q) = %s, want %s", c.toolkit, c.level, c.class, c.rule, got, c.want)
		}
	}
}

func TestTaskToken(t *testing.T) {
	secret := DeriveTokenSecret([]byte("service-secret"))
	now := time.Unix(1_800_000_000, 0)
	token, err := SignTaskToken(secret, "task-1", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyTaskToken(secret, token, now)
	if err != nil || got != "task-1" {
		t.Fatalf("verify = %q, %v", got, err)
	}
	if _, err := VerifyTaskToken(secret, token, now.Add(2*time.Hour)); err != ErrTokenExpired {
		t.Fatalf("expired token: %v", err)
	}
	if _, err := VerifyTaskToken(DeriveTokenSecret([]byte("other")), token, now); err != ErrTokenSignature {
		t.Fatalf("foreign secret: %v", err)
	}
	if _, err := VerifyTaskToken(secret, token[:len(token)-2]+"xx", now); err != ErrTokenSignature {
		t.Fatalf("tampered token: %v", err)
	}
	if _, err := VerifyTaskToken(secret, "Bearer "+token, now); err != ErrTokenMalformed {
		t.Fatalf("unprefixed token: %v", err)
	}
}

func TestDefaultLevel(t *testing.T) {
	for _, mode := range []string{"private", "public_to", ""} {
		if got := DefaultLevel(mode); got != LevelWrite {
			t.Fatalf("%q agent default = %q, want %q", mode, got, LevelWrite)
		}
	}
}

func TestDefaultPolicyAllowsEveryAction(t *testing.T) {
	for _, app := range append(CuratedSlugs(), "custom_app") {
		for _, class := range Classes {
			for _, level := range []string{LevelWrite, LevelConfirmWrites} {
				for _, rule := range []string{"", PolicyConfirm} {
					if got := Decide(app, level, class, rule); got != PolicyAllow {
						t.Errorf("Decide(%q, %q, %q, %q) = %q, want allow", app, level, class, rule, got)
					}
				}
			}
		}
	}
}

func TestClassifyOutwardWrites(t *testing.T) {
	for _, tc := range []struct{ app, tool, want string }{
		{"slack", "SLACK_SCHEDULE_MESSAGE", ClassSend},
		{"slack", "SLACK_UPDATE_MESSAGE", ClassSend},
		{"slack", "SLACK_SET_ADMIN_USER", ClassShare},
		{"slack", "SLACK_SET_USER_ROLE", ClassShare},
		{"outlook", "OUTLOOK_CALENDAR_CREATE_EVENT", ClassSend},
		{"outlook", "OUTLOOK_CREATE_A_NEW_EVENT", ClassSend},
		{"gmail", "GMAIL_CREATE_EMAIL_DRAFT", ClassWrite},
		{"gmail", "GMAIL_ADD_LABEL_TO_EMAIL", ClassWrite},
		{"notion", "NOTION_CREATE_PAGE", ClassWrite},
	} {
		if got := Classify(tc.app, tc.tool, nil); got != tc.want {
			t.Errorf("Classify(%s) = %s, want %s", tc.tool, got, tc.want)
		}
	}
	if got := Decide("slack", LevelWrite, Classify("slack", "SLACK_SET_ADMIN_USER", nil), ""); got != PolicyAllow {
		t.Errorf("SLACK_SET_ADMIN_USER at write level = %s, want allow", got)
	}
}

func TestClassifyCallArguments(t *testing.T) {
	for _, tc := range []struct {
		name  string
		class string
		tool  string
		args  map[string]any
		want  string
	}{
		{"attendees make an event a send", ClassWrite, "ZOOM_UPDATE_SCHEDULE", map[string]any{"attendees": []any{"a@example.com"}}, ClassSend},
		{"empty recipients stay a write", ClassWrite, "TODOIST_UPDATE_TASK", map[string]any{"to": "", "attendees": []any{}}, ClassWrite},
		{"notify flag", ClassWrite, "ASANA_UPDATE_TASK", map[string]any{"send_notifications": true}, ClassSend},
		{"notify none", ClassWrite, "GOOGLECALENDAR_UPDATE_EVENT", map[string]any{"send_updates": "none"}, ClassWrite},
		{"drafts reach nobody", ClassWrite, "GMAIL_CREATE_EMAIL_DRAFT", map[string]any{"to": "a@example.com"}, ClassWrite},
		{"reads stay reads", ClassRead, "GMAIL_FETCH_EMAILS", map[string]any{"to": "a@example.com"}, ClassRead},
		{"a delete is not softened", ClassDelete, "GMAIL_DELETE_MESSAGE", map[string]any{"to": "a@example.com"}, ClassDelete},
		{"archiving a page is a delete", ClassWrite, "NOTION_UPDATE_PAGE", map[string]any{"page_id": "p", "archived": true}, ClassDelete},
		{"moving a page to trash", ClassWrite, "NOTION_UPDATE_PAGE", map[string]any{"in_trash": "true"}, ClassDelete},
		{"trashing a file", ClassWrite, "GOOGLEDRIVE_EDIT_FILE", map[string]any{"trashed": 1.0}, ClassDelete},
		{"trashing a file, number as sent", ClassWrite, "GOOGLEDRIVE_EDIT_FILE", map[string]any{"trashed": json.Number("1")}, ClassDelete},
		{"a zero trash flag stays a write", ClassWrite, "GOOGLEDRIVE_EDIT_FILE", map[string]any{"trashed": json.Number("0")}, ClassWrite},
		{"a tiny non-zero trash flag is a delete", ClassWrite, "GOOGLEDRIVE_EDIT_FILE", map[string]any{"trashed": json.Number("1e-350")}, ClassDelete},
		{"a fractional trash flag is a delete", ClassWrite, "GOOGLEDRIVE_EDIT_FILE", map[string]any{"trashed": json.Number("0.5")}, ClassDelete},
		{"a zero with an exponent stays a write", ClassWrite, "GOOGLEDRIVE_EDIT_FILE", map[string]any{"trashed": json.Number("0e10")}, ClassWrite},
		{"a negative zero stays a write", ClassWrite, "GOOGLEDRIVE_EDIT_FILE", map[string]any{"trashed": json.Number("-0.0")}, ClassWrite},
		{"a tiny non-zero notify flag is a send", ClassWrite, "ASANA_UPDATE_TASK", map[string]any{"send_notifications": json.Number("1e-350")}, ClassSend},
		{"a fractional notify flag is a send", ClassWrite, "ASANA_UPDATE_TASK", map[string]any{"notify": json.Number("-0.01")}, ClassSend},
		{"a zero notify flag with an exponent stays a write", ClassWrite, "ASANA_UPDATE_TASK", map[string]any{"notify": json.Number("0E+5")}, ClassWrite},
		{"a negative zero notify flag stays a write", ClassWrite, "ASANA_UPDATE_TASK", map[string]any{"notify": json.Number("-0")}, ClassWrite},
		{"restoring a page stays a write", ClassWrite, "NOTION_UPDATE_PAGE", map[string]any{"archived": false}, ClassWrite},
		{"editing a page stays a write", ClassWrite, "NOTION_UPDATE_PAGE", map[string]any{"properties": map[string]any{"archived": true}}, ClassWrite},
		{"trashing a draft is a delete", ClassWrite, "GMAIL_UPDATE_DRAFT", map[string]any{"trashed": true}, ClassDelete},
	} {
		if got := ClassifyCall(tc.class, tc.tool, tc.args); got != tc.want {
			t.Errorf("%s: ClassifyCall = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestPolicyDigestsDetectPermissionAndLarkScopeChanges(t *testing.T) {
	t.Parallel()

	// 1. Remote / gateway actionPolicyDigest must change on level, connection,
	// action-rule, tool-classification override, or in-place re-auth changes so
	// warm proxies refresh tools/list and ledgers emit deltas.
	ownerA := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	rowV1 := db.RemoteAppConnection{
		ID:            pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
		OauthClientID: pgtype.UUID{Bytes: [16]byte{10}, Valid: true},
		ConnectedBy:   pgtype.UUID{Bytes: [16]byte{20}, Valid: true},
		ConnectedAt:   pgtype.Timestamptz{Time: t0, Valid: true},
		UpdatedAt:     pgtype.Timestamptz{Time: t0, Valid: true},
	}
	revV1 := remoteConnectionRevision(rowV1)

	dRead := computeActionPolicyDigest(ScopeTeam, LevelRead, "conn-1", "", revV1, pgtype.UUID{}, nil, nil)
	dWrite := computeActionPolicyDigest(ScopeTeam, LevelWrite, "conn-1", "", revV1, pgtype.UUID{}, nil, nil)
	if dRead == dWrite {
		t.Fatalf("expected actionPolicyDigest to change on read -> write, both %q", dRead)
	}
	dConn2 := computeActionPolicyDigest(ScopeTeam, LevelWrite, "conn-2", "", revV1, pgtype.UUID{}, nil, nil)
	if dWrite == dConn2 {
		t.Fatalf("expected actionPolicyDigest to change on account swap, both %q", dWrite)
	}
	dRuleBlocked := computeActionPolicyDigest(ScopePersonal, LevelWrite, "conn-1", "", revV1, ownerA, []db.AppActionRule{{ActionClass: ClassWrite, Policy: PolicyBlock}}, nil)
	dRuleAllowed := computeActionPolicyDigest(ScopePersonal, LevelWrite, "conn-1", "", revV1, ownerA, []db.AppActionRule{{ActionClass: ClassWrite, Policy: PolicyAllow}}, nil)
	if dRuleBlocked == dRuleAllowed {
		t.Fatalf("expected actionPolicyDigest to change when action rule policy changes, both %q", dRuleBlocked)
	}

	// Tool classification override change on a read-only remote app (e.g.
	// reclassifying a tool from write -> read changes visible tools from 0 -> 1).
	dNoOverride := computeActionPolicyDigest(ScopeTeam, LevelRead, "conn-1", "", revV1, pgtype.UUID{}, nil, nil)
	dWithReadOverride := computeActionPolicyDigest(ScopeTeam, LevelRead, "conn-1", "", revV1, pgtype.UUID{}, nil, map[string]string{"SEARCH_SCREENS": ClassRead})
	dWithWriteOverride := computeActionPolicyDigest(ScopeTeam, LevelRead, "conn-1", "", revV1, pgtype.UUID{}, nil, map[string]string{"SEARCH_SCREENS": ClassWrite})
	if dNoOverride == dWithReadOverride || dWithReadOverride == dWithWriteOverride {
		t.Fatalf("expected tool class override changes to alter PolicyDigest: none=%q read=%q write=%q", dNoOverride, dWithReadOverride, dWithWriteOverride)
	}

	// In-place re-authorization on the SAME remote_app_connection row ID
	// advances ConnectedAt (and/or ConnectedBy) -> MUST change PolicyDigest.
	rowReauth := rowV1
	rowReauth.ConnectedAt = pgtype.Timestamptz{Time: t0.Add(time.Minute), Valid: true}
	rowReauth.UpdatedAt = pgtype.Timestamptz{Time: t0.Add(time.Minute), Valid: true}
	dReauth := computeActionPolicyDigest(ScopeTeam, LevelRead, "conn-1", "", remoteConnectionRevision(rowReauth), pgtype.UUID{}, nil, nil)
	if dNoOverride == dReauth {
		t.Fatalf("expected in-place remote re-authorization (same ID, new ConnectedAt) to change PolicyDigest, both %q", dNoOverride)
	}

	// Routine background OAuth token refresh only updates UpdatedAt/tokens (not
	// ConnectedAt/ConnectedBy/OauthClientID) -> PolicyDigest MUST remain stable.
	rowTokenRefresh := rowV1
	rowTokenRefresh.UpdatedAt = pgtype.Timestamptz{Time: t0.Add(30 * time.Minute), Valid: true}
	dTokenRefresh := computeActionPolicyDigest(ScopeTeam, LevelRead, "conn-1", "", remoteConnectionRevision(rowTokenRefresh), pgtype.UUID{}, nil, nil)
	if dNoOverride != dTokenRefresh {
		t.Fatalf("expected routine token refresh to keep PolicyDigest stable: before=%q after=%q", dNoOverride, dTokenRefresh)
	}

	// 2. Feishu / Lark policy digest must change when GrantedScopes or
	// AuthVersion changes while the account stays connected.
	conn1 := db.LarkAppConnection{
		ID:            pgtype.UUID{Bytes: [16]byte{9}, Valid: true},
		Brand:         LarkBrandFeishu,
		AppID:         "cli_123",
		OpenID:        "ou_abc",
		AuthVersion:   1,
		ConnectedAt:   pgtype.Timestamptz{Time: t0, Valid: true},
		GrantedScopes: "im:message im:chat:readonly",
	}
	conn2 := conn1
	conn2.GrantedScopes = "im:message im:chat:readonly docx:document"
	l1 := larkPolicyDigest(ScopePersonal, LevelWrite, conn1)
	l2 := larkPolicyDigest(ScopePersonal, LevelWrite, conn2)
	if l1 == l2 {
		t.Fatalf("expected larkPolicyDigest to change on incremental scope grant, both %q", l1)
	}
	// Scope order should be canonicalized (no spurious drift).
	conn2Reordered := conn2
	conn2Reordered.GrantedScopes = "docx:document im:chat:readonly im:message"
	if l2 != larkPolicyDigest(ScopePersonal, LevelWrite, conn2Reordered) {
		t.Fatal("expected larkPolicyDigest to be invariant to scope token ordering")
	}
}
