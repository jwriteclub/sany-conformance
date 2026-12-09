// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// The intraprocedural dead-arm engine shared by three adapters, each of which
// enables one set of facts and so matches one shape (docs/adapters/):
//
//	redundant-int-retest  int constants and an int local narrowed on each branch edge
//	assert-disabled       the fall-through of `getstatic C.$assertionsDisabled; ifne`
//	null-after-deref      a null test of a local that was dereferenced on every path
//
// The whole-program adapters (wholeprog.go: param-facts, return-facts, field-facts) run it
// too, with the int and nullness facts, null refinement on branch edges, and facts about
// parameters, invoke results and fields joined across methods (intraFacts.inter).
//
// One forward abstract interpretation per method: a frame of abstract values (an int
// interval, a reference's nullness, or "other") for each local and stack slot, joined
// at merge points (the hull for ints, the union for nullness). A stack value loaded from
// a local carries that slot as its origin until any store to the slot clears it, so a
// fact learnt about the stack value can be written back to the local. A handler is
// entered with the locals before every instruction its range covers and the caught
// exception on the stack. A conditional is decided on the in-frame at the fixed point;
// an edge so decided is not followed. The adapter says which conditionals it may decide,
// and in which direction (intraAllow), so that each claim has a rewrite.
//
// An arm is dead when its conditional is decided against it, or when its branch
// instruction is not reached although plain control flow (every edge, every handler)
// reaches it: only a decision can remove code, so every dead arm is owed to one. A
// method with a catch-any handler is not analysed (JaCoCo merges the copies of a
// finally block, so an arm of one copy is not a unit of its own), and nor is one the
// engine cannot follow (jsr/ret, an unknown instruction, an inconsistent stack, or no
// fixed point): they claim nothing.
//
// The rewrite changes only the decided conditionals, in place, so no offset moves and
// max_stack, max_locals, the stack map and the debug tables stay valid: a conditional
// that never jumps becomes pop (pop2 for a comparison of two values) and two nops; one
// that always jumps becomes `aconst_null; ifnull L`, its operand pushers turned into
// nops, which the adapter allows only where those pushers are pure and nothing enters
// or carries a frame between them (assert-disabled has its own one-byte form).

// avKind is what an abstract value tracks.
type avKind uint8

const (
	avOther avKind = iota // untracked: float, long, double, an uninitialised slot, or a merge of unlike values
	avInt
	avRef
)

// Nullness of a reference, as a set: null, non-null, either.
const (
	nulNull    = 1
	nulNonNull = 2
	nulTop     = 3
)

const (
	intMin = -1 << 31
	intMax = 1<<31 - 1
)

// aval is one abstract value. Size is 1 or 2 slots (long and double take 2, held as one
// stack entry and, in the locals, as the value in its first slot and avOther in the
// second).
type intraVal struct {
	kind   avKind
	size   uint8
	lo, hi int64
	nul    uint8
	origin int32
}

func avOtherOf(size uint8) intraVal { return intraVal{kind: avOther, size: size, origin: -1} }
func avIntTop() intraVal            { return intraVal{kind: avInt, size: 1, lo: intMin, hi: intMax, origin: -1} }
func avRefTop() intraVal            { return intraVal{kind: avRef, size: 1, nul: nulTop, origin: -1} }

func (v intraVal) withOrigin(o int32) intraVal { v.origin = o; return v }

// join is the least upper bound of two values.
func (a intraVal) join(b intraVal) intraVal {
	if a == b {
		return a
	}
	o := int32(-1)
	if a.origin == b.origin {
		o = a.origin
	}
	switch {
	case a.size != b.size:
		return avOtherOf(min(a.size, b.size))
	case a.kind == avRef && b.kind == avRef:
		return intraVal{kind: avRef, size: 1, nul: a.nul | b.nul, origin: o}
	case a.kind == avInt && b.kind == avInt:
		return intraVal{kind: avInt, size: 1, lo: min(a.lo, b.lo), hi: max(a.hi, b.hi), origin: o}
	}
	return intraVal{kind: avOther, size: a.size, origin: o}
}

// aframe is the abstract state before one instruction.
type intraFrame struct {
	locals []intraVal
	stack  []intraVal
}

func (f *intraFrame) clone() *intraFrame {
	return &intraFrame{locals: append([]intraVal(nil), f.locals...), stack: append([]intraVal(nil), f.stack...)}
}

// joinInto merges g into f and says whether f changed.
func (f *intraFrame) joinInto(g *intraFrame) (bool, error) {
	if len(f.stack) != len(g.stack) || len(f.locals) != len(g.locals) {
		return false, fmt.Errorf("frames of different shapes meet")
	}
	changed := false
	for i := range f.locals {
		if v := f.locals[i].join(g.locals[i]); v != f.locals[i] {
			f.locals[i], changed = v, true
		}
	}
	for i := range f.stack {
		if v := f.stack[i].join(g.stack[i]); v != f.stack[i] {
			f.stack[i], changed = v, true
		}
	}
	return changed, nil
}

