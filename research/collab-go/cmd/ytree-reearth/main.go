// Command ytree-reearth is ytools tree for github.com/reearth/ygo: the same
// walk of each document's Yjs tree, through that library's public API.
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"

	"github.com/reearth/ygo/crdt"
)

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

func walk(child any) node {
	switch c := child.(type) {
	case *crdt.YXmlElement:
		n := node{Name: c.NodeName, Attrs: c.GetAttributeValues()}
		for _, ch := range c.Children() {
			n.Children = append(n.Children, walk(ch))
		}
		return n
	case *crdt.YXmlText:
		var n node
		for _, d := range c.ToDelta() {
			o := op{Insert: d.Insert}
			if len(d.Attributes) > 0 {
				o.Attributes = map[string]any{}
				for k, v := range d.Attributes {
					o.Attributes[k] = v
				}
			}
			n.Delta = append(n.Delta, o)
		}
		return n
	}
	return node{Name: fmt.Sprintf("unknown %T", child)}
}

func main() {
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	var f struct {
		Docs []struct {
			Name   string  `json:"name"`
			YState *string `json:"ystate"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		panic(err)
	}
	out := map[string][]node{}
	for _, d := range f.Docs {
		if d.YState == nil {
			continue
		}
		state, _ := base64.StdEncoding.DecodeString(*d.YState)
		doc := crdt.New()
		if err := crdt.ApplyUpdateV1(doc, state, nil); err != nil {
			panic(err)
		}
		var nodes []node
		for _, ch := range doc.GetXmlFragment("default").Children() {
			nodes = append(nodes, walk(ch))
		}
		out[d.Name] = nodes
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}
