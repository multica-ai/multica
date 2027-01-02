package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/spf13/cobra"
)

func TestProjectSkillCommands(t *testing.T) {
	const project = "11111111-1111-4111-8111-111111111111"
	const skill = "22222222-2222-4222-8222-222222222222"
	const path = "/api/projects/" + project + "/skills"
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/api/skills":
			fmt.Fprintf(w, `[{"id":%q,"name":"go-tests"}]`, skill)
		case path:
			fmt.Fprintf(w, `{"skills":[{"id":%q,"name":"go-tests"}]}`, skill)
		case path + "/" + skill:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws")
	t.Setenv("MULTICA_TOKEN", "test-token")
	for _, tc := range []struct {
		name, input string
		fail        bool
	}{
		{"add", "go-tests", false}, {"list", "", false}, {"remove", skill, false}, {"add", skill, false}, {"add", "unknown", true}, {"remove", "../skills", true},
	} {
		cmd := &cobra.Command{Use: tc.name}
		cmd.Flags().String("skill", tc.input, "")
		cmd.Flags().String("output", "json", "")
		if err := runProjectSkill(cmd, []string{project, tc.input}); (err != nil) != tc.fail {
			t.Fatalf("%s %s: %v", tc.name, tc.input, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"GET /api/skills", "PUT " + path + "/" + skill, "GET " + path, "DELETE " + path + "/" + skill, "PUT " + path + "/" + skill, "GET /api/skills"}) {
		t.Fatalf("requests: %v", calls)
	}
}
