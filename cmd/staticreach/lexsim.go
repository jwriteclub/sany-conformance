// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
)

// An abstract interpreter of a JavaCC token manager's bytecode, for the adapter
// lexer-dead-arms (lexdead.go, docs/adapters/lexer-dead-arms.md).
//
// It runs getNextToken from every lexical state on every input at once. A value is a
// constant, a function of the character last read, or unknown. A branch on a constant
// takes one arm; a branch on a function of the character splits the set of characters
// the path stands for; a branch on anything else takes both arms. The paths are
// explored to a fixpoint, and a branch outcome that no path took cannot be taken.
//
// Everything errs towards "reachable":
//
//   - what is not modelled is unknown: every field but the few named in lexFields,
//     every value an outside method returns, every object;
//   - a method outside the class is a black box that may also throw anything: each
//     exception handler around the call, in any frame, is entered as well;
//   - an outside method that returns a char returns any char: that is the input;
//   - an instruction, a call or a use of `this` that the interpreter does not know
//     stops the analysis with an error, and the adapter is then not applied.
//
// Three facts about the class are not derived by the interpreter but checked by shape
// (lexShape): curLexState stays within the lexical states, the jjround/jjrounds idiom
// (an entry of jjrounds equals jjround exactly when it was stored since jjround last
// changed; not so in a class just constructed, where both are 0, which is why the entry
// starts with every entry unknown), and the static int and long tables are never written after <clinit>.
//
// Precision, never soundness, rests on four rules that only ever replace a value by
// "unknown": dead locals at loop heads (live), the curPos argument of jjMoveNfa_*,
// entries of jjstateSet older than one round, and the NFA's scratch state whenever
// only getNextToken is on the stack. A wrong rule can only make more outcomes reachable.

// The kinds of abstract value.
const (
	lvTop    uint8 = iota // unknown; n is the width in slots, 1 or 2
	lvInt                 // the int n
	lvLong                // the long n
	lvChar                // a function of the current character: expression n
	lvThis                // the token manager
	lvStatic              // a static int[] or long[] of the class: table n
	lvSet                 // this.jjstateSet
	lvRounds              // this.jjrounds
	lvCur                 // the value of this.jjround
	lvOld                 // a value of jjrounds known to differ from jjround
	lvNew                 // an array under construction in <clinit>: array n
	lvNull                // null, on the stack or in a tracked field; unknown once in a local
)

type lval struct {
	k uint8
	n int64
}

var (
	lexTop1 = lval{lvTop, 1}
	lexTop2 = lval{lvTop, 2}
)

// The fields the interpreter tracks; every other field reads as unknown.
const (
	lfLexState = iota
	lfNewStateCnt
	lfMatchedKind
	lfMatchedPos
	lfCurChar
	lfImage
	lfCount
)

var lexFields = map[string]int{
	"curLexState:I": lfLexState, "jjnewStateCnt:I": lfNewStateCnt, "jjmatchedKind:I": lfMatchedKind,
	"jjmatchedPos:I": lfMatchedPos, "curChar:C": lfCurChar, "image:Ljava/lang/StringBuffer;": lfImage,
}

// Budgets: beyond them the analysis fails closed.
const (
	lexMaxStates       = 40_000_000
	lexMaxSteps  int64 = 60_000_000_000
	lexMaxDepth        = 24
	// lexMaxRounds bounds the entries of jjrounds and jjstateSet that a state tracks;
	// lexShape refuses a jjrounds that is longer.
	lexMaxRounds = 1 << 20
)

// lexSet is a set of chars.
type lexSet [1024]uint64

// lexExpr is a function of the current character: the character itself (op 0), an
// operation on such functions and constants, or a load from a static table.
type lexExpr struct {
	op   uint8
	a, b lval
}

type lexMethod struct {
	m     *Method
	id    int
	insns []Insn
	index map[int]int // offset to instruction
	// head marks where a path is checked against the states already explored: the
	// targets of backward gotos and of handlers.
	head []bool
	// liveIn and liveOut are the live locals before and after each instruction.
	liveIn, liveOut []uint64
	sw              []map[int32]int // switch key to position in Targets
	exec            []bool
	arms            [][]bool // per branch instruction, the arms some path took
	widenCurPos     bool
	rounds          bool // ReInitRounds: may store constants in jjrounds
}

type lexFrame struct {
	m      *lexMethod
	pc     int
	locals []lval
	stack  []lval
}

type lexState struct {
	frames []lexFrame
	fld    [lfCount]lval
	set    []lval  // jjstateSet
	age    []uint8 // rounds since the entry of set was stored
	rounds []uint8 // jjrounds: 0 unknown, 1 differs from jjround, 2 equals it
	rdef   uint8   // the entries of jjrounds beyond rounds
	chars  int     // the set of chars the current character may be
	// check marks a path that took a backward conditional jump another path did not:
	// it is compared with the states already explored, as at a head.
	check bool
}

func (st *lexState) clone() *lexState {
	c := &lexState{fld: st.fld, chars: st.chars, rdef: st.rdef}
	c.frames = make([]lexFrame, len(st.frames))
	for i, f := range st.frames {
		c.frames[i] = lexFrame{m: f.m, pc: f.pc, locals: append([]lval(nil), f.locals...), stack: append(make([]lval, 0, cap(f.stack)), f.stack...)}
	}
	c.set = append([]lval(nil), st.set...)
	c.age = append([]uint8(nil), st.age...)
	c.rounds = append([]uint8(nil), st.rounds...)
	return c
}

type lexSwitchKey struct {
	m, pc int
	v     lval
	chars int
}

type lexArm struct{ pos, chars int }

type lexSim struct {
	c       *Class
	methods map[*Method]*lexMethod
	order   []*lexMethod
	// states is the number of lexical states: curLexState is in [0, states).
	states int

	statics map[string]int // field name to table
	tables  [][]int64
	fresh   [][]lval // arrays under construction in <clinit>
	// freshUse says what became of a new array: 1 it is a static table, 2 it was stored
	// somewhere else. A table is stored once and never touched again.
	freshUse []uint8
	clinit   bool

	exprs    []lexExpr
	exprIdx  map[lexExpr]int
	sets     []*lexSet
	setIdx   map[lexSet]int
	truth    map[lexExpr]int
	splits   map[[2]int][2]int
	switches map[lexSwitchKey][]lexArm

	// callees are the classes outside the class whose methods the paths call.
	callees map[string]bool

	seen  map[[32]byte]struct{}
	work  []*lexState
	steps int64
	buf   []byte
}