// intraFacts are the facts an adapter enables, and the decisions it may take.
type intraFacts struct {
	// ints: int constants (iconst, bipush, sipush, ldc of an Integer) and the ranges the
	// JVM guarantees (i2b, i2c, i2s; lcmp, fcmpl, fcmpg, dcmpl, dcmpg in [-1,1];
	// instanceof in [0,1]). Every parameter, return value, field and array load is any int.
	ints bool
	// refine: on each edge of an int conditional, narrow the local its operand was loaded
	// from (against zero, or against a constant).
	refine bool
	// nulls: non-null from new, newarray, anewarray, multianewarray, ldc of a String,
	// Class, MethodType or MethodHandle, invokedynamic through StringConcatFactory or
	// LambdaMetafactory, `this`, a caught exception, and StringBuilder or StringBuffer
	// append and toString; null from aconst_null.
	nulls bool
	// deref: the reference a getfield, putfield, arraylength, array load or store,
	// monitorenter, monitorexit, or invokevirtual, invokeinterface or invokespecial
	// (not of <init>) used is non-null after the instruction completes; the local it was
	// loaded from is narrowed.
	deref bool
	// nullRefine: on each edge of an ifnull or ifnonnull, narrow the local its operand was
	// loaded from to null or to non-null.
	nullRefine bool
	// inter, when set, holds the whole-program facts (wholeprog.go): the values of a
	// method's parameters, of an invoke's result, and of a field.
	inter *wpFacts
	// assertsOff, when set, says that a getstatic reads the int 1.
	assertsOff func(m *Method, ref MemberRef) bool
	// allow says which decisions the adapter may take at the conditional insns[i]:
	// that it never jumps, that it always jumps.
	allow func(m *Method, insns []Insn, i int) (never, always bool)
	// makeJump, when set, rewrites a conditional decided as always jumping in code (the
	// method's bytes in the class file); otherwise makeJumpPure does.
	makeJump func(m *Method, insns []Insn, i int, code []byte) error
}

// intraMethod is the engine's result for one method.
type intraMethod struct {
	m     *Method
	insns []Insn
	in    []*intraFrame
	// plain says that plain control flow reaches the instruction.
	plain []bool
	// decided maps a conditional to 0 (never jumps) or 1 (always jumps).
	decided map[int]int
}

// intraLocal reads the local slot of a load, store, iinc or ret, wide forms included.
func intraLocal(m *Method, in Insn) int {
	code := m.Code
	op := in.Op
	switch {
	case op == opWide:
		return int(binary.BigEndian.Uint16(code[in.Off+2:]))
	case op >= 21 && op <= 25, op >= 54 && op <= 58, op == 132, op == opRet:
		return int(code[in.Off+1])
	case op >= 26 && op <= 45:
		return int(op-26) % 4
	case op >= 59 && op <= 78:
		return int(op-59) % 4
	}
	return -1
}

// descValue is the abstract value of a field, parameter or return value of descriptor d:
// any int, any reference, or other. ok is false for void.
func descValue(d string) (intraVal, bool) {
	switch d[0] {
	case 'V':
		return intraVal{}, false
	case 'J', 'D':
		return avOtherOf(2), true
	case 'F':
		return avOtherOf(1), true
	case 'L', '[':
		return avRefTop(), true
	}
	return avIntTop(), true
}

// intraState is the interpreter over one method.
type intraState struct {
	m     *Method
	insns []Insn
	f     *intraFacts
	stack []intraVal
	loc   []intraVal
	err   error
}

func (s *intraState) fail(format string, args ...any) {
	if s.err == nil {
		s.err = fmt.Errorf(format, args...)
	}
}

func (s *intraState) pop() intraVal {
	if len(s.stack) == 0 {
		s.fail("stack underflow")
		return avOtherOf(1)
	}
	v := s.stack[len(s.stack)-1]
	s.stack = s.stack[:len(s.stack)-1]
	return v
}

func (s *intraState) popN(n int) {
	for ; n > 0; n-- {
		s.pop()
	}
}

func (s *intraState) push(v intraVal) { s.stack = append(s.stack, v) }

func (s *intraState) intConst(n int64) intraVal {
	if s.f.ints {
		return intraVal{kind: avInt, size: 1, lo: n, hi: n, origin: -1}
	}
	return avIntTop()
}

func (s *intraState) intRange(lo, hi int64) intraVal {
	if s.f.ints {
		return intraVal{kind: avInt, size: 1, lo: lo, hi: hi, origin: -1}
	}
	return avIntTop()
}

func (s *intraState) nonNull() intraVal {
	if s.f.nulls {
		return intraVal{kind: avRef, size: 1, nul: nulNonNull, origin: -1}
	}
	return avRefTop()
}

// clearOrigin forgets that any stack value is a copy of local slot n.
func (s *intraState) clearOrigin(n int) {
	for i := range s.stack {
		if s.stack[i].origin == int32(n) {
			s.stack[i].origin = -1
		}
	}
}

// store writes v into local n, clearing every origin the write invalidates.
func (s *intraState) store(n int, v intraVal) {
	if n < 0 || n+int(v.size) > len(s.loc) {
		s.fail("store to local %d out of range", n)
		return
	}
	v.origin = -1
	if n > 0 && s.loc[n-1].size == 2 {
		s.loc[n-1] = avOtherOf(1)
		s.clearOrigin(n - 1)
	}
	s.loc[n] = v
	s.clearOrigin(n)
	if v.size == 2 {
		s.loc[n+1] = avOtherOf(1)
		s.clearOrigin(n + 1)
	}
}

