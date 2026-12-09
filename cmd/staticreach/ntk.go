// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"sort"
	"strings"
)

// The ntk-recompute adapter (docs/adapters/ntk-recompute.md).
//
// A JavaCC parser reads the kind of the next token through a memo:
//
//	switch ((jj_ntk==-1)?jj_ntk():jj_ntk)
//
// The adapter matches that ternary by shape, and its rewrite always recomputes:
// jj_ntk() runs at every site. It excludes both arms of each matched ternary.
//
// The rewrite is equivalent when this holds wherever the memo is read:
//
//	INV  jj_ntk != -1  implies  token.next != null and jj_ntk == token.next.kind
//
// Under INV a set memo makes jj_ntk() take its non-null arm: it fetches no token, and
// writes the value jj_ntk already holds. It also assigns jj_nt, which nothing reads
// but jj_ntk() itself (checked). The precondition proves INV at every read by a
// forward dataflow over the parser class with three facts about the memo:
//
//	U  jj_ntk == -1
//	S  jj_ntk != -1 and INV holds
//	B  jj_ntk != -1 and INV may be broken
//
// jj_ntk() gives S. Writing the constant -1 to jj_ntk gives U. A write to Token.kind,
// Token.next or the parser's token field turns S into B, unless it is a null-guarded
// append (see guarded). The proof is that no read of jj_ntk is reached with B. Calls
// inside the parser class use method summaries per entry fact; an exception handler
// starts with every fact an instruction it covers could throw with.
//
// The facts are about one parser, this. So the memo and the methods of the parser
// class may only be used on this (thisCall): the class creates no other parser, and a
// read, a clear or a call whose receiver is not provably this fails the check. The
// constructors are checked the same way, entered with B: the fields of a parser under
// construction satisfy nothing.
//
// What the check assumes and does not prove (also in the adapter's doc):
//
//	A1  the parser is entered from outside only by its constructors and by the entry
//	    method, once per constructed parser, on one thread;
//	A2  the token manager keeps JavaCC special tokens apart: a value stored in or read
//	    from Token.specialToken is never the parser's current or next token;
//	A3  no reflection or native code writes the fields named here or reads jj_nt.

const (
	ntkU uint8 = 1 << iota
	ntkS
	ntkB
)

