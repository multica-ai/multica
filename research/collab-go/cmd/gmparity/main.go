// Command gmparity measures how often an off-the-shelf Go Markdown stack
// (goldmark + GFM, rendered back to Markdown) produces the same bytes as
// the editor codec's canonical form (MUL-10675).
//
// Usage: gmparity <corpus.json>
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	markdown "github.com/teekennedy/goldmark-markdown"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

func main() {
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	var corpus struct {
		Docs []struct {
			Name, Raw, Canonical string
		} `json:"docs"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		panic(err)
	}
	md := goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRenderer(markdown.NewRenderer()))
	same, sameCanon := 0, 0
	for _, d := range corpus.Docs {
		var a, b bytes.Buffer
		if err := md.Convert([]byte(d.Raw), &a); err != nil {
			continue
		}
		// Starting from the codec's own output, does goldmark keep it?
		if err := md.Convert([]byte(d.Canonical), &b); err != nil {
			continue
		}
		if strings.TrimSpace(a.String()) == d.Canonical {
			same++
		}
		if strings.TrimSpace(b.String()) == d.Canonical {
			sameCanon++
		}
	}
	fmt.Printf("goldmark round trip of the raw Markdown equals the codec's canonical form: %d/%d\n", same, len(corpus.Docs))
	fmt.Printf("goldmark keeps the codec's canonical form unchanged:                       %d/%d\n", sameCanon, len(corpus.Docs))
}
