// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// The escape gate (coverage-version 4, docs/coverage.md "Escape-gated callbacks").
//
// RTA gives every instantiated application class all its JDK callbacks: the JDK
// might call toString, equals, compareTo... on any object. But JDK code can call a
// method on an object only if it holds a reference to it. The gate keeps the
// callbacks of class k only when a reference to a k may reach code outside the
// application, that is when k or one of its ancestors is in the escaped set E.
// finalize is always kept (the JVM calls it), and lambda objects are JDK objects,
// never gated.
//
// E is computed by an intraprocedural forward dataflow over every reached method.
// Each reference value carries the set of application types whose subtypes it may
// hold, or no type when it holds only escaped objects, JDK objects or null. The
// invariant: every application object a value holds is an instance of a subtype of
// a type in its set, or is already escaped. A value escapes (its whole set enters E)
// when it is handed to code the analysis does not see:
//   - an argument or receiver of a JDK method, of a native method, of a virtual call
//     that can select a JDK implementation (inherited, a JDK interface default, the
//     generated method of a lambda object, a JDK proxy for an interface whose Class
//     the JDK may hold), or of a call an external harness object may override; the
//     application types such a call returns escape too;
//   - stored into a slot whose declared type is not an application class or
//     interface: a parameter, a field, a return value, a JDK class's field, and any
//     array element at all (so an array never holds an unescaped object);
//   - an invokedynamic operand, or thrown.
// A value stored into a slot of application type T escapes the types of its set
// that are not subtypes of T, because the verifier lets any reference into an
// interface-typed slot; for javac output this never fires. The MethodHandle
// channel adds what JDK code receives from application code it calls through a
// handle: the return type of a method handle (the element type of an array), the
// class of a constructor handle, the type of a getter handle. A bootstrap other than
// LambdaMetafactory and StringConcatFactory escapes every application type its
// handle arguments name, with the field types of their classes (records). A class
// or method type constant escapes the types it names. Classes with a JDK
// superclass other than Object, the entries' parameter and return types, the
// classes of constructor and instance entries, and root classes start in E.
//
// Anything the analysis does not understand (condy, jsr, an unknown opcode or
// constant, inconsistent frames) aborts it: the scope falls back to plain RTA
// callbacks and the report says so.

// escapeAbort is the error that turns the gate off for a scope.
type escapeAbort struct{ why string }

func (e *escapeAbort) Error() string { return e.why }

func abortf(format string, args ...any) error {
	return &escapeAbort{why: fmt.Sprintf(format, args...)}
}

// EscapeInfo describes the gate's outcome for one scope.
type EscapeInfo struct {
	// Aborted says why the gate is off; empty when it applied.
	Aborted string
	// Rounds is the number of reach passes to the fixed point.
	Rounds int
	// Types maps every escaped type to the first site that escaped it.
	Types map[string]string
	// External lists the application types an external (harness) object may have.
	External []string
	// Withheld lists the callbacks the gate withheld that nothing else reaches.
	Withheld []*Method
}

// Status is one line for the logs: what decided the scope's callbacks.
func (e *EscapeInfo) Status() string {
	if e == nil {
		return "callbacks: every instantiated class has its JDK callbacks (no escape gate)"
	}
	if !e.Applied() {
		return "callbacks: ESCAPE GATE ABORTED, plain RTA callbacks: " + e.Aborted
	}
	return fmt.Sprintf("callbacks: escape gate, %d escaped types after %d rounds, %d callbacks withheld", len(e.Types), e.Rounds, len(e.Withheld))
}

// tsv is escapes.tsv: the gate's status, every escaped type with the first site
// that escaped it, and every withheld callback.
func (e *EscapeInfo) tsv() string {
	var b strings.Builder
	b.WriteString("kind\tname\twhy\n")
	if e == nil {
		return b.String()
	}
	if !e.Applied() {
		fmt.Fprintf(&b, "aborted\t-\t%s\n", e.Aborted)
		return b.String()
	}
	names := make([]string, 0, len(e.Types))
	for n := range e.Types {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(&b, "escaped\t%s\t%s\n", n, e.Types[n])
	}
	for _, n := range e.External {
		fmt.Fprintf(&b, "external\t%s\tan external harness object may have this type\n", n)
	}
	for _, m := range e.Withheld {
		fmt.Fprintf(&b, "withheld\t%s\tno ancestor of %s escapes\n", m.Key(), m.Class.Name)
	}
	return b.String()
}

// Applied says that the gate decided the scope's callbacks.
func (e *EscapeInfo) Applied() bool { return e != nil && e.Aborted == "" }

// escapeState is the analysis across rounds: E and the external types.
type escapeState struct {
	w       *World
	E       map[string]string
	ext     map[string]bool
	lambdas []*Class // the lambda classes instantiated in the current round
}

