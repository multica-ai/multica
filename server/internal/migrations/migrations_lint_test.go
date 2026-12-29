package migrations

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestMigrationNumericPrefixesAreUnique(t *testing.T) {
	files := migrationFilesForLint(t, "*.up.sql")

	// Migrations through 128 contain historical duplicate numeric prefixes.
	// From 129 onward, keep the numeric sequence unique so release tooling and
	// operators can identify one schema change unambiguously by its number.
	const firstUniqueMigrationNumber = 129
	stemByNumber := make(map[int]string)
	for _, file := range files {
		stem, _, ok := splitMigrationFilename(filepath.Base(file))
		if !ok {
			continue
		}
		prefix, _, ok := strings.Cut(stem, "_")
		if !ok {
			continue
		}
		number, err := strconv.Atoi(prefix)
		if err != nil || number < firstUniqueMigrationNumber {
			continue
		}
		if previous, exists := stemByNumber[number]; exists {
			t.Errorf("migrations %s and %s share numeric prefix %s", previous, stem, prefix)
			continue
		}
		stemByNumber[number] = stem
	}
}

func TestMigrationFilesHaveMatchingDirections(t *testing.T) {
	files := migrationFilesForLint(t, "*.sql")

	directionsByStem := make(map[string]map[string]bool)
	for _, file := range files {
		stem, direction, ok := splitMigrationFilename(filepath.Base(file))
		if !ok {
			continue
		}
		if directionsByStem[stem] == nil {
			directionsByStem[stem] = make(map[string]bool)
		}
		directionsByStem[stem][direction] = true
	}

	for stem, directions := range directionsByStem {
		if !directions["up"] || !directions["down"] {
			t.Errorf("migration %s must have both .up.sql and .down.sql files", stem)
		}
	}
}

func TestMigrationsAvoidUnsupportedIsFiniteOnDoublePrecision(t *testing.T) {
	for _, file := range migrationFilesForLint(t, "*.sql") {
		contents, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read migration %s: %v", file, err)
		}
		if strings.Contains(string(contents), "isfinite(") {
			t.Errorf("migration %s uses isfinite(...), which is not portable for double precision in our Postgres environments", filepath.Base(file))
		}
	}
}

func migrationFilesForLint(t *testing.T, pattern string) []string {
	t.Helper()

	dir := realMigrationsDir(t)
	files, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no migration files matched %s in %s", pattern, dir)
	}
	sort.Strings(files)
	return files
}

func realMigrationsDir(t *testing.T) string {
	t.Helper()

	// Relative to the package directory go test runs in; runtime.Caller
	// would return a module path under -trimpath.
	dir, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatalf("resolve migrations dir: %v", err)
	}
	return dir
}

func splitMigrationFilename(name string) (stem, direction string, ok bool) {
	for _, candidateDirection := range []string{"up", "down"} {
		suffix := fmt.Sprintf(".%s.sql", candidateDirection)
		if strings.HasSuffix(name, suffix) {
			return strings.TrimSuffix(name, suffix), candidateDirection, true
		}
	}
	return "", "", false
}

