// Package processhardening keeps the server's memory out of reach of other
// processes in the same container. The process holds decrypted credentials
// (the agent secret data key, database and provider credentials), so a core
// file or a same-user read of /proc/<pid>/mem or /proc/<pid>/environ would
// expose them.
package processhardening

import (
	"strconv"
	"strings"
)

// EnvAllowDump opts out, for debugging a process with a core dump or a
// debugger attached. Accepts the usual boolean spellings.
const EnvAllowDump = "MULTICA_ALLOW_PROCESS_DUMP"

// Result reports what Apply did. Supported is false on platforms where the
// hardening is not implemented (it is Linux-only).
type Result struct {
	Supported bool
	Skipped   bool
}

// Apply disables core dumps and marks the process non-dumpable, unless
// EnvAllowDump is set. A nil getenv reads nothing and always applies.
func Apply(getenv func(string) string) (Result, error) {
	if getenv != nil && allowDump(getenv(EnvAllowDump)) {
		return Result{Supported: supported, Skipped: true}, nil
	}
	if err := apply(); err != nil {
		return Result{Supported: supported}, err
	}
	return Result{Supported: supported}, nil
}

func allowDump(raw string) bool {
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	return err == nil && v
}