// newEscapeState seeds E with the classes that start escaped.
func newEscapeState(w *World, o Options) (*escapeState, error) {
	s := &escapeState{w: w, E: map[string]string{}, ext: map[string]bool{}}
	// Object's constructor runs on every object; it must do nothing.
	obj := w.mustClass("java/lang/Object")
	if init := obj.MethodBy["<init>:()V"]; init == nil || len(init.Code) != 1 || init.Code[0] != opReturn {
		return nil, abortf("java/lang/Object.<init> is not a bare return in this JDK")
	}
	for _, n := range w.AppNames {
		c := w.Classes[n]
		if c.Super != "" && c.Super != "java/lang/Object" && !w.mustClass(c.Super).App {
			s.add(n, "jdk-superclass "+c.Super)
		}
	}
	addExt := func(name string) {
		c := w.mustClass(name)
		for _, a := range w.Ancestors(c) {
			if w.mustClass(a).App {
				s.ext[a] = true
			}
		}
	}
	for _, m := range o.Entries {
		site := "entry " + m.Key()
		args, ret := parseDesc(m.Desc)
		for _, d := range append(args, ret) {
			if t := s.leaf(d); t != "" {
				s.add(t, site)
				addExt(t)
			}
		}
		// The harness holds the object it made or calls a method on.
		if m.Name == "<init>" || !m.IsStatic() {
			s.add(m.Class.Name, site)
			addExt(m.Class.Name)
		}
	}
	for _, c := range o.RootClass {
		s.add(c.Name, "root class")
		addExt(c.Name)
	}
	return s, nil
}

func (s *escapeState) add(t, site string) bool {
	if _, ok := s.E[t]; ok {
		return false
	}
	s.E[t] = site
	return true
}

// leaf is the application class an object descriptor names, or the element class
// of an array descriptor; "" for primitives and JDK types.
func (s *escapeState) leaf(d string) string {
	d = strings.TrimLeft(d, "[")
	if len(d) > 2 && d[0] == 'L' {
		n := d[1 : len(d)-1]
		if s.w.mustClass(n).App {
			return n
		}
	}
	return ""
}

// scan analyses every reached method of a round and adds the escapes to E, in
// method ID order so that the first site recorded per type is stable. A call
// through an interface counts the lambda classes this round instantiates, so every
// method is analysed again each round. It says whether E grew.
func (s *escapeState) scan(r *Result) (bool, error) {
	s.lambdas = s.lambdas[:0]
	for _, n := range r.instSorted() {
		if c := s.w.Classes[n]; c != nil && c.Lambda {
			s.lambdas = append(s.lambdas, c)
		}
	}
	grew := false
	for _, m := range s.w.Methods {
		if !r.Reached[m.ID] {
			continue
		}
		escs, err := s.method(m)
		if err != nil {
			return false, err
		}
		for _, e := range escs {
			if s.add(e.typ, e.site) {
				grew = true
			}
		}
	}
	return grew, nil
}

// escape is one type escaping at one site.
type escape struct{ typ, site string }

// Abstract values. A long or double takes two slots, the second vHalf.
const (
	vTop uint8 = iota
	vInt
	vFloat
	vLong
	vDouble
	vHalf
	vRef
)

type aval struct {
	kind uint8
	set  []string // sorted application types, references only
}

type aframe struct {
	locals []aval
	stack  []aval
}

func (f *aframe) clone() *aframe {
	return &aframe{locals: append([]aval(nil), f.locals...), stack: append([]aval(nil), f.stack...)}
}

func unionSet(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]string, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case j == len(b) || (i < len(a) && a[i] < b[j]):
			out = append(out, a[i])
			i++
		case i == len(a) || b[j] < a[i]:
			out = append(out, b[j])
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	return out
}

func mergeVal(a, b aval) aval {
	if a.kind != b.kind {
		return aval{kind: vTop}
	}
	if a.kind != vRef {
		return a
	}
	return aval{kind: vRef, set: unionSet(a.set, b.set)}
}

func sameVal(a, b aval) bool {
	if a.kind != b.kind || len(a.set) != len(b.set) {
		return false
	}
	for i := range a.set {
		if a.set[i] != b.set[i] {
			return false
		}
	}
	return true
}

// mergeInto merges src into dst and says whether dst changed.
func mergeInto(dst, src *aframe) (bool, error) {
	if len(dst.locals) != len(src.locals) {
		return false, abortf("frames with %d and %d locals meet", len(dst.locals), len(src.locals))
	}
	if len(dst.stack) != len(src.stack) {
		return false, abortf("stack heights %d and %d meet", len(dst.stack), len(src.stack))
	}
	changed := false
	for i := range dst.locals {
		v := mergeVal(dst.locals[i], src.locals[i])
		if !sameVal(v, dst.locals[i]) {
			dst.locals[i] = v
			changed = true
		}
	}
	for i := range dst.stack {
		v := mergeVal(dst.stack[i], src.stack[i])
		if v.kind == vTop && (dst.stack[i].kind != vTop || src.stack[i].kind != vTop) {
			return false, abortf("stack slot %d holds different kinds", i)
		}
		if !sameVal(v, dst.stack[i]) {
			dst.stack[i] = v
			changed = true
		}
	}
	return changed, nil
}

// interp is one method's analysis.
type interp struct {
	s      *escapeState
	m      *Method
	insns  []Insn
	at     map[int]int // offset to instruction index
	escs   []escape
	record bool
}

