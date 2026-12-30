package main

import (
	"fmt"
	"go/token"
	"go/types"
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

// source says where a database handle comes from: the pool, or what the function
// being looked at was given. That is one of its parameters, or for a closure a
// variable it captured. A handle that belongs to a transaction has no source.
type source struct {
	pool  bool
	given []ssa.Value // *ssa.Parameter or *ssa.FreeVar
}

var fromPool = source{pool: true}

func from(v ssa.Value) source { return source{given: []ssa.Value{v}} }

func (s source) empty() bool { return !s.pool && len(s.given) == 0 }

func (s source) covers(o source) bool {
	return (s.pool || !o.pool) && !slices.ContainsFunc(o.given, func(v ssa.Value) bool { return !slices.Contains(s.given, v) })
}

func (s source) with(o source) source {
	if s.covers(o) {
		return s
	}
	out := source{pool: s.pool || o.pool, given: slices.Clone(s.given)}
	for _, v := range o.given {
		if !slices.Contains(out.given, v) {
			out.given = append(out.given, v)
		}
	}
	return out
}

// holding says what is known about the transaction open in the code being
// looked at.
type holding int

const (
	handed holding = iota // begun by a caller, who may also have passed handles on it
	body                  // begun by the function that runs this one as its body
	begun                 // begun here, on a connection of its own
)

// use is one step on the way to a pool query: a call, and why what it calls
// needs a connection.
type use struct {
	call ssa.CallInstruction
	what string
	next *summary
	why  ssa.Value // the entry of next.example to go on with
}

// summary is what calling a function does to the pool: which sources it takes a
// connection from, and one example of each.
type summary struct {
	uses    source
	example map[ssa.Value]use // by what is given, or nil for the pool
}

// roots yields the sources in s one by one: nil for the pool, then what is given.
func (s *summary) roots() []ssa.Value {
	if s.uses.pool {
		return append([]ssa.Value{nil}, s.uses.given...)
	}
	return s.uses.given
}

// add records what one call uses, and reports whether that is new.
func (s *summary) add(uses source, via use) bool {
	if s.uses.covers(uses) {
		return false
	}
	if uses.pool && !s.uses.pool {
		s.example[nil] = via
	}
	for _, v := range uses.given {
		if !slices.Contains(s.uses.given, v) {
			s.example[v] = via
		}
	}
	s.uses = s.uses.with(uses)
	return true
}

type analyzer struct {
	dir       string
	prog      *ssa.Program
	graph     *callgraph.Graph
	funcs     []*ssa.Function
	summaries map[*ssa.Function]*summary
	queries   map[string]*types.Signature // methods of the generated Queries
	// finishes holds the parameters and captured variables whose transaction a
	// function ends.
	finishes map[*ssa.Function]map[ssa.Value]bool
	// untilEnd is what those functions use before they end it, as far as only
	// their callers can judge it.
	untilEnd   map[*ssa.Function]*summary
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
		untilEnd:   map[*ssa.Function]*summary{},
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
			a.summaries[f] = &summary{example: map[ssa.Value]use{}}
		}
	}
	slices.SortFunc(a.funcs, func(x, y *ssa.Function) int { return strings.Compare(x.String(), y.String()) })

	a.summarize()
	a.findFinishers()
	a.summarizeUntilEnd()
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
				uses, via := a.usesOf(f, call, nil, false)
				if s.uses.covers(uses) {
					continue
				}
				// A silenced call is silenced for every caller above it.
				if a.ignored(f, call, uses, handed) {
					continue
				}
				updates = append(updates, update{s, uses, via})
			}
		}
		if len(updates) == 0 {
			break
		}
		for _, u := range updates {
			u.s.add(u.uses, u.via)
		}
	}
	for _, f := range a.funcs {
		if !a.directives.coversFunc(f) {
			continue
		}
		for call := range calls(f) {
			if uses, _ := a.usesOf(f, call, nil, false); a.reachesPool(f, uses, handed) {
				a.directives.useFunc(f)
				break
			}
		}
	}
}

