package main

import (
	"fmt"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/callgraph/vta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

const modulePath = "github.com/multica-ai/multica/server"

// source says where a database handle comes from, as a set: the pool, or a
// parameter of the function being looked at. A handle that belongs to a
// transaction has no source.
type source uint64

const (
	fromPool  source = 1
	maxParams        = 62
	// fromCaptured is a handle parameter of the function around a closure.
	fromCaptured source = 1 << (maxParams + 1)
)

func fromParam(i int) source {
	if i < 0 || i >= maxParams {
		return 0
	}
	return 1 << (i + 1)
}

// use is one step on the way to a pool query.
type use struct {
	call ssa.CallInstruction
	next *ssa.Function
	what string
}

// summary is what calling a function does to the pool: which sources it takes a
// connection from, and one example of each.
type summary struct {
	uses    source
	example map[source]use
}

type analyzer struct {
	dir       string
	prog      *ssa.Program
	graph     *callgraph.Graph
	funcs     []*ssa.Function
	summaries map[*ssa.Function]*summary
	queries   map[string]*types.Signature // methods of the generated Queries
	// finishes holds the transactions a function ends that it did not begin,
	// as origins names them.
	finishes   map[*ssa.Function]map[ssa.Value]bool
	directives *directives
	findings   map[string]finding // by position
}

type finding struct {
	pos      string // file:line
	function string // empty for a problem with a directive
	message  string
}

func (f finding) String() string { return f.pos + ": " + f.message }

type result struct {
	findings     []finding // by position
	transactions int
}

func check(dir string, patterns ...string) (result, error) {
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadAllSyntax, Dir: dir}, patterns...)
	if err != nil {
		return result{}, err
	}
	if n := packages.PrintErrors(pkgs); n > 0 {
		return result{}, fmt.Errorf("%d package errors", n)
	}
	prog, _ := ssautil.AllPackages(pkgs, ssa.InstantiateGenerics)
	prog.Build()
	all := ssautil.AllFunctions(prog)
	abs, err := filepath.Abs(dir)
	if err != nil {
		return result{}, err
	}
	a := &analyzer{
		dir:        abs,
		prog:       prog,
		graph:      vta.CallGraph(all, cha.CallGraph(prog)),
		summaries:  map[*ssa.Function]*summary{},
		queries:    map[string]*types.Signature{},
		finishes:   map[*ssa.Function]map[ssa.Value]bool{},
		directives: collectDirectives(pkgs),
		findings:   map[string]finding{},
	}
	for f := range all {
		if recv := f.Signature.Recv(); recv != nil && isQueries(recv.Type()) {
			if f.Name() != "WithTx" {
				a.queries[f.Name()] = f.Signature
			}
			continue
		}
		if isOurs(f) && len(f.Blocks) > 0 {
			a.funcs = append(a.funcs, f)
			a.summaries[f] = &summary{example: map[source]use{}}
		}
	}
	slices.SortFunc(a.funcs, func(x, y *ssa.Function) int { return strings.Compare(x.String(), y.String()) })

	a.summarize()
	a.findFinishers()
	transactions := a.reportHeld()
	a.directives.reportUnused(a.prog.Fset, a.findings)

	out := result{transactions: transactions}
	for pos, f := range a.findings {
		f.pos = a.relative(pos)
		out.findings = append(out.findings, f)
	}
	slices.SortFunc(out.findings, func(x, y finding) int { return strings.Compare(x.pos, y.pos) })
	return out, nil
}

// summarize computes every function's summary. Each round applies its updates
// together, so the example kept for a source is a shortest one.
func (a *analyzer) summarize() {
	type update struct {
		s    *summary
		uses source
		via  use
	}
	for {
		var updates []update
		for _, f := range a.funcs {
			if a.directives.coversFunc(f) {
				continue
			}
			s := a.summaries[f]
			for call := range calls(f) {
				uses, via := a.usesOf(f, call, nil)
				if uses&^s.uses == 0 {
					continue
				}
				// A silenced call is silenced for every caller above it.
				if a.ignored(f, call, uses, false) {
					continue
				}
				updates = append(updates, update{s, uses, via})
			}
		}
		if len(updates) == 0 {
			break
		}
		for _, u := range updates {
			for i := range maxParams + 1 {
				if bit := source(1) << i; u.uses&^u.s.uses&bit != 0 {
					u.s.example[bit] = u.via
				}
			}
			u.s.uses |= u.uses
		}
	}
	for _, f := range a.funcs {
		if !a.directives.coversFunc(f) {
			continue
		}
		for call := range calls(f) {
			if uses, _ := a.usesOf(f, call, nil); a.reachesPool(f, uses, false) {
				a.directives.useFunc(f)
				break
			}
		}
	}
}

