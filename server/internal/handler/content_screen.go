package handler

import (
	"errors"
	"net/http"

	"github.com/multica-ai/multica/server/internal/contentscreen"
)

// contentScreenUnavailableMessage tells the writer their text was not saved,
// rather than a generic server error that reads as "try again blindly".
const contentScreenUnavailableMessage = "content screening is unavailable, so the text was not saved; try again shortly"

// screenContent redacts credentials from texts in place before they are
// stored (contentscreen). With screening off it does nothing. When the screen
// fails it writes 503 and returns false; the caller must return without
// storing anything.
func (h *Handler) screenContent(w http.ResponseWriter, r *http.Request, kind contentscreen.Kind, workspaceID, authorType, authorID string, texts ...*string) bool {
	err := contentscreen.Apply(r.Context(), h.ContentScreen, contentscreen.Request{
		Kind: kind, WorkspaceID: workspaceID, AuthorType: authorType, AuthorID: authorID,
	}, texts...)
	return !writeIfContentScreenFailed(w, err)
}

// writeIfContentScreenFailed answers a write the content screen refused. It
// reports false, writing nothing, for any other error.
func writeIfContentScreenFailed(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, contentscreen.ErrUnavailable) {
		return false
	}
	writeErrorCode(w, http.StatusServiceUnavailable, "content_screen_unavailable", contentScreenUnavailableMessage)
	return true
}