// usesOf returns the sources a call takes a connection from, seen from f.
// chosen is what is known about the path to the call, if anything. With ending,
// the call ends the transaction and only what it uses before that counts.
func (a *analyzer) usesOf(f *ssa.Function, call ssa.CallInstruction, chosen choices, ending bool) (source, use) {
	if _, ok := call.(*ssa.Go); ok {
		return source{}, use{}
	}
	if uses, what, ok := a.query(f, call, chosen); ok {
		return unlessGiven(f, call.Block(), uses), use{call: call, what: what}
	}
	var out source
	var via use
	// Calling a function f was given does what that function does, which each
	// caller of f knows best. Only what f passes to it is known here.
	argument := calledParam(f, call)
	if argument >= 0 {
		out, via = from(f.Params[argument]), use{call: call, what: "function argument"}
	}
	for _, callee := range a.callees(f, call) {
		s := a.summaries[callee]
		if ending && a.untilEnd[callee] != nil {
			s = a.untilEnd[callee]
		}
		if s == nil {
			// Other modules' code, such as an iterator's, has no handle of its
			// own but calls the functions it is given.
			for i, arg := range arguments(call) {
				if !isFunc(arg.Type()) || runsLater(callee) {
					continue
				}
				if uses := a.usesOfFunc(f, arg, callee, i, chosen); !out.covers(uses) {
					out, via = out.with(uses), use{call: call, what: a.name(callee) + " calls a function that does"}
				}
			}
			continue
		}
		for _, root := range s.roots() {
			if _, passed := root.(*ssa.Parameter); argument >= 0 && !passed {
				continue
			}
			uses := a.seenFrom(f, call, callee, root, chosen)
			if out.covers(uses) {
				continue
			}
			if via.next == nil || uses.pool && !out.pool {
				via = use{call: call, what: a.name(callee), next: s, why: root}
			}
			out = out.with(uses)
		}
	}
	return unlessGiven(f, call.Block(), out), via
}

// runsLater reports whether a function from another module keeps the function it
// is given for another goroutine.
func runsLater(f *ssa.Function) bool {
	return f.Name() == "Go" || f.Name() == "AfterFunc"
}

// seenFrom restates one source of callee in terms of f, which calls it.
func (a *analyzer) seenFrom(f *ssa.Function, call ssa.CallInstruction, callee *ssa.Function, root ssa.Value, chosen choices) source {
	switch root := root.(type) {
	case *ssa.FreeVar:
		return capturedAt(f, root, call.Common().Value, chosen)
	case *ssa.Parameter:
		args := arguments(call)
		i := slices.Index(callee.Params, root)
		if i < 0 || i >= len(args) {
			return source{}
		}
		arg := args[i]
		if isNilConst(arg) && (isHandle(arg.Type()) || hasWithTx(arg.Type())) {
			// Given no handle, the callee falls back to its own.
			return fromPool
		}
		if isFunc(arg.Type()) {
			return a.usesOfFunc(f, arg, callee, i, chosen)
		}
		return sourceOf(f, arg, chosen)
	}
	return fromPool
}

// unlessGiven adjusts what is found in a block that runs only when an optional
// handle parameter is nil, as in `if q == nil { q = s.Queries }`. That is the
// pool only for callers that pass nil.
func unlessGiven(f *ssa.Function, b *ssa.BasicBlock, uses source) source {
	if uses.empty() {
		return uses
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
			return from(p)
		}
	}
	return uses
}