// narrowNul narrows local n and its copies on the stack to non-null.
func narrowNul(loc, stack []intraVal, n int32) {
	if n < 0 || int(n) >= len(loc) || loc[n].kind != avRef {
		return
	}
	loc[n].nul = nulNonNull
	for i := range stack {
		if stack[i].origin == n && stack[i].kind == avRef {
			stack[i].nul = nulNonNull
		}
	}
}

// narrowInt narrows local n and its copies on the stack to [lo, hi]; an empty result
// (an edge no run takes) leaves the frame as it is.
func narrowInt(loc, stack []intraVal, n int32, lo, hi int64) {
	if n < 0 || int(n) >= len(loc) || loc[n].kind != avInt {
		return
	}
	nl, nh := max(loc[n].lo, lo), min(loc[n].hi, hi)
	if nl > nh {
		return
	}
	loc[n].lo, loc[n].hi = nl, nh
	for i := range stack {
		if stack[i].origin == n && stack[i].kind == avInt {
			stack[i].lo, stack[i].hi = nl, nh
		}
	}
}

// derefDepth is the depth, from the top of the stack before the instruction, of the
// reference the instruction dereferences, or -1.
func derefDepth(m *Method, in Insn) int {
	switch op := in.Op; {
	case op == 180, op == 190, op == 194, op == 195: // getfield, arraylength, monitorenter, monitorexit
		return 0
	case op == 181, op >= 46 && op <= 53: // putfield, xaload
		return 1
	case op >= 79 && op <= 86: // xastore
		return 2
	case op == opInvokevirt, op == opInvokespec, op == opInvokeifc:
		ref := m.Class.memberRef(in.Index)
		if op == opInvokespec && ref.Name == "<init>" {
			return -1
		}
		args, _ := parseDesc(ref.Desc)
		return len(args)
	}
	return -1
}

