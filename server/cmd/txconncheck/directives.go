package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
)

const directivePrefix = "//txconn:ignore"

type directive struct {
	pos    token.Pos
	reason string
	used   bool
}

type directives struct {
	lines map[string]*directive    // "file:line" of the comment
	funcs map[token.Pos]*directive // by the position of the function's name
	all   []*directive
}

func collectDirectives(pkgs []*packages.Package) *directives {
	d := &directives{lines: map[string]*directive{}, funcs: map[token.Pos]*directive{}}
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if !strings.HasPrefix(p.PkgPath, modulePath) {
			return
		}
		for _, file := range p.Syntax {
			onFunc := map[*ast.Comment]token.Pos{}
			for _, decl := range file.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Doc != nil {
					for _, c := range fn.Doc.List {
						onFunc[c] = fn.Name.Pos()
					}
				}
			}
			for _, group := range file.Comments {
				for _, c := range group.List {
					reason, ok := strings.CutPrefix(c.Text, directivePrefix)
					if !ok {
						continue
					}
					found := &directive{pos: c.Pos(), reason: strings.TrimSpace(reason)}
					d.all = append(d.all, found)
					if name, ok := onFunc[c]; ok {
						d.funcs[name] = found
						continue
					}
					at := p.Fset.Position(c.Pos())
					d.lines[fmt.Sprintf("%s:%d", at.Filename, at.Line)] = found
				}
			}
		}
	})
	return d
}

func (d *directives) coversFunc(f *ssa.Function) bool { return d.funcs[f.Pos()] != nil }

func (d *directives) useFunc(f *ssa.Function) { d.funcs[f.Pos()].used = true }

// useLine reports whether a directive on the line, or the one above, covers it.
func (d *directives) useLine(file string, line int) bool {
	for _, n := range []int{line, line - 1} {
		if found := d.lines[fmt.Sprintf("%s:%d", file, n)]; found != nil {
			found.used = true
			return true
		}
	}
	return false
}

func (d *directives) reportUnused(fset *token.FileSet, findings map[string]finding) {
	for _, found := range d.all {
		at := fset.Position(found.pos)
		key := fmt.Sprintf("%s:%d", at.Filename, at.Line)
		switch {
		case found.reason == "":
			findings[key] = finding{message: directivePrefix + " needs a reason"}
		case !found.used:
			findings[key] = finding{message: directivePrefix + " silences nothing; remove it"}
		}
	}
}
