//go:build ignore

package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type literal struct {
	File string `json:"file"`
	SQL  string `json:"sql"`
}

var sqlFragment = regexp.MustCompile(`(?i)(::[a-z]|\$(?:[0-9]+|%(?:\[[0-9]+\])?d)|\bILIKE\b|\bjsonb_[a-z_]+\s*\(|\s[?]\s+%)`)

func stringConstant(node ast.Node) (string, bool) {
	switch value := node.(type) {
	case *ast.BasicLit:
		if value.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(value.Value)
		check(err)
		return text, true
	case *ast.BinaryExpr:
		if value.Op != token.ADD {
			return "", false
		}
		left, ok := stringConstant(value.X)
		if !ok {
			return "", false
		}
		right, ok := stringConstant(value.Y)
		return left + right, ok
	case *ast.ParenExpr:
		return stringConstant(value.X)
	}
	return "", false
}

func main() {
	if len(os.Args) < 3 {
		panic("usage: overlay extract|apply <server-directory> [translations.json]")
	}
	root := os.Args[2]
	dependencies := map[string]bool{}
	if os.Args[1] == "extract" {
		command := exec.Command("go", "list", "-deps", "-tags", "personal", "-f", "{{.Dir}}", "./cmd/server")
		command.Dir = root
		output, err := command.Output()
		check(err)
		for _, directory := range strings.Split(string(output), "\n") {
			dependencies[filepath.Clean(directory)] = true
		}
	}
	translations := map[string]string{}
	if os.Args[1] == "apply" {
		data, err := os.ReadFile(os.Args[3])
		check(err)
		check(json.Unmarshal(data, &translations))
	}
	var queries []literal
	check(filepath.WalkDir(root, func(filename string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(filename, ".go") {
			return err
		}
		relative, err := filepath.Rel(root, filename)
		check(err)
		absolute, err := filepath.Abs(filepath.Dir(filename))
		check(err)
		if os.Args[1] == "extract" && !dependencies[absolute] {
			return nil
		}
		if strings.HasSuffix(filename, "_test.go") || strings.HasPrefix(relative, "internal/sqlitepool/") || strings.HasPrefix(relative, "internal/sqlitefmt/") {
			return nil
		}
		source, err := os.ReadFile(filename)
		check(err)
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filename, source, 0)
		check(err)
		type change struct {
			start, end int
			text       string
		}
		var changes []change
		usesNativeFormat := false
		ast.Inspect(file, func(node ast.Node) bool {
			if os.Args[1] == "apply" {
				if call, ok := node.(*ast.CallExpr); ok {
					if selector, ok := call.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Sprintf" {
						if name, ok := selector.X.(*ast.Ident); ok && name.Name == "fmt" {
							changes = append(changes, change{fset.Position(selector.Pos()).Offset, fset.Position(selector.End()).Offset, "nativefmt.Sprintf"})
							changes = append(changes, change{fset.Position(call.Lparen).Offset + 1, fset.Position(call.Lparen).Offset + 1, "fmt.Sprintf, "})
							usesNativeFormat = true
						}
					}
				}
			}
			text, ok := stringConstant(node)
			if !ok {
				return true
			}
			if os.Args[1] == "extract" {
				if strings.HasPrefix(text, "-- name:") {
					queries = append(queries, literal{relative, text})
					return false
				}
				sqlBuilder := false
				for _, prefix := range []string{"internal/handler/", "internal/service/", "internal/maintenance/", "internal/secretrekey/", "internal/selfhosttelemetry/", "internal/testutil/", "pkg/db/"} {
					sqlBuilder = sqlBuilder || strings.HasPrefix(relative, prefix)
				}
				if sqlBuilder && sqlFragment.MatchString(text) {
					queries = append(queries, literal{relative, text})
					return false
				}
				trimmed := strings.ToUpper(strings.TrimSpace(text))
				for strings.HasPrefix(trimmed, "--") {
					if _, after, ok := strings.Cut(trimmed, "\n"); ok {
						trimmed = strings.TrimSpace(after)
					} else {
						break
					}
				}
				for _, prefix := range []string{"SELECT ", "WITH ", "WITH\n", "INSERT INTO ", "UPDATE ", "DELETE FROM ", "SET LOCAL ", "SET ", "SHOW "} {
					if strings.HasPrefix(trimmed, prefix) {
						queries = append(queries, literal{relative, text})
						break
					}
				}
			} else {
				replacement, found := translations[text]
				if text == "github.com/jackc/pgx/v5/pgxpool" {
					replacement = "github.com/multica-ai/multica/server/internal/sqlitepool"
					found = true
				}
				if found {
					changes = append(changes, change{
						fset.Position(node.Pos()).Offset,
						fset.Position(node.End()).Offset,
						strconv.Quote(replacement),
					})
				}
			}
			return false
		})
		if usesNativeFormat {
			position := fset.Position(file.Name.End()).Offset
			changes = append(changes, change{position, position, "\n\nimport nativefmt \"github.com/multica-ai/multica/server/internal/sqlitefmt\"\n"})
		}
		sort.Slice(changes, func(i, j int) bool {
			if changes[i].start == changes[j].start {
				return changes[i].end > changes[j].end
			}
			return changes[i].start > changes[j].start
		})
		for _, change := range changes {
			source = append(append(append([]byte{}, source[:change.start]...), change.text...), source[change.end:]...)
		}
		if len(changes) > 0 {
			source, err = format.Source(source)
			if err != nil {
				fmt.Fprintln(os.Stderr, filename)
			}
			check(err)
			check(os.WriteFile(filename, source, 0o600))
		}
		return nil
	}))
	if os.Args[1] == "extract" {
		check(json.NewEncoder(os.Stdout).Encode(queries))
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