// method returns the escapes of one method, in bytecode order.
func (s *escapeState) method(m *Method) ([]escape, error) {
	if len(m.Code) == 0 {
		return nil, nil
	}
	insns, err := m.Decode()
	if err != nil {
		return nil, abortf("%v", err)
	}
	it := &interp{s: s, m: m, insns: insns, at: map[int]int{}}
	for i, in := range insns {
		it.at[in.Off] = i
	}
	for _, h := range m.Handlers {
		if _, ok := it.at[h.Target]; !ok {
			return nil, abortf("%s: handler target %d is not an instruction", m.Key(), h.Target)
		}
	}
	entry, err := it.entryFrame()
	if err != nil {
		return nil, err
	}
	in := make([]*aframe, len(insns))
	in[0] = entry
	dirty := make([]bool, len(insns))
	dirty[0] = true
	again := true
	flow := func(to int, f *aframe) error {
		i, ok := it.at[to]
		if !ok {
			return abortf("%s: jump to %d, not an instruction", m.Key(), to)
		}
		if in[i] == nil {
			in[i] = f.clone()
		} else {
			changed, err := mergeInto(in[i], f)
			if err != nil {
				return abortf("%s at %d: %v", m.Key(), to, err)
			}
			if !changed {
				return nil
			}
		}
		dirty[i] = true
		again = true
		return nil
	}
	for again {
		again = false
		for i := range insns {
			if !dirty[i] {
				continue
			}
			dirty[i] = false
			if err := it.visit(i, in[i], flow); err != nil {
				return nil, err
			}
		}
	}
	// The frames are stable: one more pass records the escapes in bytecode order.
	it.record = true
	none := func(int, *aframe) error { return nil }
	for i := range insns {
		if in[i] == nil {
			continue // unreachable code
		}
		if err := it.visit(i, in[i], none); err != nil {
			return nil, err
		}
	}
	return it.escs, nil
}

// entryFrame holds this and the parameters by their declared types.
func (it *interp) entryFrame() (*aframe, error) {
	n := 0
	for _, in := range it.insns {
		if idx, ok := it.localIndex(in); ok && idx+2 > n {
			n = idx + 2
		}
	}
	args, _ := parseDesc(it.m.Desc)
	f := &aframe{}
	if !it.m.IsStatic() {
		f.locals = append(f.locals, aval{kind: vRef, set: []string{it.m.Class.Name}})
	}
	for _, d := range args {
		f.locals = append(f.locals, it.valueOf(d)...)
	}
	for len(f.locals) < n {
		f.locals = append(f.locals, aval{kind: vTop})
	}
	return f, nil
}

// localIndex is the local variable a load, store, iinc or ret names.
func (it *interp) localIndex(in Insn) (int, bool) {
	code := it.m.Code
	op := in.Op
	switch {
	case op >= 21 && op <= 25, op >= 54 && op <= 58, op == 132, op == opRet:
		return int(code[in.Off+1]), true
	case op >= 26 && op <= 45:
		return int(op-26) % 4, true
	case op >= 59 && op <= 78:
		return int(op-59) % 4, true
	case op == opWide:
		return int(binary.BigEndian.Uint16(code[in.Off+2:])), true
	}
	return 0, false
}

// valueOf is a fresh value of a declared type, in slots.
func (it *interp) valueOf(d string) []aval {
	switch d[0] {
	case 'J':
		return []aval{{kind: vLong}, {kind: vHalf}}
	case 'D':
		return []aval{{kind: vDouble}, {kind: vHalf}}
	case 'F':
		return []aval{{kind: vFloat}}
	case 'L':
		if t := it.s.leaf(d); t != "" {
			return []aval{{kind: vRef, set: []string{t}}}
		}
		return []aval{{kind: vRef}}
	case '[':
		return []aval{{kind: vRef}}
	case 'V':
		return nil
	}
	return []aval{{kind: vInt}}
}

func (it *interp) site(in Insn, what string) string {
	return fmt.Sprintf("%s %s @%d", what, it.m.Key(), in.Off)
}

// esc records that every type in v's set escapes.
func (it *interp) esc(v aval, in Insn, what string) {
	if !it.record {
		return
	}
	for _, t := range v.set {
		it.escs = append(it.escs, escape{t, it.site(in, what)})
	}
}

func (it *interp) escType(t string, in Insn, what string) {
	if it.record && t != "" {
		it.escs = append(it.escs, escape{t, it.site(in, what)})
	}
}

// widen stores v into a slot of declared type d: everything escapes unless d is
// an application class or interface, and then the types that are not subtypes.
func (it *interp) widen(v aval, d string, in Insn, what string) {
	if v.kind != vRef || len(v.set) == 0 {
		return
	}
	t := ""
	if d[0] == 'L' {
		t = it.s.leaf(d)
	}
	if t == "" {
		it.esc(v, in, what)
		return
	}
	for _, s := range v.set {
		if !contains(it.s.w.Ancestors(it.s.w.mustClass(s)), t) {
			it.escType(s, in, what+" (not a "+t+")")
		}
	}
}

