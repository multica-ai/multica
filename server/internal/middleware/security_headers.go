package middleware

import "net/http"

// SecurityHeaders sets the hardening headers that are the same on every
// response. ContentSecurityPolicy owns the policy that varies per request.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		// For browsers without CSP frame-ancestors, which overrides this one.
		// SAMEORIGIN because the app frames attachment previews.
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}