var (
	sqlBlockCommentRe   = regexp.MustCompile(`(?s)/\*.*?\*/`)
	sqlLineCommentRe    = regexp.MustCompile(`--[^\n]*`)
	foreignKeyOrCascRe  = regexp.MustCompile(`(?i)\b(?:FOREIGN\s+KEY\b|REFERENCES\s+(?:"?[a-zA-Z_][a-zA-Z0-9_$]*"?(?:\."?[a-zA-Z_][a-zA-Z0-9_$]*"?)?)|ON\s+(?:DELETE|UPDATE)\s+CASCADE\b)`)
	createIndexRe       = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\b(\s+CONCURRENTLY\b)?`)
	concurrentIndexOpRe = regexp.MustCompile(`(?i)\b(?:CREATE\s+(?:UNIQUE\s+)?|DROP\s+)INDEX\s+CONCURRENTLY\b`)
)

func stripSQLComments(sqlText string) string {
	noBlock := sqlBlockCommentRe.ReplaceAllString(sqlText, " ")
	return sqlLineCommentRe.ReplaceAllString(noBlock, "")
}

func countSQLStatements(cleanSQL string) int {
	// Split on top-level semicolons, ignoring semicolons inside single-quoted
	// strings or dollar-quoted blocks ($tag$...$tag$).
	count := 0
	hasToken := false
	inSingleQuote := false
	dollarTag := ""

	for i := 0; i < len(cleanSQL); i++ {
		ch := cleanSQL[i]
		if dollarTag != "" {
			if strings.HasPrefix(cleanSQL[i:], dollarTag) {
				i += len(dollarTag) - 1
				dollarTag = ""
			}
			continue
		}
		if inSingleQuote {
			if ch == '\'' {
				if i+1 < len(cleanSQL) && cleanSQL[i+1] == '\'' {
					i++
				} else {
					inSingleQuote = false
				}
			}
			continue
		}
		if ch == '\'' {
			inSingleQuote = true
			hasToken = true
			continue
		}
		if ch == '$' {
			end := i + 1
			for end < len(cleanSQL) && (cleanSQL[end] == '_' || (cleanSQL[end] >= 'a' && cleanSQL[end] <= 'z') || (cleanSQL[end] >= 'A' && cleanSQL[end] <= 'Z') || (cleanSQL[end] >= '0' && cleanSQL[end] <= '9')) {
				end++
			}
			if end < len(cleanSQL) && cleanSQL[end] == '$' {
				dollarTag = cleanSQL[i : end+1]
				hasToken = true
				i = end
				continue
			}
		}
		if ch == ';' {
			if hasToken {
				count++
				hasToken = false
			}
			continue
		}
		if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
			hasToken = true
		}
	}
	if hasToken {
		count++
	}
	return count
}

func migrationPrefixNumber(name string) (int, bool) {
	stem, _, ok := splitMigrationFilename(name)
	if !ok {
		return 0, false
	}
	prefix, _, ok := strings.Cut(stem, "_")
	if !ok {
		return 0, false
	}
	num, err := strconv.Atoi(prefix)
	if err != nil {
		return 0, false
	}
	return num, true
}

func checkMigrationNoForeignKeys(sqlText string) string {
	clean := stripSQLComments(sqlText)
	if m := foreignKeyOrCascRe.FindString(clean); m != "" {
		return fmt.Sprintf("contains forbidden foreign key / cascade clause %q; enforce relationships and cleanup in application code", m)
	}
	return ""
}

func checkMigrationIndexesUseConcurrently(sqlText string) string {
	clean := stripSQLComments(sqlText)
	for _, match := range createIndexRe.FindAllStringSubmatch(clean, -1) {
		if strings.TrimSpace(match[1]) == "" {
			return fmt.Sprintf("uses %q without CONCURRENTLY; build every migration index with CREATE [UNIQUE] INDEX CONCURRENTLY in its own single-statement file", strings.TrimSpace(match[0]))
		}
	}
	return ""
}

func checkConcurrentIndexSingleStatement(sqlText string) string {
	clean := stripSQLComments(sqlText)
	if !concurrentIndexOpRe.MatchString(clean) {
		return ""
	}
	if n := countSQLStatements(clean); n > 1 {
		return fmt.Sprintf("combines CONCURRENTLY index DDL with %d statements; each concurrent index operation must live in its own single-statement migration file", n)
	}
	if !IsConcurrentIndexSQL(sqlText) {
		return "mentions CONCURRENTLY index DDL that IsConcurrentIndexSQL does not recognize, so the migration runner would not lift session timeouts for it; start the file with the statement, preceded only by comments"
	}
	return ""
}

func TestMigrationsNoForeignKeysOrCascades(t *testing.T) {
	// Historical migrations through 113 predated the application-layer relationship rule.
	const firstNoForeignKeyMigration = 114
	for _, file := range migrationFilesForLint(t, "*.up.sql") {
		base := filepath.Base(file)
		num, ok := migrationPrefixNumber(base)
		if !ok || num < firstNoForeignKeyMigration {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", base, err)
		}
		if reason := checkMigrationNoForeignKeys(string(raw)); reason != "" {
			t.Errorf("%s: %s", base, reason)
		}
	}
}

func TestMigrationsIndexesUseConcurrently(t *testing.T) {
	// Historical migrations through 133 predated the CONCURRENTLY-only index rule.
	const firstConcurrentOnlyMigration = 134
	for _, file := range migrationFilesForLint(t, "*.up.sql") {
		base := filepath.Base(file)
		num, ok := migrationPrefixNumber(base)
		if !ok || num < firstConcurrentOnlyMigration {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", base, err)
		}
		if reason := checkMigrationIndexesUseConcurrently(string(raw)); reason != "" {
			t.Errorf("%s: %s", base, reason)
		}
	}
}

func TestConcurrentIndexMigrationsAreSingleStatement(t *testing.T) {
	for _, file := range migrationFilesForLint(t, "*.sql") {
		base := filepath.Base(file)
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", base, err)
		}
		if reason := checkConcurrentIndexSingleStatement(string(raw)); reason != "" {
			t.Errorf("%s: %s", base, reason)
		}
	}
}

func TestMigrationSQLLintHelpers(t *testing.T) {
	t.Run("foreign key and cascade detection", func(t *testing.T) {
		bad := []string{
			"ALTER TABLE foo ADD CONSTRAINT fk FOREIGN KEY (bar_id) REFERENCES bar(id);",
			"CREATE TABLE foo (id UUID PRIMARY KEY, ws_id UUID REFERENCES workspace(id));",
			"CREATE TABLE foo (id UUID PRIMARY KEY, ws_id UUID REFERENCES workspace ( id ));",
			`CREATE TABLE foo (id UUID PRIMARY KEY, ws_id UUID REFERENCES workspace("id"));`,
			"CREATE TABLE foo (id UUID PRIMARY KEY, ws_id UUID REFERENCES workspace);",
			`CREATE TABLE foo (id UUID PRIMARY KEY, ws_id UUID REFERENCES "workspace"(id));`,
			`CREATE TABLE foo (id UUID PRIMARY KEY, ws_id UUID REFERENCES public."workspace"(id));`,
			"ALTER TABLE foo ADD COLUMN bar_id UUID ON DELETE CASCADE;",
			"ALTER TABLE foo ADD COLUMN bar_id UUID ON UPDATE CASCADE;",
		}
		for _, sql := range bad {
			if checkMigrationNoForeignKeys(sql) == "" {
				t.Errorf("expected violation for %q", sql)
			}
		}
		good := []string{
			"-- No FOREIGN KEY or REFERENCES workspace(id) ON DELETE CASCADE here\nCREATE TABLE foo (id UUID PRIMARY KEY, workspace_id UUID NOT NULL);",
			"/* FOREIGN KEY (a) REFERENCES b(id) */\nALTER TABLE foo ADD COLUMN note TEXT;",
		}
		for _, sql := range good {
			if reason := checkMigrationNoForeignKeys(sql); reason != "" {
				t.Errorf("unexpected violation for %q: %s", sql, reason)
			}
		}
	})

	t.Run("CONCURRENTLY index detection", func(t *testing.T) {
		bad := []string{
			"CREATE INDEX idx_foo_ws ON foo (workspace_id);",
			"CREATE UNIQUE INDEX IF NOT EXISTS idx_foo_ws ON foo (workspace_id);",
		}
		for _, sql := range bad {
			if checkMigrationIndexesUseConcurrently(sql) == "" {
				t.Errorf("expected violation for %q", sql)
			}
		}
		good := []string{
			"-- CREATE INDEX idx_old ON foo (a)\nCREATE INDEX CONCURRENTLY IF NOT EXISTS idx_foo_ws ON foo (workspace_id);",
			"CREATE UNIQUE INDEX CONCURRENTLY idx_foo_uniq ON foo (workspace_id, name);",
		}
		for _, sql := range good {
			if reason := checkMigrationIndexesUseConcurrently(sql); reason != "" {
				t.Errorf("unexpected violation for %q: %s", sql, reason)
			}
		}
	})

	t.Run("single-statement CONCURRENTLY detection", func(t *testing.T) {
		bad := []string{
			"CREATE TABLE foo (id UUID PRIMARY KEY);\nCREATE INDEX CONCURRENTLY idx_foo ON foo (id);",
			"DROP INDEX CONCURRENTLY IF EXISTS idx_a;\nDROP INDEX CONCURRENTLY IF EXISTS idx_b;",
			"DO $$ BEGIN EXECUTE 'CREATE INDEX CONCURRENTLY idx_foo ON foo (id)'; END $$;",
		}
		for _, sql := range bad {
			if checkConcurrentIndexSingleStatement(sql) == "" {
				t.Errorf("expected violation for %q", sql)
			}
		}
		good := []string{
			"-- Leading comment;\nCREATE INDEX CONCURRENTLY IF NOT EXISTS idx_foo ON foo (id) WHERE note <> 'a;b';",
			"DO $$ BEGIN PERFORM 1; PERFORM 2; END $$;",
		}
		for _, sql := range good {
			if reason := checkConcurrentIndexSingleStatement(sql); reason != "" {
				t.Errorf("unexpected violation for %q: %s", sql, reason)
			}
		}
	})
}

func TestIsConcurrentIndexSQL(t *testing.T) {
	for _, sql := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_foo ON foo (id);",
		"create unique\n  index concurrently idx_foo on foo (id);",
		"DROP INDEX CONCURRENTLY IF EXISTS idx_foo;",
		"\n-- It's a note; see below.\n/* block * note **/\n\nDROP INDEX CONCURRENTLY idx_foo;",
	} {
		if !IsConcurrentIndexSQL(sql) {
			t.Errorf("expected %q to be concurrent index DDL", sql)
		}
	}
	for _, sql := range []string{
		"",
		"CREATE INDEX idx_foo ON foo (id);",
		`CREATE INDEX "concurrently" ON foo (id);`,
		"-- CREATE INDEX CONCURRENTLY idx_foo ON foo (id);",
		"-- CREATE INDEX CONCURRENTLY idx_foo ON foo (id);\nALTER TABLE foo ADD COLUMN note TEXT;",
		"/* a */ ALTER TABLE foo ADD COLUMN note TEXT; /* b */ DROP INDEX CONCURRENTLY idx_foo;",
		"INSERT INTO note (body) VALUES ('CREATE INDEX CONCURRENTLY idx_foo ON foo (id)');",
	} {
		if IsConcurrentIndexSQL(sql) {
			t.Errorf("expected %q not to be concurrent index DDL", sql)
		}
	}
}
