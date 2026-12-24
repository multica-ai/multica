package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// taskInsertQueries are the sqlc queries that insert an agent_task_queue row.
// Each one starts an agent run, so each call must write agent.invoked.
var taskInsertQueries = map[string]bool{
	"CreateAutopilotTask":              true,
	"CreateWakeupTask":                 true,
	"CreateChatTask":                   true,
	"CreateAgentTask":                  true,
	"CreateDeferredChannelIssueTask":   true,
	"CreateQuickCreateTask":            true,
	"CreateRetryTask":                  true,
	"CreateManualQuickCreateRetryTask": true,
	"CreateDocCommentTask":             true,
}

// TestEveryTaskInsertRecordsAgentInvoked keeps the agent.invoked audit trail
// complete: every task insert in this package must be followed by
// recordAgentInvoked in the same function or closure (the same transaction),
// and no other package may insert tasks directly.
func TestEveryTaskInsertRecordsAgentInvoked(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	inserts := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, call := range taskInsertCalls(file) {
			inserts++
			body := enclosingFuncBody(file, call.Pos())
			if body == nil || !callsFunc(body, "recordAgentInvoked") {
				t.Errorf("%s: %s inserts a task without recordAgentInvoked in the same function or closure",
					fset.Position(call.Pos()), call.Fun.(*ast.SelectorExpr).Sel.Name)
			}
		}
	}
	if inserts == 0 {
		t.Fatal("found no task inserts; the guard is not looking at the right files")
	}

	// Inserting tasks elsewhere would bypass the audit helper, which is
	// package-private here.
	serverRoot := filepath.Join("..", "..")
	for _, dir := range []string{filepath.Join(serverRoot, "internal"), filepath.Join(serverRoot, "cmd")} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == filepath.Join(serverRoot, "internal", "service") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			file, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				return err
			}
			for _, call := range taskInsertCalls(file) {
				t.Errorf("%s: %s inserts a task outside internal/service; enqueue through TaskService so agent.invoked is recorded",
					fset.Position(call.Pos()), call.Fun.(*ast.SelectorExpr).Sel.Name)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}

func taskInsertCalls(file *ast.File) []*ast.CallExpr {
	var calls []*ast.CallExpr
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && taskInsertQueries[sel.Sel.Name] {
			calls = append(calls, call)
		}
		return true
	})
	return calls
}

// enclosingFuncBody returns the body of the innermost function declaration or
// literal containing pos.
func enclosingFuncBody(file *ast.File, pos token.Pos) *ast.BlockStmt {
	var body *ast.BlockStmt
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil || pos < n.Pos() || pos >= n.End() {
			return false
		}
		switch fn := n.(type) {
		case *ast.FuncDecl:
			body = fn.Body
		case *ast.FuncLit:
			body = fn.Body
		}
		return true
	})
	return body
}

// callsFunc reports whether body itself calls name; calls inside a nested
// closure do not count, since that closure may run outside the insert's
// transaction.
func callsFunc(body *ast.BlockStmt, name string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok || found {
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok {
			if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == name {
				found = true
			}
		}
		return true
	})
	return found
}
