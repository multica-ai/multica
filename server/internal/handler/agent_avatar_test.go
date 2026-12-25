package handler

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestServeRobotAvatar(t *testing.T) {
	router := chi.NewRouter()
	router.Get(RobotAvatarPath+"{robotPNG}", ServeRobotAvatar)
	get := func(name string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, RobotAvatarPath+name, nil))
		return w
	}
	for _, name := range []string{"0.png", "647.png"} {
		w := get(name)
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("%s: %d %v", name, w.Code, w.Header())
		}
		if !bytes.Equal(w.Body.Bytes(), get(name).Body.Bytes()) {
			t.Errorf("%s changed on a second read", name)
		}
		img, err := png.Decode(w.Body)
		if err != nil || img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 {
			t.Fatalf("%s: invalid robot PNG: %v", name, err)
		}
	}
	for _, name := range []string{"-1.png", "648.png", "00.png", "1.svg", "1.png.png", "xyz.png"} {
		if w := get(name); w.Code != 404 {
			t.Errorf("%s: got %d, want 404", name, w.Code)
		}
	}
}

func TestRobotAvatarCombinations(t *testing.T) {
	// Check the visible cells, independent of PNG compression and metadata.
	seen := make(map[string]int)
	for seed := range robotCount {
		img, err := png.Decode(bytes.NewReader(renderRobot(seed)))
		if err != nil {
			t.Fatal(err)
		}
		var pixels []byte
		for y := 4; y < 128; y += 8 {
			for x := 4; x < 128; x += 8 {
				r, g, b, _ := img.At(x, y).RGBA()
				pixels = append(pixels, byte(r>>8), byte(g>>8), byte(b>>8))
			}
		}
		if other, ok := seen[string(pixels)]; ok {
			t.Fatalf("seeds %d and %d render identically", other, seed)
		}
		seen[string(pixels)] = seed
	}
}

func TestSuggestRobot(t *testing.T) {
	existing := []pgtype.Text{{String: "emoji:👾", Valid: true}, {String: RobotAvatarPath + "invalid.png", Valid: true}, {}}
	colors, shapes, pairs := map[int]bool{}, map[int]bool{}, map[int]bool{}
	for i := range robotPairs {
		path := suggestRobot(existing)
		seed, ok := robotSeed(strings.TrimPrefix(path, RobotAvatarPath))
		if !ok {
			t.Fatalf("invalid suggestion %s", path)
		}
		color, shape := seed%len(robotPalettes), seed/len(robotPalettes)%len(robotHeads)
		if i < 6 && (colors[color] || shapes[shape]) {
			t.Fatalf("repeated color or head at %d: %s", i, path)
		}
		if pairs[seed%robotPairs] {
			t.Fatalf("repeated pair at %d: %s", i, path)
		}
		colors[color], shapes[shape], pairs[seed%robotPairs] = true, true, true
		existing = append(existing, pgtype.Text{String: path, Valid: true})
	}
	var full []pgtype.Text
	for seed := range robotCount {
		full = append(full, pgtype.Text{String: RobotAvatarPath + strconv.Itoa(seed) + ".png", Valid: true})
	}
	if got := suggestRobot(full[1:]); got != full[0].String {
		t.Fatalf("expected last unused avatar, got %s", got)
	}
	if _, ok := robotSeed(strings.TrimPrefix(suggestRobot(full), RobotAvatarPath)); !ok {
		t.Fatal("no fallback after exhaustion")
	}
}

func TestSuggestAgentAvatar(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	w := httptest.NewRecorder()
	testHandler.SuggestAgentAvatar(w, newRequest(http.MethodGet, "/api/agent-avatars/suggestion", nil))
	var result struct {
		URL string `json:"avatar_url"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || !strings.HasPrefix(result.URL, RobotAvatarPath) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("suggestion: %d %s", w.Code, w.Body)
	}
	other := newRequest(http.MethodGet, "/api/agent-avatars/suggestion", nil)
	other.Header.Set("X-Workspace-ID", "c7681414-4bec-4257-87e5-27c945acfdbe")
	w = httptest.NewRecorder()
	testHandler.SuggestAgentAvatar(w, other)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 outside a member's workspace, got %d", w.Code)
	}
}
