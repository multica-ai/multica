package main

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatCallAndFirstArgumentRewriteDoNotOverlap(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "query.go")
	source := `package probe
import "fmt"
func query(table string)string{return fmt.Sprintf("SELECT "+"id FROM %s",table)}
`
	if err := os.WriteFile(filename, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	translations, err := json.Marshal(map[string]string{"SELECT id FROM %s": "SELECT id FROM %[1]s"})
	if err != nil {
		t.Fatal(err)
	}
	mapping := filepath.Join(t.TempDir(), "queries.json")
	if err := os.WriteFile(mapping, translations, 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("go", "run", "overlay.go", "apply", root, mapping)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	output, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), filename, output, parser.AllErrors); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), `nativefmt.Sprintf(fmt.Sprintf, "SELECT id FROM %[1]s", table)`) {
		t.Fatalf("rewritten query: %s", output)
	}
}