// visit interprets one instruction from its in-frame and flows the result.
func (it *interp) visit(i int, inFrame *aframe, flow func(int, *aframe) error) error {
	in := it.insns[i]
	f := inFrame.clone()
	m := it.m
	c := m.Class
	code := m.Code
	under := func(n int) error {
		if len(f.stack) < n {
			return abortf("%s at %d: stack underflow", m.Key(), in.Off)
		}
		return nil
	}
	pop := func(n int) ([]aval, error) {
		if err := under(n); err != nil {
			return nil, err
		}
		out := append([]aval(nil), f.stack[len(f.stack)-n:]...)
		f.stack = f.stack[:len(f.stack)-n]
		return out, nil
	}
	push := func(vs ...aval) { f.stack = append(f.stack, vs...) }
	pushKind := func(k uint8) {
		push(aval{kind: k})
		if k == vLong || k == vDouble {
			push(aval{kind: vHalf})
		}
	}
	// popVals pops the values of descriptors, slot sizes included, first value first.
	popVals := func(descs []string) ([]aval, error) {
		n := 0
		for _, d := range descs {
			n++
			if d[0] == 'J' || d[0] == 'D' {
				n++
			}
		}
		raw, err := pop(n)
		if err != nil {
			return nil, err
		}
		out := make([]aval, 0, len(descs))
		k := 0
		for _, d := range descs {
			out = append(out, raw[k])
			k++
			if d[0] == 'J' || d[0] == 'D' {
				k++
			}
		}
		return out, nil
	}
	setLocal := func(idx int, vs ...aval) error {
		if idx+len(vs) > len(f.locals) {
			return abortf("%s at %d: local %d out of range", m.Key(), in.Off, idx)
		}
		if idx > 0 && (f.locals[idx-1].kind == vLong || f.locals[idx-1].kind == vDouble) {
			f.locals[idx-1] = aval{kind: vTop}
		}
		end := idx + len(vs)
		if end < len(f.locals) && f.locals[end].kind == vHalf {
			f.locals[end] = aval{kind: vTop}
		}
		copy(f.locals[idx:], vs)
		return nil
	}
	op := in.Op
	idx, _ := it.localIndex(in)
	if op == opWide {
		op = code[in.Off+1]
	}
	if e := arith(op); e.ok {
		if _, err := pop(e.pop); err != nil {
			return err
		}
		if e.push != vTop {
			pushKind(e.push)
		}
	} else {
		switch {
		case op == opAconstNull:
			push(aval{kind: vRef})
		case op == opLdc || op == opLdcW || op == opLdc2W:
			e := c.entry(in.Index)
			switch e.tag {
			case tagInteger:
				pushKind(vInt)
			case tagFloat:
				pushKind(vFloat)
			case tagLong:
				pushKind(vLong)
			case tagDouble:
				pushKind(vDouble)
			case tagString:
				push(aval{kind: vRef})
			case tagMethodType:
				// The JDK can build handles of this type: its types escape.
				for _, d := range parseDescAll(c.utf(e.a)) {
					it.escType(it.s.leaf(d), in, "method type constant")
				}
				push(aval{kind: vRef})
			case tagClass:
				// A Class object gives the JDK the class: reflection, arrays of it.
				it.escType(it.s.leaf(classDesc(c.className(in.Index))), in, "class constant")
				push(aval{kind: vRef})
			case tagMethodHandle:
				it.handle(uint8(e.a), c.memberRef(e.b), in, "ldc method handle")
				push(aval{kind: vRef})
			case tagDynamic:
				return abortf("%s at %d: constant dynamic", m.Key(), in.Off)
			default:
				return abortf("%s at %d: ldc of constant tag %d", m.Key(), in.Off, e.tag)
			}
		case op >= 21 && op <= 24, op >= 26 && op <= 41:
			k := []uint8{vInt, vLong, vFloat, vDouble}[loadType(op)]
			pushKind(k)
		case op == 25 || (op >= 42 && op <= 45):
			if idx >= len(f.locals) || f.locals[idx].kind != vRef {
				return abortf("%s at %d: aload of a non-reference", m.Key(), in.Off)
			}
			push(f.locals[idx])
		case op >= 54 && op <= 57, op >= 59 && op <= 74:
			k := []uint8{vInt, vLong, vFloat, vDouble}[storeType(op)]
			size := 1
			if k == vLong || k == vDouble {
				size = 2
			}
			if _, err := pop(size); err != nil {
				return err
			}
			vs := []aval{{kind: k}}
			if size == 2 {
				vs = append(vs, aval{kind: vHalf})
			}
			if err := setLocal(idx, vs...); err != nil {
				return err
			}
		case op == 58 || (op >= 75 && op <= 78):
			v, err := pop(1)
			if err != nil {
				return err
			}
			if v[0].kind != vRef {
				return abortf("%s at %d: astore of a non-reference", m.Key(), in.Off)
			}
			if err := setLocal(idx, v[0]); err != nil {
				return err
			}
		case op == 50: // aaload: arrays hold only escaped objects
			if _, err := pop(2); err != nil {
				return err
			}
			push(aval{kind: vRef})
		case op == 83: // aastore
			v, err := pop(3)
			if err != nil {
				return err
			}
			it.esc(v[2], in, "array store")
		case op == 87:
			if _, err := pop(1); err != nil {
				return err
			}
		case op == 88:
			if _, err := pop(2); err != nil {
				return err
			}
		case op >= 89 && op <= 95:
			if err := stackOp(op, f); err != nil {
				return abortf("%s at %d: %v", m.Key(), in.Off, err)
			}
		case op == 132: // iinc
		case op == opJsr || op == opJsrW || op == opRet:
			return abortf("%s at %d: jsr/ret", m.Key(), in.Off)
		case op == 176: // areturn
			v, err := pop(1)
			if err != nil {
				return err
			}
			_, ret := parseDesc(m.Desc)
			it.widen(v[0], ret, in, "return")
		case op == opGetstatic || op == opGetfield:
			ref := c.memberRef(in.Index)
			if op == opGetfield {
				if _, err := pop(1); err != nil {
					return err
				}
			}
			push(it.valueOf(ref.Desc)...)
		case op == opPutstatic || op == opPutfield:
			ref := c.memberRef(in.Index)
			vs, err := popVals([]string{ref.Desc})
			if err != nil {
				return err
			}
			if op == opPutfield {
				if _, err := pop(1); err != nil {
					return err
				}
			}
			fld := it.s.w.ResolveField(ref.Class, ref.Name+":"+ref.Desc)
			if fld == nil || !fld.Class.App {
				it.esc(vs[0], in, "store to JDK field "+ref.Class+"."+ref.Name)
			} else {
				it.widen(vs[0], ref.Desc, in, "store to field "+fld.Key())
			}
		case op >= opInvokevirt && op <= opInvokeifc:
			if err := it.invoke(in, op, f, popVals, pop, push); err != nil {
				return err
			}
		case op == opInvokedyn:
			if err := it.indy(in, popVals, push); err != nil {
				return err
			}
		case op == opNew:
			n := c.className(in.Index)
			v := aval{kind: vRef}
			if it.s.w.mustClass(n).App {
				v.set = []string{n}
			}
			push(v)
		case op == 188 || op == 189: // newarray, anewarray
			if _, err := pop(1); err != nil {
				return err
			}
			push(aval{kind: vRef})
		case op == 197: // multianewarray
			if _, err := pop(int(code[in.Off+3])); err != nil {
				return err
			}
			push(aval{kind: vRef})
		case op == opAthrow:
			v, err := pop(1)
			if err != nil {
				return err
			}
			it.esc(v[0], in, "throw")
		case op == 192: // checkcast
			v, err := pop(1)
			if err != nil {
				return err
			}
			push(it.narrow(v[0], c.className(in.Index)))
		default:
			return abortf("%s at %d: opcode %d not modelled", m.Key(), in.Off, op)
		}
	}
	// Successors.
	next := in.Off + in.Len
	switch {
	case in.Op == opGoto || in.Op == opGotoW:
		if err := flow(in.Targets[0], f); err != nil {
			return err
		}
	case in.IsSwitch():
		for _, t := range in.Targets {
			if err := flow(t, f); err != nil {
				return err
			}
		}
	case in.IsConditional():
		if err := flow(in.Targets[0], f); err != nil {
			return err
		}
		if err := flow(next, f); err != nil {
			return err
		}
	case (in.Op >= opIreturn && in.Op <= opReturn) || in.Op == opAthrow:
	default:
		if next >= len(code) {
			return abortf("%s: falls off the end of the code", m.Key())
		}
		if err := flow(next, f); err != nil {
			return err
		}
	}
	// Handlers see the locals before and after the instruction.
	for _, h := range m.Handlers {
		if in.Off < h.Start || in.Off >= h.End {
			continue
		}
		exc := aval{kind: vRef}
		if h.Catch != "" {
			if t := it.s.leaf("L" + h.Catch + ";"); t != "" {
				exc.set = []string{t}
			}
		}
		for _, src := range []*aframe{inFrame, f} {
			hf := &aframe{locals: append([]aval(nil), src.locals...), stack: []aval{exc}}
			if err := flow(h.Target, hf); err != nil {
				return err
			}
		}
	}
	return nil
}

