package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

// A joined display string cannot be split back into option names once an
// option name contains a comma, so multi-value rows also carry the names as
// an array that stays index-parallel with the stored ids.
func TestBuildIssuePropertyRowsMultiValueDisplays(t *testing.T) {
	platforms := propertyDTO{ID: testPlatformsDefID, Name: "Platforms", Type: "multi_select"}
	platforms.Config.Options = []propertyOptionDTO{
		{ID: testPlatformsIOSID, Name: "iOS"},
		{ID: "ffffffff-3333-4333-8333-333333333333", Name: "Android, tablets"},
	}
	impact := propertyDTO{ID: testImpactDefID, Name: "Impact", Type: "select"}
	impact.Config.Options = []propertyOptionDTO{{ID: testImpactHighID, Name: "High"}}
	owners := propertyDTO{ID: testReviewerDefID, Name: "Owners", Type: "multi_actor"}
	catalog := []propertyDTO{impact, platforms, owners}

	bag := map[string]any{
		testImpactDefID:    testImpactHighID,
		testPlatformsDefID: []any{testPlatformsIOSID, "ffffffff-3333-4333-8333-333333333333", float64(7)},
		testReviewerDefID:  []any{"member:abababab-2222-4222-8222-222222222222", "member:abababab-3333-4333-8333-333333333333"},
	}
	actorNames := map[string]string{"member:abababab-2222-4222-8222-222222222222": "Ada"}

	rows := buildIssuePropertyRows(catalog, bag, actorNames)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3: %+v", len(rows), rows)
	}

	if rows[0].DisplayValues != nil {
		t.Errorf("select row carries display_values %v; only multi-value types should", rows[0].DisplayValues)
	}
	if rows[0].Display != "High" {
		t.Errorf("select display = %q, want High", rows[0].Display)
	}

	// The stray number keeps its slot so display_values lines up with value.
	wantPlatforms := []string{"iOS", "Android, tablets", "7"}
	if !reflect.DeepEqual(rows[1].DisplayValues, wantPlatforms) {
		t.Errorf("multi_select display_values = %v, want %v", rows[1].DisplayValues, wantPlatforms)
	}
	if rows[1].Display != "iOS, Android, tablets, 7" {
		t.Errorf("multi_select display = %q", rows[1].Display)
	}

	// An unknown member keeps its raw reference rather than an empty name.
	wantOwners := []string{"Ada", "member:abababab-3333-4333-8333-333333333333"}
	if !reflect.DeepEqual(rows[2].DisplayValues, wantOwners) {
		t.Errorf("multi_actor display_values = %v, want %v", rows[2].DisplayValues, wantOwners)
	}
}

// Free-form lists are stored and shown as the caller wrote them. Member-name
// lookup belongs to actor properties only: a multi_text or multi_url entry
// that happens to equal a member reference must not be replaced by that
// member's name.
func TestIssuePropertyDisplayValuesFreeFormListsIgnoreActorNames(t *testing.T) {
	ref := "member:abababab-2222-4222-8222-222222222222"
	actorNames := map[string]string{ref: "Ada"}

	aliases := propertyDTO{ID: "p-aliases", Name: "Aliases", Type: "multi_text"}
	gotText := issuePropertyDisplayValues(aliases, []any{ref, "plain"}, actorNames)
	wantText := []string{ref, "plain"}
	if !reflect.DeepEqual(gotText, wantText) {
		t.Fatalf("multi_text display_values = %v, want %v", gotText, wantText)
	}

	links := propertyDTO{ID: "p-links", Name: "Links", Type: "multi_url"}
	gotURL := issuePropertyDisplayValues(links, []any{ref}, actorNames)
	if !reflect.DeepEqual(gotURL, []string{ref}) {
		t.Fatalf("multi_url display_values = %v, want [%s]", gotURL, ref)
	}

	owners := propertyDTO{ID: testReviewerDefID, Name: "Owners", Type: "multi_actor"}
	gotActors := issuePropertyDisplayValues(owners, []any{ref}, actorNames)
	if !reflect.DeepEqual(gotActors, []string{"Ada"}) {
		t.Fatalf("multi_actor display_values = %v, want [Ada]", gotActors)
	}
}

