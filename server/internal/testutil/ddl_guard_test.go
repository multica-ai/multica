package testutil

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// sharedSchemaChange matches the statements that take a table lock strong
// enough to queue every other session touching that table.
var sharedSchemaChange = regexp.MustCompile(`(?i)\b(CREATE|DROP)\s+(OR\s+REPLACE\s+)?(CONSTRAINT\s+)?TRIGGER\b|\bALTER\s+TABLE\b`)

// ownDatabase lists the test code that runs its schema changes against a
// database or schema of its own rather than the one every package shares.
var ownDatabase = map[string]bool{
	"cmd/migrate":         true, // migration fixtures, own databases
	"internal/migrations": true, // migration fixtures, own databases
	"internal/attributionbackfill/backfill_test.go":               true, // own schema
	"internal/maintenance/job_test.go":                            true, // own schema
	"internal/service/delegated_failure_recovery_settled_test.go": true, // IsolatedDB
	"internal/service/task_claim_trigger_test.go":                 true, // IsolatedDB
}

// rawExec are the pgx and Fixture methods that send SQL without ExecDDL's
// bounded lock wait.
var rawExec = map[string]bool{"Exec": true, "Query": true, "QueryRow": true}

// Test code must send schema changes for the shared database through ExecDDL;
// its comment explains how a raw one stalls, and can hang, the whole suite.
func TestSharedDatabaseSchemaChangesUseExecDDL(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var violations []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if ownDatabase[rel] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !rawExec[sel.Sel.Name] {
				return true
			}
			for _, arg := range call.Args {
				if sharedSchemaChange.MatchString(stringLiterals(arg)) {
					violations = append(violations, rel+":"+strconv.Itoa(fset.Position(call.Pos()).Line))
					break
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("scan test files: %v", err)
	}
	for _, v := range violations {
		t.Errorf("%s: run this schema change through testutil.ExecDDL, or list the file in ownDatabase if it targets a database of its own", v)
	}
}

// stringLiterals joins every string literal inside expr, which covers SQL
// passed directly, through fmt.Sprintf, or built by concatenation.
func stringLiterals(expr ast.Expr) string {
	var b strings.Builder
	ast.Inspect(expr, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				b.WriteString(s)
				b.WriteByte(' ')
			}
		}
		return true
	})
	return b.String()
}
