package wakeupcallback

import (
	"errors"
	"strings"
	"testing"
)

func TestTokenShapeAndHash(t *testing.T) {
	token, hash, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if !WellFormed(token) || !strings.HasPrefix(token, TokenPrefix) || len(token) != len(TokenPrefix)+43 {
		t.Fatalf("token shape: %d chars", len(token))
	}
	if string(hash) != string(Hash(token)) || len(hash) != 32 {
		t.Fatal("hash must be the token's SHA-256")
	}
	other, _, _ := NewToken()
	if other == token {
		t.Fatal("tokens must differ")
	}
	for _, bad := range []string{"", "mwc_", "mat_" + token[4:], token + "x", token[:len(token)-1] + "!"} {
		if WellFormed(bad) {
			t.Errorf("%q must not be well formed", bad)
		}
	}
}

func TestParseOutcome(t *testing.T) {
	o, err := Parse(nil)
	if err != nil || o.Status != StatusReported || o.Success != nil {
		t.Fatalf("empty body: %+v %v", o, err)
	}
	o, err = Parse([]byte(`{"status":"exited","exit_code":2,"summary":"tests failed","details":{"run":7}}`))
	if err != nil || *o.Success || *o.ExitCode != 2 {
		t.Fatalf("exit 2: %+v %v", o, err)
	}
	o, err = Parse([]byte(`{"status":"exited","exit_code":0}`))
	if err != nil || !*o.Success {
		t.Fatalf("exit 0: %+v %v", o, err)
	}
	o, err = Parse([]byte(`{"status":"timed_out"}`))
	if err != nil || *o.Success {
		t.Fatalf("timed out reads as failure: %+v %v", o, err)
	}
	for _, body := range []string{
		`{"status":"done"}`,
		`{"status":"signaled"}`,
		`{"unknown":1}`,
		`{"details":[1,2]}`,
		`{"summary":"` + strings.Repeat("x", MaxSummaryRunes+1) + `"}`,
		`not json`,
	} {
		if _, err := Parse([]byte(body)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%.40s: want ErrInvalid, got %v", body, err)
		}
	}
	long := strings.Repeat("line\n", 4000)
	o, err = Parse([]byte(`{"log_tail":"` + strings.ReplaceAll(long, "\n", `\n`) + `"}`))
	if err != nil || len(o.LogTail) > MaxLogTailBytes || !strings.HasPrefix(o.LogTail, "line") {
		t.Fatalf("log tail is cut to the last lines: %d %v", len(o.LogTail), err)
	}
}

func TestTailBytesKeepsValidUTF8(t *testing.T) {
	s := strings.Repeat("é", 100)
	got := TailBytes(s, 51)
	if len(got) > 51 || strings.ContainsRune(got, '�') {
		t.Fatalf("got %q", got)
	}
}