// exec runs one instruction on s.stack and s.loc.
func (s *intraState) exec(in Insn) {
	m, c, op := s.m, s.m.Class, in.Op
	code := m.Code
	switch {
	case op == 0: // nop
	case op == opAconstNull:
		if s.f.nulls {
			s.push(intraVal{kind: avRef, size: 1, nul: nulNull, origin: -1})
		} else {
			s.push(avRefTop())
		}
	case op >= opIconstM1 && op <= opIconst5:
		s.push(s.intConst(int64(op) - 3))
	case op == 9 || op == 10 || op == 14 || op == 15: // lconst, dconst
		s.push(avOtherOf(2))
	case op >= 11 && op <= 13: // fconst
		s.push(avOtherOf(1))
	case op == opBipush:
		s.push(s.intConst(int64(int8(code[in.Off+1]))))
	case op == opSipush:
		s.push(s.intConst(int64(int16(binary.BigEndian.Uint16(code[in.Off+1:])))))
	case op == opLdc || op == opLdcW:
		e := c.entry(in.Index)
		switch e.tag {
		case tagInteger:
			s.push(s.intConst(int64(int32(e.n))))
		case tagFloat:
			s.push(avOtherOf(1))
		case tagString, tagClass, tagMethodType, tagMethodHandle:
			s.push(s.nonNull())
		case tagDynamic:
			v, _ := descValue(c.utf(c.entry(e.b).b))
			s.push(v)
		default:
			s.fail("ldc of constant tag %d", e.tag)
		}
	case op == opLdc2W:
		s.push(avOtherOf(2))
	case op >= 21 && op <= 45: // loads
		n := intraLocal(m, in)
		if n < 0 || n >= len(s.loc) {
			s.fail("load of local %d out of range", n)
			return
		}
		s.push(s.loc[n].withOrigin(int32(n)))
	case op >= 46 && op <= 53: // xaload
		s.popN(2)
		switch op {
		case 47, 49:
			s.push(avOtherOf(2))
		case 48:
			s.push(avOtherOf(1))
		case 50:
			s.push(avRefTop())
		default:
			s.push(avIntTop())
		}
	case op >= 54 && op <= 78: // stores
		s.store(intraLocal(m, in), s.pop())
	case op >= 79 && op <= 86: // xastore
		s.popN(3)
	case op == 87: // pop
		s.pop()
	case op == 88: // pop2
		if v := s.pop(); v.size == 1 {
			s.pop()
		}
	case op == 89: // dup
		v := s.pop()
		s.push(v)
		s.push(v)
	case op == 90: // dup_x1
		v1, v2 := s.pop(), s.pop()
		s.push(v1)
		s.push(v2)
		s.push(v1)
	case op == 91: // dup_x2
		v1, v2 := s.pop(), s.pop()
		if v2.size == 2 {
			s.push(v1)
			s.push(v2)
			s.push(v1)
		} else {
			v3 := s.pop()
			s.push(v1)
			s.push(v3)
			s.push(v2)
			s.push(v1)
		}
	case op == 92: // dup2
		v1 := s.pop()
		if v1.size == 2 {
			s.push(v1)
			s.push(v1)
		} else {
			v2 := s.pop()
			s.push(v2)
			s.push(v1)
			s.push(v2)
			s.push(v1)
		}
	case op == 93: // dup2_x1
		v1 := s.pop()
		if v1.size == 2 {
			v2 := s.pop()
			s.push(v1)
			s.push(v2)
			s.push(v1)
		} else {
			v2, v3 := s.pop(), s.pop()
			s.push(v2)
			s.push(v1)
			s.push(v3)
			s.push(v2)
			s.push(v1)
		}
	case op == 94: // dup2_x2
		v1 := s.pop()
		if v1.size == 2 {
			v2 := s.pop()
			if v2.size == 2 {
				s.push(v1)
				s.push(v2)
				s.push(v1)
			} else {
				v3 := s.pop()
				s.push(v1)
				s.push(v3)
				s.push(v2)
				s.push(v1)
			}
		} else {
			v2, v3 := s.pop(), s.pop()
			if v3.size == 2 {
				s.push(v2)
				s.push(v1)
				s.push(v3)
				s.push(v2)
				s.push(v1)
			} else {
				v4 := s.pop()
				s.push(v2)
				s.push(v1)
				s.push(v4)
				s.push(v3)
				s.push(v2)
				s.push(v1)
			}
		}
	case op == 95: // swap
		v1, v2 := s.pop(), s.pop()
		s.push(v1)
		s.push(v2)
	case op >= 96 && op <= 115: // add, sub, mul, div, rem
		s.popN(2)
		s.push(arithResult((op - 96) % 4))
	case op >= 116 && op <= 119: // neg
		s.pop()
		s.push(arithResult((op - 116) % 4))
	case op >= 120 && op <= 131: // shifts and bitwise
		s.popN(2)
		s.push(arithResult((op - 120) % 2))
	case op == 132: // iinc
		n := intraLocal(m, in)
		if n < 0 || n >= len(s.loc) {
			s.fail("iinc of local %d out of range", n)
			return
		}
		s.store(n, avIntTop())
	case op >= 133 && op <= 144: // conversions
		s.pop()
		switch op {
		case 136, 139, 142: // l2i, f2i, d2i
			s.push(avIntTop())
		case 134, 137, 144: // i2f, l2f, d2f
			s.push(avOtherOf(1))
		default:
			s.push(avOtherOf(2))
		}
	case op == 145: // i2b
		s.pop()
		s.push(s.intRange(-128, 127))
	case op == 146: // i2c
		s.pop()
		s.push(s.intRange(0, 65535))
	case op == 147: // i2s
		s.pop()
		s.push(s.intRange(-32768, 32767))
	case op >= 148 && op <= 152: // lcmp, fcmpl, fcmpg, dcmpl, dcmpg
		s.popN(2)
		s.push(s.intRange(-1, 1))
	case op >= opIfeq && op <= opIfle, op == opIfnull, op == opIfnonnull, op == opTableswi, op == opLookupswi:
		s.pop()
	case op >= opIfIcmpeq && op <= opIfAcmpne:
		s.popN(2)
	case op == opGoto || op == opGotoW || op == opReturn:
	case op >= opIreturn && op < opReturn:
		s.pop()
	case op == opGetstatic:
		ref := c.memberRef(in.Index)
		if s.f.assertsOff != nil && s.f.assertsOff(m, ref) {
			s.push(intraVal{kind: avInt, size: 1, lo: 1, hi: 1, origin: -1})
			return
		}
		v, _ := descValue(ref.Desc)
		if fv, ok := s.f.inter.field(ref); ok {
			v = fv
		}
		s.push(v)
	case op == opPutstatic:
		s.pop()
	case op == opGetfield:
		s.pop()
		ref := c.memberRef(in.Index)
		v, _ := descValue(ref.Desc)
		if fv, ok := s.f.inter.field(ref); ok {
			v = fv
		}
		s.push(v)
	case op == opPutfield:
		s.popN(2)
	case op >= opInvokevirt && op <= opInvokeifc:
		ref := c.memberRef(in.Index)
		args, ret := parseDesc(ref.Desc)
		s.popN(len(args))
		if op != opInvokestat {
			s.pop()
		}
		v, ok := descValue(ret)
		if !ok {
			return
		}
		if s.f.nulls && (ref.Class == "java/lang/StringBuilder" || ref.Class == "java/lang/StringBuffer") &&
			(ref.Name == "append" || ref.Name == "toString") && v.kind == avRef {
			v = s.nonNull()
		}
		if rv, ok := s.f.inter.result(m, in.Off); ok {
			v = rv
		}
		s.push(v)
	case op == opInvokedyn:
		e := c.entry(in.Index)
		if e.tag != tagInvokeDynamic || int(e.a) >= len(c.bootstraps) {
			s.fail("bad invokedynamic constant")
			return
		}
		args, ret := parseDesc(c.utf(c.entry(e.b).b))
		s.popN(len(args))
		v, ok := descValue(ret)
		if !ok {
			return
		}
		owner := c.memberRef(c.entry(c.bootstraps[e.a].Handle).b).Class
		if v.kind == avRef && (owner == "java/lang/invoke/StringConcatFactory" || owner == "java/lang/invoke/LambdaMetafactory") {
			v = s.nonNull()
		}
		s.push(v)
	case op == opNew:
		s.push(s.nonNull())
	case op == 188 || op == 189: // newarray, anewarray
		s.pop()
		s.push(s.nonNull())
	case op == 190: // arraylength
		s.pop()
		s.push(avIntTop())
	case op == opAthrow:
		s.pop()
	case op == 192: // checkcast: the same reference
	case op == 193: // instanceof
		s.pop()
		s.push(s.intRange(0, 1))
	case op == 194 || op == 195: // monitorenter, monitorexit
		s.pop()
	case op == opWide:
		s.execWide(in, code[in.Off+1])
	case op == 197: // multianewarray
		s.popN(int(code[in.Off+3]))
		s.push(s.nonNull())
	default:
		s.fail("instruction %d not modelled", op)
	}
}

