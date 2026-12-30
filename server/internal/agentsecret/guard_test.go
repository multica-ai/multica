package agentsecret

import (
	"bytes"
	"go/ast"
	"go/types"
	"os"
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
	"WorkspaceShareLink":            {"Code", "CodeSealed"},
	"ListShareLinksByWorkspaceRow":  {"Code", "CodeSealed"},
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
	"CreateShareLinkParams":            {"Code", "CodeSealed"},
}

const codecHelpersFile = "internal/handler/agent_secrets.go"

// paramWriterFiles may set the write parameters, in addition to the helpers.
var paramWriterFiles = map[string]bool{
	"internal/handler/agent.go":             true,
	"internal/handler/agent_env.go":         true,
	"internal/handler/agent_env_batch.go":   true,
	"internal/handler/workspace_mcp_api.go": true,
	"internal/handler/share_link.go":        true,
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
	candidates := candidateSecretGuardPackages(t)
	cfg := &packages.Config{
		Mode:       packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo,
		Dir:        "../..",
		BuildFlags: guardBuildFlags,
	}
	pkgs, err := packages.Load(cfg, candidates...)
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
				switch x := n.(type) {
				case *ast.SelectorExpr:
					if !isGuardedFieldName(x.Sel.Name) {
						return true
					}
					sel := pkg.TypesInfo.Selections[x]
					if sel == nil || sel.Kind() != types.FieldVal {
						return true
					}
					field, _ := sel.Obj().(*types.Var)
					if field != nil && guarded(sel.Recv(), field.Name(), rel) {
						violations = append(violations, pkg.Fset.Position(x.Pos()).String()+": "+field.Name())
					}
				case *ast.CompositeLit:
					litType := pkg.TypesInfo.TypeOf(x)
					if litType == nil || !isGuardedType(litType) {
						return true
					}
					for _, elt := range x.Elts {
						kv, ok := elt.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						ident, ok := kv.Key.(*ast.Ident)
						if !ok || !isGuardedFieldName(ident.Name) {
							continue
						}
						obj, _ := pkg.TypesInfo.Uses[ident].(*types.Var)
						if obj != nil && obj.IsField() && guarded(litType, obj.Name(), rel) {
							violations = append(violations, pkg.Fset.Position(kv.Pos()).String()+": "+obj.Name())
						}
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

var guardedFieldNameSet = func() map[string]bool {
	m := make(map[string]bool)
	for _, fields := range guardedRowFields {
		for _, f := range fields {
			m[f] = true
		}
	}
	for _, fields := range guardedParamFields {
		for _, f := range fields {
			m[f] = true
		}
	}
	return m
}()

func isGuardedFieldName(name string) bool {
	return guardedFieldNameSet[name]
}

func isGuardedType(recv types.Type) bool {
	if p, ok := recv.(*types.Pointer); ok {
		recv = p.Elem()
	}
	named, ok := recv.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != generatedDBPkg {
		return false
	}
	typeName := named.Obj().Name()
	_, isRow := guardedRowFields[typeName]
	_, isParam := guardedParamFields[typeName]
	return isRow || isParam
}

func guardedFieldNames() [][]byte {
	names := make([][]byte, 0, len(guardedFieldNameSet))
	for name := range guardedFieldNameSet {
		names = append(names, []byte(name))
	}
	return names
}

// candidateSecretGuardPackages narrows the full type-checked load to packages
// that can actually reference a guarded generated-db struct field: they must
// transitively import pkg/db/generated and contain at least one guarded field
// identifier in their Go source files. Both conditions are necessary in Go,
// so skipping packages that fail either cannot miss a violation.
func candidateSecretGuardPackages(t *testing.T) []string {
	t.Helper()
	metaCfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps,
		Dir:  "../..",
	}
	metaPkgs, err := packages.Load(metaCfg, "./internal/...", "./cmd/...", "./pkg/...")
	if err != nil {
		t.Fatalf("list packages: %v", err)
	}
	if n := packages.PrintErrors(metaPkgs); n > 0 {
		t.Fatalf("%d package list errors; cannot determine secret-guard candidates", n)
	}

	dependsCache := make(map[string]bool)
	var dependsOnGeneratedDB func(*packages.Package) bool
	dependsOnGeneratedDB = func(pkg *packages.Package) bool {
		if pkg == nil {
			return false
		}
		if res, ok := dependsCache[pkg.PkgPath]; ok {
			return res
		}
		dependsCache[pkg.PkgPath] = false
		for _, imp := range pkg.Imports {
			if imp.PkgPath == generatedDBPkg || dependsOnGeneratedDB(imp) {
				dependsCache[pkg.PkgPath] = true
				return true
			}
		}
		return false
	}

	fieldNames := guardedFieldNames()
	packageMentionsGuardedField := func(pkg *packages.Package) bool {
		for _, file := range pkg.GoFiles {
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			for _, field := range fieldNames {
				if bytes.Contains(src, field) {
					return true
				}
			}
		}
		return false
	}

	var candidates []string
	for _, pkg := range metaPkgs {
		if pkg.PkgPath == generatedDBPkg {
			continue
		}
		if !dependsOnGeneratedDB(pkg) {
			continue
		}
		if !packageMentionsGuardedField(pkg) {
			continue
		}
		candidates = append(candidates, pkg.PkgPath)
	}
	sort.Strings(candidates)
	if len(candidates) == 0 {
		t.Fatal("secret-guard pre-filter matched zero packages; expected at least internal/handler")
	}
	return candidates
}