// usesOf returns the sources a call takes a connection from, seen from f.
// chosen is what is known about the path to the call, if anything.
func (a *analyzer) usesOf(f *ssa.Function, call ssa.CallInstruction, chosen choices) (source, use) {
	if _, ok := call.(*ssa.Go); ok {
		return 0, use{}
	}
	if uses, what, ok := a.query(f, call, chosen); ok {
		return unlessGiven(f, call.Block(), uses), use{call: call, what: what}
	}
	// Calling a function f was given does what that function does, which
	// each caller of f knows best.
	if i := calledParam(f, call); i >= 0 {
		return fromParam(i), use{call: call, what: "function argument"}
	}
	var out source
	var via use
	for _, callee := range a.callees(f, call) {
		s := a.summaries[callee]
		if s == nil || s.uses == 0 {
			continue
		}
		uses := s.uses & fromPool
		for i, arg := range arguments(call) {
			if s.uses&fromParam(i) == 0 {
				continue
			}
			if isNilConst(arg) && (isHandle(arg.Type()) || hasWithTx(arg.Type())) {
				// Given no handle, the callee falls back to its own.
				uses |= fromPool
			} else if isFunc(arg.Type()) {
				uses |= a.usesOfFunc(f, arg, callee, i)
			} else {
				uses |= sourceOf(f, arg, chosen)
			}
		}
		if uses&^out != 0 {
			if via.call == nil || uses&fromPool != 0 && out&fromPool == 0 {
				via = use{call: call, next: callee, what: a.name(callee)}
			}
			out |= uses
		}
	}
	return unlessGiven(f, call.Block(), out), via
}

// unlessGiven adjusts what is found in a block that runs only when an optional
// handle parameter is nil, as in `if q == nil { q = s.Queries }`. That is the
// pool only for callers that pass nil.
func unlessGiven(f *ssa.Function, b *ssa.BasicBlock, uses source) source {
	if uses == 0 {
		return 0
	}
	for ; b.Idom() != nil; b = b.Idom() {
		if len(b.Preds) != 1 {
			continue
		}
		branch, ok := b.Idom().Instrs[len(b.Idom().Instrs)-1].(*ssa.If)
		if !ok || b.Preds[0] != b.Idom() {
			continue
		}
		v, nonNil, ok := nilTest(branch.Cond)
		p, isParam := v.(*ssa.Parameter)
		if ok && isParam && (isHandle(p.Type()) || hasWithTx(p.Type())) && b == b.Idom().Succs[map[bool]int{false: 0, true: 1}[nonNil]] {
			return fromParam(slices.Index(f.Params, p))
		}
	}
	return uses
}

// usesOfFunc returns the sources a function value takes a connection from when
// callee calls it as its parameter i.
func (a *analyzer) usesOfFunc(f *ssa.Function, v ssa.Value, callee *ssa.Function, i int) source {
	switch v := v.(type) {
	case *ssa.Const:
		return 0
	case *ssa.Parameter:
		return fromParam(slices.Index(f.Params, v))
	case *ssa.MakeClosure:
		if s := a.summaries[v.Fn.(*ssa.Function)]; s != nil {
			return s.uses & fromPool
		}
		return 0
	case *ssa.Function:
		if s := a.summaries[v]; s != nil {
			return s.uses & fromPool
		}
		return 0
	}
	// Not visible here, such as one read from a field: assume anything the
	// call graph allows.
	for call := range calls(callee) {
		if calledParam(callee, call) != i {
			continue
		}
		for _, g := range a.callees(callee, call) {
			if s := a.summaries[g]; s != nil && s.uses&fromPool != 0 {
				return fromPool
			}
		}
	}
	return 0
}

// calledParam returns the index of f's parameter that call calls, or -1.
func calledParam(f *ssa.Function, call ssa.CallInstruction) int {
	if call.Common().IsInvoke() {
		return -1
	}
	p, ok := call.Common().Value.(*ssa.Parameter)
	if !ok {
		return -1
	}
	return slices.Index(f.Params, p)
}

