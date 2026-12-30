package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// maxStates bounds one walk. Past it, branches are no longer told apart, which
// can only add findings.
const maxStates = 20000

// facts records what a path has established: true for a value known to be
// non-nil (or a bool known to be true), false for the opposite.
type facts map[ssa.Value]bool

// visitor is called for each call made while a transaction is open. ending marks
// the one that ends it, which may use the pool before it does.
type visitor func(call ssa.CallInstruction, chosen choices, ending bool)

// walkHeld visits every call that can run between begin and the matching
// commit or rollback. It follows only branches that agree with each other, so
// after `if err == nil { err = tx.Commit() }` the code under `if err == nil`
// is known to run after the commit. A nil begin means the transaction is open
// from the start.
func (a *analyzer) walkHeld(f *ssa.Function, begin *ssa.Call, block *ssa.BasicBlock, index int, visit visitor) {
	w := walker{a: a, f: f, held: heldBy(begin), shared: assignedInClosures(f), visit: visit, seen: map[string]bool{}, relevant: relevantValues(f)}
	known := facts{}
	if begin != nil {
		w.assumeBegun(begin, known)
	}
	w.walk(block, index, known, choices{})
}

type walker struct {
	a        *analyzer
	f        *ssa.Function
	held     map[ssa.Value]bool // nil when the transaction was handed in
	shared   map[ssa.Value]bool // variables a closure assigns
	visit    visitor
	seen     map[string]bool
	relevant map[ssa.Value]bool
}

// heldBy returns the transactions whose end releases what begin opened: its own,
// and for a savepoint the ones around it.
func heldBy(begin *ssa.Call) map[ssa.Value]bool {
	if begin == nil {
		return nil
	}
	held := map[ssa.Value]bool{}
	var add func(ssa.Value)
	add = func(tx ssa.Value) {
		if held[tx] {
			return
		}
		held[tx] = true
		if call, ok := tx.(*ssa.Call); ok {
			for _, arg := range arguments(call) {
				if isTx(arg.Type()) {
					outer, _ := origins(arg, nil)
					for tx := range outer {
						add(tx)
					}
				}
			}
		}
	}
	add(begin)
	return held
}

// releases reports whether a call ends the transaction being walked, rather
// than a savepoint inside it or one begun separately. When that cannot be told,
// the transaction counts as open.
func (w *walker) releases(call ssa.CallInstruction, chosen choices) bool {
	return slices.ContainsFunc(w.a.ended(w.f, call), func(tx ssa.Value) bool {
		txs, known := origins(tx, chosen)
		if !known || len(txs) == 0 {
			return false
		}
		for tx := range txs {
			if w.held != nil && !w.held[tx] {
				return false
			}
			if begin, ok := tx.(*ssa.Call); w.held == nil && ok && begin.Parent() == w.f {
				return false
			}
		}
		return true
	})
}

// assignedInClosures returns f's variables that a closure assigns.
func assignedInClosures(f *ssa.Function) map[ssa.Value]bool {
	out := map[ssa.Value]bool{}
	var visit func(*ssa.Function)
	visit = func(g *ssa.Function) {
		for _, v := range g.FreeVars {
			if slices.ContainsFunc(*v.Referrers(), func(ref ssa.Instruction) bool {
				store, ok := ref.(*ssa.Store)
				return ok && store.Addr == v
			}) {
				var declared func(ssa.Value)
				declared = func(v ssa.Value) {
					if outer, ok := v.(*ssa.FreeVar); ok {
						for binding := range bindings(outer) {
							declared(binding)
						}
						return
					}
					out[v] = true
				}
				declared(v)
			}
		}
		for _, inner := range g.AnonFuncs {
			visit(inner)
		}
	}
	for _, inner := range f.AnonFuncs {
		visit(inner)
	}
	return out
}

