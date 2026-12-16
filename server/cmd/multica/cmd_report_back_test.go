package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestReportBackErrorKeepsTheServerReason(t *testing.T) {
	refused := &cli.HTTPError{Method: "POST", Path: "/api/report-backs/x", StatusCode: http.StatusForbidden,
		Body: `{"error":"only a run of the delegated agent on the delegated issue can report back"}`}
	got := cli.FormatError(reportBackError(refused), false)
	if !strings.Contains(got, "only a run of the delegated agent") {
		t.Fatalf("403 lost the server's reason: %q", got)
	}
	if !errors.As(reportBackError(refused), new(*cli.HTTPError)) {
		t.Fatal("the HTTP error must stay wrapped for the exit code")
	}
	server := &cli.HTTPError{Method: "POST", Path: "/api/report-backs/x", StatusCode: http.StatusInternalServerError, Body: `{"error":"internal error"}`}
	if reportBackError(server) != error(server) {
		t.Fatal("other statuses keep the generic copy")
	}
}

func TestParseReportDuration(t *testing.T) {
	cases := map[string]int64{"5m": 300, "1h": 3600, "2d": 172800}
	for in, want := range cases {
		got, err := parseReportDuration("watchdog", in)
		if err != nil || got != want {
			t.Fatalf("%s: got %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := parseReportDuration("watchdog", "soon"); err == nil {
		t.Fatal("a bad duration must be refused")
	}
}