// query recognizes a call that itself sends SQL or opens a transaction.
func (a *analyzer) query(f *ssa.Function, call ssa.CallInstruction, chosen choices) (source, string, bool) {
	c := call.Common()
	if c.IsInvoke() {
		name := c.Method.Name()
		if isTx(c.Value.Type()) {
			return 0, "", true
		}
		if isDatabase(c.Value.Type()) && databaseMethods[name] {
			return sourceOf(f, c.Value, chosen), typeName(c.Value.Type()) + "." + name, true
		}
		// An interface cut down from *db.Queries, such as a reader.
		if sig := a.queries[name]; sig != nil && sameParams(sig, c.Signature()) {
			return sourceOf(f, c.Value, chosen), typeName(c.Value.Type()) + "." + name, true
		}
		if name == "Publish" && strings.HasSuffix(typeName(c.Value.Type()), ".Publisher") {
			// inbox.Deferred holds events back until the commit.
			return 0, "", true
		}
		return 0, "", false
	}
	callee := c.StaticCallee()
	if callee == nil || callee.Signature.Recv() == nil {
		return 0, "", false
	}
	recv := callee.Signature.Recv().Type()
	switch {
	case isQueries(recv):
		if callee.Name() == "WithTx" {
			return 0, "", true
		}
		return sourceOf(f, c.Args[0], chosen), "Queries." + callee.Name(), true
	case typeName(recv) == "*pgxpool.Pool" && databaseMethods[callee.Name()]:
		return fromPool, "Pool." + callee.Name(), true
	case typeName(recv) == "*events.Bus" && callee.Name() == "Publish":
		return fromPool, "Bus.Publish runs its listeners, which query the pool", true
	}
	return 0, "", false
}

func (a *analyzer) callees(f *ssa.Function, call ssa.CallInstruction) []*ssa.Function {
	if callee := call.Common().StaticCallee(); callee != nil {
		return []*ssa.Function{callee}
	}
	var out []*ssa.Function
	if node := a.graph.Nodes[f]; node != nil {
		for _, edge := range node.Out {
			if edge.Site == call {
				out = append(out, edge.Callee.Func)
			}
		}
	}
	return out
}

// reachesPool decides a use at the top of a transaction. A parameter that is a
// service or handler reads its own handle, which is the pool. One that is a
// database handle belongs to whoever passed it and is judged there, unless f
// took a connection for the transaction itself (own): the handle was there
// before, so it cannot be on it. A function is always judged by its caller.
func (a *analyzer) reachesPool(f *ssa.Function, uses source, own bool) bool {
	if uses&fromPool != 0 || own && uses&fromCaptured != 0 {
		return true
	}
	for i, p := range f.Params {
		if uses&fromParam(i) != 0 && !isFunc(p.Type()) && (own || !isHandle(p.Type())) {
			return true
		}
	}
	return false
}

// findFinishers finds the functions that commit or roll back a transaction
// they did not begin, such as a local commit closure. That transaction is over
// once they return.
func (a *analyzer) findFinishers() {
	for changed := true; changed; {
		changed = false
		for _, f := range a.funcs {
			for call := range calls(f) {
				if _, ok := call.(*ssa.Call); !ok {
					continue
				}
				ended, _ := a.ended(f, call, nil)
				for tx := range ended {
					if begunIn(f, tx) || a.finishes[f][tx] {
						continue
					}
					if a.finishes[f] == nil {
						a.finishes[f] = map[ssa.Value]bool{}
					}
					a.finishes[f][tx], changed = true, true
				}
			}
		}
	}
}

func begunIn(f *ssa.Function, tx ssa.Value) bool {
	call, ok := tx.(*ssa.Call)
	return ok && call.Parent() == f
}

// ended returns the transactions a call may commit or roll back, itself or in
// what it calls. known is false when it ends one that cannot be told.
func (a *analyzer) ended(f *ssa.Function, call ssa.CallInstruction, chosen choices) (txs map[ssa.Value]bool, known bool) {
	if isFinish(call) {
		return origins(call.Common().Value, chosen)
	}
	txs, known = map[ssa.Value]bool{}, true
	args := arguments(call)
	for _, callee := range a.callees(f, call) {
		for tx := range a.finishes[callee] {
			p, ok := tx.(*ssa.Parameter)
			if !ok || p.Parent() != callee {
				txs[tx] = true
				continue
			}
			if i := slices.Index(callee.Params, p); i < len(args) {
				from, ok := origins(args[i], chosen)
				maps.Copy(txs, from)
				known = known && ok
			}
		}
	}
	return txs, known
}

