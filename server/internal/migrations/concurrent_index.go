package migrations

import "regexp"

// concurrentIndexSQLRe matches a CREATE [UNIQUE] INDEX CONCURRENTLY or DROP
// INDEX CONCURRENTLY at the start of a file, after whitespace and comments.
var concurrentIndexSQLRe = regexp.MustCompile(
	`(?i)^(?:\s|--[^\n]*\n|/\*(?:[^*]|\*+[^*/])*\*+/)*` +
		`(?:CREATE\s+(?:UNIQUE\s+)?|DROP\s+)INDEX\s+CONCURRENTLY\b`)

// IsConcurrentIndexSQL reports whether a migration file is a concurrent index
// build or drop, which the runner executes without the session's timeouts.
// Looking only at the first statement is enough: the migration lint requires
// concurrent index DDL to be the only statement in its file and to match here.
func IsConcurrentIndexSQL(sql string) bool {
	return concurrentIndexSQLRe.MatchString(sql)
}
