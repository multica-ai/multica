package transcript

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every transcript read goes through this package. A reader that called the
// queries itself would miss messages stored anywhere else.
func TestOnlyThisPackageReadsTranscripts(t *testing.T) {
	queries := []string{
		"ListTaskMessages", "ListTaskMessagesSince", "ListTaskMessagesPage",
		"ListTaskProgressSince", "ListTaskReplyFragments", "HasTaskMessages",
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	skip := []string{filepath.Join(root, "internal", "transcript"), filepath.Join(root, "pkg", "db", "generated")}
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if slices.Contains(skip, path) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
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
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && slices.Contains(queries, sel.Sel.Name) {
				t.Errorf("%s calls %s; read transcripts through package transcript", fset.Position(call.Pos()), sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
