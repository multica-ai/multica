package telegram

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// MenuConfig is an installation-scoped menu authorized by member.
// Requests are ordinary text sent through the router,
// not tool calls or a substitute for the agent's confirmation policy.
type MenuConfig struct {
	Audience MenuAudience `json:"audience"`
	RootText string       `json:"root_text"`
	BackText string       `json:"back_text"`
	Pages    []MenuPage   `json:"pages"`
}

type MenuAudience struct {
	Mode    string   `json:"mode"`
	UserIDs []string `json:"user_ids,omitempty"`
}

func (m *MenuConfig) allows(userID string) bool {
	if m == nil {
		return false
	}
	if m.Audience.Mode == "all_bound" {
		return true
	}
	for _, id := range m.Audience.UserIDs {
		if id == userID {
			return true
		}
	}
	return false
}

type MenuPage struct {
	Command string       `json:"command"`
	Title   string       `json:"title"`
	Actions []MenuAction `json:"actions"`
}

type MenuAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Request string `json:"request"`
}

var menuIDPattern = regexp.MustCompile(`^[a-z0-9_]{1,24}$`)

var ErrInvalidMenuConfig = errors.New("telegram: invalid menu config")

// ValidateMenuConfig bounds keyboards and callback payloads before storage or
// channel construction. Nil preserves the existing, menu-free installation.
func ValidateMenuConfig(m *MenuConfig) error {
	if m == nil {
		return nil
	}
	if len(m.Pages) == 0 || len(m.Pages) > 32 {
		return fmt.Errorf("%w: menu requires 1–32 pages", ErrInvalidMenuConfig)
	}
	if m.Audience.Mode != "selected" && m.Audience.Mode != "all_bound" {
		return fmt.Errorf("%w: audience.mode must be selected or all_bound", ErrInvalidMenuConfig)
	}
	if m.Audience.Mode == "all_bound" && len(m.Audience.UserIDs) > 0 {
		return fmt.Errorf("%w: all_bound cannot specify user_ids", ErrInvalidMenuConfig)
	}
	if len(m.Audience.UserIDs) > 100 {
		return fmt.Errorf("%w: at most 100 selected members", ErrInvalidMenuConfig)
	}
	seen := map[string]bool{}
	for _, id := range m.Audience.UserIDs {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.String() != id || seen[id] {
			return fmt.Errorf("%w: invalid or duplicate audience user ID", ErrInvalidMenuConfig)
		}
		seen[id] = true
	}
	if strings.TrimSpace(m.RootText) == "" || len(m.RootText) > 512 || strings.TrimSpace(m.BackText) == "" || len(m.BackText) > 64 {
		return fmt.Errorf("%w: menu root_text and back_text are required (maximum 512/64 bytes)", ErrInvalidMenuConfig)
	}
	pages := make(map[string]bool)
	for _, p := range m.Pages {
		if !menuIDPattern.MatchString(p.Command) || p.Command == "root" || p.Command == "new" || p.Command == "clear" || p.Command == "issue" || pages[p.Command] || len(p.Actions) == 0 || len(p.Actions) > 32 || strings.TrimSpace(p.Title) == "" || utf8.RuneCountInString(p.Title) > 128 || !utf8.ValidString(p.Title) {
			return fmt.Errorf("%w: invalid or duplicate menu page", ErrInvalidMenuConfig)
		}
		pages[p.Command] = true
		actions := make(map[string]bool)
		for _, a := range p.Actions {
			if !menuIDPattern.MatchString(a.ID) || actions[a.ID] || strings.TrimSpace(a.Label) == "" || len(a.Label) > 64 || strings.TrimSpace(a.Request) == "" || len(a.Request) > 4096 {
				return fmt.Errorf("%w: invalid or duplicate menu action", ErrInvalidMenuConfig)
			}
			actions[a.ID] = true
		}
	}
	return nil
}

func (m *MenuConfig) page(id string) (MenuPage, bool) {
	for _, p := range m.Pages {
		if p.Command == id {
			return p, true
		}
	}
	return MenuPage{}, false
}
