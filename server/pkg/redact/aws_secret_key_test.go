package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactAWSSecretKeyForms(t *testing.T) {
	t.Parallel()
	const m = "[REDACTED AWS SECRET]"
	k40, k64 := asm("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY"), asm("0123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdef")
	for _, tc := range []struct {
		in, want, comment string
		wantJSON          bool
	}{
		{"AWS_SECRET_ACCESS_KEY=" + k40, "AWS_SECRET_ACCESS_KEY=" + m, "AWS_SECRET_ACCESS_KEY=" + m, false},
		{`AWS_SECRET_ACCESS_KEY="` + k40 + `"`, "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", `AWS_SECRET_ACCESS_KEY="` + m + `"`, false},
		{"export AWS_SECRET_ACCESS_KEY='" + k40 + "'", "export AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", "export AWS_SECRET_ACCESS_KEY='" + m + "'", false},
		{`{"SecretAccessKey": "` + k40 + `"}`, `{"SecretAccessKey": "` + m + `"}`, `{"SecretAccessKey": "` + m + `"}`, true},
		{`"{\"SecretAccessKey\": \"` + k40 + `\"}"`, `"{\"SecretAccessKey\": \"` + m + `\"}"`, `"{\"SecretAccessKey\": \"` + m + `\"}"`, true},
		{`{\\\\\\\"SecretAccessKey\\\\\\\": \\\\\\\"` + k40 + `\\\\\\\"}`, `{\\\\\\\"SecretAccessKey\\\\\\\": \\\\\\\"` + m + `\\\\\\\"}`, `{\\\\\\\"SecretAccessKey\\\\\\\": \\\\\\\"` + m + `\\\\\\\"}`, false},
		{"AWS_SECRET_ACCESS_KEY=" + k64, "AWS_SECRET_ACCESS_KEY=" + m, "AWS_SECRET_ACCESS_KEY=" + m, false},
	} {
		for _, r := range []struct {
			fn   func(string) string
			want string
		}{{Text, tc.want}, {Prose, tc.want}, {Comment, tc.comment}} {
			got := r.fn(tc.in)
			if got != r.want || strings.Contains(got, k40) || strings.Contains(got, k64) || (tc.wantJSON && !json.Valid([]byte(got))) || r.fn(got) != got {
				t.Errorf("%q -> %q, want %q", tc.in, got, r.want)
			}
		}
	}
	for _, tc := range [][2]string{
		{`{"name":"AWS_SECRET_ACCESS_KEY","value":"` + k40 + `"}`, `{"name":"AWS_SECRET_ACCESS_KEY","value":"[REDACTED CREDENTIAL]"}`},
		{"- name: AWS_SECRET_ACCESS_KEY\n  value: " + k40, "- name: AWS_SECRET_ACCESS_KEY\n  value: [REDACTED CREDENTIAL]"},
	} {
		for _, fn := range []func(string) string{Text, Prose} {
			if got := fn(tc[0]); got != tc[1] || fn(got) != got {
				t.Errorf("env pair %q -> %q, want %q", tc[0], got, tc[1])
			}
		}
	}
	if got := InputMap(map[string]any{"name": "AWS_SECRET_ACCESS_KEY", "value": k40}); got["value"] != "[REDACTED CREDENTIAL]" {
		t.Errorf("InputMap = %#v, want [REDACTED CREDENTIAL]", got)
	}
	for _, safe := range []string{`{"SecretAccessKey": "` + k40[:39] + `"}`, "AWS_SECRET_ACCESS_KEY_FILE=/run/secrets/aws", "Set AWS_SECRET_ACCESS_KEY before running."} {
		if got := Text(safe); got != safe || len(Find(safe)) != 0 {
			t.Errorf("safe input %q altered to %q", safe, got)
		}
	}
	for _, tc := range []struct{ in, secret, want string }{
		{`{"SecretAccessKey": "` + k40 + `"}`, k40, `{"SecretAccessKey": "` + m + `"}`},
		{"AWS_SECRET_ACCESS_KEY=" + k64, k64, "AWS_SECRET_ACCESS_KEY=" + m},
		{`aws\_secret\_access\_key="` + k40 + `"`, k40, `aws\_secret\_access\_key="` + m + `"`},
	} {
		ms := FindBoundedMarkdownEscaped(tc.in, 1<<20)
		if len(ms) != 1 || ms[0].Rule != RuleAWSSecretKey || ms[0].Value != tc.secret || ms[0].Placeholder != m || Mask(ms[0]) != "••••" || Replace(tc.in, ms) != tc.want || (strings.HasPrefix(tc.in, "{") && !json.Valid([]byte(Replace(tc.in, ms)))) {
			t.Errorf("Find(%q) = %+v, Replace = %q, want %q", tc.in, ms, Replace(tc.in, ms), tc.want)
		}
	}
}

