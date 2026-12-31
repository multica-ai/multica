package maintenance

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// The listener is reachable by anything that can open a loopback connection in
// its network namespace: another container of the pod, or a request the server
// itself was tricked into sending. Only a process that can read the server's
// files can present the token, which is what container exec gives an operator.

// TokenPath is where the listener on port leaves its token. The server and the
// CLI resolve it alike because both run in the same container.
func TokenPath(port string) string {
	return filepath.Join(os.TempDir(), "multica-maintenance-"+port+".token")
}

// ReadToken returns the token of the listener on port.
func ReadToken(port string) (string, error) {
	raw, err := os.ReadFile(TokenPath(port))
	if err != nil {
		return "", fmt.Errorf("read the maintenance token (run this in the backend container as the server's user, with MAINTENANCE_PORT set on the server): %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

// writeToken replaces the previous process's token. Creating the file anew,
// rather than truncating it, never follows a link or reuses a file someone
// else can read.
func writeToken(port, token string) error {
	path := TokenPath(port)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(token)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func requireToken(token string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte("Bearer " + token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"missing or wrong maintenance token"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
