package publiclinks

import "testing"

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"MULTICA_DOCS_URL", "DOCS_URL", "MULTICA_APP_URL", "FRONTEND_ORIGIN",
		"MULTICA_SUPPORT_EMAIL",
		"MULTICA_FEEDBACK_URL", "MULTICA_FEEDBACK_DISABLED",
		"MULTICA_HIDE_OFFICIAL_LINKS", "MULTICA_GITHUB_STARS_DISABLED",
	} {
		t.Setenv(k, "")
	}
}

func TestDocsURL(t *testing.T) {
	cases := []struct {
		name                    string
		explicit, proxy, appURL string
		wantDocs, wantResolved  string
	}{
		{name: "unset keeps official", wantDocs: "", wantResolved: OfficialDocsURL},
		{name: "DOCS_URL implies same-origin /docs", proxy: "http://docs:3000", wantDocs: "/docs", wantResolved: OfficialDocsURL},
		{name: "DOCS_URL with app URL is absolute", proxy: "http://docs:3000", appURL: "https://app.example.test/", wantDocs: "https://app.example.test/docs", wantResolved: "https://app.example.test/docs"},
		{name: "explicit absolute wins", explicit: "https://docs.example.test/", proxy: "http://docs:3000", appURL: "https://app.example.test", wantDocs: "https://docs.example.test", wantResolved: "https://docs.example.test"},
		{name: "explicit path", explicit: "/help", appURL: "https://app.example.test", wantDocs: "https://app.example.test/help", wantResolved: "https://app.example.test/help"},
		{name: "invalid explicit falls back to DOCS_URL", explicit: "javascript:alert(1)", proxy: "http://docs:3000", wantDocs: "/docs", wantResolved: OfficialDocsURL},
		{name: "protocol-relative rejected", explicit: "//evil.example.test", wantDocs: "", wantResolved: OfficialDocsURL},
		{name: "credentials rejected", explicit: "https://user:pw@docs.example.test", wantDocs: "", wantResolved: OfficialDocsURL},
		{name: "inner whitespace rejected", explicit: "https://docs.example.test/a b", wantDocs: "", wantResolved: OfficialDocsURL},
		{name: "tab in path rejected", explicit: "/do\tcs", wantDocs: "", wantResolved: OfficialDocsURL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("MULTICA_DOCS_URL", tc.explicit)
			t.Setenv("DOCS_URL", tc.proxy)
			t.Setenv("MULTICA_APP_URL", tc.appURL)
			if got := DocsURL(); got != tc.wantDocs {
				t.Errorf("DocsURL() = %q, want %q", got, tc.wantDocs)
			}
			if got := ResolvedDocsURL(); got != tc.wantResolved {
				t.Errorf("ResolvedDocsURL() = %q, want %q", got, tc.wantResolved)
			}
		})
	}
}

func TestDocsURLUsesFrontendOrigin(t *testing.T) {
	clearEnv(t)
	t.Setenv("DOCS_URL", "http://docs:3000")
	t.Setenv("FRONTEND_ORIGIN", "https://web.example.test")
	if got := DocsPage("/auth-tokens#rate-limits"); got != "https://web.example.test/docs/auth-tokens#rate-limits" {
		t.Fatalf("DocsPage = %q", got)
	}
}

func TestSupportEmail(t *testing.T) {
	clearEnv(t)
	if got := SupportEmail(); got != OfficialSupportEmail {
		t.Fatalf("default SupportEmail = %q", got)
	}
	t.Setenv("MULTICA_SUPPORT_EMAIL", " help@example.test ")
	if got := SupportEmail(); got != "help@example.test" {
		t.Fatalf("configured SupportEmail = %q", got)
	}
	for _, bad := range []string{"not-an-email", "a@b", `"x"@example.test`, "a@example.test<script>", "Name <a@example.test>"} {
		t.Setenv("MULTICA_SUPPORT_EMAIL", bad)
		if got := SupportEmail(); got != OfficialSupportEmail {
			t.Errorf("SupportEmail(%q) = %q, want fallback", bad, got)
		}
		if got := ConfiguredSupportEmail(); got != "" {
			t.Errorf("ConfiguredSupportEmail(%q) = %q, want empty", bad, got)
		}
	}
}

func TestFeedbackAndSwitches(t *testing.T) {
	clearEnv(t)
	if FeedbackURL() != "" || FeedbackDisabled() || OfficialLinksHidden() || GitHubStarsDisabled() {
		t.Fatal("defaults must be off")
	}
	t.Setenv("MULTICA_FEEDBACK_URL", "https://git.example.test/org/repo/issues/")
	if got := FeedbackURL(); got != "https://git.example.test/org/repo/issues" {
		t.Fatalf("FeedbackURL = %q", got)
	}
	for _, bad := range []string{"javascript:alert(1)", "https://git.example.test/a b", "https://git.example.test/\u2028x"} {
		t.Setenv("MULTICA_FEEDBACK_URL", bad)
		if got := FeedbackURL(); got != "" {
			t.Fatalf("FeedbackURL accepted %q", got)
		}
	}
	for _, v := range []string{"true", "1", "TRUE"} {
		t.Setenv("MULTICA_FEEDBACK_DISABLED", v)
		t.Setenv("MULTICA_HIDE_OFFICIAL_LINKS", v)
		t.Setenv("MULTICA_GITHUB_STARS_DISABLED", v)
		if !FeedbackDisabled() || !OfficialLinksHidden() || !GitHubStarsDisabled() {
			t.Fatalf("%q must enable switches", v)
		}
	}
	t.Setenv("MULTICA_HIDE_OFFICIAL_LINKS", "yes")
	if OfficialLinksHidden() {
		t.Fatal("only true/1 enable a switch")
	}
}