func newLexSim(c *Class) *lexSim {
	s := &lexSim{c: c, methods: map[*Method]*lexMethod{}, statics: map[string]int{}, exprIdx: map[lexExpr]int{},
		setIdx: map[lexSet]int{}, truth: map[lexExpr]int{}, splits: map[[2]int][2]int{}, switches: map[lexSwitchKey][]lexArm{},
		seen: map[[32]byte]struct{}{}, callees: map[string]bool{}}
	s.exprs = []lexExpr{{}} // expression 0 is the character itself
	s.exprIdx[lexExpr{}] = 0
	var all lexSet
	for i := range all {
		all[i] = ^uint64(0)
	}
	s.intern(&all) // set 0 is every char
	return s
}

func (s *lexSim) intern(x *lexSet) int {
	if id, ok := s.setIdx[*x]; ok {
		return id
	}
	empty := true
	for _, w := range x {
		if w != 0 {
			empty = false
			break
		}
	}
	if empty {
		return -1
	}
	c := *x
	s.sets = append(s.sets, &c)
	s.setIdx[c] = len(s.sets) - 1
	return len(s.sets) - 1
}

// method prepares a method of the class for interpretation.
func (s *lexSim) method(m *Method) (*lexMethod, error) {
	if lm, ok := s.methods[m]; ok {
		return lm, nil
	}
	if len(m.Code) == 0 {
		return nil, fmt.Errorf("%s has no code", m.Key())
	}
	insns, err := m.Decode()
	if err != nil {
		return nil, err
	}
	n := len(insns)
	lm := &lexMethod{m: m, id: len(s.order), insns: insns, index: make(map[int]int, n), head: make([]bool, n),
		sw: make([]map[int32]int, n), exec: make([]bool, n), arms: make([][]bool, n)}
	lm.widenCurPos = strings.HasPrefix(m.Name, "jjMoveNfa_") && m.Desc == "(II)I"
	lm.rounds = m.Name == "ReInitRounds"
	for i, in := range insns {
		lm.index[in.Off] = i
	}
	for i, in := range insns {
		for _, t := range in.Targets {
			j, ok := lm.index[t]
			if !ok {
				return nil, fmt.Errorf("%s: jump from %d into an instruction", m.Key(), in.Off)
			}
			if (in.Op == opGoto || in.Op == opGotoW) && j <= i {
				lm.head[j] = true
			}
		}
		switch {
		case in.IsConditional():
			lm.arms[i] = make([]bool, 2)
		case in.IsSwitch():
			lm.arms[i] = make([]bool, len(in.Targets))
			keys := switchKeys(m, in)
			lm.sw[i] = make(map[int32]int, len(keys))
			for k, key := range keys {
				lm.sw[i][key] = k + 1
			}
		}
	}
	for _, h := range m.Handlers {
		j, ok := lm.index[h.Target]
		if !ok {
			return nil, fmt.Errorf("%s: handler at %d is inside an instruction", m.Key(), h.Target)
		}
		lm.head[j] = true
	}
	lm.live()
	s.methods[m] = lm
	s.order = append(s.order, lm)
	return lm, nil
}

// switchKeys returns the case keys of a switch, in the order of Targets[1:].
func switchKeys(m *Method, in Insn) []int32 {
	be := binary.BigEndian
	p := (in.Off + 4) &^ 3
	var keys []int32
	if in.Op == opTableswi {
		low := int32(be.Uint32(m.Code[p+4:]))
		for i := range in.Targets[1:] {
			keys = append(keys, low+int32(i))
		}
		return keys
	}
	for i := range in.Targets[1:] {
		keys = append(keys, int32(be.Uint32(m.Code[p+8+8*i:])))
	}
	return keys
}

// lexLocal says which local an instruction reads and which it writes, -1 for none.
func lexLocal(m *Method, in Insn) (use, def int) {
	use, def = -1, -1
	op := in.Op
	switch {
	case op >= 21 && op <= 25:
		use = int(m.Code[in.Off+1])
	case op >= 26 && op <= 45:
		use = int(op-26) % 4
	case op >= 54 && op <= 58:
		def = int(m.Code[in.Off+1])
	case op >= 59 && op <= 78:
		def = int(op-59) % 4
	case op == 132:
		use = int(m.Code[in.Off+1])
		def = use
	}
	return use, def
}

// live computes the live locals of the method (a backward dataflow). A method with
// more than 64 locals gets none: every local then counts as live.
func (lm *lexMethod) live() {
	n := len(lm.insns)
	lm.liveIn, lm.liveOut = make([]uint64, n), make([]uint64, n)
	for _, in := range lm.insns {
		u, d := lexLocal(lm.m, in)
		if u >= 64 || d >= 64 || in.Op == opWide {
			for i := range lm.liveIn {
				lm.liveIn[i], lm.liveOut[i] = ^uint64(0), ^uint64(0)
			}
			return
		}
	}
	for changed := true; changed; {
		changed = false
		for i := n - 1; i >= 0; i-- {
			in := lm.insns[i]
			var out uint64
			if !endsFlow(in.Op) && i+1 < n {
				out |= lm.liveIn[i+1]
			}
			for _, t := range in.Targets {
				out |= lm.liveIn[lm.index[t]]
			}
			var thrown uint64
			for _, h := range lm.m.Handlers {
				if h.Start <= in.Off && in.Off < h.End {
					thrown |= lm.liveIn[lm.index[h.Target]]
				}
			}
			out |= thrown
			u, d := lexLocal(lm.m, in)
			live := out
			if d >= 0 {
				live &^= 1 << d
			}
			if u >= 0 {
				live |= 1 << u
			}
			live |= thrown
			if live != lm.liveIn[i] || out != lm.liveOut[i] {
				lm.liveIn[i], lm.liveOut[i] = live, out
				changed = true
			}
		}
	}
}