// narrow is a value after checkcast: an object that passes is an instance of the
// cast type, so a set type that is not a subtype becomes the cast type itself.
func (it *interp) narrow(v aval, cast string) aval {
	if cast == "" || cast[0] == '[' {
		return aval{kind: vRef} // an array holds no unescaped object itself
	}
	w := it.s.w
	if !w.mustClass(cast).App {
		return v
	}
	var out []string
	for _, s := range v.set {
		if contains(w.Ancestors(w.mustClass(s)), cast) {
			out = unionSet(out, []string{s})
		} else {
			out = unionSet(out, []string{cast})
		}
	}
	return aval{kind: vRef, set: out}
}

func classDesc(name string) string {
	if strings.HasPrefix(name, "[") {
		return name
	}
	return "L" + name + ";"
}

func loadType(op uint8) int {
	if op <= 25 {
		return int(op - 21)
	}
	return int(op-26) / 4
}

func storeType(op uint8) int {
	if op <= 58 {
		return int(op - 54)
	}
	return int(op-59) / 4
}

// arithEffect is the stack effect of an instruction that only pops and pushes
// primitives: slots popped and the kind pushed (vTop for none).
type arithEffect struct {
	pop  int
	push uint8
	ok   bool
}

func arith(op uint8) arithEffect {
	ilfd := []uint8{vInt, vLong, vFloat, vDouble}
	size := func(k uint8) int {
		if k == vLong || k == vDouble {
			return 2
		}
		return 1
	}
	e := func(pop int, push uint8) arithEffect { return arithEffect{pop, push, true} }
	switch {
	case op == 0:
		return e(0, vTop)
	case op >= 2 && op <= 8, op == opBipush, op == opSipush:
		return e(0, vInt)
	case op == 9 || op == 10:
		return e(0, vLong)
	case op >= 11 && op <= 13:
		return e(0, vFloat)
	case op == 14 || op == 15:
		return e(0, vDouble)
	case op >= 46 && op <= 53 && op != 50: // primitive array loads
		k := []uint8{vInt, vLong, vFloat, vDouble, vTop, vInt, vInt, vInt}[op-46]
		return e(2, k)
	case op >= 79 && op <= 86 && op != 83: // primitive array stores
		return e([]int{3, 4, 3, 4, 0, 3, 3, 3}[op-79], vTop)
	case op >= 96 && op <= 115:
		k := ilfd[(op-96)%4]
		return e(2*size(k), k)
	case op >= 116 && op <= 119:
		k := ilfd[op-116]
		return e(size(k), k)
	case op >= 120 && op <= 125:
		if (op-120)%2 == 0 {
			return e(2, vInt)
		}
		return e(3, vLong)
	case op >= 126 && op <= 131:
		if (op-126)%2 == 0 {
			return e(2, vInt)
		}
		return e(4, vLong)
	case op >= 133 && op <= 147:
		conv := [][2]uint8{
			{vInt, vLong}, {vInt, vFloat}, {vInt, vDouble},
			{vLong, vInt}, {vLong, vFloat}, {vLong, vDouble},
			{vFloat, vInt}, {vFloat, vLong}, {vFloat, vDouble},
			{vDouble, vInt}, {vDouble, vLong}, {vDouble, vFloat},
			{vInt, vInt}, {vInt, vInt}, {vInt, vInt},
		}[op-133]
		return e(size(conv[0]), conv[1])
	case op == 148 || op == 151 || op == 152:
		return e(4, vInt)
	case op == 149 || op == 150:
		return e(2, vInt)
	case op >= opIfeq && op <= opIfle, op == opIfnull, op == opIfnonnull, op == opTableswi, op == opLookupswi:
		return e(1, vTop)
	case op >= opIfIcmpeq && op <= opIfAcmpne:
		return e(2, vTop)
	case op == opGoto || op == opGotoW || op == opReturn:
		return e(0, vTop)
	case op == opIreturn || op == 174: // ireturn, freturn
		return e(1, vTop)
	case op == 173 || op == 175: // lreturn, dreturn
		return e(2, vTop)
	case op == 190 || op == 193: // arraylength, instanceof
		return e(1, vInt)
	case op == 194 || op == 195: // monitorenter, monitorexit
		return e(1, vTop)
	}
	return arithEffect{}
}