// execWide runs a wide load, store or iinc (wide ret fails the method).
func (s *intraState) execWide(in Insn, inner uint8) {
	n := intraLocal(s.m, in)
	switch {
	case inner >= 21 && inner <= 25:
		if n >= len(s.loc) {
			s.fail("load of local %d out of range", n)
			return
		}
		s.push(s.loc[n].withOrigin(int32(n)))
	case inner >= 54 && inner <= 58:
		s.store(n, s.pop())
	case inner == 132:
		if n >= len(s.loc) {
			s.fail("iinc of local %d out of range", n)
			return
		}
		s.store(n, avIntTop())
	default:
		s.fail("wide %d not modelled", inner)
	}
}

// arithResult is the value of an arithmetic instruction by type (0 int, 1 long, 2 float,
// 3 double): any int, or other.
func arithResult(t uint8) intraVal {
	switch t {
	case 0:
		return avIntTop()
	case 2:
		return avOtherOf(1)
	}
	return avOtherOf(2)
}

// cmpDecide decides `a rel b` for a in [al,ah] and b in [bl,bh]: 1 always, 0 never, -1
// either. rel is 0 eq, 1 ne, 2 lt, 3 ge, 4 gt, 5 le.
func cmpDecide(rel int, al, ah, bl, bh int64) int {
	var yes, no bool
	switch rel {
	case 0:
		yes, no = al == ah && bl == bh && al == bl, ah < bl || bh < al
	case 1:
		no, yes = al == ah && bl == bh && al == bl, ah < bl || bh < al
	case 2:
		yes, no = ah < bl, al >= bh
	case 3:
		yes, no = al >= bh, ah < bl
	case 4:
		yes, no = al > bh, ah <= bl
	default:
		yes, no = ah <= bl, al > bh
	}
	switch {
	case yes:
		return 1
	case no:
		return 0
	}
	return -1
}

// relRange is the interval of x with `x rel c`, or false when it is not one interval.
func relRange(rel int, c int64) (int64, int64, bool) {
	switch rel {
	case 0:
		return c, c, true
	case 2:
		return intMin, c - 1, true
	case 3:
		return c, intMax, true
	case 4:
		return c + 1, intMax, true
	case 5:
		return intMin, c, true
	}
	return 0, 0, false
}

var relNegate = [6]int{1, 0, 3, 2, 5, 4}
var relSwap = [6]int{0, 1, 4, 5, 2, 3} // a rel c  <=>  c relSwap[rel] a

// decideRaw decides a conditional on the frame before it: 1 always jumps, 0 never, -1
// either.
func decideRaw(op uint8, f *intraFrame) int {
	sp := len(f.stack)
	switch {
	case op == opIfnull || op == opIfnonnull:
		v := f.stack[sp-1]
		if v.kind != avRef || (v.nul != nulNull && v.nul != nulNonNull) {
			return -1
		}
		if (op == opIfnull) == (v.nul == nulNull) {
			return 1
		}
		return 0
	case op == opIfAcmpeq || op == opIfAcmpne:
		a, b := f.stack[sp-2], f.stack[sp-1]
		if a.kind != avRef || b.kind != avRef {
			return -1
		}
		var eq bool
		switch {
		case a.nul == nulNull && b.nul == nulNull:
			eq = true
		case a.nul == nulNull && b.nul == nulNonNull, a.nul == nulNonNull && b.nul == nulNull:
			eq = false
		default:
			return -1
		}
		if (op == opIfAcmpeq) == eq {
			return 1
		}
		return 0
	case op >= opIfeq && op <= opIfle:
		v := f.stack[sp-1]
		if v.kind != avInt {
			return -1
		}
		return cmpDecide(int(op-opIfeq), v.lo, v.hi, 0, 0)
	case op >= opIfIcmpeq && op <= opIfIcmple:
		a, b := f.stack[sp-2], f.stack[sp-1]
		if a.kind != avInt || b.kind != avInt {
			return -1
		}
		return cmpDecide(int(op-opIfIcmpeq), a.lo, a.hi, b.lo, b.hi)
	}
	return -1
}

// refineEdge narrows, on one edge of an int conditional, the local its operand came from.
func refineEdge(op uint8, before *intraFrame, out *intraFrame, jump bool) {
	sp := len(before.stack)
	switch {
	case op >= opIfeq && op <= opIfle:
		v := before.stack[sp-1]
		if v.origin < 0 || v.kind != avInt {
			return
		}
		rel := int(op - opIfeq)
		if !jump {
			rel = relNegate[rel]
		}
		if lo, hi, ok := relRange(rel, 0); ok {
			narrowInt(out.locals, out.stack, v.origin, lo, hi)
		}
	case op >= opIfIcmpeq && op <= opIfIcmple:
		a, b := before.stack[sp-2], before.stack[sp-1]
		if a.kind != avInt || b.kind != avInt {
			return
		}
		rel := int(op - opIfIcmpeq)
		if !jump {
			rel = relNegate[rel]
		}
		if a.origin >= 0 && b.lo == b.hi {
			if lo, hi, ok := relRange(rel, b.lo); ok {
				narrowInt(out.locals, out.stack, a.origin, lo, hi)
			}
		}
		if b.origin >= 0 && a.lo == a.hi {
			if lo, hi, ok := relRange(relSwap[rel], a.lo); ok {
				narrowInt(out.locals, out.stack, b.origin, lo, hi)
			}
		}
	}
}