func lexWidth(s *lexSim, v lval) int {
	switch v.k {
	case lvLong:
		return 2
	case lvTop:
		return int(v.n)
	case lvChar:
		if lexLongOp(s.exprs[v.n].op) {
			return 2
		}
	}
	return 1
}

// lexLongOp says that an operation's result is a long.
func lexLongOp(op uint8) bool {
	switch op {
	case 97, 101, 105, 117, 121, 123, 125, 127, 129, 131, 133, 47:
		return true
	}
	return false
}

// lexBinop is the JVM's arithmetic on two operands; ok is false for an opcode that is
// not a supported binary operation.
func lexBinop(op uint8, a, b int64) (int64, bool) {
	x, y := int32(a), int32(b)
	switch op {
	case 96:
		return int64(x + y), true
	case 100:
		return int64(x - y), true
	case 104:
		return int64(x * y), true
	case 120:
		return int64(x << (uint32(y) & 31)), true
	case 122:
		return int64(x >> (uint32(y) & 31)), true
	case 124:
		return int64(int32(uint32(x) >> (uint32(y) & 31))), true
	case 126:
		return int64(x & y), true
	case 128:
		return int64(x | y), true
	case 130:
		return int64(x ^ y), true
	case 97:
		return a + b, true
	case 101:
		return a - b, true
	case 105:
		return a * b, true
	case 121:
		return a << (uint64(b) & 63), true
	case 123:
		return a >> (uint64(b) & 63), true
	case 125:
		return int64(uint64(a) >> (uint64(b) & 63)), true
	case 127:
		return a & b, true
	case 129:
		return a | b, true
	case 131:
		return a ^ b, true
	case 148: // lcmp
		switch {
		case a < b:
			return -1, true
		case a > b:
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

// lexUnop is the JVM's arithmetic on one operand.
func lexUnop(op uint8, a int64) (int64, bool) {
	switch op {
	case 116:
		return int64(-int32(a)), true
	case 117:
		return -a, true
	case 133: // i2l
		return int64(int32(a)), true
	case 136: // l2i
		return int64(int32(a)), true
	case 145:
		return int64(int8(a)), true
	case 146:
		return int64(uint16(a)), true
	case 147:
		return int64(int16(a)), true
	}
	return 0, false
}

// lexRel is the comparison of ifeq..ifle and if_icmpeq..if_icmple, by position.
func lexRel(r int, a, b int64) bool {
	switch r {
	case 0:
		return a == b
	case 1:
		return a != b
	case 2:
		return a < b
	case 3:
		return a >= b
	case 4:
		return a > b
	}
	return a <= b
}

func lexConst(v lval) bool { return v.k == lvInt || v.k == lvLong }

func (s *lexSim) expr(e lexExpr) lval {
	id, ok := s.exprIdx[e]
	if !ok {
		id = len(s.exprs)
		s.exprs = append(s.exprs, e)
		s.exprIdx[e] = id
	}
	return lval{lvChar, int64(id)}
}

// eval is the value of v when the current character is c.
func (s *lexSim) eval(v lval, c int64) int64 {
	if v.k != lvChar {
		return v.n
	}
	e := s.exprs[v.n]
	switch {
	case e.op == 0:
		return c
	case e.a.k == lvStatic:
		t := s.tables[e.a.n]
		i := s.eval(e.b, c)
		if i < 0 || i >= int64(len(t)) {
			return 0 // the JVM throws here: no path continues, any value is sound
		}
		return t[i]
	case e.b.k == lvTop:
		r, _ := lexUnop(e.op, s.eval(e.a, c))
		return r
	}
	r, _ := lexBinop(e.op, s.eval(e.a, c), s.eval(e.b, c))
	return r
}

// arith applies a binary operation to abstract values.
func (s *lexSim) arith(op uint8, a, b lval) lval {
	if lexConst(a) && lexConst(b) {
		r, _ := lexBinop(op, a.n, b.n)
		if lexLongOp(op) {
			return lval{lvLong, r}
		}
		return lval{lvInt, r}
	}
	if (lexConst(a) || a.k == lvChar) && (lexConst(b) || b.k == lvChar) {
		return s.expr(lexExpr{op, a, b})
	}
	if lexLongOp(op) {
		return lexTop2
	}
	return lexTop1
}

func (s *lexSim) unary(op uint8, a lval) lval {
	if lexConst(a) {
		r, _ := lexUnop(op, a.n)
		if lexLongOp(op) {
			return lval{lvLong, r}
		}
		return lval{lvInt, r}
	}
	if a.k == lvChar {
		return s.expr(lexExpr{op, a, lexTop1})
	}
	if lexLongOp(op) {
		return lexTop2
	}
	return lexTop1
}

// split divides a set of chars by a truth set: the ids of the part inside and the part
// outside, -1 for an empty part.
func (s *lexSim) split(chars, truth int) (int, int) {
	if r, ok := s.splits[[2]int{chars, truth}]; ok {
		return r[0], r[1]
	}
	var in, out lexSet
	a, t := s.sets[chars], s.sets[truth]
	for i := range a {
		in[i] = a[i] & t[i]
		out[i] = a[i] &^ t[i]
	}
	r := [2]int{s.intern(&in), s.intern(&out)}
	s.splits[[2]int{chars, truth}] = r
	return r[0], r[1]
}

// branch decides a comparison: the chars for which it holds and those for which it
// does not, -1 where no char is left. Unknown operands leave both sides whole.
func (s *lexSim) branch(st *lexState, r int, a, b lval) (yes, no int) {
	switch {
	case a.k == lvInt && b.k == lvInt:
		if lexRel(r, a.n, b.n) {
			return st.chars, -1
		}
		return -1, st.chars
	case r <= 1 && (a.k == lvCur && (b.k == lvCur || b.k == lvOld) || a.k == lvOld && b.k == lvCur):
		if (a.k == b.k) == (r == 0) {
			return st.chars, -1
		}
		return -1, st.chars
	case (a.k == lvInt || a.k == lvChar) && (b.k == lvInt || b.k == lvChar):
		key := lexExpr{uint8(200 + r), a, b}
		t, ok := s.truth[key]
		if !ok {
			var set lexSet
			for c := 0; c < 65536; c++ {
				if lexRel(r, s.eval(a, int64(c)), s.eval(b, int64(c))) {
					set[c>>6] |= 1 << (c & 63)
				}
			}
			t = s.intern(&set)
			s.truth[key] = t
		}
		if t < 0 {
			return -1, st.chars
		}
		return s.split(st.chars, t)
	}
	return st.chars, st.chars
}

// newChar is a read of the input: the current character is any char, and every value
// computed from the previous one is unknown.
func (s *lexSim) newChar(st *lexState) lval {
	fix := func(v *lval) {
		if v.k == lvChar {
			*v = lval{lvTop, int64(lexWidth(s, *v))}
		}
	}
	for i := range st.frames {
		f := &st.frames[i]
		for j := range f.locals {
			fix(&f.locals[j])
		}
		for j := range f.stack {
			fix(&f.stack[j])
		}
	}
	for i := range st.fld {
		fix(&st.fld[i])
	}
	for i := range st.set {
		fix(&st.set[i])
	}
	st.chars = 0
	return lval{lvChar, 0}
}

// weaken replaces by "unknown" what the precision rules say no longer matters. It is
// called at the heads, before a state is compared with those already explored.
func (s *lexSim) weaken(st *lexState) {
	top := len(st.frames) - 1
	for i := range st.frames {
		f := &st.frames[i]
		live := f.m.liveOut[f.pc]
		if i == top {
			live = f.m.liveIn[f.pc]
		}
		for j := 0; j < len(f.locals) && j < 64; j++ {
			if live&(1<<j) == 0 {
				f.locals[j] = lexTop1
			}
		}
	}
	if top == 0 {
		st.set, st.age, st.rounds, st.rdef = st.set[:0], st.age[:0], st.rounds[:0], 0
		st.fld[lfNewStateCnt] = lexTop1
	}
}

// explored says whether the state was seen before, and records it.
func (s *lexSim) explored(st *lexState) bool {
	b := s.buf[:0]
	val := func(v lval) {
		b = append(b, v.k)
		b = binary.AppendVarint(b, v.n)
	}
	for i := range st.frames {
		f := &st.frames[i]
		b = binary.AppendUvarint(b, uint64(f.m.id))
		b = binary.AppendUvarint(b, uint64(f.pc))
		b = binary.AppendUvarint(b, uint64(len(f.locals)))
		for _, v := range f.locals {
			val(v)
		}
		b = binary.AppendUvarint(b, uint64(len(f.stack)))
		for _, v := range f.stack {
			val(v)
		}
	}
	b = append(b, 0xff)
	for _, v := range st.fld {
		val(v)
	}
	n := len(st.set)
	for n > 0 && st.set[n-1].k == lvTop {
		n--
	}
	b = binary.AppendUvarint(b, uint64(n))
	for i := 0; i < n; i++ {
		val(st.set[i])
		b = append(b, st.age[i])
	}
	n = len(st.rounds)
	for n > 0 && st.rounds[n-1] == st.rdef {
		n--
	}
	b = append(b, st.rdef)
	b = binary.AppendUvarint(b, uint64(n))
	b = append(b, st.rounds[:n]...)
	b = binary.AppendVarint(b, int64(st.chars))
	s.buf = b
	k := sha256.Sum256(b)
	if _, ok := s.seen[k]; ok {
		return true
	}
	s.seen[k] = struct{}{}
	return false
}

// bump is a change of jjround: no entry of jjrounds equals it any more. When it starts
// a round, an entry of jjstateSet that has now seen two is not read again (a precision
// rule).
func (st *lexState) bump(round bool) {
	st.rounds, st.rdef = st.rounds[:0], 1
	// A copy of the old jjround, or of an entry of jjrounds, says nothing about the new one.
	stray := func(v *lval) {
		if v.k == lvCur || v.k == lvOld {
			*v = lexTop1
		}
	}
	for i := range st.frames {
		f := &st.frames[i]
		for j := range f.locals {
			stray(&f.locals[j])
		}
		for j := range f.stack {
			stray(&f.stack[j])
		}
	}
	for i := range st.set {
		stray(&st.set[i])
	}
	if !round {
		return
	}
	for i := range st.set {
		if st.age[i] >= 1 {
			st.set[i] = lexTop1
		} else {
			st.age[i]++
		}
	}
}

func (st *lexState) setStore(i int64, v lval) {
	if i < 0 || i > lexMaxRounds {
		return
	}
	for int64(len(st.set)) <= i {
		st.set = append(st.set, lexTop1)
		st.age = append(st.age, 0)
	}
	st.set[i], st.age[i] = v, 0
}

func (st *lexState) roundsStore(i int64, flag uint8) {
	if i < 0 || i > lexMaxRounds {
		return
	}
	for int64(len(st.rounds)) <= i {
		st.rounds = append(st.rounds, st.rdef)
	}
	st.rounds[i] = flag
}

type lexErr struct{ msg string }

func (e *lexErr) Error() string { return e.msg }

func (s *lexSim) errf(f *lexFrame, format string, args ...any) error {
	in := f.m.insns[f.pc]
	return &lexErr{fmt.Sprintf("%s offset %d (opcode %d): %s", f.m.m.Key(), in.Off, in.Op, fmt.Sprintf(format, args...))}
}

// lexOpaque says whether a value may be handed to code outside the class, or stored
// where the interpreter does not follow it: not the token manager or one of its arrays.
func lexOpaque(v lval) bool {
	switch v.k {
	case lvThis, lvStatic, lvSet, lvRounds, lvNew:
		return false
	}
	return true
}

func lexDescTop(desc string) lval {
	if desc == "J" || desc == "D" {
		return lexTop2
	}
	return lexTop1
}

// throwTo enters every handler that covers the current instruction of a frame, from
// the top frame down: an exception of unknown type may be caught by any of them.
func (s *lexSim) throwTo(st *lexState) {
	for i := len(st.frames) - 1; i >= 0; i-- {
		f := &st.frames[i]
		off := f.m.insns[f.pc].Off
		for _, h := range f.m.m.Handlers {
			if h.Start <= off && off < h.End {
				c := st.clone()
				c.frames = c.frames[:i+1]
				cf := &c.frames[i]
				cf.pc = cf.m.index[h.Target]
				cf.stack = append(cf.stack[:0], lexTop1)
				s.work = append(s.work, c)
			}
		}
	}
}

// run explores every path from a state.
func (s *lexSim) run(st *lexState) error {
	s.work = append(s.work, st)
	for len(s.work) > 0 {
		st := s.work[len(s.work)-1]
		s.work = s.work[:len(s.work)-1]
		for st != nil {
			var err error
			if st, err = s.step(st); err != nil {
				return err
			}
		}
	}
	return nil
}

// step runs one instruction of the top frame. It returns the state to go on with, or
// nil when the path ends; other paths that start here are put on the work list.
func (s *lexSim) step(st *lexState) (*lexState, error) {
	f := &st.frames[len(st.frames)-1]
	lm := f.m
	if (lm.head[f.pc] || st.check) && !s.clinit {
		st.check = false
		s.weaken(st)
		if s.explored(st) {
			return nil, nil
		}
	}
	// The budget is checked on every instruction: a path that never ends must fail too.
	if s.steps++; !s.clinit && (len(s.seen) > lexMaxStates || s.steps > lexMaxSteps) {
		return nil, &lexErr{fmt.Sprintf("the exploration exceeds its budget (%d states, %d steps)", len(s.seen), s.steps)}
	}
	in := lm.insns[f.pc]
	lm.exec[f.pc] = true
	code := lm.m.Code
	op := in.Op
	push := func(v lval) { f.stack = append(f.stack, v) }
	under := false
	pop := func() lval {
		if len(f.stack) == 0 {
			under = true
			return lexTop1
		}
		v := f.stack[len(f.stack)-1]
		f.stack = f.stack[:len(f.stack)-1]
		return v
	}
	load := func(n int, wide bool) error {
		if n >= len(f.locals) {
			return s.errf(f, "local %d out of range", n)
		}
		v := f.locals[n]
		if v.k == lvTop {
			v = lexTop1
			if wide {
				v = lexTop2
			}
		}
		push(v)
		return nil
	}
	store := func(n int) {
		v := pop()
		if v.k == lvNull {
			v = lexTop1
		}
		for len(f.locals) <= n+1 {
			f.locals = append(f.locals, lexTop1)
		}
		f.locals[n] = v
	}
	next := true
	switch {
	case op == 0: // nop
	case op == 1: // aconst_null
		push(lval{lvNull, 0})
	case op >= 2 && op <= 8:
		push(lval{lvInt, int64(op) - 3})
	case op == 9 || op == 10:
		push(lval{lvLong, int64(op) - 9})
	case op == opBipush:
		push(lval{lvInt, int64(int8(code[in.Off+1]))})
	case op == opSipush:
		push(lval{lvInt, int64(int16(binary.BigEndian.Uint16(code[in.Off+1:])))})
	case op == opLdc || op == opLdcW || op == opLdc2W:
		e := lm.m.Class.entry(in.Index)
		switch e.tag {
		case tagInteger:
			push(lval{lvInt, e.n})
		case tagLong:
			push(lval{lvLong, e.n})
		case tagDouble:
			push(lexTop2)
		case tagString, tagClass, tagFloat:
			push(lexTop1)
		default:
			return nil, s.errf(f, "constant with tag %d", e.tag)
		}
	case op == 21 || op == 25:
		if err := load(int(code[in.Off+1]), false); err != nil {
			return nil, err
		}
	case op == 22:
		if err := load(int(code[in.Off+1]), true); err != nil {
			return nil, err
		}
	case op >= 26 && op <= 29, op >= 42 && op <= 45:
		if err := load(int(op-26)%4, false); err != nil {
			return nil, err
		}
	case op >= 30 && op <= 33:
		if err := load(int(op-30), true); err != nil {
			return nil, err
		}
	case op == 54 || op == 55 || op == 58:
		store(int(code[in.Off+1]))
	case op >= 59 && op <= 66, op >= 75 && op <= 78:
		store(int(op-59) % 4)
	case op == 46 || op == 47 || op == 50 || op == 52: // iaload, laload, aaload, caload
		idx, arr := pop(), pop()
		unknown := lexTop1
		if op == 47 {
			unknown = lexTop2
		}
		switch {
		case arr.k == lvStatic && (op == 46 || op == 47) && idx.k == lvInt:
			t := s.tables[arr.n]
			if idx.n < 0 || idx.n >= int64(len(t)) {
				return nil, nil // ArrayIndexOutOfBounds, which no handler of the class catches (lexShape)
			}
			if op == 47 {
				push(lval{lvLong, t[idx.n]})
			} else {
				push(lval{lvInt, t[idx.n]})
			}
		case arr.k == lvStatic && (op == 46 || op == 47) && idx.k == lvChar:
			push(s.expr(lexExpr{op, arr, idx}))
		case arr.k == lvSet && op == 46 && idx.k == lvInt && idx.n >= 0 && idx.n < int64(len(st.set)):
			push(st.set[idx.n])
		case arr.k == lvRounds && op == 46 && idx.k == lvInt && idx.n >= 0:
			flag := st.rdef
			if idx.n < int64(len(st.rounds)) {
				flag = st.rounds[idx.n]
			}
			push([]lval{lexTop1, {lvOld, 0}, {lvCur, 0}}[flag])
		case arr.k == lvNew:
			return nil, s.errf(f, "a load from an array under construction")
		default:
			push(unknown)
		}
	case op == 79 || op == 80 || op == 83 || op == 85: // iastore, lastore, aastore, castore
		v, idx, arr := pop(), pop(), pop()
		switch arr.k {
		case lvSet:
			if !lexOpaque(v) || op != 79 {
				return nil, s.errf(f, "a store of this kind into jjstateSet")
			}
			if idx.k == lvInt {
				st.setStore(idx.n, v)
			} else {
				st.set, st.age = st.set[:0], st.age[:0]
			}
		case lvRounds:
			flag := uint8(2)
			if v.k != lvCur {
				if !lm.rounds {
					return nil, s.errf(f, "a store into jjrounds of a value that is not jjround")
				}
				flag = 1
			}
			if idx.k == lvInt {
				st.roundsStore(idx.n, flag)
			} else {
				st.rounds, st.rdef = st.rounds[:0], 0
			}
		case lvStatic, lvThis:
			return nil, s.errf(f, "a store into a static table")
		case lvNew:
			if !s.clinit || idx.k != lvInt || idx.n < 0 || idx.n >= int64(len(s.fresh[arr.n])) || s.freshUse[arr.n] == 1 {
				return nil, s.errf(f, "a store into a new array that is not a constant element in <clinit>, or into a table already stored")
			}
			if v.k == lvNew {
				return nil, s.errf(f, "an array stored in an array")
			}
			if !lexOpaque(v) {
				return nil, s.errf(f, "the token manager or one of its arrays stored in an array")
			}
			s.fresh[arr.n][idx.n] = v
		default:
			if !lexOpaque(v) || v.k == lvNew {
				return nil, s.errf(f, "the token manager or one of its arrays stored in an array")
			}
		}
	case op == 87: // pop
		pop()
	case op == 88: // pop2
		if lexWidth(s, pop()) == 1 {
			pop()
		}
	case op == 89: // dup
		v := pop()
		if lexWidth(s, v) != 1 {
			return nil, s.errf(f, "dup of a long")
		}
		push(v)
		push(v)
	case op == 90: // dup_x1
		a, b := pop(), pop()
		if lexWidth(s, a) != 1 || lexWidth(s, b) != 1 {
			return nil, s.errf(f, "dup_x1 of a long")
		}
		push(a)
		push(b)
		push(a)
	case op == 92: // dup2
		a := pop()
		if lexWidth(s, a) == 2 {
			push(a)
			push(a)
		} else {
			b := pop()
			if lexWidth(s, b) != 1 {
				return nil, s.errf(f, "dup2 across a long")
			}
			push(b)
			push(a)
			push(b)
			push(a)
		}
	case op == 132: // iinc
		n := int(code[in.Off+1])
		if n >= len(f.locals) {
			return nil, s.errf(f, "local %d out of range", n)
		}
		v := f.locals[n]
		if v.k == lvTop {
			v = lexTop1
		}
		f.locals[n] = s.arith(96, v, lval{lvInt, int64(int8(code[in.Off+2]))})
	case op == 116 || op == 117 || op == 133 || op == 136 || op >= 145 && op <= 147:
		push(s.unary(op, pop()))
	case op == 190: // arraylength
		pop()
		push(lexTop1)
	case op == 192: // checkcast
	case op == 193: // instanceof
		pop()
		push(lexTop1)
	case op == opGoto || op == opGotoW:
		f.pc = lm.index[in.Targets[0]]
		next = false
	case in.IsConditional():
		var yes, no int
		switch {
		case op <= opIfle:
			yes, no = s.branch(st, int(op-opIfeq), pop(), lval{lvInt, 0})
		case op <= opIfIcmple:
			b, a := pop(), pop()
			yes, no = s.branch(st, int(op-opIfIcmpeq), a, b)
		case op == opIfAcmpeq || op == opIfAcmpne:
			pop()
			pop()
			yes, no = st.chars, st.chars
		default: // ifnull, ifnonnull
			yes, no = st.chars, st.chars
			if pop().k == lvNull {
				if op == opIfnull {
					no = -1
				} else {
					yes = -1
				}
			}
		}
		target := lm.index[in.Targets[0]]
		next = false
		switch {
		case yes >= 0 && no >= 0:
			lm.arms[f.pc][0], lm.arms[f.pc][1] = true, true
			c := st.clone()
			c.chars = yes
			c.frames[len(c.frames)-1].pc = target
			c.check = target <= f.pc
			s.work = append(s.work, c)
			st.chars = no
			f.pc++
		case yes >= 0:
			lm.arms[f.pc][1] = true
			st.chars = yes
			f.pc = target
		default:
			lm.arms[f.pc][0] = true
			st.chars = no
			f.pc++
		}
	case in.IsSwitch():
		arms := s.switchArms(st, lm, f.pc, in, pop())
		pc := f.pc
		next = false
		for i, a := range arms {
			lm.arms[pc][a.pos] = true
			to := st
			if i < len(arms)-1 {
				to = st.clone()
				s.work = append(s.work, to)
			}
			to.chars = a.chars
			to.frames[len(to.frames)-1].pc = lm.index[in.Targets[a.pos]]
		}
	case op >= opIreturn && op <= opReturn:
		var v lval
		if op != opReturn {
			v = pop()
			if !lexOpaque(v) {
				return nil, s.errf(f, "the token manager or one of its arrays returned")
			}
			// The JVM narrows a boolean, byte, char or short on return; a value that
			// is not plainly in range is unknown.
			if _, ret := parseDesc(lm.m.Desc); ret == "Z" && !(v.k == lvInt && (v.n == 0 || v.n == 1)) ||
				(ret == "B" || ret == "C" || ret == "S") && !(v.k == lvInt && v.n >= 0 && v.n < 128) {
				v = lexTop1
			}
		}
		if under {
			return nil, s.errf(f, "stack underflow")
		}
		st.frames = st.frames[:len(st.frames)-1]
		if len(st.frames) == 0 {
			return nil, nil
		}
		f = &st.frames[len(st.frames)-1]
		if op != opReturn {
			f.stack = append(f.stack, v)
		}
		f.pc++
		return st, nil
	case op == opGetstatic || op == opPutstatic || op == opGetfield || op == opPutfield:
		if err := s.field(st, f, in); err != nil {
			return nil, err
		}
	case isInvoke(op) || op == opInvokedyn:
		return s.invoke(st, f, in)
	case op == opNew:
		push(lexTop1)
	case op == 188 || op == 189: // newarray, anewarray
		n := pop()
		if s.clinit && n.k == lvInt && n.n >= 0 && n.n < 1<<20 {
			a := make([]lval, n.n)
			for i := range a {
				a[i] = lval{lvInt, 0}
				if op == 188 && code[in.Off+1] == 11 { // T_LONG
					a[i] = lval{lvLong, 0}
				}
				if op == 189 || op == 188 && code[in.Off+1] != 10 && code[in.Off+1] != 11 {
					a[i] = lexTop1
				}
			}
			s.fresh = append(s.fresh, a)
			s.freshUse = append(s.freshUse, 0)
			push(lval{lvNew, int64(len(s.fresh) - 1)})
		} else {
			push(lexTop1)
		}
	case op == opAthrow:
		pop()
		s.throwTo(st)
		return nil, nil
	default:
		if _, ok := lexBinop(op, 0, 0); !ok {
			return nil, s.errf(f, "an instruction the interpreter does not know")
		}
		b, a := pop(), pop()
		push(s.arith(op, a, b))
	}
	if under {
		return nil, s.errf(f, "stack underflow")
	}
	if next {
		f.pc++
		if f.pc >= len(lm.insns) {
			return nil, s.errf(f, "control runs off the method")
		}
	}
	return st, nil
}

// switchArms lists the arms a switch on v can take, by position in Targets (the first
// position of each target), each with the chars that take it.
func (s *lexSim) switchArms(st *lexState, lm *lexMethod, pc int, in Insn, v lval) []lexArm {
	first := func(p int) int {
		for q := 0; q < p; q++ {
			if in.Targets[q] == in.Targets[p] {
				return q
			}
		}
		return p
	}
	switch v.k {
	case lvInt:
		return []lexArm{{first(lm.sw[pc][int32(v.n)]), st.chars}}
	case lvChar:
		key := lexSwitchKey{lm.id, pc, v, st.chars}
		if a, ok := s.switches[key]; ok {
			return a
		}
		parts := map[int]*lexSet{}
		set := s.sets[st.chars]
		for c := 0; c < 65536; c++ {
			if set[c>>6]&(1<<(c&63)) == 0 {
				continue
			}
			x := s.eval(v, int64(c))
			p := 0
			if x == int64(int32(x)) {
				p = first(lm.sw[pc][int32(x)])
			}
			if parts[p] == nil {
				parts[p] = &lexSet{}
			}
			parts[p][c>>6] |= 1 << (c & 63)
		}
		var out []lexArm
		for p := range in.Targets {
			if parts[p] != nil {
				out = append(out, lexArm{p, s.intern(parts[p])})
			}
		}
		s.switches[key] = out
		return out
	}
	var out []lexArm
	for p := range in.Targets {
		if first(p) == p {
			out = append(out, lexArm{p, st.chars})
		}
	}
	return out
}

// field runs a field instruction.
func (s *lexSim) field(st *lexState, f *lexFrame, in Insn) error {
	ref := f.m.m.Class.memberRef(in.Index)
	own := ref.Class == s.c.Name
	key := ref.Name + ":" + ref.Desc
	pop := func() (lval, error) {
		if len(f.stack) == 0 {
			return lval{}, s.errf(f, "stack underflow")
		}
		v := f.stack[len(f.stack)-1]
		f.stack = f.stack[:len(f.stack)-1]
		return v, nil
	}
	switch in.Op {
	case opGetstatic:
		if t, ok := s.statics[key]; ok && own {
			f.stack = append(f.stack, lval{lvStatic, int64(t)})
			return nil
		}
		if own && s.clinit && (ref.Desc == "[I" || ref.Desc == "[J") {
			return s.errf(f, "<clinit> reads the table %s", ref.Name)
		}
		f.stack = append(f.stack, lexDescTop(ref.Desc))
	case opPutstatic:
		v, err := pop()
		if err != nil {
			return err
		}
		if own && (ref.Desc == "[I" || ref.Desc == "[J") {
			if _, dup := s.statics[key]; !s.clinit || v.k != lvNew || dup || s.freshUse[v.n] != 0 {
				return s.errf(f, "a write of the static table %s that is not its one initialisation in <clinit> with an array of its own", ref.Name)
			}
			s.freshUse[v.n] = 1
			t := make([]int64, len(s.fresh[v.n]))
			for i, e := range s.fresh[v.n] {
				if !lexConst(e) {
					return s.errf(f, "the static table %s has an element that is not a constant", ref.Name)
				}
				t[i] = e.n
			}
			s.tables = append(s.tables, t)
			s.statics[key] = len(s.tables) - 1
			return nil
		}
		if v.k == lvNew && s.freshUse[v.n] != 1 {
			s.freshUse[v.n] = 2
		} else if !lexOpaque(v) {
			return s.errf(f, "the token manager or one of its arrays stored in a static field")
		}
	case opGetfield:
		recv, err := pop()
		if err != nil {
			return err
		}
		if own != (recv.k == lvThis) || !own && !lexOpaque(recv) {
			return s.errf(f, "field %s.%s read on a receiver the interpreter cannot tell from this", ref.Class, ref.Name)
		}
		v := lexDescTop(ref.Desc)
		if own {
			if i, ok := lexFields[key]; ok {
				v = st.fld[i]
				if v.k == lvTop {
					v = lexTop1
				}
			}
			switch key {
			case "jjround:I":
				v = lval{lvCur, 0}
			case "jjstateSet:[I":
				v = lval{lvSet, 0}
			case "jjrounds:[I":
				v = lval{lvRounds, 0}
			}
		}
		f.stack = append(f.stack, v)
	case opPutfield:
		v, err := pop()
		if err != nil {
			return err
		}
		recv, err := pop()
		if err != nil {
			return err
		}
		if own != (recv.k == lvThis) || !own && !lexOpaque(recv) {
			return s.errf(f, "field %s.%s written on a receiver the interpreter cannot tell from this", ref.Class, ref.Name)
		}
		if !lexOpaque(v) {
			return s.errf(f, "the token manager or one of its arrays stored in a field")
		}
		if !own {
			return nil
		}
		switch key {
		case "jjround:I":
			st.bump(!f.m.rounds)
		case "jjstateSet:[I", "jjrounds:[I":
			return s.errf(f, "a write of the field %s", ref.Name)
		case "curLexState:I", "defaultLexState:I":
			if v.k != lvInt || v.n < 0 || v.n >= int64(s.states) {
				return s.errf(f, "a write to %s of a value not known to be a lexical state", ref.Name)
			}
		}
		if i, ok := lexFields[key]; ok {
			if v.k == lvCur || v.k == lvOld {
				v = lexTop1
			}
			// The JVM narrows an int stored in a char field. javac narrows before the
			// store, so this only matters for other bytecode: a value that is not
			// the character read, or a constant, is unknown afterwards.
			switch {
			case ref.Desc == "I" || ref.Desc[0] == 'L' || v.k == lvTop:
			case ref.Desc == "C" && v.k == lvInt:
				v.n &= 0xffff
			case ref.Desc == "C" && v == lval{lvChar, 0}:
			default:
				v = lexTop1
			}
			st.fld[i] = v
		}
	}
	return nil
}

// invoke runs a call: a method of the class is entered, any other is a black box.
func (s *lexSim) invoke(st *lexState, f *lexFrame, in Insn) (*lexState, error) {
	c := f.m.m.Class
	var ref MemberRef
	if in.Op == opInvokedyn {
		nt := c.entry(c.entry(in.Index).b)
		ref = MemberRef{Name: c.utf(nt.a), Desc: c.utf(nt.b)}
	} else {
		ref = c.memberRef(in.Index)
	}
	types, ret := parseDesc(ref.Desc)
	n := len(types)
	if in.Op != opInvokestat && in.Op != opInvokedyn {
		n++
	}
	if len(f.stack) < n {
		return nil, s.errf(f, "stack underflow")
	}
	args := append([]lval(nil), f.stack[len(f.stack)-n:]...)
	f.stack = f.stack[:len(f.stack)-n]
	own := in.Op != opInvokedyn && ref.Class == s.c.Name
	if s.clinit {
		return nil, s.errf(f, "<clinit> calls %s.%s", ref.Class, ref.Name)
	}
	if !own {
		for _, a := range args {
			if !lexOpaque(a) {
				return nil, s.errf(f, "the token manager or one of its arrays passed to %s.%s", ref.Class, ref.Name)
			}
		}
		if in.Op != opInvokedyn {
			s.callees[ref.Class] = true
		}
		s.throwTo(st)
		switch ret {
		case "V":
		case "C":
			f.stack = append(f.stack, s.newChar(st))
		default:
			f.stack = append(f.stack, lexDescTop(ret))
		}
		f.pc++
		return st, nil
	}
	m := s.c.MethodBy[ref.Name+":"+ref.Desc]
	if m == nil || len(m.Code) == 0 || m.Name == "<init>" || m.Name == "<clinit>" {
		return nil, s.errf(f, "a call of %s.%s, which is not a method of the class with code", ref.Class, ref.Name)
	}
	if m.IsStatic() != (in.Op == opInvokestat) {
		return nil, s.errf(f, "a call of %s with the wrong kind of invoke", m.Key())
	}
	for i, a := range args {
		if this := i == 0 && !m.IsStatic(); this != (a.k == lvThis) || !this && !lexOpaque(a) {
			return nil, s.errf(f, "a call of %s whose receiver is not provably this, or that passes this or one of its arrays", m.Key())
		}
	}
	lm, err := s.method(m)
	if err != nil {
		return nil, err
	}
	var locals []lval
	for _, a := range args {
		locals = append(locals, a)
		if lexWidth(s, a) == 2 {
			locals = append(locals, lexTop1)
		}
	}
	if lm.widenCurPos && len(locals) > 2 {
		locals[2] = lexTop1
	}
	callee := lexFrame{m: lm, locals: locals, stack: make([]lval, 0, 8)}
	// A call whose value is returned at once, outside every handler, needs no frame.
	tail := false
	if f.pc+1 < len(f.m.insns) {
		r := f.m.insns[f.pc+1].Op
		// The same return type: a caller that returns a narrower one narrows the value.
		_, own := parseDesc(f.m.m.Desc)
		tail = own == ret && (r == opReturn && ret == "V" || r >= opIreturn && r < opReturn && ret != "V")
		for _, h := range f.m.m.Handlers {
			if h.Start <= in.Off && in.Off < h.End {
				tail = false
			}
		}
	}
	if tail {
		st.frames[len(st.frames)-1] = callee
	} else {
		if len(st.frames) >= lexMaxDepth {
			return nil, s.errf(f, "calls nest deeper than %d", lexMaxDepth)
		}
		st.frames = append(st.frames, callee)
	}
	return st, nil
}

// runClinit reads the static tables: <clinit> must run as one path of constant stores.
func (s *lexSim) runClinit() error {
	m := s.c.MethodBy["<clinit>:()V"]
	if m == nil {
		return nil
	}
	lm, err := s.method(m)
	if err != nil {
		return err
	}
	s.clinit = true
	defer func() { s.clinit = false }()
	st := &lexState{frames: []lexFrame{{m: lm}}}
	for st != nil {
		if st, err = s.step(st); err != nil {
			return err
		}
		if len(s.work) > 0 {
			return &lexErr{"<clinit> branches on a value that is not a constant"}
		}
		if s.steps > 10_000_000 {
			return &lexErr{"<clinit> does not end"}
		}
	}
	return nil
}

// runEntry explores the entry method from every lexical state, with nothing else known.
func (s *lexSim) runEntry(m *Method) error {
	lm, err := s.method(m)
	if err != nil {
		return err
	}
	if m.IsStatic() {
		return &lexErr{m.Key() + " is static"}
	}
	for k := 0; k < s.states; k++ {
		st := &lexState{frames: []lexFrame{{m: lm, locals: []lval{{lvThis, 0}}}}}
		for i := range st.fld {
			st.fld[i] = lexTop1
		}
		st.fld[lfLexState] = lval{lvInt, int64(k)}
		if err := s.run(st); err != nil {
			return err
		}
	}
	return nil
}
