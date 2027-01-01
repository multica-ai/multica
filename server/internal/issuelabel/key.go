// Package issuelabel defines the name convention for issue labels only.
package issuelabel

import (
	"errors"
	"regexp"
	"strings"
)

// NamePattern is shared with the PostgreSQL predicates (C collation). Keep
// packages/core/labels/key.ts in sync. A comma would split a key in list URLs.
// Include non-ASCII spaces explicitly because the SQL uses C collation.
const spaces = "[:space:]\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000\ufeff"
const NamePattern = "^[^:," + spaces + "]+::[^:" + spaces + "][^:]*$"

var namePattern = regexp.MustCompile(NamePattern)
var ErrConflict = errors.New("choose only one issue label per key")

// Key returns "" for plain labels, including malformed historical names.
// Fold ASCII only so keys have the same identity in every database locale.
func Key(name string) string {
	if !namePattern.MatchString(name) {
		return ""
	}
	key, _, _ := strings.Cut(name, "::")
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, key)
}

// FilterKey recognizes the key:: token used alongside exact label UUIDs.
func FilterKey(token string) string {
	if !strings.HasSuffix(token, "::") {
		return ""
	}
	return Key(token + "x")
}

type Keys map[string]bool

// Add checks distinct labels in one explicit selection. Never apply this
// check to all existing links, which can predate the naming convention.
func (keys Keys) Add(name string) error {
	if k := Key(name); k != "" {
		if keys[k] {
			return ErrConflict
		}
		keys[k] = true
	}
	return nil
}