func ntkFacts(s uint8) string {
	var b strings.Builder
	for i, c := range "USB" {
		if s&(1<<i) != 0 {
			b.WriteRune(c)
		}
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

// What an instruction of the parser class does to the memo fact.
const (
	nkPlain   uint8 = iota // nothing
	nkClear                // aload_0; iconst_m1; putfield jj_ntk
	nkRead                 // getfield jj_ntk
	nkWrite                // a write to Token.kind, Token.next or the token field
	nkGuarded              // a null-guarded append: no effect on INV
	nkNtk                  // a call of jj_ntk()
	nkCall                 // a call of another method of the parser class
	nkBad                  // something the check does not model
)

// Opcodes this file names beyond bytecode.go's.
const (
	opAload   = 25
	opAload0  = 42
	opAload3  = 45
	opAstore  = 58
	opAstore0 = 75
	opAstore3 = 78
	opPop     = 87
	opDup     = 89
	opDupX1   = 90
	opNop     = 0
)

// ntkNoThrow says that an opcode cannot raise an exception: constants, local loads and
// stores, stack shuffles, arithmetic other than integer division, conversions,
// comparisons, jumps and returns.
func ntkNoThrow(op uint8) bool {
	switch {
	case op <= 17, op >= 21 && op <= 45, op >= 54 && op <= 78, op >= 87 && op <= 107,
		op == 110, op == 111, op == 114, op == 115, op >= 116 && op <= 167,
		op == opTableswi, op == opLookupswi, op >= opIreturn && op <= opReturn,
		op == opIfnull, op == opIfnonnull, op == opGotoW:
		return true
	}
	return false
}

// ntkMethod is one method of the parser class, classified.
type ntkMethod struct {
	m       *Method
	insns   []Insn
	index   map[int]int  // offset to instruction index
	targets map[int]int  // offset to the number of jumps and handlers that enter it
	kind    []uint8      // nk* per instruction
	callee  []*ntkMethod // for nkCall
	note    []string     // for nkBad, and the field for nkWrite and nkGuarded
}

// ntkSite is one matched ternary: Index is its first instruction (aload_0), and the
// conditional is at Index+3.
type ntkSite struct {
	M     *Method
	Index int
	Off   int
}

// ntkCheck is the adapter's work on one build.
type ntkCheck struct {
	w        *World
	c        *Class // the parser
	tokenCls string // the class of the parser's token field
	entry    *ntkMethod
	methods  map[*Method]*ntkMethod
	order    []*ntkMethod
	ntk      *Method // jj_ntk()I
	sum      map[ntkCtx][2]uint8
	ctxs     []ntkCtx
	problems []string
}

type ntkCtx struct {
	m  *ntkMethod
	in uint8
}

func (p *ntkCheck) failf(format string, args ...any) {
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

func aloadIndex(m *Method, in Insn) int {
	switch {
	case in.Op == opAload:
		return int(m.Code[in.Off+1])
	case in.Op >= opAload0 && in.Op <= opAload3:
		return int(in.Op - opAload0)
	}
	return -1
}

func astoreIndex(m *Method, in Insn) int {
	switch {
	case in.Op == opAstore:
		return int(m.Code[in.Off+1])
	case in.Op >= opAstore0 && in.Op <= opAstore3:
		return int(in.Op - opAstore0)
	}
	return -1
}

// jumpTargets counts, per offset, the jumps, switch arms and handlers that enter it.
func jumpTargets(m *Method, insns []Insn) map[int]int {
	t := map[int]int{}
	for _, in := range insns {
		seen := map[int]bool{}
		for _, off := range in.Targets {
			if !seen[off] {
				seen[off] = true
				t[off]++
			}
		}
	}
	for _, h := range m.Handlers {
		t[h.Target]++
	}
	return t
}

// isField says that a field instruction names this field of this class, by name and
// descriptor.
func isField(c *Class, in Insn, class, name, desc string) bool {
	if in.Op < opGetstatic || in.Op > opPutfield {
		return false
	}
	r := c.memberRef(in.Index)
	return r.Class == class && r.Name == name && r.Desc == desc
}

// ntkSitesOf finds the ternary in one method, by shape:
//
//	aload_0; getfield jj_ntk; iconst_m1; if_icmpne L; aload_0; invoke jj_ntk()I; goto M;
//	L: aload_0; getfield jj_ntk; M:
//
// with nothing but the conditional entering L, nothing entering the instructions
// between, and no exception range that starts or ends inside (the rewrite moves the
// call within the site). The stock units are the two arms of the if_icmpne.
func ntkSitesOf(m *Method) ([]ntkSite, error) {
	insns, err := m.Decode()
	if err != nil {
		return nil, err
	}
	c := m.Class
	targets := jumpTargets(m, insns)
	memo := func(in Insn) bool { return in.Op == opGetfield && isField(c, in, c.Name, "jj_ntk", "I") }
	var out []ntkSite
	for i := 0; i+9 < len(insns); i++ {
		s := insns[i : i+10]
		if s[0].Op != opAload0 || !memo(s[1]) || s[2].Op != opIconstM1 || s[3].Op != opIfIcmpne ||
			s[4].Op != opAload0 || (s[5].Op != opInvokespec && s[5].Op != opInvokevirt) || s[6].Op != opGoto ||
			s[7].Op != opAload0 || !memo(s[8]) {
			continue
		}
		if r := c.memberRef(s[5].Index); r.Class != c.Name || r.Name != "jj_ntk" || r.Desc != "()I" {
			continue
		}
		if s[3].Targets[0] != s[7].Off || s[6].Targets[0] != s[9].Off || targets[s[7].Off] != 1 {
			continue
		}
		inside := false
		for _, x := range append(append([]Insn(nil), s[1:7]...), s[8]) {
			inside = inside || targets[x.Off] != 0
		}
		for _, h := range m.Handlers {
			for _, edge := range []int{h.Start, h.End} {
				inside = inside || edge > s[0].Off && edge < s[9].Off
			}
		}
		if inside {
			continue
		}
		out = append(out, ntkSite{M: m, Index: i, Off: s[0].Off})
	}
	return out, nil
}

// ntkBody is jj_ntk() as JavaCC writes it and javac compiles it. The check models the
// method by this text, so anything else fails the precondition.
var ntkBody = []string{
	"aload_0", "aload_0", "getfield P.token", "getfield T.next", "dup_x1", "putfield P.jj_nt", "ifnonnull +13",
	"aload_0", "aload_0", "getfield P.token", "aload_0", "getfield P.token_source", "invokevirtual getNextToken", "dup_x1",
	"putfield T.next", "getfield T.kind", "dup_x1", "putfield P.jj_ntk", "ireturn",
	"aload_0", "aload_0", "getfield P.jj_nt", "getfield T.kind", "dup_x1", "putfield P.jj_ntk", "ireturn",
}

// checkNtkBody compares jj_ntk() with ntkBody.
func (p *ntkCheck) checkNtkBody() {
	insns, err := p.ntk.Decode()
	if err != nil {
		p.failf("%v", err)
		return
	}
	var got []string
	for i, in := range insns {
		switch {
		case in.Op == opAload0:
			got = append(got, "aload_0")
		case in.Op == opDupX1:
			got = append(got, "dup_x1")
		case in.Op == opIreturn:
			got = append(got, "ireturn")
		case in.Op == opIfnonnull:
			got = append(got, fmt.Sprintf("ifnonnull %+d", p.indexOf(insns, in.Targets[0])-i))
		case in.Op == opGetfield || in.Op == opPutfield:
			r := p.c.memberRef(in.Index)
			owner := map[string]string{p.c.Name: "P", p.tokenCls: "T"}[r.Class]
			text := map[uint8]string{opGetfield: "getfield ", opPutfield: "putfield "}[in.Op] + owner + "." + r.Name
			// The fields the check reasons about must be the ones of that type.
			if want, ok := map[string]string{"token": p.tokenDesc(), "jj_nt": p.tokenDesc(), "next": p.tokenDesc(), "kind": "I", "jj_ntk": "I"}[r.Name]; ok && r.Desc != want {
				text += ":" + r.Desc
			}
			got = append(got, text)
		case in.Op == opInvokevirt:
			got = append(got, "invokevirtual "+p.c.memberRef(in.Index).Name)
		default:
			got = append(got, fmt.Sprintf("opcode %d", in.Op))
		}
	}
	if strings.Join(got, "; ") != strings.Join(ntkBody, "; ") || len(p.ntk.Handlers) != 0 {
		p.failf("jj_ntk() is not the JavaCC method the check models: %s", strings.Join(got, "; "))
	}
}

// tokenDesc is the descriptor of a field that holds a token.
func (p *ntkCheck) tokenDesc() string { return "L" + p.tokenCls + ";" }

func (p *ntkCheck) indexOf(insns []Insn, off int) int {
	for i, in := range insns {
		if in.Off == off {
			return i
		}
	}
	return -1
}

// tokenExpr reads a token expression that ends at instruction j: a local (aload N) or
// a field of the parser (aload_0; getfield F). It returns a name for the expression
// and its first instruction, or "".
func (p *ntkCheck) tokenExpr(mi *ntkMethod, j int) (string, int) {
	if j < 0 {
		return "", 0
	}
	in := mi.insns[j]
	if n := aloadIndex(mi.m, in); n > 0 {
		return fmt.Sprintf("local %d", n), j
	}
	if in.Op == opGetfield && j > 0 && mi.insns[j-1].Op == opAload0 {
		if r := p.c.memberRef(in.Index); r.Class == p.c.Name {
			return "field " + r.Name, j - 1
		}
	}
	return "", 0
}

// straight says that control enters instructions i+1..k only from the one before.
func (mi *ntkMethod) straight(i, k int) bool {
	for x := i + 1; x <= k; x++ {
		if mi.targets[mi.insns[x].Off] != 0 {
			return false
		}
	}
	return true
}

// guarded says that the putfield Token.next at instruction k is a null-guarded append:
//
//	if (R.next == null) R.next = <parser field>.getNextToken()
//
// compiled as a null test of R.next whose null arm does nothing but load R, call the
// token manager and store. R is a local or a field of the parser, the same in the test
// and the store. Since R.next is null when it is written, R is not the parser's
// current token while the memo is set (INV says token.next is not null), so the store
// changes neither token.next nor any kind: INV survives. (A2: if the token manager
// itself gave R a next in between, R is a special token, and so again not the token.)
// Nothing may jump into the test after its R is loaded, or the R tested would not be
// the R stored.
func (p *ntkCheck) guarded(mi *ntkMethod, k int) bool {
	ins := mi.insns
	j := k - 1
	if j >= 0 && ins[j].Op == opDupX1 {
		j--
	}
	if j < 2 || ins[j].Op != opInvokevirt || ins[j-1].Op != opGetfield || ins[j-2].Op != opAload0 {
		return false
	}
	call, src := p.c.memberRef(ins[j].Index), p.c.memberRef(ins[j-1].Index)
	if call.Class == p.c.Name || call.Name != "getNextToken" || call.Desc != "()L"+p.tokenCls+";" || src.Class != p.c.Name {
		return false
	}
	recv, start := p.tokenExpr(mi, j-3)
	if recv == "" {
		return false
	}
	first := start
	for first > 0 && ins[first-1].Op == opAload0 {
		first--
	}
	if first == 0 {
		return false
	}
	test := -1
	switch g := ins[first-1]; {
	case g.Op == opIfnonnull && mi.straight(first-1, k):
		// The null arm falls through.
		test = first - 1
	case endsFlow(g.Op) && mi.targets[ins[first].Off] == 1 && mi.straight(first, k):
		// The null arm is the target of the one ifnull that enters here.
		for q, x := range ins {
			if x.Op == opIfnull && x.Targets[0] == ins[first].Off {
				test = q
			}
		}
	}
	if test < 1 || !isField(p.c, ins[test-1], p.tokenCls, "next", p.tokenDesc()) || ins[test-1].Op != opGetfield {
		return false
	}
	tested, tstart := p.tokenExpr(mi, test-2)
	return tested == recv && mi.straight(tstart, test)
}

// thisCall says that the instruction at i, which takes a receiver under `slots`
// argument slots, takes this: the method is an instance method that never stores to
// local 0, the receiver is loaded by aload_0, and from there the arguments are pushed
// in a straight line that nothing jumps into. Anything it cannot follow is false.
func (mi *ntkMethod) thisCall(c *Class, i, slots int) bool {
	if mi.m.IsStatic() {
		return false
	}
	for _, in := range mi.insns {
		if astoreIndex(mi.m, in) == 0 || in.Op == opWide && mi.m.Code[in.Off+1] == opAstore {
			return false
		}
	}
	for j := i - 1; j >= 0; j-- {
		if mi.targets[mi.insns[j+1].Off] != 0 {
			return false
		}
		if slots == 0 {
			return mi.insns[j].Op == opAload0
		}
		pop, push, ok := stackEffect(c, mi.insns[j])
		if !ok || push > slots {
			return false
		}
		slots += pop - push
	}
	return false
}

// stackEffect is how many stack slots an instruction pops and pushes, for the
// instructions javac uses to push arguments; ok is false for the rest.
func stackEffect(c *Class, in Insn) (pop, push int, ok bool) {
	size := func(desc string) int {
		switch desc {
		case "V":
			return 0
		case "J", "D":
			return 2
		}
		return 1
	}
	switch op := in.Op; {
	case op >= 1 && op <= 8, op >= 11 && op <= 13, op == 16, op == 17, op == opLdc, op == opLdcW,
		op == 21, op == 23, op == opAload, op >= 26 && op <= 29, op >= 34 && op <= 37, op >= opAload0 && op <= opAload3, op == opNew:
		// A one-slot constant, a load of a one-slot local, or new.
		return 0, 1, true
	case op == opDup:
		return 1, 2, true
	case op == 96, op == 100:
		// iadd, isub
		return 2, 1, true
	case op == 50:
		// aaload
		return 2, 1, true
	case op == 189, op == 192:
		// anewarray, checkcast
		return 1, 1, true
	case op == 83:
		// aastore
		return 3, 0, true
	case op == opGetstatic:
		return 0, size(c.memberRef(in.Index).Desc), true
	case op == opGetfield:
		return 1, size(c.memberRef(in.Index).Desc), true
	case op == opInvokevirt, op == opInvokespec, op == opInvokestat, op == opInvokeifc:
		args, ret := parseDesc(c.memberRef(in.Index).Desc)
		for _, a := range args {
			pop += size(a)
		}
		if op != opInvokestat {
			pop++
		}
		return pop, size(ret), true
	}
	return 0, 0, false
}

// classify decodes one method of the parser class and says what each instruction does.
func (p *ntkCheck) classify(m *Method) *ntkMethod {
	mi := &ntkMethod{m: m, index: map[int]int{}}
	insns, err := m.Decode()
	if err != nil {
		p.failf("%v", err)
		return mi
	}
	mi.insns, mi.targets = insns, jumpTargets(m, insns)
	mi.kind, mi.callee, mi.note = make([]uint8, len(insns)), make([]*ntkMethod, len(insns)), make([]string, len(insns))
	for i, in := range insns {
		mi.index[in.Off] = i
	}
	return mi
}

func (p *ntkCheck) classifyInsns(mi *ntkMethod) {
	c := p.c
	for i, in := range mi.insns {
		bad := func(why string) { mi.kind[i], mi.note[i] = nkBad, why }
		switch {
		case in.Op == opJsr || in.Op == opJsrW || in.Op == opRet:
			bad("jsr or ret")
		case in.Op == opInvokedyn:
			if ev, err := c.indyEvent(in.Index); err != nil || ev.Kind != EvConcat {
				bad("an invokedynamic other than a string concatenation")
			}
		case in.Op == opPutstatic && c.memberRef(in.Index).Class == p.tokenCls:
			bad("putstatic on the token class")
		case in.Op == opNew && c.className(in.Index) == c.Name:
			bad("the parser class creates a parser")
		case in.Op == opGetfield && isField(c, in, c.Name, "jj_ntk", "I"):
			if mi.thisCall(c, i, 0) {
				mi.kind[i] = nkRead
			} else {
				bad("a read of jj_ntk that is not provably this parser's")
			}
		case in.Op == opPutfield && isField(c, in, c.Name, "jj_ntk", "I"):
			if i >= 1 && mi.insns[i-1].Op == opIconstM1 && mi.thisCall(c, i, 1) {
				mi.kind[i] = nkClear
			} else {
				bad("a write to jj_ntk that is not the constant -1 on this parser")
			}
		case in.Op == opPutfield && isField(c, in, c.Name, "token", p.tokenDesc()):
			mi.kind[i], mi.note[i] = nkWrite, "token"
		case in.Op == opPutfield && (isField(c, in, p.tokenCls, "kind", "I") || isField(c, in, p.tokenCls, "next", p.tokenDesc())):
			mi.kind[i], mi.note[i] = nkWrite, "Token."+c.memberRef(in.Index).Name
			if c.memberRef(in.Index).Name == "next" && p.guarded(mi, i) {
				mi.kind[i] = nkGuarded
			}
		case isInvoke(in.Op):
			r := c.memberRef(in.Index)
			if r.Class != c.Name {
				break
			}
			callee := c.MethodBy[r.Name+":"+r.Desc]
			args, _ := parseDesc(r.Desc)
			slots := len(args)
			for _, a := range args {
				if a == "J" || a == "D" {
					slots++
				}
			}
			switch {
			case callee == nil:
				// Inherited from java.lang.Object.
			case !callee.IsStatic() && !mi.thisCall(c, i, slots):
				bad("a call of the parser method " + callee.Sig() + " whose receiver is not provably this")
			case callee == p.ntk:
				mi.kind[i] = nkNtk
			case len(callee.Code) == 0:
				bad("a call of a parser method without code")
			default:
				mi.kind[i], mi.callee[i] = nkCall, p.methods[callee]
			}
		}
	}
}

// step is the effect of instruction i on the facts s: the facts after it, and the
// facts an exception it raises can leave behind.
func (p *ntkCheck) step(mi *ntkMethod, i int, s uint8) (out, thrown uint8) {
	in := mi.insns[i]
	switch mi.kind[i] {
	case nkClear:
		// The receiver is this, so the store cannot fail.
		return ntkU, 0
	case nkNtk:
		// A token manager error leaves the memo as it was.
		return ntkS, s
	case nkWrite:
		out = s & ntkU
		if s&(ntkS|ntkB) != 0 {
			out |= ntkB
		}
		return out, s
	case nkCall:
		thrown = s
		for _, bit := range []uint8{ntkU, ntkS, ntkB} {
			if s&bit != 0 {
				r := p.summary(ntkCtx{mi.callee[i], bit})
				out |= r[0]
				thrown |= r[1]
			}
		}
		return out, thrown
	}
	if ntkNoThrow(in.Op) {
		return s, 0
	}
	return s, s
}

// summary is what a method does from one entry fact: [facts at return, facts at any
// throw]. An unknown context starts empty and joins the work list.
func (p *ntkCheck) summary(c ntkCtx) [2]uint8 {
	r, ok := p.sum[c]
	if !ok {
		p.sum[c] = r
		p.ctxs = append(p.ctxs, c)
	}
	return r
}

// run propagates the entry fact through one method and returns the facts before each
// instruction and the method's summary.
func (p *ntkCheck) run(c ntkCtx) ([]uint8, [2]uint8) {
	mi := c.m
	before := make([]uint8, len(mi.insns))
	var sum [2]uint8
	if len(mi.insns) == 0 {
		return before, sum
	}
	before[0] = c.in
	work := []int{0}
	join := func(i int, s uint8) {
		if i >= 0 && i < len(before) && before[i]|s != before[i] {
			before[i] |= s
			work = append(work, i)
		}
	}
	for len(work) > 0 {
		i := work[len(work)-1]
		work = work[:len(work)-1]
		in := mi.insns[i]
		out, thrown := p.step(mi, i, before[i])
		if in.Op == opAthrow {
			out, thrown = 0, before[i]
		}
		if thrown != 0 {
			sum[1] |= thrown
			for _, h := range mi.m.Handlers {
				if in.Off >= h.Start && in.Off < h.End {
					join(mi.index[h.Target], thrown)
				}
			}
		}
		if in.Op >= opIreturn && in.Op <= opReturn {
			sum[0] |= out
			continue
		}
		for _, t := range in.Targets {
			join(mi.index[t], out)
		}
		if !endsFlow(in.Op) {
			join(i+1, out)
		}
	}
	return before, sum
}

// solve runs the start contexts and every context they reach to a fixed point, and
// returns the facts before each instruction, joined over the contexts.
func (p *ntkCheck) solve(start ...ntkCtx) map[*ntkMethod][]uint8 {
	p.sum, p.ctxs = map[ntkCtx][2]uint8{}, nil
	for _, c := range start {
		p.summary(c)
	}
	p.fixpoint()
	facts := map[*ntkMethod][]uint8{}
	for _, c := range p.ctxs {
		before, _ := p.run(c)
		if facts[c.m] == nil {
			facts[c.m] = make([]uint8, len(before))
		}
		for i, s := range before {
			facts[c.m][i] |= s
		}
	}
	return facts
}

// fixpoint runs every context on the work list, and those they call, until no summary
// changes. Summaries only grow, so it ends.
func (p *ntkCheck) fixpoint() {
	for changed := true; changed; {
		changed = false
		for i := 0; i < len(p.ctxs); i++ {
			c := p.ctxs[i]
			n := len(p.ctxs)
			if _, s := p.run(c); s != p.sum[c] || n != len(p.ctxs) {
				p.sum[c] = s
				changed = true
			}
		}
	}
}

// eventful marks the methods of the parser class that can touch the memo or what INV
// names, themselves or through a call inside the class.
func (p *ntkCheck) eventful() map[*ntkMethod]bool {
	ev := map[*ntkMethod]bool{}
	for changed := true; changed; {
		changed = false
		for _, mi := range p.order {
			if ev[mi] {
				continue
			}
			for i, k := range mi.kind {
				if k == nkCall && ev[mi.callee[i]] || k != nkPlain && k != nkCall && k != nkGuarded {
					ev[mi] = true
					changed = true
					break
				}
			}
		}
	}
	return ev
}

// checkOutside holds every other class of the build to what the dataflow assumes of
// it: nothing outside the parser class writes its fields, reads jj_nt or calls its
// eventful methods other than the constructors and the entry; no class holds a method
// handle to such a method or to a field of the parser or the token; and the only
// writes to Token.kind and Token.next outside the parser are on a token just created
// (fresh) or on a special token (A2). It returns how many writes each rule excuses.
func (p *ntkCheck) checkOutside(ev map[*ntkMethod]bool) (fresh, special int) {
	// A parser method that an interface or java.lang.Object declares can be called
	// from anywhere: it must be the entry or leave the memo alone.
	for _, name := range p.w.Ancestors(p.c) {
		k, err := p.w.Class(name)
		if name == p.c.Name || err != nil {
			continue
		}
		for sig := range k.MethodBy {
			if m := p.c.MethodBy[sig]; m != nil && m.Name != "<init>" && p.methods[m] != p.entry && ev[p.methods[m]] {
				p.failf("%s is declared by %s and touches the memo, but is not the entry", m.Key(), name)
			}
		}
	}
	for _, name := range p.w.AppNames {
		k := p.w.Classes[name]
		if k.Super == p.c.Name || k.Super == p.tokenCls {
			p.failf("%s extends %s", k.Name, k.Super)
		}
		// A method handle is a call or a field access from somewhere the check cannot
		// see: a method reference, or a constant made by hand.
		for _, e := range k.cp {
			if e.tag != tagMethodHandle {
				continue
			}
			r := k.memberRef(e.b)
			callee := p.c.MethodBy[r.Name+":"+r.Desc]
			switch {
			case r.Class != p.c.Name && r.Class != p.tokenCls:
			case e.a <= refPutStatic:
				p.failf("%s holds a method handle to the field %s.%s", k.Name, r.Class, r.Name)
			case r.Class == p.c.Name && callee != nil && ev[p.methods[callee]] && (k == p.c || callee.Name != "<init>" && p.methods[callee] != p.entry):
				p.failf("%s holds a method handle to %s, which touches the memo", k.Name, callee.Key())
			}
		}
		for _, m := range k.Methods {
			insns, err := m.Decode()
			if err != nil {
				p.failf("%v", err)
				continue
			}
			var targets map[int]int
			for i, in := range insns {
				switch {
				case in.Op == opGetfield && isField(k, in, p.c.Name, "jj_nt", p.tokenDesc()) && m != p.ntk:
					p.failf("%s reads jj_nt", m.Key())
				case k == p.c:
				case (in.Op == opPutfield || in.Op == opPutstatic) && k.memberRef(in.Index).Class == p.c.Name:
					p.failf("%s writes the parser's field %s", m.Key(), k.memberRef(in.Index).Name)
				case isInvoke(in.Op) && k.memberRef(in.Index).Class == p.c.Name:
					r := k.memberRef(in.Index)
					if callee := p.c.MethodBy[r.Name+":"+r.Desc]; callee != nil && callee.Name != "<init>" && p.methods[callee] != p.entry && ev[p.methods[callee]] {
						p.failf("%s calls %s, which touches the memo and is not the entry", m.Key(), callee.Key())
					}
				case in.Op == opPutstatic && k.memberRef(in.Index).Class == p.tokenCls:
					p.failf("%s: putstatic on the token class", m.Key())
				case in.Op == opPutfield && (isField(k, in, p.tokenCls, "kind", "I") || isField(k, in, p.tokenCls, "next", p.tokenDesc())):
					if targets == nil {
						targets = jumpTargets(m, insns)
					}
					switch {
					case p.freshWrite(m, insns, targets, i):
						fresh++
					case p.specialWrite(m, insns, targets, i):
						special++
					default:
						p.failf("%s ordinal %d writes Token.%s on a token that is neither fresh nor special", m.Key(), i, k.memberRef(in.Index).Name)
					}
				}
			}
		}
	}
	return fresh, special
}

// freshWrite says that the write at instruction k is the first use of a token made
// just before it, so no other code has seen the token yet:
//
//	invokestatic Token.newToken; astore N; aload N; aload_0; getfield F; putfield
//
// with newToken doing nothing but return new Token().
func (p *ntkCheck) freshWrite(m *Method, ins []Insn, targets map[int]int, k int) bool {
	if k < 5 || ins[k-1].Op != opGetfield || ins[k-2].Op != opAload0 || m.IsStatic() {
		return false
	}
	n := aloadIndex(m, ins[k-3])
	if n < 1 || astoreIndex(m, ins[k-4]) != n || ins[k-5].Op != opInvokestat {
		return false
	}
	if !noTargets(ins, targets, k-4, k) {
		return false
	}
	r := m.Class.memberRef(ins[k-5].Index)
	tok, err := p.w.Class(p.tokenCls)
	if err != nil || r.Class != p.tokenCls {
		return false
	}
	return p.onlyOpcodes(tok.MethodBy[r.Name+":"+r.Desc], map[uint8]bool{opNew: true, opDup: true, opInvokespec: true, 176: true,
		opTableswi: true, opLookupswi: true, 21: true, 26: true}, p.tokenCls+".<init>:()V") &&
		p.onlyOpcodes(tok.MethodBy["<init>:()V"], map[uint8]bool{opAload0: true, opInvokespec: true, opReturn: true}, "java/lang/Object.<init>:()V")
}

// onlyOpcodes says that a method uses only these opcodes and that every call it makes
// is to the one named method.
func (p *ntkCheck) onlyOpcodes(m *Method, ops map[uint8]bool, call string) bool {
	if m == nil || len(m.Handlers) != 0 {
		return false
	}
	insns, err := m.Decode()
	if err != nil || len(insns) == 0 {
		return false
	}
	for _, in := range insns {
		if !ops[in.Op] {
			return false
		}
		if isInvoke(in.Op) {
			if r := m.Class.memberRef(in.Index); r.Class+"."+r.Name+":"+r.Desc != call {
				return false
			}
		}
		if in.Op == opNew && m.Class.className(in.Index) != p.tokenCls {
			return false
		}
	}
	return true
}

// specialWrite says that the write at instruction k is to a special token by shape
// (assumption A2 is that such a token is never the parser's current or next token).
// The receiver is a local L, the value another local, and either every store to L that
// reaches the write takes its value from a Token.specialToken field (a walk of the
// special chain), or the value of L was stored into a Token.specialToken field just
// before, with nothing in between (the token manager's special-token cursor):
//
//	aload L; putfield Token.specialToken; aload L; aload V; [dup_x1]; putfield
func (p *ntkCheck) specialWrite(m *Method, ins []Insn, targets map[int]int, k int) bool {
	j := k - 1
	if j >= 0 && ins[j].Op == opDupX1 {
		j--
	}
	if j < 1 || aloadIndex(m, ins[j]) < 0 || !noTargets(ins, targets, j, k) {
		return false
	}
	l := aloadIndex(m, ins[j-1])
	if l < 0 {
		return false
	}
	isSpecial := func(in Insn) bool { return isField(m.Class, in, p.tokenCls, "specialToken", p.tokenDesc()) }
	for _, in := range ins {
		if in.Op == opWide {
			return false
		}
	}
	if j >= 3 && ins[j-2].Op == opPutfield && isSpecial(ins[j-2]) && aloadIndex(m, ins[j-3]) == l && noTargets(ins, targets, j-2, k) {
		return true
	}
	stores, entry := reachingStores(m, ins, l, j-1)
	for _, i := range stores {
		if i == 0 || ins[i-1].Op != opGetfield || !isSpecial(ins[i-1]) || targets[ins[i].Off] != 0 {
			return false
		}
	}
	return len(stores) > 0 && !entry
}

// noTargets says that nothing jumps to instructions i..k.
func noTargets(ins []Insn, targets map[int]int, i, k int) bool {
	for x := i; x <= k; x++ {
		if targets[ins[x].Off] != 0 {
			return false
		}
	}
	return true
}

// reachingStores lists the stores to local l whose value can be the one instruction
// `at` loads, and says whether the value the method started with can be. Exception
// edges count: a handler can be entered from any instruction it covers.
func reachingStores(m *Method, ins []Insn, l, at int) (stores []int, entry bool) {
	index := map[int]int{}
	for i, in := range ins {
		index[in.Off] = i
	}
	next := func(i int) []int {
		in := ins[i]
		var out []int
		for _, t := range in.Targets {
			out = append(out, index[t])
		}
		if !endsFlow(in.Op) && i+1 < len(ins) {
			out = append(out, i+1)
		}
		for _, h := range m.Handlers {
			if in.Off >= h.Start && in.Off < h.End {
				out = append(out, index[h.Target])
			}
		}
		return out
	}
	// reaches walks forward from instruction i and stops at every store to l.
	reaches := func(i int) bool {
		seen := map[int]bool{}
		work := []int{i}
		for len(work) > 0 {
			x := work[len(work)-1]
			work = work[:len(work)-1]
			if seen[x] {
				continue
			}
			seen[x] = true
			if x == at {
				return true
			}
			if astoreIndex(m, ins[x]) == l {
				continue
			}
			work = append(work, next(x)...)
		}
		return false
	}
	for i, in := range ins {
		if astoreIndex(m, in) != l {
			continue
		}
		for _, n := range next(i) {
			if reaches(n) {
				stores = append(stores, i)
				break
			}
		}
	}
	return stores, reaches(0)
}

// newNtkCheck sets up the check for a parser class and its entry method.
func newNtkCheck(w *World, d *AdapterDef) (*ntkCheck, error) {
	c, ok := w.Classes[d.Args["parser"]]
	if !ok || !c.App {
		return nil, nil
	}
	p := &ntkCheck{w: w, c: c, methods: map[*Method]*ntkMethod{}}
	p.ntk = c.MethodBy["jj_ntk:()I"]
	for _, f := range c.Fields {
		if f.Name == "token" {
			p.tokenCls = descClass(f.Desc)
		}
	}
	if p.ntk == nil || p.tokenCls == "" || c.FieldBy["jj_ntk:I"] == nil {
		return nil, nil
	}
	for _, m := range c.Methods {
		if len(m.Code) > 0 && m != p.ntk {
			mi := p.classify(m)
			p.methods[m] = mi
			p.order = append(p.order, mi)
		}
	}
	for _, mi := range p.order {
		p.classifyInsns(mi)
	}
	if e := c.MethodBy[d.Args["entry"]]; e != nil {
		p.entry = p.methods[e]
	}
	return p, nil
}

// matchNtkRecompute is the adapter: the sites, the precondition and the rewrite.
func matchNtkRecompute(w *World, d *AdapterDef) (*AdapterMatch, error) {
	if d.Args["parser"] == "" || d.Args["entry"] == "" {
		return nil, fmt.Errorf("needs parser=<class> and entry=<name:descriptor>")
	}
	p, err := newNtkCheck(w, d)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return &AdapterMatch{Status: adapterNoMatch, Reason: "no JavaCC parser class " + d.Args["parser"] + " (jj_ntk field, jj_ntk() and token field)"}, nil
	}
	out := &AdapterMatch{Status: adapterApplied}
	var sites []ntkSite
	for _, m := range p.c.Methods {
		s, err := ntkSitesOf(m)
		if err != nil {
			return nil, err
		}
		sites = append(sites, s...)
	}
	out.Sites = len(sites)
	if len(sites) == 0 {
		out.Status, out.Reason = adapterNoMatch, "no jj_ntk ternary in "+p.c.Name
		return out, nil
	}
	for _, s := range sites {
		out.Units = append(out.Units, AdapterUnit{Method: s.M, Ordinal: s.Index + 3, Arm: -1})
	}

	// The precondition.
	p.checkNtkBody()
	if p.entry == nil {
		p.failf("no entry method %s.%s", p.c.Name, d.Args["entry"])
	}
	for _, mi := range p.order {
		for i, k := range mi.kind {
			if k == nkBad {
				p.failf("%s ordinal %d: %s", mi.m.Key(), i, mi.note[i])
			}
		}
	}
	// A1 starts from a constructed parser: every constructor must leave the memo clear,
	// whatever the fields held before it ran, and read the memo only after clearing it.
	if len(p.problems) == 0 {
		var ctors []ntkCtx
		for _, mi := range p.order {
			if mi.m.Name == "<init>" {
				ctors = append(ctors, ntkCtx{mi, ntkB})
			}
		}
		facts := p.solve(ctors...)
		for _, c := range ctors {
			if p.sum[c][0] != ntkU {
				p.failf("%s can return with the memo set", c.m.m.Key())
			}
		}
		for _, mi := range p.order {
			for i, k := range mi.kind {
				if k == nkRead && at(facts[mi], i)&ntkB != 0 {
					p.failf("%s ordinal %d reads jj_ntk in a constructor before the memo is cleared", mi.m.Key(), i)
				}
			}
		}
	}
	proof := map[string]int{"memo_reads": 0, "memo_reads_unproved": 0, "writes_memo_clear": 0, "writes_cleared_before_read": 0,
		"writes_null_guarded": 0, "writes_outside_fresh": 0, "writes_outside_special": 0, "methods_analysed": 0,
		"memo_reads_outside_sites": -2 * len(sites)}
	// Every read of the memo should be one of the two of a matched ternary. One that is
	// not is still checked below, but it is a shape the adapter does not know: counted.
	for _, mi := range p.order {
		for _, in := range mi.insns {
			if in.Op == opGetfield && isField(p.c, in, p.c.Name, "jj_ntk", "I") {
				proof["memo_reads_outside_sites"]++
			}
		}
	}
	if len(p.problems) == 0 {
		facts := p.solve(ntkCtx{p.entry, ntkU})
		proof["writes_outside_fresh"], proof["writes_outside_special"] = p.checkOutside(p.eventful())
		proof["methods_analysed"] = len(facts)
		for _, mi := range p.order {
			f := facts[mi]
			for i, k := range mi.kind {
				where := fmt.Sprintf("%s\t%d", mi.m.Key(), i)
				switch {
				case k == nkGuarded:
					proof["writes_null_guarded"]++
					out.Detail = append(out.Detail, fmt.Sprintf("write\t%s\t%s\tnull-guarded\t%s", where, mi.note[i], ntkFacts(at(f, i))))
				case k == nkWrite && f != nil && f[i] != 0:
					if f[i] == ntkU {
						proof["writes_memo_clear"]++
					} else {
						proof["writes_cleared_before_read"]++
					}
					out.Detail = append(out.Detail, fmt.Sprintf("write\t%s\t%s\t-\t%s", where, mi.note[i], ntkFacts(f[i])))
				case k == nkRead && f != nil && f[i] != 0:
					proof["memo_reads"]++
					if f[i]&ntkB != 0 {
						proof["memo_reads_unproved"]++
						p.failf("%s ordinal %d reads jj_ntk where a token may have changed since the memo was set", mi.m.Key(), i)
					}
				}
			}
		}
		for _, c := range p.ctxs {
			out.Detail = append(out.Detail, fmt.Sprintf("context\t%s\t%s", c.m.m.Key(), ntkFacts(c.in)))
		}
		sort.Strings(out.Detail)
	}
	out.Proof = proof
	if len(p.problems) > 0 {
		sort.Strings(p.problems)
		out.Status = adapterPreconditionFailed
		out.Reason = fmt.Sprintf("%d problems; first: %s", len(p.problems), p.problems[0])
		for _, e := range p.problems {
			out.Detail = append(out.Detail, "problem\t"+e)
		}
		return out, nil
	}
	rw, err := ntkRewrite(p.c, sites)
	if err != nil {
		return nil, err
	}
	out.Rewrite = map[string][]byte{p.c.Name: rw}
	return out, nil
}

func at(f []uint8, i int) uint8 {
	if f == nil {
		return 0
	}
	return f[i]
}

// ntkRewrite is the adapter's rewrite of the parser class: every matched site always
// recomputes. The site's 19 bytes
//
//	aload_0; getfield jj_ntk; iconst_m1; if_icmpne L; aload_0; invoke jj_ntk()I; goto M;
//	L: aload_0; getfield jj_ntk; M:
//
// become, in place,
//
//	aload_0; invoke jj_ntk()I; pop; nop (10 times); L: aload_0; getfield jj_ntk; M:
//
// jj_ntk() stores what it returns in jj_ntk (ntkBody), so reading the field after the
// call is the call's value. The call moves from offset 9 to offset 1 of the site, and
// no exception range starts or ends inside a site (ntkSitesOf), so it is covered as
// before. Nothing outside the 15 bytes changes: every jump target, exception range and
// line number still holds, and so do the stack map frames javac writes, which are at L
// and M. A class with a frame elsewhere inside a site would fail verification, and
// with it the gate.
func ntkRewrite(c *Class, sites []ntkSite) ([]byte, error) {
	out := append([]byte(nil), c.raw...)
	for _, s := range sites {
		insns, err := s.M.Decode()
		if err != nil {
			return nil, err
		}
		x := insns[s.Index : s.Index+10]
		if x[9].Off-x[0].Off != 19 || x[7].Off-x[0].Off != 15 {
			return nil, fmt.Errorf("%s offset %d: the ternary is not 19 bytes", s.M.Key(), s.Off)
		}
		code := out[s.M.CodeOff+s.Off : s.M.CodeOff+s.Off+19]
		call := append([]byte(nil), code[9:12]...)
		code[0] = opAload0
		copy(code[1:4], call)
		code[4] = opPop
		for i := 5; i < 15; i++ {
			code[i] = opNop
		}
	}
	return out, nil
}