func TestFormatIssuePropertyValueMultiValueNotArray(t *testing.T) {
	platforms := propertyDTO{ID: testPlatformsDefID, Name: "Platforms", Type: "multi_select"}
	// A value that is not an array falls through to the raw rendering and
	// yields no display_values, the same as before the array existed.
	if got := formatIssuePropertyValue(platforms, "not-a-list", nil); got != "not-a-list" {
		t.Errorf("display = %q, want the raw value", got)
	}
	if got := issuePropertyDisplayValues(platforms, "not-a-list", nil); got != nil {
		t.Errorf("display_values = %v, want nil", got)
	}
}

// An actor --value becomes an id through the member list, and the rows
// printed afterwards turn that id back into a name; one command, one request.
func TestRunIssuePropertySetSharesMembersRequest(t *testing.T) {
	srv := newResolveTestServer(t, testIssue("issue-1", "MUL-1", nil))
	cmd := &cobra.Command{Use: "set"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("value", "", "")
	cmd.Flags().String("output", "json", "")
	_ = cmd.Flags().Set("name", "Reviewer")
	_ = cmd.Flags().Set("value", "Ada")
	out, err := captureStdout(t, func() error { return runIssuePropertySet(cmd, []string{"MUL-1"}) })
	if err != nil {
		t.Fatalf("runIssuePropertySet: %v", err)
	}
	if srv.membersCalls != 1 {
		t.Errorf("members calls = %d, want one shared by the value and the printed rows", srv.membersCalls)
	}
	var rows []issuePropertyValueRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, out)
	}
	want := []issuePropertyValueRow{{PropertyID: testReviewerDefID, Name: "Reviewer", Type: "actor", Value: "member:" + testMemberAdaID, Display: "Ada"}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %#v, want %#v", rows, want)
	}
}

// `property get` prints usage_count, so it must not use the catalog fetch
// that opts out of counting (the server returns 0 under include_usage=false).
func TestRunPropertyGetKeepsUsageCount(t *testing.T) {
	const propID = "11111111-1111-1111-1111-111111111111"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/properties" {
			http.NotFound(w, r)
			return
		}
		usage := int64(2)
		if r.URL.Query().Get("include_usage") == "false" {
			usage = 0
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"properties": []propertyDTO{
			{ID: propID, Name: "Impact", Type: "text", UsageCount: usage},
		}})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	for _, ref := range []string{"Impact", propID} {
		cmd := &cobra.Command{Use: "get"}
		cmd.Flags().String("output", "json", "")
		out, err := captureStdout(t, func() error { return runPropertyGet(cmd, []string{ref}) })
		if err != nil {
			t.Fatalf("runPropertyGet(%q): %v", ref, err)
		}
		var got propertyDTO
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("unmarshal output: %v\n%s", err, out)
		}
		if got.UsageCount != 2 {
			t.Errorf("runPropertyGet(%q) usage_count = %d, want 2", ref, got.UsageCount)
		}
	}
}

func TestIssuePropertyReferencesBatchKeysAndNames(t *testing.T) {
	const first = "11111111-2222-4333-8444-555555555555"
	const second = "22222222-2222-4333-8444-555555555555"
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues/references" {
			t.Errorf("unexpected request %s", r.URL)
		}
		refs := r.URL.Query().Get("ids")
		calls = append(calls, refs)
		items := []propertyIssueRef{{ID: first, Identifier: "DEV-1", Title: "Updated"}}
		if refs == "DEV-1,DEV-2" {
			items = append(items, propertyIssueRef{ID: second, Identifier: "DEV-2"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issues": items})
	}))
	defer srv.Close()
	client := cli.NewAPIClient(srv.URL, "workspace", "")
	def := propertyDTO{ID: "p", Type: "multi_issue"}
	raw, err := encodeIssuePropertyValue(t.Context(), client, nil, def, "dev-1, DEV-2")
	if err != nil || string(raw) != `["`+first+`","`+second+`"]` {
		t.Fatalf("stored %s, %v", raw, err)
	}
	bag := map[string]any{"p": []any{first, second}}
	names, err := fetchPropertyNames(t.Context(), client, nil, []propertyDTO{def}, bag, bag)
	if err != nil || !reflect.DeepEqual(calls, []string{"DEV-1,DEV-2", first + "," + second}) {
		t.Fatalf("requests %v, %v", calls, err)
	}
	if got := formatIssuePropertyValue(def, bag["p"], names); got != "DEV-1 Updated, Unavailable" {
		t.Fatal(got)
	}
}
