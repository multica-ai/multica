package localenv

import (
	"context"
	"testing"
)

func TestParsePublicHost(t *testing.T) {
	for value, want := range map[string]string{
		"":               "localhost",
		" devbox.lan ":   "devbox.lan",
		"192.168.1.10":   "192.168.1.10",
		"fd00::10":       "[fd00::10]",
		"[fd00::10]":     "[fd00::10]",
		"http://devbox":  "",
		"devbox.lan:80":  "",
		"devbox.lan/app": "",
		"me@devbox.lan":  "",
		"fe80::1%en0":    "",
	} {
		got, err := ParsePublicHost(value)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("ParsePublicHost(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
}

func TestPublicHostInDeclaredURLs(t *testing.T) {
	for _, tc := range []struct{ name, fields, host, url, ready string }{
		{"default", ``, "devbox.lan", "http://devbox.lan:41000", "http://localhost:41000"},
		{"no public host", `url = "http://$MULTICA_HOST:$MULTICA_PORT/docs"`, DefaultHost, "http://localhost:41000/docs", "http://localhost:41000/docs"},
		{"localhost with a path", `url = "http://localhost:$MULTICA_PORT/docs?a=1#b"`, "devbox.lan", "http://devbox.lan:41000/docs?a=1#b", "http://localhost:41000/docs?a=1#b"},
		{"variable", `url = "http://${MULTICA_HOST}:${MULTICA_PORT}"`, "[fd00::10]", "http://[fd00::10]:41000", "http://localhost:41000"},
		{"another host is kept", `url = "http://127.0.0.1:$MULTICA_PORT"`, "devbox.lan", "http://127.0.0.1:41000", "http://127.0.0.1:41000"},
		{"explicit ready is kept", `ready = "http://localhost:$MULTICA_PORT/healthz"`, "devbox.lan", "http://devbox.lan:41000", "http://localhost:41000/healthz"},
		{"explicit ready with the variable", `ready = "http://$MULTICA_HOST:$MULTICA_PORT/healthz"`, "devbox.lan", "http://devbox.lan:41000", "http://devbox.lan:41000/healthz"},
		{"no url", `url = ""`, "devbox.lan", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseConfig([]byte("[environments.web]\nstart = \"x\"\n" + tc.fields))
			if err != nil {
				t.Fatal(err)
			}
			def := cfg.Environments["web"]
			if got := publicURL(expandVars(def.URL, 41000, tc.host), tc.host); got != tc.url {
				t.Errorf("url = %q, want %q", got, tc.url)
			}
			if got := expandVars(def.Ready, 41000, tc.host); got != tc.ready {
				t.Errorf("ready = %q, want %q", got, tc.ready)
			}
		})
	}
}

func TestDetectorReportsThePublicHost(t *testing.T) {
	listeners := []Listener{{PID: 1, Port: 5173, Command: "node", Cwd: "/ws/task-a/workdir/app"}}
	d := fakeDetector(&listeners, nil, nil)
	d.PublicHost = "devbox.lan"
	d.Detect(context.Background(), resolveTaskA, notOwned)
	envs, err := d.Detect(context.Background(), resolveTaskA, notOwned)
	if err != nil || len(envs) != 1 || envs[0].URL != "http://devbox.lan:5173" {
		t.Fatalf("detected = %+v, %v; want one server at the public host", envs, err)
	}
}
