package handler

import (
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const agentEmojiAvatarPrefix = "emoji:"

const (
	RobotAvatarPath = "/api/agent-avatars/v1/"
	robotPairs      = len(robotPalettes) * len(robotHeads)
	robotCount      = robotPairs * len(robotFaces) * len(robotBodies)
)

func robotSeed(filename string) (int, bool) {
	stem, ok := strings.CutSuffix(filename, ".png")
	if !ok || len(stem) > 3 {
		return 0, false
	}
	seed, err := strconv.Atoi(stem)
	return seed, err == nil && seed >= 0 && seed < robotCount && strconv.Itoa(seed) == stem
}

// The seed indexes public artwork only. No agent lookup, storage access or
// arbitrary image parameters. Cache at most one small PNG per combination.
var robotImages [robotCount]struct {
	once sync.Once
	png  []byte
}

func ServeRobotAvatar(w http.ResponseWriter, r *http.Request) {
	seed, ok := robotSeed(chi.URLParam(r, "robotPNG"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	entry := &robotImages[seed]
	entry.once.Do(func() { entry.png = renderRobot(seed) })
	if entry.png == nil {
		http.Error(w, "failed to render avatar", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Write(entry.png)
}

// A preview is a suggestion, not a reservation. Prefer distinct silhouettes
// and colors, then reuse the least common combinations as the directory grows.
func suggestRobot(avatars []pgtype.Text) string {
	var exact [robotCount]int
	var pairs [robotPairs]int
	var colors [len(robotPalettes)]int
	var shapes [len(robotHeads)]int
	for _, avatar := range avatars {
		name, found := strings.CutPrefix(avatar.String, RobotAvatarPath)
		if !found {
			continue
		}
		seed, ok := robotSeed(name)
		if !ok {
			continue
		}
		exact[seed]++
		pairs[seed%robotPairs]++
		colors[seed%len(robotPalettes)]++
		shapes[seed/len(robotPalettes)%len(robotHeads)]++
	}
	// Shuffling breaks ties without bias toward early palette entries.
	var best [3]int
	var selected int
	for i, seed := range rand.Perm(robotCount) {
		score := [3]int{
			exact[seed],
			pairs[seed%robotPairs],
			colors[seed%len(robotPalettes)] + shapes[seed/len(robotPalettes)%len(robotHeads)],
		}
		if i == 0 || slices.Compare(score[:], best[:]) < 0 {
			selected, best = seed, score
			if score == [3]int{} {
				break
			}
		}
	}
	return RobotAvatarPath + strconv.Itoa(selected) + ".png"
}

func (h *Handler) SuggestAgentAvatar(w http.ResponseWriter, r *http.Request) {
	member, ok := h.workspaceMember(w, r, h.resolveWorkspaceID(r))
	if !ok {
		return
	}
	avatars, err := h.Queries.ListActiveAgentAvatars(r.Context(), member.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to suggest agent avatar")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"avatar_url": suggestRobot(avatars)})
}

// newAgentAvatar resolves the avatar to persist for a newly created agent. An
// explicit value is validated through acceptAvatarURL — a create path is still
// a way to publish a storage object, so it carries the same authorization
// boundary as an update. ok=false means the error response is already written
// and the caller must abort.
func (h *Handler) newAgentAvatar(w http.ResponseWriter, r *http.Request, avatarURL *string, existing []pgtype.Text) (pgtype.Text, bool) {
	if avatarURL != nil && strings.TrimSpace(*avatarURL) != "" {
		accepted, ok := h.acceptAvatarURL(w, r, *avatarURL, "")
		if !ok {
			return pgtype.Text{}, false
		}
		return pgtype.Text{String: accepted, Valid: true}, true
	}
	return pgtype.Text{String: suggestRobot(existing), Valid: true}, true
}
