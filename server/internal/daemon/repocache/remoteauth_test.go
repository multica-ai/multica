package repocache

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func TestWithRemoteAuthFor_ScopesHeaderToRemoteURL(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	// A pre-existing env-scoped config entry must survive.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.name")
	t.Setenv("GIT_CONFIG_VALUE_0", "Host User")

	const remote = "https://github.com/acme/demo.git"
	var asked []string
	ctx := WithRemoteAuth(context.Background(), func(_ context.Context, remoteURL string) (string, string, bool) {
		asked = append(asked, remoteURL)
		return "x-access-token", "ghs_scoped", remoteURL == remote
	})

	authed := withRemoteAuthFor(ctx, remote)
	want := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:ghs_scoped"))
	get := func(ctx context.Context, url string) string {
		out, _ := newGitCommandContext(ctx, "config", "--get-urlmatch", "http.extraheader", url).Output()
		return strings.TrimSpace(string(out))
	}
	if got := get(authed, remote+"/info/refs"); got != want {
		t.Fatalf("header for the authorized remote = %q, want %q", got, want)
	}
	if got := get(authed, "https://github.com/acme/other.git/info/refs"); got != "" {
		t.Fatalf("header leaked to another repository: %q", got)
	}
	if out, _ := newGitCommandContext(authed, "config", "--get", "user.name").Output(); strings.TrimSpace(string(out)) != "Host User" {
		t.Fatalf("pre-existing GIT_CONFIG entry lost: %q", out)
	}

	// A remote the func declines gets no header, and no func means no lookup.
	if got := get(withRemoteAuthFor(ctx, "https://github.com/acme/other.git"), "https://github.com/acme/other.git/info/refs"); got != "" {
		t.Fatalf("declined remote got a header: %q", got)
	}
	if len(asked) != 2 {
		t.Fatalf("auth func calls = %v, want 2", asked)
	}
	if got := gitConfigFromContext(withRemoteAuthFor(context.Background(), remote)); got != nil {
		t.Fatalf("expected no config without a RemoteAuthFunc, got %v", got)
	}
}