// stackOp applies a dup, pop or swap form, JVMS 6.5, on slots.
func stackOp(op uint8, f *aframe) error {
	s := f.stack
	n := len(s)
	need := map[uint8]int{89: 1, 90: 2, 91: 3, 92: 2, 93: 3, 94: 4, 95: 2}[op]
	if n < need {
		return fmt.Errorf("stack underflow")
	}
	top := func(k int) aval { return s[n-k] }
	var out []aval
	switch op {
	case 89: // dup
		out = append(s, top(1))
	case 90: // dup_x1
		v1, v2 := top(1), top(2)
		out = append(s[:n-2:n-2], v1, v2, v1)
	case 91: // dup_x2
		v1, v2, v3 := top(1), top(2), top(3)
		out = append(s[:n-3:n-3], v1, v3, v2, v1)
	case 92: // dup2
		v1, v2 := top(1), top(2)
		out = append(s, v2, v1)
	case 93: // dup2_x1
		v1, v2, v3 := top(1), top(2), top(3)
		out = append(s[:n-3:n-3], v2, v1, v3, v2, v1)
	case 94: // dup2_x2
		v1, v2, v3, v4 := top(1), top(2), top(3), top(4)
		out = append(s[:n-4:n-4], v2, v1, v4, v3, v2, v1)
	case 95: // swap
		v1, v2 := top(1), top(2)
		out = append(s[:n-2:n-2], v1, v2)
	}
	f.stack = out
	return nil
}