// reportHeld walks the code that runs while each transaction is open. It
// returns the number of transactions begun.
func (a *analyzer) reportHeld() int {
	// underTx holds the function parameters that are called inside a
	// transaction, like the body passed to a runInTx helper.
	underTx := map[*ssa.Function]map[int]bool{}
	mark := func(f *ssa.Function, v ssa.Value) bool {
		p, ok := v.(*ssa.Parameter)
		if !ok {
			return false
		}
		i := slices.Index(f.Params, p)
		if i < 0 || underTx[f][i] {
			return false
		}
		if underTx[f] == nil {
			underTx[f] = map[int]bool{}
		}
		underTx[f][i] = true
		return true
	}
	begun := 0
	for _, f := range a.funcs {
		visitor := func(own bool) func(ssa.CallInstruction, choices) {
			return func(call ssa.CallInstruction, chosen choices) {
				a.report(f, call, chosen, own)
				if !call.Common().IsInvoke() {
					mark(f, call.Common().Value)
				}
			}
		}
		for _, b := range f.Blocks {
			for i, instr := range b.Instrs {
				if call, ok := instr.(*ssa.Call); ok && returnsTx(call) {
					if call.Pos().IsValid() { // not a wrapper the compiler added
						begun++
					}
					a.walkHeld(f, call, b, i+1, visitor(!isSavepoint(call)))
				}
			}
		}
		// A function handed an open transaction runs inside it from the start.
		handed := slices.ContainsFunc(f.Params, func(p *ssa.Parameter) bool { return isTx(p.Type()) }) ||
			slices.ContainsFunc(f.FreeVars, func(v *ssa.FreeVar) bool { return isTx(deref(v.Type())) }) && len(a.finishes[f]) > 0
		if handed {
			a.walkHeld(f, nil, f.Blocks[0], 0, visitor(false))
		}
	}

	type argument struct {
		f     *ssa.Function
		value ssa.Value
	}
	var bodies []argument
	for changed := true; changed; {
		changed = false
		bodies = bodies[:0]
		for _, f := range a.funcs {
			for call := range calls(f) {
				for _, callee := range a.callees(f, call) {
					args := arguments(call)
					for i := range underTx[callee] {
						if i < len(args) {
							changed = mark(f, args[i]) || changed
							bodies = append(bodies, argument{f, args[i]})
						}
					}
				}
			}
		}
	}
	for _, body := range bodies {
		var f *ssa.Function
		switch v := body.value.(type) {
		case *ssa.MakeClosure:
			f = v.Fn.(*ssa.Function)
		case *ssa.Function:
			f = v
		}
		if f == nil || !isOurs(f) || len(f.Blocks) == 0 {
			continue
		}
		a.walkHeld(f, nil, f.Blocks[0], 0, func(call ssa.CallInstruction, chosen choices) { a.report(f, call, chosen, false) })
	}
	return begun
}

func (a *analyzer) report(f *ssa.Function, call ssa.CallInstruction, chosen choices, own bool) {
	if _, ok := call.(*ssa.Defer); ok {
		return
	}
	uses, via := a.usesOf(f, call, chosen)
	if !a.reachesPool(f, uses, own) {
		return
	}
	if a.ignored(f, call, uses, own) {
		return
	}
	pos := a.prog.Fset.Position(call.Pos())
	key := fmt.Sprintf("%s:%d", pos.Filename, pos.Line)
	if _, ok := a.findings[key]; ok {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s takes a pool connection while holding a transaction", a.name(f))
	for depth := 0; via.call != nil && depth < 20; depth++ {
		at := a.prog.Fset.Position(via.call.Pos())
		fmt.Fprintf(&b, "\n\t%s (%s:%d)", via.what, a.relative(at.Filename), at.Line)
		if via.next == nil {
			break
		}
		next := a.summaries[via.next]
		step, ok := next.example[fromPool]
		for i := 0; !ok && i < maxParams; i++ {
			step, ok = next.example[fromParam(i)]
		}
		via = step
	}
	a.findings[key] = finding{function: a.name(f), message: b.String()}
}

// ignored reports whether a directive covers a call that uses the pool.
func (a *analyzer) ignored(f *ssa.Function, call ssa.CallInstruction, uses source, own bool) bool {
	pos := a.prog.Fset.Position(call.Pos())
	return a.reachesPool(f, uses, own) && a.directives.useLine(pos.Filename, pos.Line)
}

func (a *analyzer) name(f *ssa.Function) string {
	return strings.NewReplacer(modulePath+"/internal/", "", modulePath+"/", "").Replace(f.String())
}

func (a *analyzer) relative(path string) string {
	return strings.TrimPrefix(path, a.dir+string(filepath.Separator))
}