func TestRedactCompactJSONArrayAndQuoteBoundaries(t *testing.T) {
	t.Parallel()
	k40 := asm("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY")
	k64 := asm("0123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdef")

	for _, tc := range []struct {
		name  string
		elems []string
		want  []string
		leaks []string
	}{
		{
			name:  "40-char AWS secret",
			elems: []string{"AWS_SECRET_ACCESS_KEY=" + k40, "AWS_REGION=us-east-1"},
			want:  []string{"AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]", "AWS_REGION=us-east-1"},
			leaks: []string{k40[:12], k40[28:]},
		},
		{
			name:  "64-char AWS secret",
			elems: []string{"AWS_SECRET_ACCESS_KEY=" + k64, "AWS_REGION=us-east-1"},
			want:  []string{"AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]", "AWS_REGION=us-east-1"},
			leaks: []string{k64[:12], k64[40:]},
		},
		{
			name:  "short value",
			elems: []string{"AWS_SECRET_ACCESS_KEY=shortsecret123", "AWS_REGION=us-east-1"},
			want:  []string{"AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", "AWS_REGION=us-east-1"},
			leaks: []string{"shortsecret123"},
		},
		{
			name:  "value containing escaped quote",
			elems: []string{`AWS_SECRET_ACCESS_KEY=part1"part2`, "AWS_REGION=us-east-1"},
			want:  []string{"AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", "AWS_REGION=us-east-1"},
			leaks: []string{"part1", "part2"},
		},
		{
			name:  "value ending in backslash",
			elems: []string{`AWS_SECRET_ACCESS_KEY=trail\`, "AWS_REGION=us-east-1"},
			want:  []string{"AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", "AWS_REGION=us-east-1"},
			leaks: []string{"trail"},
		},
		{
			name:  "empty value first",
			elems: []string{"AWS_SECRET_ACCESS_KEY=", "AWS_REGION=us-east-1"},
			want:  []string{"AWS_SECRET_ACCESS_KEY=", "AWS_REGION=us-east-1"},
		},
		{
			name:  "empty value last",
			elems: []string{"AWS_REGION=us-east-1", "AWS_SECRET_ACCESS_KEY="},
			want:  []string{"AWS_REGION=us-east-1", "AWS_SECRET_ACCESS_KEY="},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.elems)
			if err != nil {
				t.Fatal(err)
			}
			got := Text(string(raw))
			var parsed []string
			if err := json.Unmarshal([]byte(got), &parsed); err != nil {
				t.Fatalf("Text(%s) produced invalid JSON %q: %v", raw, got, err)
			}
			if len(parsed) != len(tc.want) || parsed[0] != tc.want[0] || parsed[1] != tc.want[1] {
				t.Fatalf("parsed = %#v, want %#v (raw output %q)", parsed, tc.want, got)
			}
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Fatalf("leak %q remained in %q", leak, got)
				}
			}
			if twice := Text(got); twice != got {
				t.Fatalf("second pass changed output: %q -> %q", got, twice)
			}

			// Same compact array nested as a JSON-escaped string.
			outer, err := json.Marshal(map[string]string{"env": string(raw)})
			if err != nil {
				t.Fatal(err)
			}
			gotOuter := Text(string(outer))
			var decoded map[string]string
			if err := json.Unmarshal([]byte(gotOuter), &decoded); err != nil {
				t.Fatalf("Text(%s) produced invalid outer JSON %q: %v", outer, gotOuter, err)
			}
			var inner []string
			if err := json.Unmarshal([]byte(decoded["env"]), &inner); err != nil {
				t.Fatalf("inner env is invalid JSON %q: %v", decoded["env"], err)
			}
			if len(inner) != len(tc.want) || inner[0] != tc.want[0] || inner[1] != tc.want[1] {
				t.Fatalf("inner = %#v, want %#v (outer output %q)", inner, tc.want, gotOuter)
			}
			for _, leak := range tc.leaks {
				if strings.Contains(gotOuter, leak) {
					t.Fatalf("leak %q remained in outer JSON %q", leak, gotOuter)
				}
			}
			if twice := Text(gotOuter); twice != gotOuter {
				t.Fatalf("second pass changed outer output: %q -> %q", gotOuter, twice)
			}
		})
	}

	// Single-quoted compact items (including empty values) also stop at their closing quote.
	for _, tc := range []struct{ in, want string }{
		{"['AWS_SECRET_ACCESS_KEY=" + k40 + "','AWS_REGION=us-east-1']", "['AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]','AWS_REGION=us-east-1']"},
		{"['AWS_SECRET_ACCESS_KEY=','AWS_REGION=us-east-1']", "['AWS_SECRET_ACCESS_KEY=','AWS_REGION=us-east-1']"},
	} {
		if got := Text(tc.in); got != tc.want || Text(got) != got {
			t.Fatalf("Text(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Adjacent concatenated value after a closed quote is still masked, and code
	// like strings.HasPrefix(l, "API_KEY=") keeps its existing Text behavior.
	if got := Text(`"DB_PASSWORD="hunter2" next`); strings.Contains(got, "hunter2") {
		t.Fatalf("adjacent secret after empty quoted name leaked: %q", got)
	}
	if in := `strings.HasPrefix(l, "API_KEY=")`; Text(in) == in {
		t.Fatalf("Text(%q) unexpectedly unchanged", in)
	}

	// Without a quote opening before the name, a quote inside the value is masked in full.
	for _, tc := range []struct {
		in, want string
		leaks    []string
	}{
		{`AWS_SECRET_ACCESS_KEY=abc"def`, "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", []string{"abc", "def"}},
		{`AWS_SECRET_ACCESS_KEY=abc\"def`, "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", []string{"abc", "def"}},
		{`AWS_SECRET_ACCESS_KEY=abc'def`, "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", []string{"abc", "def"}},
		{`aws_secret_access_key=os.environ["X"]`, "aws_secret_access_key=[REDACTED CREDENTIAL]", []string{"os.environ"}},
	} {
		got := Text(tc.in)
		if got != tc.want || Text(got) != got {
			t.Fatalf("Text(%q) = %q, want %q", tc.in, got, tc.want)
		}
		for _, leak := range tc.leaks {
			if strings.Contains(got, leak) {
				t.Fatalf("leak %q remained in %q", leak, got)
			}
		}
	}
}

func TestRedactShellQuoteContinuationAndWhitespaceBoundaries(t *testing.T) {
	t.Parallel()
	const r = "[REDACTED CREDENTIAL]"
	k40 := asm("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY")

	for _, tc := range []struct{ name, in, want string }{
		{"shell single-quote escape", `docker run -e 'DB_PASSWORD=it'\''s-example' app`, `docker run -e 'DB_PASSWORD=` + r + ` app`},
		{"shell double-quote adjacent", `docker run -e "DB_PASSWORD=abc"def-example app`, `docker run -e "DB_PASSWORD=` + r + ` app`},
		{"shell double-quote comma", `docker run -e "DB_PASSWORD=abc",def-example app`, `docker run -e "DB_PASSWORD=` + r + ` app`},
		{"shell empty quote then JSON object", `docker run -e "APP_SECRET="'{"user":"x","pw":"hunter2"}' app`, `docker run -e "APP_SECRET=` + r + ` app`},
		{"shell quoted JSON object value", `docker run -e "APP_SECRET={"user":"x","pw":"hunter2"}" app`, `docker run -e "APP_SECRET=` + r + ` app`},
		{"shell double-quote comma-quote", `docker run -e "DB_PASSWORD=abc"","def-example app`, `docker run -e "DB_PASSWORD=` + r + ` app`},
		{"sh -c escaped quote continuation", `sh -c "docker run -e \"DB_PASSWORD=abc\""def-example" app"`, `sh -c "docker run -e \"DB_PASSWORD=` + r + ` app"`},
		{"bare bracket then text", `docker run -e "DB_PASSWORD=abc"]def-example app`, `docker run -e "DB_PASSWORD=` + r + ` app`},
		{"bare brace then text", `docker run -e "DB_PASSWORD=abc"}def-example app`, `docker run -e "DB_PASSWORD=` + r + ` app`},
		{"bracket then same-depth quote", `docker run -e "DB_PASSWORD=abc"]"def-example" app`, `docker run -e "DB_PASSWORD=` + r + ` app`},
		{"comma then deeper-escaped quote", `docker run -e "DB_PASSWORD=abc",\"def-example app`, `docker run -e "DB_PASSWORD=` + r + ` app`},
		{"JSON object continuation", `{"a":"DB_PASSWORD=abc","b":"ok"}`, `{"a":"DB_PASSWORD=` + r + `","b":"ok"}`},
		{"JSON array inside object", `{"env":["DB_PASSWORD=abc"],"b":1}`, `{"env":["DB_PASSWORD=` + r + `"],"b":1}`},
		{"JSON array with space after comma", `["DB_PASSWORD=abc", "next"]`, `["DB_PASSWORD=` + r + `", "next"]`},
		{"empty quoted value before credential", `["DB_PASSWORD=","API_KEY=secret123"]`, `["DB_PASSWORD=","API_KEY=` + r + `"]`},
		{"nested JSON string holding quoted assignment", `{"msg":"\"DB_PASSWORD=abc\""}`, `{"msg":"\"DB_PASSWORD=` + r + `\""}`},
		{"nested JSON string with trailing text", `{"msg":"\"DB_PASSWORD=abc\"def"}`, `{"msg":"\"DB_PASSWORD=` + r + `"}`},
		{"vertical tab before value", "DB_PASSWORD=\vdef-example", "DB_PASSWORD=" + r},
		{"vertical tab inside value", "DB_PASSWORD=abc\vdef-example", "DB_PASSWORD=" + r},
		{"non-breaking space before value", "DB_PASSWORD=\u00a0def-example", "DB_PASSWORD=" + r},
		{"non-breaking space inside value", "DB_PASSWORD=abc\u00a0def-example", "DB_PASSWORD=" + r},
		{"AWS secret vertical tab before value", "AWS_SECRET_ACCESS_KEY=\v" + k40, "AWS_SECRET_ACCESS_KEY=" + r},
		{"AWS secret NBSP before value", "AWS_SECRET_ACCESS_KEY=\u00a0" + k40, "AWS_SECRET_ACCESS_KEY=" + r},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Text(tc.in); got != tc.want {
				t.Fatalf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if twice := Text(tc.want); twice != tc.want {
				t.Fatalf("Text is not idempotent: %q -> %q", tc.want, twice)
			}
			gotMap := InputMap(map[string]any{"command": tc.in, "argv": []string{tc.in}})
			if gotMap["command"] != tc.want {
				t.Fatalf("InputMap command = %#v, want %q", gotMap["command"], tc.want)
			}
			if argv, _ := gotMap["argv"].([]string); len(argv) != 1 || argv[0] != tc.want {
				t.Fatalf("InputMap argv = %#v, want [%q]", argv, tc.want)
			}
		})
	}
}