// invoke handles the four invoke instructions.
func (it *interp) invoke(in Insn, op uint8, f *aframe, popVals func([]string) ([]aval, error), pop func(int) ([]aval, error), push func(...aval)) error {
	w := it.s.w
	ref := it.m.Class.memberRef(in.Index)
	args, ret := parseDesc(ref.Desc)
	vals, err := popVals(args)
	if err != nil {
		return err
	}
	var recv aval
	hasRecv := op != opInvokestat
	if hasRecv {
		r, err := pop(1)
		if err != nil {
			return err
		}
		recv = r[0]
	}
	sig := ref.Name + ":" + ref.Desc
	where := ref.Class + "." + ref.Name
	outside, why := false, ""
	switch {
	case ref.Class[0] == '[':
		outside, why = true, "array method "+where
	case !w.mustClass(ref.Class).App:
		if ref.Name == "<init>" && ref.Class == "java/lang/Object" {
			break // checked empty in newEscapeState
		}
		outside, why = true, "JDK method "+where
	case op == opInvokestat:
		t := w.ResolveMethod(ref.Class, sig)
		if t == nil || !t.Class.App || t.Access&accNative != 0 {
			outside, why = true, "static call outside the application "+where
		}
	case op == opInvokespec:
		t := it.special(ref, sig)
		if t == nil || !t.Class.App || t.Access&accNative != 0 {
			outside, why = true, "special call outside the application "+where
		}
	default:
		if o, wh := it.s.virtualOutside(ref.Class, sig); o {
			outside, why = true, wh+" "+where
		}
	}
	if outside {
		if hasRecv {
			it.esc(recv, in, "receiver of "+why)
		}
		for _, v := range vals {
			it.esc(v, in, "argument of "+why)
		}
		// Outside code (native, harness) may return an object it holds.
		it.escType(it.s.leaf(ret), in, "result of "+why)
	} else {
		for k, v := range vals {
			it.widen(v, args[k], in, "argument of "+where)
		}
	}
	push(it.valueOf(ret)...)
	return nil
}

// special resolves invokespecial statically, JVMS 6.5: a call naming a proper
// superclass of the current class starts at the direct superclass.
func (it *interp) special(ref MemberRef, sig string) *Method {
	w := it.s.w
	cur := it.m.Class
	start := ref.Class
	owner := w.mustClass(ref.Class)
	if ref.Name != "<init>" && !owner.IsInterface() && ref.Class != cur.Name && cur.Super != "" {
		if contains(w.Ancestors(cur), ref.Class) {
			start = cur.Super
		}
	}
	return w.ResolveMethod(start, sig)
}

// virtualOutside says that a virtual call on an application owner may run code the
// analysis does not see, for some receiver.
func (s *escapeState) virtualOutside(owner, sig string) (bool, string) {
	w := s.w
	res := w.ResolveMethod(owner, sig)
	if res != nil && res.IsPrivate() {
		if !res.Class.App || res.Access&accNative != 0 {
			return true, "private method outside the application"
		}
		return false, ""
	}
	for _, k := range w.ConcreteSubtypes(owner) {
		sel := w.Select(k, sig)
		for _, t := range sel {
			if !t.Class.App || t.Access&accNative != 0 {
				return true, "virtual call selecting " + t.Key() + " for " + k.Name
			}
		}
	}
	if w.mustClass(owner).IsInterface() {
		for _, lc := range s.lambdas {
			if !contains(w.Ancestors(lc), owner) {
				continue
			}
			// The generated method answers, or a JDK proxy does: the JDK made the
			// lambda object, so it holds the interface's Class.
			return true, "call that a lambda object or a JDK proxy may answer (" + lc.Name + ")"
		}
	}
	if w.mustClass(owner).IsInterface() {
		if t := s.proxyable(owner); t != "" {
			return true, "call a JDK proxy may answer (the JDK may hold the Class of " + t + ")"
		}
	}
	if s.ext[owner] && res != nil && res.Access&accFinal == 0 && !res.IsStatic() && w.mustClass(owner).Access&accFinal == 0 {
		return true, "call an external harness object may override"
	}
	if s.ext[owner] && res == nil {
		return true, "call an external harness object may answer"
	}
	return false, ""
}

// proxyable says whether JDK code may hold the Class object of an application
// interface, and so may make a proxy that implements it: some escaped type, or
// one whose class constant was loaded, has it as an ancestor (getClass and
// getInterfaces reach it). It returns that type, "" if none.
func (s *escapeState) proxyable(iface string) string {
	names := make([]string, 0, len(s.E))
	for t := range s.E {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		if contains(s.w.Ancestors(s.w.mustClass(t)), iface) {
			return t
		}
	}
	return ""
}

