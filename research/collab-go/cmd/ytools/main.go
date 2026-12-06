// Command ytools holds the Go side of two MUL-10675 measurements:
//
//	ytools bench <fixtures.json>   Yjs apply/encode/diff cost in ygo, per document
//	ytools tree  <fixtures.json>   each document's Yjs tree as JSON (element names,
//	                               typed attributes, text deltas), compared against
//	                               the same walk in yjs by bench/ytree.ts
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/Deln0r/ygo"
)

type fixture struct {
	Name    string  `json:"name"`
	Content string  `json:"content"`
	YState  *string `json:"ystate"`
}

func load(path string) []fixture {
	raw, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	var f struct {
		Docs []fixture `json:"docs"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		panic(err)
	}
	return f.Docs
}

func stats(n int, fn func()) map[string]float64 {
	fn()
	xs := make([]float64, n)
	for i := range xs {
		t := time.Now()
		fn()
		xs[i] = float64(time.Since(t).Microseconds()) / 1000
	}
	sort.Float64s(xs)
	q := func(p float64) float64 { return xs[min(len(xs)-1, int(p*float64(len(xs))))] }
	return map[string]float64{"p50": q(0.5), "p95": q(0.95), "max": xs[len(xs)-1]}
}

func bench(docs []fixture) {
	seen := map[int]bool{}
	for _, d := range docs {
		if d.YState == nil {
			continue
		}
		state, _ := base64.StdEncoding.DecodeString(*d.YState)
		// One of each size is enough.
		if seen[len(state)/1000] {
			continue
		}
		seen[len(state)/1000] = true
		doc := ygo.NewDoc()
		if err := ygo.ApplyUpdate(doc, state); err != nil {
			panic(err)
		}
		// A keystroke from another client: one character in the first paragraph.
		editor := ygo.NewDoc()
		_ = ygo.ApplyUpdate(editor, state)
		sv := ygo.EncodeStateVector(editor)
		frag := ygo.NewXmlFragment(editor, "default")
		var keystroke []byte
		if first, ok := frag.Get(0).(*ygo.XmlElement); ok {
			if t, ok := first.Get(0).(*ygo.XmlText); ok {
				txn := editor.WriteTxn()
				t.Insert(txn, 0, "x")
				txn.Commit()
				keystroke, _ = ygo.EncodeDiff(editor, sv)
			}
		}
		out := map[string]any{
			"name":             d.Name,
			"state_bytes":      len(state),
			"yjs_apply_state":  stats(30, func() { _ = ygo.ApplyUpdate(ygo.NewDoc(), state) }),
			"yjs_encode_state": stats(30, func() { _ = ygo.EncodeStateAsUpdate(doc) }),
			"sync_step1_diff":  stats(30, func() { _, _ = ygo.EncodeDiff(doc, ygo.EncodeStateVector(ygo.NewDoc())) }),
			"persist_body": stats(30, func() {
				_, _ = json.Marshal(map[string]string{"content": d.Content, "ystate": base64.StdEncoding.EncodeToString(ygo.EncodeStateAsUpdate(doc))})
			}),
		}
		if keystroke != nil {
			copies := make([]*ygo.Doc, 200)
			for i := range copies {
				copies[i] = ygo.NewDoc()
				_ = ygo.ApplyUpdate(copies[i], state)
			}
			i := 0
			out["apply_keystroke"] = stats(len(copies)-1, func() { _ = ygo.ApplyUpdate(copies[i%len(copies)], keystroke); i++ })
		}
		line, _ := json.Marshal(out)
		fmt.Println(string(line))
	}
}

// node is the walk both languages produce for comparison.
type node struct {
	Name     string         `json:"name,omitempty"`
	Attrs    map[string]any `json:"attrs,omitempty"`
	Children []node         `json:"children,omitempty"`
	Delta    []op           `json:"delta,omitempty"`
}

type op struct {
	Insert     any            `json:"insert"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

// typedAttrs reads every attribute with its type, which the public
// GetAttribute/Attributes (strings only) cannot: y-prosemirror stores
// numbers, booleans and null (heading level, task checked, image width).
func typedAttrs(e *ygo.XmlElement, typed bool) map[string]any {
	out := map[string]any{}
	if !typed {
		for k, v := range e.Attributes() {
			out[k] = v
		}
		return out
	}
	for k, item := range e.Branch().Map {
		if item.IsDeleted() || len(item.Content.Anys) == 0 {
			continue
		}
		out[k] = ygo.JSONValue(item.Content.Anys[len(item.Content.Anys)-1])
	}
	return out
}

func walk(child any, typed bool) node {
	switch c := child.(type) {
	case *ygo.XmlElement:
		n := node{Name: c.NodeName(), Attrs: typedAttrs(c, typed)}
		c.Range(func(_ uint64, ch any) bool { n.Children = append(n.Children, walk(ch, typed)); return true })
		return n
	case *ygo.XmlText:
		var n node
		for _, d := range c.ToDelta() {
			o := op{Insert: d.Insert}
			if d.Embed != nil {
				o.Insert = ygo.JSONValue(d.Embed)
			}
			if len(d.Attributes) > 0 {
				o.Attributes = map[string]any{}
				for k, v := range d.Attributes {
					o.Attributes[k] = ygo.JSONValue(v)
				}
			}
			n.Delta = append(n.Delta, o)
		}
		return n
	}
	return node{Name: fmt.Sprintf("unknown %T", child)}
}

func tree(docs []fixture, typed bool) {
	out := map[string][]node{}
	for _, d := range docs {
		if d.YState == nil {
			continue
		}
		state, _ := base64.StdEncoding.DecodeString(*d.YState)
		doc := ygo.NewDoc()
		if err := ygo.ApplyUpdate(doc, state); err != nil {
			panic(err)
		}
		var nodes []node
		ygo.NewXmlFragment(doc, "default").Range(func(_ uint64, ch any) bool { nodes = append(nodes, walk(ch, typed)); return true })
		out[d.Name] = nodes
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: ytools bench|tree|tree-public <fixtures.json>")
		os.Exit(2)
	}
	docs := load(os.Args[2])
	switch os.Args[1] {
	case "bench":
		bench(docs)
	case "tree":
		tree(docs, true)
	case "tree-public":
		tree(docs, false)
	}
}