// refineNullEdge narrows, on one edge of an ifnull or ifnonnull, the local its operand
// came from: to null where the test says null, to non-null where it says non-null. An
// empty result (an edge no run takes) leaves the frame as it is.
func refineNullEdge(op uint8, before *intraFrame, out *intraFrame, jump bool) {
	if op != opIfnull && op != opIfnonnull {
		return
	}
	v := before.stack[len(before.stack)-1]
	n := v.origin
	if n < 0 || v.kind != avRef || int(n) >= len(out.locals) || out.locals[n].kind != avRef {
		return
	}
	isNull := (op == opIfnull) == jump
	want := uint8(nulNonNull)
	if isNull {
		want = nulNull
	}
	nul := out.locals[n].nul & want
	if nul == 0 {
		return
	}
	out.locals[n].nul = nul
	for i := range out.stack {
		if out.stack[i].origin == n && out.stack[i].kind == avRef {
			out.stack[i].nul = nul
		}
	}
}

// hasCatchAny says that the method has a handler of any exception (a finally block).
func hasCatchAny(m *Method) bool {
	for _, h := range m.Handlers {
		if h.Catch == "" {
			return true
		}
	}
	return false
}

// intraVisitCap bounds the visits of one instruction; reaching it fails the method.
const intraVisitCap = 2000

// intraAnalyse runs the engine on one method.
func intraAnalyse(m *Method, f *intraFacts) (*intraMethod, error) {
	insns, err := m.Decode()
	if err != nil {
		return nil, err
	}
	n := len(insns)
	index := make(map[int]int, n)
	for i, in := range insns {
		index[in.Off] = i
	}
	r := &intraMethod{m: m, insns: insns, in: make([]*intraFrame, n), plain: make([]bool, n), decided: map[int]int{}}
	// Plain control flow: every edge and every handler.
	succ := func(i int) ([]int, error) {
		in := insns[i]
		var out []int
		switch {
		case in.Op == opJsr || in.Op == opJsrW || in.Op == opRet || in.Op == opWide && m.Code[in.Off+1] == opRet:
			return nil, fmt.Errorf("jsr/ret at %d", in.Off)
		case in.Op == opGoto || in.Op == opGotoW || in.IsSwitch():
		case in.Op >= opIreturn && in.Op <= opReturn || in.Op == opAthrow:
			return nil, nil
		default:
			if i+1 >= n {
				return nil, fmt.Errorf("falls off the code at %d", in.Off)
			}
			out = append(out, i+1)
		}
		for _, t := range in.Targets {
			j, ok := index[t]
			if !ok {
				return nil, fmt.Errorf("jump into an instruction at %d", in.Off)
			}
			out = append(out, j)
		}
		return out, nil
	}
	handlersAt := make([][]int, n)
	for _, h := range m.Handlers {
		t, ok := index[h.Target]
		if !ok {
			return nil, fmt.Errorf("handler target %d is no instruction", h.Target)
		}
		for i, in := range insns {
			if in.Off >= h.Start && in.Off < h.End {
				handlersAt[i] = append(handlersAt[i], t)
			}
		}
	}
	work := []int{0}
	r.plain[0] = true
	for len(work) > 0 {
		i := work[len(work)-1]
		work = work[:len(work)-1]
		next, err := succ(i)
		if err != nil {
			return nil, err
		}
		for _, j := range append(next, handlersAt[i]...) {
			if !r.plain[j] {
				r.plain[j] = true
				work = append(work, j)
			}
		}
	}
	// The entry frame.
	if m.MaxLocals > 1<<16 {
		return nil, fmt.Errorf("max_locals %d", m.MaxLocals)
	}
	entry := &intraFrame{locals: make([]intraVal, m.MaxLocals)}
	for i := range entry.locals {
		entry.locals[i] = avOtherOf(1)
	}
	slot := 0
	put := func(v intraVal) error {
		if slot+int(v.size) > len(entry.locals) {
			return fmt.Errorf("parameters exceed max_locals")
		}
		entry.locals[slot] = v
		slot += int(v.size)
		return nil
	}
	if !m.IsStatic() {
		this := avRefTop()
		if f.nulls {
			this.nul = nulNonNull
		}
		if err := put(this); err != nil {
			return nil, err
		}
	}
	args, _ := parseDesc(m.Desc)
	known := f.inter.params(m)
	for k, a := range args {
		v, _ := descValue(a)
		if len(known) == len(args) && known[k].size == v.size {
			v = known[k]
			v.origin = -1
		}
		if err := put(v); err != nil {
			return nil, err
		}
	}
	exc := avRefTop()
	if f.nulls {
		exc.nul = nulNonNull
	}
	// decide is the adapter's decision at a conditional, on the frame before it.
	decide := func(i int, fr *intraFrame) int {
		in := insns[i]
		if !in.IsConditional() || in.Targets[0] == in.Off+in.Len {
			return -1
		}
		d := decideRaw(in.Op, fr)
		if d < 0 || f.allow == nil {
			return -1
		}
		never, always := f.allow(m, insns, i)
		if d == 0 && never || d == 1 && always {
			return d
		}
		return -1
	}
	visits := make([]int, n)
	inWork := make([]bool, n)
	r.in[0] = entry
	inWork[0] = true
	pending := 1
	flow := func(j int, fr *intraFrame) error {
		if r.in[j] == nil {
			r.in[j] = fr.clone()
		} else if changed, err := r.in[j].joinInto(fr); err != nil {
			return fmt.Errorf("at %d: %w", insns[j].Off, err)
		} else if !changed {
			return nil
		}
		if !inWork[j] {
			inWork[j] = true
			pending++
		}
		return nil
	}
	for pending > 0 {
		// The lowest pending instruction first: forward code is visited once per change.
		i := -1
		for j := range inWork {
			if inWork[j] {
				i = j
				break
			}
		}
		pending--
		inWork[i] = false
		if visits[i]++; visits[i] > intraVisitCap {
			return nil, fmt.Errorf("no fixed point at %d", insns[i].Off)
		}
		before := r.in[i]
		for _, h := range handlersAt[i] {
			if err := flow(h, &intraFrame{locals: before.locals, stack: []intraVal{exc}}); err != nil {
				return nil, err
			}
		}
		in := insns[i]
		s := &intraState{m: m, insns: insns, f: f, stack: append([]intraVal(nil), before.stack...), loc: append([]intraVal(nil), before.locals...)}
		s.exec(in)
		if s.err != nil {
			return nil, fmt.Errorf("at %d: %w", in.Off, s.err)
		}
		if f.deref {
			if d := derefDepth(m, in); d >= 0 && d < len(before.stack) {
				if v := before.stack[len(before.stack)-1-d]; v.kind == avRef {
					narrowNul(s.loc, s.stack, v.origin)
				}
			}
		}
		after := &intraFrame{locals: s.loc, stack: s.stack}
		next, err := succ(i)
		if err != nil {
			return nil, err
		}
		if in.IsConditional() {
			d := decide(i, before)
			if d != 1 {
				fall := after.clone()
				if f.refine {
					refineEdge(in.Op, before, fall, false)
				}
				if f.nullRefine {
					refineNullEdge(in.Op, before, fall, false)
				}
				if err := flow(i+1, fall); err != nil {
					return nil, err
				}
			}
			if d != 0 {
				jump := after.clone()
				if f.refine {
					refineEdge(in.Op, before, jump, true)
				}
				if f.nullRefine {
					refineNullEdge(in.Op, before, jump, true)
				}
				if err := flow(index[in.Targets[0]], jump); err != nil {
					return nil, err
				}
			}
			continue
		}
		for _, j := range next {
			if err := flow(j, after); err != nil {
				return nil, err
			}
		}
	}
	for i, in := range insns {
		if r.in[i] == nil || !in.IsConditional() {
			continue
		}
		if d := decide(i, r.in[i]); d >= 0 {
			r.decided[i] = d
		}
	}
	return r, nil
}