// assumeBegun: the transaction exists and beginning it did not fail. Otherwise
// there is no connection to hold.
func (w *walker) assumeBegun(begin *ssa.Call, known facts) {
	set := func(v ssa.Value) {
		if isTx(v.Type()) {
			known[v] = true
		} else if types.Identical(v.Type(), types.Universe.Lookup("error").Type()) {
			known[v] = false
		}
	}
	set(begin)
	for _, ref := range *begin.Referrers() {
		if extract, ok := ref.(*ssa.Extract); ok {
			set(extract)
		}
	}
}

func (w *walker) walk(b *ssa.BasicBlock, index int, known facts, chosen choices) {
	for ; index < len(b.Instrs); index++ {
		switch instr := b.Instrs[index].(type) {
		case *ssa.Store:
			if _, ok := instr.Addr.(*ssa.Alloc); ok {
				w.assign(known, instr.Addr, instr.Val)
				if isHandle(instr.Val.Type()) {
					chosen[instr.Addr] = resolve(chosen, instr.Val)
				}
			}
		case *ssa.UnOp:
			if _, ok := instr.X.(*ssa.Alloc); ok && instr.Op == token.MUL {
				w.copyFact(known, instr, instr.X)
				if value, ok := chosen[instr.X]; ok {
					chosen[instr] = value
				}
			}
		case ssa.CallInstruction:
			if _, deferred := instr.(*ssa.Defer); !deferred {
				callees := w.a.callees(w.f, instr)
				if w.releases(instr, chosen) {
					w.visit(instr, chosen, true)
					return
				}
				w.visit(instr, chosen, false)
				// A closure can assign the variables it shares with f.
				if slices.ContainsFunc(callees, func(g *ssa.Function) bool { return len(g.FreeVars) > 0 }) || takesClosure(instr) {
					maps.DeleteFunc(known, func(v ssa.Value, _ bool) bool { return w.shared[v] })
					maps.DeleteFunc(chosen, func(v, _ ssa.Value) bool { return w.shared[v] })
				}
			}
			if v, ok := instr.(ssa.Value); ok && !isBegin(instr) {
				delete(known, v)
			}
		}
	}
	branch, _ := b.Instrs[len(b.Instrs)-1].(*ssa.If)
	for i, next := range b.Succs {
		after := maps.Clone(known)
		if branch != nil && len(w.seen) < maxStates && !w.take(after, branch.Cond, i == 0) {
			continue
		}
		w.enter(b, next, after, maps.Clone(chosen))
	}
}

func isBegin(call ssa.CallInstruction) bool {
	c, ok := call.(*ssa.Call)
	return ok && returnsTx(c)
}

func takesClosure(call ssa.CallInstruction) bool {
	return slices.ContainsFunc(call.Common().Args, func(v ssa.Value) bool {
		_, ok := v.(*ssa.MakeClosure)
		return ok
	})
}

func (w *walker) enter(from, to *ssa.BasicBlock, known facts, chosen choices) {
	pred := slices.Index(to.Preds, from)
	before, chosenBefore := maps.Clone(known), maps.Clone(chosen)
	for _, instr := range to.Instrs {
		phi, ok := instr.(*ssa.Phi)
		if !ok {
			break
		}
		if value, ok := evaluate(before, phi.Edges[pred]); ok {
			known[phi] = value
		} else {
			delete(known, phi)
		}
		if isHandle(phi.Type()) {
			chosen[phi] = resolve(chosenBefore, phi.Edges[pred])
		}
	}
	maps.DeleteFunc(known, func(v ssa.Value, _ bool) bool { return !w.relevant[v] })
	if len(w.seen) >= maxStates {
		clear(known)
		clear(chosen)
	}
	key := stateKey(to, known, chosen)
	if w.seen[key] {
		return
	}
	w.seen[key] = true
	w.walk(to, 0, known, chosen)
}

