package agentsecret

import (
	"go/ast"
	"go/types"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

const generatedDBPkg = "github.com/multica-ai/multica/server/pkg/db/generated"

// guardedRowFields are the generated row fields that hold an agent secret
// column. Only the codec helpers may read them: anything else would read a
// placeholder as the real value, or the ciphertext as configuration.
var guardedRowFields = map[string][]string{
	"Agent":                         {"CustomEnv", "CustomArgs", "McpConfig", "CustomEnvSealed", "CustomArgsSealed", "McpConfigSealed"},
	"WorkspaceMcpServer":            {"Config", "ConfigSealed"},
	"ListAgentMcpServersRow":        {"Config", "ConfigSealed"},
	"ListEnabledAgentMcpServersRow": {"Config", "ConfigSealed"},
	"SquadMember":                   {"CustomEnv", "CustomEnvSealed"},
}

// guardedParamFields are the query parameters that write those columns. The
// write paths hand them the codec helpers' output.
var guardedParamFields = map[string][]string{
	"CreateAgentParams":                {"CustomEnv", "CustomArgs", "McpConfig", "CustomEnvSealed", "CustomArgsSealed", "McpConfigSealed"},
	"UpdateAgentParams":                {"CustomArgs", "McpConfig", "CustomArgsSealed", "McpConfigSealed"},
	"UpdateAgentCustomEnvParams":       {"CustomEnv", "CustomEnvSealed"},
	"UpdateSquadMemberCustomEnvParams": {"CustomEnv", "CustomEnvSealed"},
	"CreateWorkspaceMcpServerParams":   {"Config", "ConfigSealed"},
	"UpdateWorkspaceMcpServerParams":   {"Config", "ConfigSealed"},
}

const codecHelpersFile = "internal/handler/agent_secrets.go"

// paramWriterFiles may set the write parameters, in addition to the helpers.
var paramWriterFiles = map[string]bool{
	"internal/handler/agent.go":             true,
	"internal/handler/agent_env.go":         true,
	"internal/handler/agent_env_batch.go":   true,
	"internal/handler/workspace_mcp_api.go": true,
	"internal/handler/squad_env.go":         true,
}

func allowedAccess(file, typeName string) bool {
	if file == codecHelpersFile {
		return true
	}
	_, isParam := guardedParamFields[typeName]
	return isParam && paramWriterFiles[file]
}

func TestAgentSecretColumnsOnlyAccessedThroughCodec(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the module with type information")
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo,
		Dir:  "../..",
	}
	pkgs, err := packages.Load(cfg, "./internal/...", "./cmd/...", "./pkg/...")
	if err != nil {
		t.Fatalf("load packages: %v", err)
	}
	if n := packages.PrintErrors(pkgs); n > 0 {
		t.Fatalf("%d package load errors; the guard needs complete type information", n)
	}
	root, _ := filepath.Abs("../..")
	var violations []string
	for _, pkg := range pkgs {
		if pkg.PkgPath == generatedDBPkg {
			continue
		}
		for _, file := range pkg.Syntax {
			name := pkg.Fset.Position(file.Pos()).Filename
			rel, _ := filepath.Rel(root, name)
			rel = filepath.ToSlash(rel)
			ast.Inspect(file, func(n ast.Node) bool {
				var field *types.Var
				var pos = n
				switch x := n.(type) {
				case *ast.SelectorExpr:
					sel := pkg.TypesInfo.Selections[x]
					if sel == nil || sel.Kind() != types.FieldVal {
						return true
					}
					field, _ = sel.Obj().(*types.Var)
					if field != nil && guarded(sel.Recv(), field.Name(), rel) {
						violations = append(violations, pkg.Fset.Position(pos.Pos()).String()+": "+field.Name())
					}
				case *ast.KeyValueExpr:
					ident, ok := x.Key.(*ast.Ident)
					if !ok {
						return true
					}
					obj, _ := pkg.TypesInfo.Uses[ident].(*types.Var)
					if obj == nil || !obj.IsField() {
						return true
					}
					if lit := enclosingLitType(pkg.TypesInfo, file, x); lit != nil && guarded(lit, obj.Name(), rel) {
						violations = append(violations, pkg.Fset.Position(pos.Pos()).String()+": "+obj.Name())
					}
				}
				return true
			})
		}
	}
	sort.Strings(violations)
	for _, v := range violations {
		if rel, err := filepath.Rel(root, v); err == nil {
			v = rel
		}
		t.Errorf("raw agent secret column accessed outside the codec helpers: %s", strings.TrimPrefix(v, root+"/"))
	}
}

func guarded(recv types.Type, field, file string) bool {
	if p, ok := recv.(*types.Pointer); ok {
		recv = p.Elem()
	}
	named, ok := recv.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != generatedDBPkg {
		return false
	}
	typeName := named.Obj().Name()
	fields := append(guardedRowFields[typeName], guardedParamFields[typeName]...)
	for _, f := range fields {
		if f == field {
			return !allowedAccess(file, typeName)
		}
	}
	return false
}

func enclosingLitType(info *types.Info, file *ast.File, kv *ast.KeyValueExpr) types.Type {
	var found types.Type
	ast.Inspect(file, func(n ast.Node) bool {
		if found != nil {
			return false
		}
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, elt := range lit.Elts {
			if elt == kv {
				found = info.TypeOf(lit)
				return false
			}
		}
		return true
	})
	return found
}