// intraArm is one arm an adapter calls dead.
type intraArm struct {
	m       *Method
	ordinal int
	arm     int // JaCoCo's number for a conditional; the position for a switch
	pos     bool
	why     string // decided or unreached
}

// deadArms lists the arms the result calls dead: the arm a decision rules out, and every
// arm of a branch instruction that plain control flow reaches and the analysis does not.
func (r *intraMethod) deadArms() []intraArm {
	var out []intraArm
	for i, in := range r.insns {
		if !r.plain[i] || !in.IsConditional() && !in.IsSwitch() {
			continue
		}
		if r.in[i] == nil {
			if in.IsConditional() {
				out = append(out, intraArm{r.m, i, 0, false, "unreached"}, intraArm{r.m, i, 1, false, "unreached"})
				continue
			}
			seen := map[int]bool{}
			for p, t := range in.Targets {
				if !seen[t] {
					seen[t] = true
					out = append(out, intraArm{r.m, i, p, true, "unreached"})
				}
			}
			continue
		}
		if d, ok := r.decided[i]; ok {
			// Never jumps: arm 1 is dead; always jumps: arm 0.
			out = append(out, intraArm{r.m, i, 1 - d, false, "decided"})
		}
	}
	return out
}

// purePush says that the instruction pushes one one-slot value and does nothing else: a
// local load, an int constant or aconst_null.
func purePush(m *Method, in Insn) bool {
	switch op := in.Op; {
	case op == opAconstNull, op >= opIconstM1 && op <= opIconst5, op == opBipush, op == opSipush:
		return true
	case op == 21 || op == 25 || op >= 26 && op <= 29 || op >= 42 && op <= 45: // iload, aload
		return true
	case op == opWide:
		inner := m.Code[in.Off+1]
		return inner == 21 || inner == 25
	case op == opLdc || op == opLdcW:
		return m.Class.entry(in.Index).tag == tagInteger
	}
	return false
}

// operands is the number of one-slot values a conditional pops.
func operands(op uint8) int {
	if op >= opIfIcmpeq && op <= opIfAcmpne {
		return 2
	}
	return 1
}