// usesOfFunc returns the sources a function value takes a connection from when
// callee calls it as its parameter i.
func (a *analyzer) usesOfFunc(f *ssa.Function, v ssa.Value, callee *ssa.Function, i int, chosen choices) source {
	var out source
	seen := map[ssa.Value]bool{}
	hidden := false
	var follow func(ssa.Value)
	follow = func(v ssa.Value) {
		if seen[v] {
			return
		}
		seen[v] = true
		switch v := v.(type) {
		case *ssa.Const:
		case *ssa.Parameter:
			out = out.with(from(v))
		case *ssa.Function:
			if s := a.summaries[v]; s != nil {
				out = out.with(source{pool: s.uses.pool})
			}
		case *ssa.MakeClosure:
			if s := a.summaries[v.Fn.(*ssa.Function)]; s != nil {
				out = out.with(usesOfClosure(f, s, v, chosen))
			}
		case *ssa.Call:
			made, ok := closuresReturned(v.Call.StaticCallee())
			hidden = hidden || !ok
			for _, g := range made {
				if s := a.summaries[g]; s != nil {
					out = out.with(usesOfClosure(f, s, v, chosen))
				}
			}
		case *ssa.ChangeType:
			follow(v.X)
		case *ssa.Phi:
			for _, edge := range v.Edges {
				follow(edge)
			}
		case *ssa.UnOp:
			alloc, ok := v.X.(*ssa.Alloc)
			if !ok {
				hidden = true
				return
			}
			for value := range storedIn(alloc) {
				follow(value)
			}
		default:
			hidden = true
		}
	}
	follow(v)
	if !hidden {
		return out
	}
	// Not visible here, such as one read from a field: assume anything the
	// call graph allows.
	for call := range calls(callee) {
		if calledParam(callee, call) != i {
			continue
		}
		for _, g := range a.callees(callee, call) {
			if s := a.summaries[g]; s != nil {
				out = out.with(usesOfClosure(f, s, v, chosen))
			}
		}
	}
	return out
}

// closuresReturned returns the functions that f, which returns one function,
// may return. ok is false when it returns any that is not made in f.
func closuresReturned(f *ssa.Function) (made []*ssa.Function, ok bool) {
	if f == nil || len(f.Blocks) == 0 || f.Signature.Results().Len() != 1 {
		return nil, false
	}
	for _, b := range f.Blocks {
		ret, isReturn := b.Instrs[len(b.Instrs)-1].(*ssa.Return)
		if !isReturn {
			continue
		}
		switch v := ret.Results[0].(type) {
		case *ssa.MakeClosure:
			made = append(made, v.Fn.(*ssa.Function))
		case *ssa.Function:
			made = append(made, v)
		default:
			return nil, false
		}
	}
	return made, true
}

// usesOfClosure restates what a closure uses in terms of f, which passes it on.
// What the closure is called with is judged at that call.
func usesOfClosure(f *ssa.Function, s *summary, closure ssa.Value, chosen choices) source {
	out := source{pool: s.uses.pool}
	for _, given := range s.uses.given {
		if v, ok := given.(*ssa.FreeVar); ok {
			out = out.with(capturedAt(f, v, closure, chosen))
		}
	}
	return out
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
			return source{}, "", true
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
			return source{}, "", true
		}
		return source{}, "", false
	}
	callee := c.StaticCallee()
	if callee == nil || callee.Signature.Recv() == nil {
		return source{}, "", false
	}
	recv := callee.Signature.Recv().Type()
	switch {
	case isQueries(recv):
		if callee.Name() == "WithTx" {
			return source{}, "", true
		}
		return sourceOf(f, c.Args[0], chosen), "Queries." + callee.Name(), true
	case typeName(recv) == "*pgxpool.Pool" && databaseMethods[callee.Name()]:
		return fromPool, "Pool." + callee.Name(), true
	case typeName(recv) == "*events.Bus" && callee.Name() == "Publish":
		return fromPool, "Bus.Publish runs its listeners, which query the pool", true
	}
	return source{}, "", false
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

