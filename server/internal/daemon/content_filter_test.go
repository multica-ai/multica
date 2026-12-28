package daemon

import "testing"

// A content-policy block is the provider's answer to this request, not a sign
// that the resumed session is broken, so it must not trigger a fresh-session
// rerun of the whole task.
func TestContentFilterDoesNotStartAnotherSession(t *testing.T) {
	t.Parallel()
	for _, message := range []string{
		"stream disconnected before completion: Incomplete response returned, reason: content_filter",
		`API Error: 400 {"error":{"type":"invalid_request_error","code":"content_filter"}}`,
	} {
		if reason, poisoned := classifyPoisonedError(message); poisoned {
			t.Errorf("filtered turn classified as a poisoned session: %s", reason)
		}
		if freshSessionMayHelp(message) {
			t.Errorf("content filtering must not cause an automatic fresh-session retry: %q", message)
		}
	}
}