func stateKey(b *ssa.BasicBlock, known facts, chosen choices) string {
	parts := make([]string, 0, len(known)+len(chosen))
	for v, value := range known {
		parts = append(parts, fmt.Sprintf("%p%t", v, value))
	}
	for v, value := range chosen {
		parts = append(parts, fmt.Sprintf("%p=%p", v, value))
	}
	slices.Sort(parts)
	return fmt.Sprintf("%d|%s", b.Index, strings.Join(parts, ","))
}

// take follows one side of a branch, recording what that establishes. It
// reports false when the path already rules that side out.
func (w *walker) take(known facts, cond ssa.Value, side bool) bool {
	if value, ok := evaluate(known, cond); ok && value != side {
		return false
	}
	known[cond] = side
	v, nonNil, ok := nilTest(cond)
	if !ok {
		return true
	}
	known[v] = side == nonNil
	if load, ok := v.(*ssa.UnOp); ok {
		if _, ok := load.X.(*ssa.Alloc); ok {
			known[load.X] = side == nonNil
		}
	}
	return true
}

// nilTest unpacks `v != nil` (nonNil true) and `v == nil`.
func nilTest(cond ssa.Value) (v ssa.Value, nonNil, ok bool) {
	op, isOp := cond.(*ssa.BinOp)
	if !isOp || op.Op != token.NEQ && op.Op != token.EQL {
		return nil, false, false
	}
	switch {
	case isNilConst(op.Y):
		return op.X, op.Op == token.NEQ, true
	case isNilConst(op.X):
		return op.Y, op.Op == token.NEQ, true
	}
	return nil, false, false
}

func evaluate(known facts, v ssa.Value) (value, ok bool) {
	if value, ok := known[v]; ok {
		return value, true
	}
	if isNilConst(v) {
		return false, true
	}
	if value, ok := boolConst(v); ok {
		return value, true
	}
	switch v.(type) {
	case *ssa.MakeInterface, *ssa.MakeClosure, *ssa.Alloc:
		return true, true
	}
	if tested, nonNil, ok := nilTest(v); ok {
		if value, ok := evaluate(known, tested); ok {
			return value == nonNil, true
		}
	}
	return false, false
}

func (w *walker) assign(known facts, to, from ssa.Value) {
	if value, ok := evaluate(known, from); ok {
		known[to] = value
	} else {
		delete(known, to)
	}
}

func (w *walker) copyFact(known facts, to, from ssa.Value) {
	if value, ok := known[from]; ok {
		known[to] = value
	} else {
		delete(known, to)
	}
}

// relevantValues are the values worth remembering across blocks: those tested
// more than once, or that flow into a value that is tested. Dropping the rest
// keeps unrelated branches from multiplying the states.
func relevantValues(f *ssa.Function) map[ssa.Value]bool {
	tests := map[ssa.Value]int{}
	for _, b := range f.Blocks {
		if branch, ok := b.Instrs[len(b.Instrs)-1].(*ssa.If); ok {
			tests[branch.Cond]++
			if v, _, ok := nilTest(branch.Cond); ok {
				tests[v]++
				if load, ok := v.(*ssa.UnOp); ok {
					tests[load.X]++
				}
			}
		}
	}
	relevant := map[ssa.Value]bool{}
	var mark func(ssa.Value)
	mark = func(v ssa.Value) {
		if relevant[v] {
			return
		}
		relevant[v] = true
		if phi, ok := v.(*ssa.Phi); ok {
			for _, edge := range phi.Edges {
				mark(edge)
			}
		}
	}
	for v, n := range tests {
		_, isPhi := v.(*ssa.Phi)
		_, isVar := v.(*ssa.Alloc)
		if n > 1 || isPhi || isVar || isTx(v.Type()) {
			mark(v)
		}
	}
	for _, b := range f.Blocks {
		for _, instr := range b.Instrs {
			store, ok := instr.(*ssa.Store)
			if ok && relevant[store.Addr] {
				mark(store.Val)
			}
		}
	}
	return relevant
}

func resolve(chosen choices, v ssa.Value) ssa.Value {
	if value, ok := chosen[v]; ok {
		return value
	}
	return v
}