// reachesPool decides a use at the top of a transaction. What f was given that
// is a service or handler reads its own handle, which is the pool. A database
// handle belongs to whoever passed it and is judged there, unless it was there
// before the transaction, which then has a connection of its own: the handle
// cannot be on it. A function is always judged by its caller.
func (a *analyzer) reachesPool(f *ssa.Function, uses source, held holding) bool {
	if uses.pool {
		return true
	}
	for _, given := range uses.given {
		switch v := given.(type) {
		case *ssa.Parameter:
			if !isFunc(v.Type()) && (!isHandle(v.Type()) || held == begun) {
				return true
			}
		case *ssa.FreeVar:
			if pool, handle := settle(v); pool || handle && held != handed {
				return true
			}
		}
	}
	return false
}

// findFinishers finds the functions that commit or roll back a transaction
// they were given, such as a local commit closure. That transaction is over once
// they return.
func (a *analyzer) findFinishers() {
	for changed := true; changed; {
		changed = false
		for _, f := range a.funcs {
			for call := range calls(f) {
				if _, ok := call.(*ssa.Call); !ok {
					continue
				}
				for _, ended := range a.ended(f, call) {
					for tx := range givenAs(ended) {
						if a.finishes[f][tx] {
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
}

// summarizeUntilEnd fills untilEnd. What a function that ends its caller's
// transaction takes from the pool by itself is reported in that function.
func (a *analyzer) summarizeUntilEnd() {
	var finishers []*ssa.Function
	for _, f := range a.funcs {
		if len(a.finishes[f]) > 0 {
			finishers = append(finishers, f)
			a.untilEnd[f] = &summary{example: map[ssa.Value]use{}}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, f := range finishers {
			if a.directives.coversFunc(f) {
				continue
			}
			a.walkHeld(f, nil, f.Blocks[0], 0, func(call ssa.CallInstruction, chosen choices, ending bool) {
				uses, via := a.usesOf(f, call, chosen, ending)
				var left source
				for _, v := range uses.given {
					if !a.reachesPool(f, from(v), handed) {
						left = left.with(from(v))
					}
				}
				changed = a.untilEnd[f].add(left, via) || changed
			})
		}
	}
}

// ended returns the variables in reach of f whose transactions a call commits or
// rolls back, itself or in what it calls.
func (a *analyzer) ended(f *ssa.Function, call ssa.CallInstruction) []ssa.Value {
	if isFinish(call) {
		return []ssa.Value{call.Common().Value}
	}
	var out []ssa.Value
	args := arguments(call)
	for _, callee := range a.callees(f, call) {
		for tx := range a.finishes[callee] {
			switch tx := tx.(type) {
			case *ssa.Parameter:
				if i := slices.Index(callee.Params, tx); i >= 0 && i < len(args) {
					out = append(out, args[i])
				}
			case *ssa.FreeVar:
				if tx.Parent().Parent() == f {
					out = slices.AppendSeq(out, bindings(tx))
				} else if within(f, tx.Parent().Parent()) {
					out = append(out, tx)
				}
			}
		}
	}
	return out
}

// reportHeld walks the code that runs while each transaction is open. It
// returns the number of transactions begun.
func (a *analyzer) reportHeld() int {
	// underTx holds the function parameters that are called inside a
	// transaction, like the body passed to a runInTx helper.
	underTx := map[*ssa.Function]map[int]holding{}
	mark := func(f *ssa.Function, v ssa.Value, held holding) bool {
		p, ok := v.(*ssa.Parameter)
		if !ok {
			return false
		}
		i := slices.Index(f.Params, p)
		if was, ok := underTx[f][i]; i < 0 || ok && was >= held {
			return false
		}
		if underTx[f] == nil {
			underTx[f] = map[int]holding{}
		}
		underTx[f][i] = held
		return true
	}
	transactions := 0
	for _, f := range a.funcs {
		visitor := func(held holding) visitor {
			return func(call ssa.CallInstruction, chosen choices, ending bool) {
				a.report(f, call, chosen, held, ending)
				if !call.Common().IsInvoke() {
					mark(f, call.Common().Value, min(held, body))
				}
			}
		}
		for _, b := range f.Blocks {
			for i, instr := range b.Instrs {
				if call, ok := instr.(*ssa.Call); ok && returnsTx(call) {
					if call.Pos().IsValid() { // not a wrapper the compiler added
						transactions++
					}
					held := begun
					if isSavepoint(call) {
						held = handed
					}
					a.walkHeld(f, call, b, i+1, visitor(held))
				}
			}
		}
		// A function handed an open transaction runs inside it from the start.
		givenTx := slices.ContainsFunc(f.Params, func(p *ssa.Parameter) bool { return isTx(p.Type()) }) ||
			slices.ContainsFunc(f.FreeVars, func(v *ssa.FreeVar) bool { return isTx(deref(v.Type())) }) && len(a.finishes[f]) > 0
		if givenTx {
			a.walkHeld(f, nil, f.Blocks[0], 0, visitor(handed))
		}
	}

	type argument struct {
		f     *ssa.Function
		value ssa.Value
		held  holding
	}
	var bodies []argument
	for changed := true; changed; {
		changed = false
		bodies = bodies[:0]
		for _, f := range a.funcs {
			for call := range calls(f) {
				for _, callee := range a.callees(f, call) {
					args := arguments(call)
					for i, held := range underTx[callee] {
						if i < len(args) {
							changed = mark(f, args[i], held) || changed
							bodies = append(bodies, argument{f, args[i], held})
						}
					}
				}
			}
		}
	}
	for _, arg := range bodies {
		var f *ssa.Function
		switch v := arg.value.(type) {
		case *ssa.MakeClosure:
			f = v.Fn.(*ssa.Function)
		case *ssa.Function:
			f = v
		}
		if f == nil || !isOurs(f) || len(f.Blocks) == 0 {
			continue
		}
		a.walkHeld(f, nil, f.Blocks[0], 0, func(call ssa.CallInstruction, chosen choices, ending bool) {
			a.report(f, call, chosen, arg.held, ending)
		})
	}
	return transactions
}

func (a *analyzer) report(f *ssa.Function, call ssa.CallInstruction, chosen choices, held holding, ending bool) {
	if _, ok := call.(*ssa.Defer); ok {
		return
	}
	uses, via := a.usesOf(f, call, chosen, ending)
	if !a.reachesPool(f, uses, held) {
		return
	}
	if a.ignored(f, call, uses, held) {
		return
	}
	pos := a.position(call)
	key := fmt.Sprintf("%s:%d", pos.Filename, pos.Line)
	if _, ok := a.findings[key]; ok {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s takes a pool connection while holding a transaction", a.name(f))
	for depth := 0; via.call != nil && depth < 20; depth++ {
		at := a.position(via.call)
		fmt.Fprintf(&b, "\n\t%s (%s:%d)", via.what, a.relative(at.Filename), at.Line)
		if via.next == nil {
			break
		}
		via = via.next.example[via.why]
	}
	a.findings[key] = finding{function: a.name(f), message: b.String()}
}

// ignored reports whether a directive covers a call that uses the pool.
func (a *analyzer) ignored(f *ssa.Function, call ssa.CallInstruction, uses source, held holding) bool {
	pos := a.position(call)
	return a.reachesPool(f, uses, held) && a.directives.useLine(pos.Filename, pos.Line)
}

// position returns where a call is. The compiler makes the call that runs a loop
// over an iterator, whose body it passes along; that one is where the body is.
func (a *analyzer) position(call ssa.CallInstruction) token.Position {
	pos := call.Pos()
	for _, arg := range call.Common().Args {
		if body, ok := arg.(*ssa.MakeClosure); ok && !pos.IsValid() {
			pos = body.Fn.Pos()
		}
	}
	return a.prog.Fset.Position(pos)
}

func (a *analyzer) name(f *ssa.Function) string {
	return strings.NewReplacer(modulePath+"/internal/", "", modulePath+"/", "").Replace(f.String())
}

func (a *analyzer) relative(path string) string {
	return strings.TrimPrefix(path, a.dir+string(filepath.Separator))
}
