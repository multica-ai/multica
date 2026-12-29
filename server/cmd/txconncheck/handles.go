package main

import (
	"go/constant"
	"go/types"
	"iter"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// databaseMethods take a connection when called on the pool.
var databaseMethods = map[string]bool{
	"Query": true, "QueryRow": true, "Exec": true, "SendBatch": true, "CopyFrom": true,
	"Begin": true, "BeginTx": true, "BeginFunc": true, "Acquire": true, "AcquireFunc": true, "AcquireAllIdle": true,
}

func typeName(t types.Type) string {
	return types.TypeString(t, func(p *types.Package) string { return p.Name() })
}

func deref(t types.Type) types.Type {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

func isTx(t types.Type) bool {
	switch typeName(t) {
	case "pgx.Tx", "*pgxpool.Tx":
		return true
	}
	return false
}

// isQueries reports whether t is a sqlc-generated Queries. The enterprise
// packages generate their own.
func isQueries(t types.Type) bool {
	named, ok := types.Unalias(deref(t)).(*types.Named)
	return ok && named.Obj().Name() == "Queries" && hasWithTx(t)
}

// hasWithTx reports whether t can be rebound to a transaction: Queries, or a
// store wrapped around one.
func hasWithTx(t types.Type) bool {
	named, ok := types.Unalias(deref(t)).(*types.Named)
	if !ok {
		return false
	}
	for m := range named.Methods() {
		if m.Name() == "WithTx" {
			return true
		}
	}
	return false
}

// isDatabase reports whether t is the pool, or an interface the pool satisfies
// that can send SQL or begin a transaction.
func isDatabase(t types.Type) bool {
	if typeName(t) == "*pgxpool.Pool" {
		return true
	}
	iface, ok := t.Underlying().(*types.Interface)
	if !ok || isTx(t) {
		return false
	}
	for m := range iface.Methods() {
		if sig := typeName(m.Type()); databaseMethods[m.Name()] && (strings.Contains(sig, "pgx") || strings.Contains(sig, "pgconn")) {
			return true
		}
	}
	return false
}

func isFunc(t types.Type) bool {
	_, ok := t.Underlying().(*types.Signature)
	return ok
}

func isHandle(t types.Type) bool { return isTx(t) || isQueries(t) || isDatabase(t) }

func isOurs(f *ssa.Function) bool {
	for f.Parent() != nil {
		f = f.Parent()
	}
	if f.Origin() != nil {
		f = f.Origin()
	}
	if f.Pkg == nil {
		return strings.Contains(f.String(), modulePath)
	}
	return strings.HasPrefix(f.Pkg.Pkg.Path(), modulePath)
}

func sameParams(a, b *types.Signature) bool {
	return types.Identical(a.Params(), b.Params()) && types.Identical(a.Results(), b.Results())
}

func calls(f *ssa.Function) iter.Seq[ssa.CallInstruction] {
	return func(yield func(ssa.CallInstruction) bool) {
		for _, b := range f.Blocks {
			for _, instr := range b.Instrs {
				if call, ok := instr.(ssa.CallInstruction); ok && !yield(call) {
					return
				}
			}
		}
	}
}

// arguments lines a call's operands up with the callee's parameters.
func arguments(call ssa.CallInstruction) []ssa.Value {
	c := call.Common()
	if c.IsInvoke() {
		return append([]ssa.Value{c.Value}, c.Args...)
	}
	return c.Args
}

func isFinish(call ssa.CallInstruction) bool {
	c := call.Common()
	return c.IsInvoke() && isTx(c.Value.Type()) && (c.Method.Name() == "Commit" || c.Method.Name() == "Rollback")
}

// origins returns the transactions v may be: the calls that began them, or the
// parameters that brought them in. A closure's captured variable is followed
// into the function that declares it. known is false when v also comes from
// somewhere else, such as a struct field.
func origins(v ssa.Value, chosen choices) (txs map[ssa.Value]bool, known bool) {
	txs, known = map[ssa.Value]bool{}, true
	seen := map[ssa.Value]bool{}
	var follow func(ssa.Value)
	follow = func(v ssa.Value) {
		if seen[v] {
			return
		}
		seen[v] = true
		if value, ok := chosen[v]; ok && value != v {
			follow(value)
			return
		}
		switch v := v.(type) {
		case *ssa.Const:
		case *ssa.Parameter, *ssa.Call:
			txs[v] = true
		case *ssa.Extract:
			follow(v.Tuple)
		case *ssa.MakeInterface:
			follow(v.X)
		case *ssa.ChangeInterface:
			follow(v.X)
		case *ssa.UnOp:
			follow(v.X)
		case *ssa.Phi:
			for _, edge := range v.Edges {
				follow(edge)
			}
		case *ssa.Alloc:
			for _, ref := range *v.Referrers() {
				if store, ok := ref.(*ssa.Store); ok && store.Addr == v {
					follow(store.Val)
				}
			}
		case *ssa.FreeVar:
			for binding := range bindings(v) {
				follow(binding)
			}
		default:
			known = false
		}
	}
	follow(v)
	return txs, known
}

// bindings yields what a closure's captured variable is bound to where the
// closure is made.
func bindings(v *ssa.FreeVar) iter.Seq[ssa.Value] {
	return func(yield func(ssa.Value) bool) {
		f := v.Parent()
		if f.Parent() == nil {
			return
		}
		index := slices.Index(f.FreeVars, v)
		for _, b := range f.Parent().Blocks {
			for _, instr := range b.Instrs {
				if closure, ok := instr.(*ssa.MakeClosure); ok && closure.Fn == f && !yield(closure.Bindings[index]) {
					return
				}
			}
		}
	}
}

// isSavepoint reports whether a call that returns a transaction nests it in one
// it was given, instead of taking a connection for it.
func isSavepoint(begin *ssa.Call) bool {
	if callee := begin.Call.StaticCallee(); callee != nil && callee.Signature.Recv() != nil && isQueries(callee.Signature.Recv().Type()) {
		return true
	}
	return slices.ContainsFunc(arguments(begin), func(v ssa.Value) bool { return isTx(v.Type()) })
}

func returnsTx(call *ssa.Call) bool {
	results := call.Common().Signature().Results()
	for v := range results.Variables() {
		if isTx(v.Type()) {
			return true
		}
	}
	return false
}

// sourceOf traces a database handle, or an object that carries one, back to
// where it came from. An object built around a transaction's handle has no
// source; one read from a field has the source of the object it was read from.
func sourceOf(f *ssa.Function, v ssa.Value, chosen choices) source {
	return tracer{f: f, seen: map[ssa.Value]bool{}, chosen: chosen}.trace(v)
}

// choices records, for a variable holding either the pool's handle or the
// transaction's, which one the path at hand put there.
type choices map[ssa.Value]ssa.Value

type tracer struct {
	f      *ssa.Function
	seen   map[ssa.Value]bool
	chosen choices
}

func (t tracer) trace(v ssa.Value) source {
	if v == nil || t.seen[v] || isTx(v.Type()) {
		return 0
	}
	t.seen[v] = true
	if value, ok := t.chosen[v]; ok {
		return t.trace(value)
	}
	switch v := v.(type) {
	case *ssa.Parameter:
		for i, p := range t.f.Params {
			if p == v {
				return fromParam(i)
			}
		}
	case *ssa.Global:
		return fromPool
	case *ssa.FreeVar:
		return t.captured(v)
	case *ssa.Alloc:
		return t.stored(v)
	case *ssa.Phi:
		var out source
		for i, edge := range v.Edges {
			out |= unlessGiven(t.f, v.Block().Preds[i], t.trace(edge))
		}
		return out
	case *ssa.Extract:
		return t.trace(v.Tuple)
	case *ssa.Call:
		return t.returned(v)
	case *ssa.UnOp:
		return t.trace(v.X)
	case *ssa.FieldAddr:
		return t.trace(v.X)
	case *ssa.Field:
		return t.trace(v.X)
	case *ssa.IndexAddr:
		return t.trace(v.X)
	case *ssa.Index:
		return t.trace(v.X)
	case *ssa.Lookup:
		return t.trace(v.X)
	case *ssa.Slice:
		return t.trace(v.X)
	case *ssa.MakeInterface:
		return t.trace(v.X)
	case *ssa.ChangeInterface:
		return t.trace(v.X)
	case *ssa.ChangeType:
		return t.trace(v.X)
	case *ssa.Convert:
		return t.trace(v.X)
	case *ssa.TypeAssert:
		return t.trace(v.X)
	}
	return 0
}

// stored traces a variable through what is assigned to it. For a struct, an
// assignment to a handle field decides: `scoped := *s; scoped.q = qtx` belongs
// to the transaction even though the rest was copied from s.
func (t tracer) stored(v *ssa.Alloc) source {
	var whole, handles source
	hasHandle := false
	for _, ref := range *v.Referrers() {
		switch ref := ref.(type) {
		case *ssa.Store:
			if ref.Addr == v {
				whole |= t.trace(ref.Val)
			}
		case *ssa.FieldAddr:
			for _, r := range *ref.Referrers() {
				if store, ok := r.(*ssa.Store); ok && store.Addr == ref && (isHandle(store.Val.Type()) || isHandle(deref(ref.Type()))) {
					hasHandle = true
					handles |= t.trace(store.Val)
				}
			}
		}
	}
	if hasHandle {
		return handles
	}
	return whole
}

// returned traces a call's result to the handle it was given, or failing that
// to its receiver.
func (t tracer) returned(call *ssa.Call) source {
	c := call.Common()
	if callee := c.StaticCallee(); callee != nil && callee.Name() == "WithTx" {
		return 0
	}
	if returnsTx(call) {
		return 0
	}
	args := arguments(call)
	var out source
	given := false
	for i, arg := range args {
		// A method's own receiver is not a handle it was given.
		if i == 0 && (c.IsInvoke() || c.Signature().Recv() != nil) {
			continue
		}
		if isTx(arg.Type()) {
			return 0
		}
		if isHandle(arg.Type()) {
			given = true
			out |= t.trace(arg)
		}
	}
	if given {
		return out
	}
	if len(args) > 0 {
		return t.trace(args[0])
	}
	return fromPool
}

// captured traces a closure variable in the function that created it. The
// closure cannot name that function's parameters, so a handle among them is
// left to its callers and anything else counts as the pool.
func (t tracer) captured(v *ssa.FreeVar) source {
	parent := t.f.Parent()
	if parent == nil {
		return 0
	}
	var out source
	for binding := range bindings(v) {
		from := tracer{f: parent, seen: t.seen}.trace(binding)
		out |= from & (fromPool | fromCaptured)
		for i, p := range parent.Params {
			if from&fromParam(i) == 0 {
				continue
			}
			if isHandle(p.Type()) {
				out |= fromCaptured
			} else {
				out |= fromPool
			}
		}
	}
	return out
}

func isNilConst(v ssa.Value) bool {
	c, ok := v.(*ssa.Const)
	return ok && c.Value == nil
}

func boolConst(v ssa.Value) (value, ok bool) {
	c, isConst := v.(*ssa.Const)
	if !isConst || c.Value == nil || c.Value.Kind() != constant.Bool {
		return false, false
	}
	return constant.BoolVal(c.Value), true
}
