package main

import (
	"bytes"
	"go/format"
	"os"
	"testing"
)

func TestMigrateMainIsGofmted(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	formatted, err := format.Source(src)
	if err != nil {
		t.Fatalf("format main.go: %v", err)
	}
	if !bytes.Equal(src, formatted) {
		t.Fatal("server/cmd/migrate/main.go is not gofmt-formatted; run `gofmt -w server/cmd/migrate/main.go`")
	}
}