// canMakeJump says that the conditional insns[i] can be rewritten as always jumping by
// makeJumpPure: the instructions just before it are pure pushes of its operands, and no
// jump, switch or handler enters, and no stack map frame sits on, any of them but the
// first, nor the conditional.
func canMakeJump(m *Method, insns []Insn, i int) bool {
	k := i - operands(insns[i].Op)
	if k < 0 || insns[i].Len != 3 {
		return false
	}
	for j := k; j < i; j++ {
		if !purePush(m, insns[j]) {
			return false
		}
	}
	frames, err := m.FrameOffsets()
	if err != nil {
		return false
	}
	for _, off := range frames {
		if off > insns[k].Off && off <= insns[i].Off {
			return false
		}
	}
	targets := jumpTargets(m, insns)
	for j := k + 1; j <= i; j++ {
		if targets[insns[j].Off] > 0 {
			return false
		}
	}
	return true
}

// makeJumpPure rewrites an always-jumping conditional as `aconst_null; ifnull L`, its
// operand pushers turned into nops (canMakeJump must hold). The ifnull sits where the
// conditional was, so its two offset bytes are the conditional's.
func makeJumpPure(m *Method, insns []Insn, i int, code []byte) error {
	in := insns[i]
	if !canMakeJump(m, insns, i) {
		return fmt.Errorf("%s offset %d: always jumps but its operands are not pure pushes", m.Key(), in.Off)
	}
	for off := insns[i-operands(in.Op)].Off; off < in.Off-1; off++ {
		code[off] = opNop
	}
	code[in.Off-1] = opAconstNull
	code[in.Off] = opIfnull
	return nil
}

// intraRewrite patches the decided conditionals of the results into their classes.
func intraRewrite(results []*intraMethod, f *intraFacts) (map[string][]byte, error) {
	makeJump := f.makeJump
	if makeJump == nil {
		makeJump = makeJumpPure
	}
	out := map[string][]byte{}
	for _, r := range results {
		if len(r.decided) == 0 {
			continue
		}
		c := r.m.Class
		raw, ok := out[c.Name]
		if !ok {
			raw = append([]byte(nil), c.raw...)
			out[c.Name] = raw
		}
		code := raw[r.m.CodeOff : r.m.CodeOff+len(r.m.Code)]
		idx := make([]int, 0, len(r.decided))
		for i := range r.decided {
			idx = append(idx, i)
		}
		sort.Ints(idx)
		for _, i := range idx {
			in := r.insns[i]
			if in.Len != 3 {
				return nil, fmt.Errorf("%s offset %d: a conditional of %d bytes", r.m.Key(), in.Off, in.Len)
			}
			if r.decided[i] == 0 {
				code[in.Off], code[in.Off+1], code[in.Off+2] = opPop, opNop, opNop
				if operands(in.Op) == 2 {
					code[in.Off] = 88 // pop2
				}
				continue
			}
			if err := makeJump(r.m, r.insns, i, code); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// intraAdapter runs the engine with an adapter's facts over every method of the classes
// under the adapter's packages= and builds its match: the dead arms, which are both its
// units and the arms the count checks against the run, and the rewrite.
func intraAdapter(w *World, d *AdapterDef, f *intraFacts) (*AdapterMatch, error) {
	pkgs := splitList(d.Args["packages"])
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("needs packages=<prefix,...>")
	}
	out := &AdapterMatch{Status: adapterApplied, SkipUnitless: true}
	proof := map[string]int{"methods_analysed": 0, "methods_finally": 0, "methods_failed": 0,
		"conditionals_never_jump": 0, "conditionals_always_jump": 0, "arms_decided": 0, "arms_unreached": 0}
	var results []*intraMethod
	for _, name := range w.AppNames {
		inPkg := false
		for _, p := range pkgs {
			inPkg = inPkg || strings.HasPrefix(name, p)
		}
		if !inPkg {
			continue
		}
		for _, m := range w.Classes[name].Methods {
			if len(m.Code) == 0 {
				continue
			}
			if hasCatchAny(m) {
				proof["methods_finally"]++
				continue
			}
			r, err := intraAnalyse(m, f)
			if err != nil {
				proof["methods_failed"]++
				out.Detail = append(out.Detail, fmt.Sprintf("failed\t%s\t%v", m.Key(), err))
				continue
			}
			proof["methods_analysed"]++
			arms := r.deadArms()
			if len(arms) == 0 {
				continue
			}
			results = append(results, r)
			for i, dd := range r.decided {
				in := r.insns[i]
				kind := "never-jumps"
				proof["conditionals_never_jump"]++
				if dd == 1 {
					kind = "always-jumps"
					proof["conditionals_never_jump"]--
					proof["conditionals_always_jump"]++
				}
				out.Sites++
				out.Detail = append(out.Detail, fmt.Sprintf("site\t%s\t%d\t%d\t%s", m.Key(), i, m.LineAt(in.Off), kind))
			}
			for _, a := range arms {
				proof["arms_"+a.why]++
				u := AdapterUnit{Method: a.m, Ordinal: a.ordinal, Arm: a.arm, Position: a.pos}
				out.Dead = append(out.Dead, u)
				out.Units = append(out.Units, u)
				out.Detail = append(out.Detail, fmt.Sprintf("dead\t%s\t%d\t%d\t%d\t%s", a.m.Key(), a.ordinal, a.arm, a.m.LineAt(r.insns[a.ordinal].Off), a.why))
			}
		}
	}
	sort.Strings(out.Detail)
	out.Proof = proof
	if len(out.Units) == 0 {
		out.Status, out.Reason = adapterNoMatch, "no conditional of the shape is decided"
		return out, nil
	}
	rw, err := intraRewrite(results, f)
	if err != nil {
		return nil, err
	}
	out.Rewrite = rw
	return out, nil
}
