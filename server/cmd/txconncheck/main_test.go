package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestFixture compares the findings with the lines marked "want" in
// testdata/fixture/app/app.go.
func TestFixture(t *testing.T) {
	const file = "testdata/fixture/app/app.go"
	source, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i, line := range strings.Split(string(source), "\n") {
		if strings.HasSuffix(line, "// want") || strings.Contains(line, "/* want */") {
			want = append(want, fmt.Sprintf("%s:%d", file, i+1))
		}
	}
	slices.Sort(want)

	result, err := check(".", "./testdata/fixture/app")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range result.findings {
		got = append(got, f.pos)
		if !slices.Contains(want, f.pos) {
			t.Errorf("unexpected finding\n%s", f)
		}
	}
	for _, pos := range want {
		if !slices.Contains(got, pos) {
			t.Errorf("%s: not reported", pos)
		}
	}
	if result.transactions == 0 {
		t.Error("found no transactions")
	}
}