// indy handles invokedynamic: its operands escape, and so does what its handles
// can hand to the JDK.
func (it *interp) indy(in Insn, popVals func([]string) ([]aval, error), push func(...aval)) error {
	c := it.m.Class
	e := c.entry(in.Index)
	if e.tag != tagInvokeDynamic || int(e.a) >= len(c.bootstraps) {
		return abortf("%s at %d: bad invokedynamic constant", it.m.Key(), in.Off)
	}
	boot := c.bootstraps[e.a]
	bh := c.entry(boot.Handle)
	if bh.tag != tagMethodHandle {
		return abortf("%s at %d: bootstrap is not a method handle", it.m.Key(), in.Off)
	}
	owner := c.memberRef(bh.b)
	desc := c.utf(c.entry(e.b).b)
	args, ret := parseDesc(desc)
	vals, err := popVals(args)
	if err != nil {
		return err
	}
	bsm := owner.Class + "." + owner.Name
	for _, v := range vals {
		it.esc(v, in, "invokedynamic operand ("+bsm+")")
	}
	// Reach models ObjectMethods (records) besides these two and fails the run on
	// any other bootstrap; here every other bootstrap is treated conservatively.
	known := owner.Class == "java/lang/invoke/LambdaMetafactory" || owner.Class == "java/lang/invoke/StringConcatFactory"
	if !known {
		// The bootstrap itself may be handed anything its descriptor names.
		for _, d := range append(parseDescAll(owner.Desc), parseDescAll(desc)...) {
			it.escType(it.s.leaf(d), in, "unmodelled bootstrap "+bsm)
		}
	}
	for _, a := range boot.Args {
		ae := c.entry(a)
		switch ae.tag {
		case tagDynamic:
			return abortf("%s at %d: constant dynamic bootstrap argument", it.m.Key(), in.Off)
		case tagMethodHandle:
			ref := c.memberRef(ae.b)
			it.handle(uint8(ae.a), ref, in, "bootstrap handle of "+bsm)
			if !known {
				it.handleAll(ref, in, "handle of unmodelled bootstrap "+bsm)
			}
		case tagClass:
			it.escType(it.s.leaf(classDesc(c.className(a))), in, "class constant for "+bsm)
		case tagMethodType:
			if !known {
				for _, d := range parseDescAll(c.utf(ae.a)) {
					it.escType(it.s.leaf(d), in, "method type of unmodelled bootstrap "+bsm)
				}
			}
		case tagString, tagInteger, tagFloat, tagLong, tagDouble:
		default:
			return abortf("%s at %d: bootstrap argument with constant tag %d", it.m.Key(), in.Off, ae.tag)
		}
	}
	if known {
		push(aval{kind: vRef}) // a lambda object or a String: JDK objects
	} else {
		it.escType(it.s.leaf(ret), in, "result of unmodelled bootstrap "+bsm)
		push(it.valueOf(ret)...)
	}
	return nil
}

// handle is the MethodHandle channel: what JDK code receives when it invokes the
// handle.
func (it *interp) handle(kind uint8, ref MemberRef, in Insn, what string) {
	switch kind {
	case refGetField, refGetStatic:
		it.escType(it.s.leaf(ref.Desc), in, what+" (field type)")
	case refInvokeVirtual, refInvokeStatic, refInvokeSpecial, refInvokeInterface:
		_, ret := parseDesc(ref.Desc)
		it.escType(it.s.leaf(ret), in, what+" (return type)")
	case refNewInvokeSpecial:
		if it.s.w.mustClass(ref.Class).App {
			it.escType(ref.Class, in, what+" (constructed class)")
		}
	}
}

// handleAll escapes every application type a handle names: its class, its
// descriptor, and the fields of its class.
func (it *interp) handleAll(ref MemberRef, in Insn, what string) {
	w := it.s.w
	c := w.mustClass(ref.Class)
	if c.App {
		it.escType(ref.Class, in, what)
		for _, a := range w.Ancestors(c) {
			for _, f := range w.mustClass(a).Fields {
				it.escType(it.s.leaf(f.Desc), in, what+" (field "+a+"."+f.Name+")")
			}
		}
	}
	for _, d := range parseDescAll(ref.Desc) {
		it.escType(it.s.leaf(d), in, what)
	}
}

// parseDescAll lists the types of a method or field descriptor.
func parseDescAll(d string) []string {
	if d == "" {
		return nil
	}
	if d[0] != '(' {
		return []string{d}
	}
	args, ret := parseDesc(d)
	return append(args, ret)
}

// escapeFixpoint runs reach and the escape scan until E stops growing.
func escapeFixpoint(w *World, o Options) *Result {
	plain := func(why string) *Result {
		r := analyse(w, o, nil)
		r.Escape = &EscapeInfo{Aborted: why}
		return r
	}
	s, err := newEscapeState(w, o)
	if err != nil {
		return plain(err.Error())
	}
	for round := 1; ; round++ {
		r := analyse(w, o, s.E)
		grew, err := s.scan(r)
		if err != nil {
			return plain(err.Error())
		}
		if grew {
			continue
		}
		info := &EscapeInfo{Rounds: round, Types: s.E}
		for n := range s.ext {
			info.External = append(info.External, n)
		}
		sort.Strings(info.External)
		for _, m := range r.withheldList() {
			if !r.Reached[m.ID] && !o.CutMethods[m.ID] {
				info.Withheld = append(info.Withheld, m)
			}
		}
		r.Escape = info
		return r
	}
}
