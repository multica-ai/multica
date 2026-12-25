package daemon

import (
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// toolOutputPreviewBudget keeps the existing byte budget for tool_result
// previews. It does not limit the full output consumed by the agent.
const toolOutputPreviewBudget = 8192

// toolOutputPreview returns the longest complete-rune prefix within the budget,
// and whether anything was dropped to fit it. Normalize malformed UTF-8 and
// NULs with the existing persistence sanitizer first, so normalization cannot
// expand a byte-bounded preview past the budget.
//
// truncated describes the SOURCE record only: it says the remainder was never
// uploaded and cannot be recovered by scrolling or expanding. Whatever a client
// does to fit the preview on screen is a separate, reversible concern.
func toolOutputPreview(raw string) (preview string, truncated bool) {
	output := util.SanitizeTextForPostgres(raw)
	if len(output) <= toolOutputPreviewBudget {
		return output, false
	}
	// A name/value pair may straddle the cut, so mask pairs before clipping.
	// Masking reads a bounded window: the rest of the output is dropped anyway.
	window, clipped := clipUTF8(output, 2*toolOutputPreviewBudget)
	preview, truncated = clipUTF8(redact.EnvPairs(window), toolOutputPreviewBudget)
	return preview, truncated || clipped
}

// clipUTF8 returns the longest complete-rune prefix of s within limit bytes,
// and whether anything was dropped. s must be valid UTF-8, so at most three
// continuation bytes are skipped.
func clipUTF8(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	for !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit], true
}
