// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"fmt"
	"sort"
)

// The lexer-dead-arms adapter (docs/adapters/lexer-dead-arms.md).
//
// JavaCC's token manager has many branch outcomes that no input can take: arms of the
// NFA switch for a state that is never active with that character, kind tests that an
// earlier arm already decided, bit tests in the literal DFA for literals that cannot
// be alive at that point. lexsim.go explores the token manager's bytecode on every
// input from every lexical state; an outcome no path took is dead. The rewrite removes
// each branch that is left with at most one arm, and the dead cases of each switch.
//
// The claim is about the methods that only the entry (getNextToken) runs. Another public
// method, or one that another class of the build calls, may run at any time between
// two tokens; nothing is claimed in those or in what they call, and lexShape checks
// that they keep the three facts the interpreter starts from.
//
// What the analysis assumes and does not prove (also in the adapter's doc):
//
//	A1  one thread uses a token manager at a time;
//	A2  code outside the class that the token manager calls (the character stream, the
//	    token factory, the error) does not call back into it; checked only as far as
//	    that those classes do not name the token manager, and not for what they call;
//	A3  the build is the world: no other class extends the token manager or touches its
//	    fields, and nothing does by reflection or native code. JavaCC's tables are
//	    public static, so a class outside the build could write them.

// lexProblems collects why the precondition fails.
type lexProblems []string

func (p *lexProblems) failf(format string, args ...any) {
	*p = append(*p, fmt.Sprintf(format, args...))
}

// lexPushInt is the int a constant push instruction pushes.
func lexPushInt(m *Method, in Insn) (int64, bool) {
	switch {
	case in.Op >= opIconstM1 && in.Op <= opIconst5:
		return int64(in.Op) - 3, true
	case in.Op == opBipush:
		return int64(int8(m.Code[in.Off+1])), true
	case in.Op == opSipush:
		return int64(int16(binary.BigEndian.Uint16(m.Code[in.Off+1:]))), true
	case in.Op == opLdc || in.Op == opLdcW:
		if e := m.Class.entry(in.Index); e.tag == tagInteger {
			return e.n, true
		}
	}
	return 0, false
}

func lexOwnField(c *Class, in Insn, name string) bool {
	if in.Op < opGetstatic || in.Op > opPutfield {
		return false
	}
	r := c.memberRef(in.Index)
	return r.Class == c.Name && r.Name+":"+r.Desc == name
}

func lexOwnCall(c *Class, in Insn) *Method {
	if !isInvoke(in.Op) {
		return nil
	}
	r := c.memberRef(in.Index)
	if r.Class != c.Name {
		return nil
	}
	return c.MethodBy[r.Name+":"+r.Desc]
}

// lexSwitchTo matches JavaCC's SwitchTo exactly and returns the number of lexical states:
//
//	iload_1; push N; if_icmpge T; iload_1; ifge OK; T: ... athrow;
//	OK: aload_0; iload_1; putfield curLexState; return
//
// with no branch and no write of the argument between T and OK. What else the block
// between T and OK does is checked with the other entry-side methods (lexShape).
func lexSwitchTo(c *Class) (int, error) {
	m := c.MethodBy["SwitchTo:(I)V"]
	if m == nil || m.IsStatic() {
		return 0, fmt.Errorf("no SwitchTo(int)")
	}
	ins, err := m.Decode()
	n := len(ins)
	if err != nil || n < 10 {
		return 0, fmt.Errorf("SwitchTo is not JavaCC's")
	}
	states, ok := lexPushInt(m, ins[1])
	ok = ok && states >= 1 && states <= 64 && ins[0].Op == 27 && ins[2].Op == opIfIcmpge && ins[2].Targets[0] == ins[5].Off &&
		ins[3].Op == 27 && ins[4].Op == opIfge && ins[4].Targets[0] == ins[n-4].Off &&
		ins[n-5].Op == opAthrow && ins[n-4].Op == opAload0 && ins[n-3].Op == 27 &&
		lexOwnField(c, ins[n-2], "curLexState:I") && ins[n-2].Op == opPutfield && ins[n-1].Op == opReturn && len(m.Handlers) == 0
	for _, in := range ins[5 : n-5] {
		_, def := lexLocal(m, in)
		ok = ok && len(in.Targets) == 0 && def < 0 && in.Op != opWide && !(in.Op >= opIreturn && in.Op <= opReturn) && in.Op != opAthrow
	}
	if !ok {
		return 0, fmt.Errorf("SwitchTo is not JavaCC's range check and store")
	}
	return int(states), nil
}

// lexEntered says that a jump, a switch arm or a handler enters one of the instructions
// from..to: a run so entered is not the straight line its shape was matched as.
func lexEntered(targets map[int]int, ins []Insn, from, to int) bool {
	for i := max(from, 0); i <= to && i < len(ins); i++ {
		if targets[ins[i].Off] > 0 {
			return true
		}
	}
	return false
}

// lexReInitRounds matches JavaCC's ReInitRounds exactly and returns the length of jjrounds:
//
//	jjround = 0x80000001; for (i = K; i-- > 0;) jjrounds[i] = 0x80000000;
func lexReInitRounds(c *Class) (int, error) {
	m := c.MethodBy["ReInitRounds:()V"]
	if m == nil || m.IsStatic() {
		return 0, fmt.Errorf("no ReInitRounds()")
	}
	ins, err := m.Decode()
	if err != nil || len(ins) != 15 || len(m.Handlers) != 0 {
		return 0, fmt.Errorf("ReInitRounds is not JavaCC's")
	}
	c1, ok1 := lexPushInt(m, ins[1])
	k, ok2 := lexPushInt(m, ins[3])
	c2, ok3 := lexPushInt(m, ins[11])
	ok := ok1 && ok2 && ok3 && c1 == -0x7fffffff && c2 == -0x80000000 && k > 0 &&
		ins[0].Op == opAload0 && ins[2].Op == opPutfield && lexOwnField(c, ins[2], "jjround:I") &&
		ins[4].Op == 60 && ins[5].Op == 27 && ins[6].Op == 132 && m.Code[ins[6].Off+1] == 1 && int8(m.Code[ins[6].Off+2]) == -1 &&
		ins[7].Op == opIfle && ins[7].Targets[0] == ins[14].Off &&
		ins[8].Op == opAload0 && ins[9].Op == opGetfield && lexOwnField(c, ins[9], "jjrounds:[I") && ins[10].Op == 27 &&
		ins[12].Op == 79 && ins[13].Op == opGoto && ins[13].Targets[0] == ins[5].Off && ins[14].Op == opReturn
	if !ok {
		return 0, fmt.Errorf("ReInitRounds is not JavaCC's reset of jjround and jjrounds")
	}
	return int(k), nil
}

// lexShape checks what the interpreter takes as given, on the class and on every other
// class of the build. It returns the number of lexical states and the entry-side
// methods: those that may run between two tokens, in which nothing is claimed.
func lexShape(w *World, c *Class, entry *Method) (states int, side map[*Method]bool, p lexProblems) {
	side = map[*Method]bool{}
	if c.Super != "java/lang/Object" {
		p.failf("%s extends %s", c.Name, c.Super)
	}
	for _, f := range []string{"curLexState:I", "defaultLexState:I", "jjnewStateCnt:I", "jjround:I", "jjmatchedPos:I", "jjmatchedKind:I", "curChar:C", "jjrounds:[I", "jjstateSet:[I"} {
		if fd := c.FieldBy[f]; fd == nil || fd.Access&accStatic != 0 {
			p.failf("no instance field %s", f)
		}
	}
	states, err := lexSwitchTo(c)
	if err != nil {
		p.failf("%v", err)
	}
	rounds, err := lexReInitRounds(c)
	if err != nil {
		p.failf("%v", err)
	}
	if rounds > lexMaxRounds {
		p.failf("jjrounds has %d entries; the interpreter tracks at most %d", rounds, lexMaxRounds)
	}
	// No method may run without the build naming the class: through a supertype, or by the JVM.
	// An interface method is implemented by a public one, which is entry-side below, so
	// an interface with methods is refused only to keep that from resting on javac;
	// finalize runs on another thread (A1) and clone copies the fields.
	seenIface := map[string]bool{}
	for ifaces := append([]string(nil), c.Interfaces...); len(ifaces) > 0; {
		name := ifaces[len(ifaces)-1]
		ifaces = ifaces[:len(ifaces)-1]
		if seenIface[name] {
			continue
		}
		seenIface[name] = true
		k := w.Classes[name]
		if k == nil {
			p.failf("%s implements %s, which is not in the build", c.Name, name)
			continue
		}
		for _, m := range k.Methods {
			if m.Name != "<clinit>" {
				p.failf("%s implements %s, which declares the method %s", c.Name, name, m.Name)
			}
		}
		ifaces = append(ifaces, k.Interfaces...)
	}
	for _, key := range []string{"finalize:()V", "clone:()Ljava/lang/Object;", "toString:()Ljava/lang/String;", "hashCode:()I", "equals:(Ljava/lang/Object;)Z"} {
		if c.MethodBy[key] != nil {
			p.failf("%s overrides Object's %s", c.Name, key)
		}
	}
	if len(p) > 0 {
		return states, side, p
	}
	table := func(in Insn) bool {
		if in.Op != opGetstatic && in.Op != opPutstatic {
			return false
		}
		r := c.memberRef(in.Index)
		return r.Class == c.Name && (r.Desc == "[I" || r.Desc == "[J")
	}
	reInit := c.MethodBy["ReInitRounds:()V"]
	for _, m := range c.Methods {
		ins, err := m.Decode()
		if err != nil {
			p.failf("%v", err)
			continue
		}
		for _, h := range m.Handlers {
			if h.Catch != "java/io/IOException" {
				p.failf("%s has a handler for %q; the interpreter knows only handlers of java/io/IOException", m.Key(), h.Catch)
			}
		}
		op := func(i int) uint8 {
			if i < 0 || i >= len(ins) {
				return 255
			}
			return ins[i].Op
		}
		targets := jumpTargets(m, ins)
		for i, in := range ins {
			switch {
			case in.Op == opPutstatic && table(in) && m.Name != "<clinit>":
				p.failf("%s offset %d writes a static table outside <clinit>", m.Key(), in.Off)
			case m == reInit:
			case in.Op == opPutfield && lexOwnField(c, in, "jjround:I"):
				// aload_0; dup; getfield jjround; iconst_1; iadd; dup_x1; putfield jjround;
				// ldc 0x7fffffff; if_icmpne L; aload_0; invoke ReInitRounds; L:
				max, isMax := int64(0), false
				if i+1 < len(ins) {
					max, isMax = lexPushInt(m, ins[i+1])
				}
				if !(op(i-6) == opAload0 && op(i-5) == opDup && op(i-4) == opGetfield && lexOwnField(c, ins[i-4], "jjround:I") &&
					op(i-3) == 4 && op(i-2) == 96 && op(i-1) == opDupX1 && isMax && max == 0x7fffffff &&
					op(i+2) == opIfIcmpne && op(i+3) == opAload0 && i+5 < len(ins) && lexOwnCall(c, ins[i+4]) == reInit &&
					ins[i+2].Targets[0] == ins[i+5].Off && !m.IsStatic()) || lexEntered(targets, ins, i-5, i+4) {
					p.failf("%s offset %d writes jjround, and not as `if (++jjround == 0x7fffffff) ReInitRounds()`", m.Key(), in.Off)
				}
			case in.Op == opGetfield && lexOwnField(c, in, "jjrounds:[I"):
				// jjrounds[x] read, or jjrounds[x] = jjround.
				read := op(i+2) == 46
				write := op(i+2) == opAload0 && op(i+3) == opGetfield && lexOwnField(c, ins[i+3], "jjround:I") && op(i+4) == 79
				if u, _ := lexLocal(m, ins[min(i+1, len(ins)-1)]); op(i-1) != opAload0 || u < 0 || !read && !write || m.IsStatic() {
					p.failf("%s offset %d uses jjrounds other than to read an entry or to store jjround in one", m.Key(), in.Off)
				}
			case in.Op == opPutfield && (lexOwnField(c, in, "jjrounds:[I") || lexOwnField(c, in, "jjstateSet:[I")):
				n, isN := int64(0), false
				if i >= 2 {
					n, isN = lexPushInt(m, ins[i-2])
				}
				if m.Name != "<init>" || op(i-1) != 188 || m.Code[ins[i-1].Off+1] != 10 || !isN || op(i-3) != opAload0 ||
					lexOwnField(c, in, "jjrounds:[I") && n != int64(rounds) || lexEntered(targets, ins, i-2, i) {
					p.failf("%s offset %d writes jjrounds or jjstateSet, and not as a constructor's new int[n]", m.Key(), in.Off)
				}
			}
		}
	}

	// The rest of the build: nothing extends the class, writes its fields, reads its
	// tables or holds a handle to one of its methods; what it calls is entry-side.
	var roots []*Method
	for _, m := range c.Methods {
		if m.Access&accPublic != 0 && m != entry && len(m.Code) > 0 {
			roots = append(roots, m)
		}
	}
	for _, name := range w.AppNames {
		k := w.Classes[name]
		if k == c {
			continue
		}
		if k.Super == c.Name {
			p.failf("%s extends the token manager", k.Name)
		}
		for _, e := range k.cp {
			if e.tag == tagMethodHandle && k.memberRef(e.b).Class == c.Name {
				p.failf("%s holds a method handle into the token manager", k.Name)
			}
		}
		for _, m := range k.Methods {
			ins, err := m.Decode()
			if err != nil {
				p.failf("%v", err)
				continue
			}
			for _, in := range ins {
				switch {
				case in.Op >= opGetstatic && in.Op <= opPutfield:
					r := k.memberRef(in.Index)
					if r.Class != c.Name {
						continue
					}
					if in.Op == opPutstatic || in.Op == opPutfield {
						p.failf("%s writes the token manager's field %s", m.Key(), r.Name)
					} else if r.Desc == "[I" || r.Desc == "[J" {
						p.failf("%s reads the token manager's array %s", m.Key(), r.Name)
					}
				case isInvoke(in.Op):
					r := k.memberRef(in.Index)
					if r.Class != c.Name {
						continue
					}
					t := c.MethodBy[r.Name+":"+r.Desc]
					if t == nil {
						p.failf("%s calls %s.%s, which the class does not declare", m.Key(), r.Class, r.Name)
					} else if t != entry {
						roots = append(roots, t)
					}
				}
			}
		}
	}
	for len(roots) > 0 {
		m := roots[len(roots)-1]
		roots = roots[:len(roots)-1]
		if side[m] {
			continue
		}
		side[m] = true
		ins, _ := m.Decode()
		for _, in := range ins {
			if t := lexOwnCall(c, in); t != nil {
				roots = append(roots, t)
			} else if isInvoke(in.Op) && c.memberRef(in.Index).Class == c.Name {
				p.failf("%s calls a method the class does not declare", m.Key())
			}
		}
	}
	if side[entry] {
		p.failf("an entry-side method calls %s", entry.Key())
	}
	// Entry-side methods keep curLexState a lexical state and leave the NFA's arrays
	// and the tables alone.
	// SwitchTo is checked like the others, but for its last store, which lexSwitchTo
	// matched behind the range check.
	switchTo := c.MethodBy["SwitchTo:(I)V"]
	for _, m := range c.Methods {
		if !side[m] || m == reInit {
			continue
		}
		ins, _ := m.Decode()
		targets := jumpTargets(m, ins)
		for i, in := range ins {
			switch {
			case m == switchTo && i == len(ins)-2:
			case in.Op == opPutfield && (lexOwnField(c, in, "curLexState:I") || lexOwnField(c, in, "defaultLexState:I")):
				ok := false
				if i >= 1 {
					v, isConst := lexPushInt(m, ins[i-1])
					ok = isConst && v >= 0 && v < int64(states)
				}
				if i >= 2 && ins[i-2].Op == opAload0 && ins[i-1].Op == opGetfield && !m.IsStatic() &&
					(lexOwnField(c, ins[i-1], "curLexState:I") || lexOwnField(c, ins[i-1], "defaultLexState:I")) {
					ok = true
				}
				// The value stored is the one pushed just before only if no jump or
				// handler enters between the two.
				if !ok || lexEntered(targets, ins, i-1, i) {
					p.failf("%s offset %d writes a lexical state that is not a constant in range or another lexical state field", m.Key(), in.Off)
				}
			case in.Op == opGetfield && (lexOwnField(c, in, "jjrounds:[I") || lexOwnField(c, in, "jjstateSet:[I")), in.Op == opGetstatic && table(in):
				p.failf("%s offset %d: an entry-side method uses the NFA's arrays or a static table", m.Key(), in.Off)
			}
		}
	}
	return states, side, p
}

// lexBranch is one branch instruction of a claimed method with at least one dead arm.
type lexBranch struct {
	m       *Method
	ordinal int
	in      Insn
	live    []bool // per arm: 0 falls through and 1 jumps; per position of Targets for a switch
	ran     bool
}

// arms lists the instruction's arms, as positions, and how many are live.
func (b *lexBranch) arms() (all []int, live int) {
	for p := range b.live {
		first := true
		if b.in.IsSwitch() {
			for q := 0; q < p; q++ {
				first = first && b.in.Targets[q] != b.in.Targets[p]
			}
		}
		if first {
			all = append(all, p)
			if b.live[p] {
				live++
			}
		}
	}
	return all, live
}

// lexAnalysis is the adapter's result on one build.
type lexAnalysis struct {
	c        *Class
	sim      *lexSim
	states   int
	problems lexProblems
	branches []lexBranch // with a dead arm, in method and instruction order
	// Counters for the proof block.
	methods, methodsNeverRun, branchInsns, outcomes int
}

// analyseLexer runs the shape checks and the interpreter. perturb, for tests, may
// change the tables after <clinit> has been read.
func analyseLexer(w *World, c *Class, entry *Method, perturb func(*lexSim)) *lexAnalysis {
	a := &lexAnalysis{c: c}
	states, side, problems := lexShape(w, c, entry)
	a.states, a.problems = states, problems
	if len(problems) > 0 {
		return a
	}
	s := newLexSim(c)
	s.states = states
	a.sim = s
	err := s.runClinit()
	if err == nil {
		if perturb != nil {
			perturb(s)
		}
		err = s.runEntry(entry)
	}
	if err != nil {
		a.problems.failf("%v", err)
		return a
	}
	// A2, as far as it is checked.
	for _, name := range s.calleeNames() {
		if k := w.Classes[name]; k != nil && k.App {
			for _, e := range k.cp {
				if e.tag == tagClass && k.utf(e.a) == c.Name {
					a.problems.failf("%s, which the token manager calls, names the token manager", name)
				}
			}
		}
	}
	for _, m := range c.Methods {
		if len(m.Code) == 0 || side[m] || m.Name == "<clinit>" {
			continue
		}
		ins, err := m.Decode()
		if err != nil {
			a.problems.failf("%v", err)
			continue
		}
		lm := s.methods[m]
		a.methods++
		if lm == nil {
			a.methodsNeverRun++
		}
		for i, in := range ins {
			if !in.IsConditional() && !in.IsSwitch() {
				continue
			}
			b := lexBranch{m: m, ordinal: i, in: in}
			if lm != nil {
				b.live, b.ran = lm.arms[i], lm.exec[i]
			} else if in.IsSwitch() {
				b.live = make([]bool, len(in.Targets))
			} else {
				b.live = make([]bool, 2)
			}
			all, live := b.arms()
			a.branchInsns++
			a.outcomes += len(all)
			if live < len(all) {
				a.branches = append(a.branches, b)
			}
		}
	}
	return a
}

func (s *lexSim) calleeNames() []string {
	var out []string
	for n := range s.callees {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// lexPure gives the stack effect, in slots, of an instruction that has no other
// effect and cannot throw: constants, local loads and arithmetic without division.
func lexPure(c *Class, in Insn) (pop, push int, ok bool) {
	op := in.Op
	switch {
	case op >= 1 && op <= 8, op == opBipush, op == opSipush, op == 21, op == 25, op >= 26 && op <= 29, op >= 42 && op <= 45:
		return 0, 1, true
	case op == opLdc || op == opLdcW:
		return 0, 1, c.entry(in.Index).tag == tagInteger
	case op == 9, op == 10, op == 22, op >= 30 && op <= 33:
		return 0, 2, true
	case op == opLdc2W:
		return 0, 2, c.entry(in.Index).tag == tagLong
	case op == 96, op == 100, op == 104, op == 120, op == 122, op == 124, op == 126, op == 128, op == 130:
		return 2, 1, true
	case op == 97, op == 101, op == 105, op == 127, op == 129, op == 131:
		return 4, 2, true
	case op == 121, op == 123, op == 125:
		return 3, 2, true
	case op == 148:
		return 4, 1, true
	case op == 133:
		return 1, 2, true
	case op == 136:
		return 2, 1, true
	case op == 116, op >= 145 && op <= 147:
		return 1, 1, true
	case op == 117:
		return 2, 2, true
	}
	return 0, 0, false
}

// lexRewrite is the adapter's rewrite of the class. Offsets and lengths never change:
//
//   - a conditional that never jumps, or never runs, becomes pop (pop2 for a
//     comparison of two values) and two nops;
//   - a conditional that always jumps becomes `aconst_null; ifnull L` when the
//     instructions that push its operands are pure (lexPure, or aload_0; getfield of
//     the class) and nothing enters between them: they become nops. One whose operands
//     come from anything else is left as it is and counted in notRewritten;
//   - a switch has each dead case sent to a live target (the default when it is live).
//
// A stack map frame is only needed at a jump target, and every target that is left was
// one before, with the same stack.
func lexRewrite(a *lexAnalysis) (out []byte, notRewritten map[int]bool, err error) {
	out = append([]byte(nil), a.c.raw...)
	notRewritten = map[int]bool{}
	be := binary.BigEndian
	for bi, b := range a.branches {
		code := out[b.m.CodeOff : b.m.CodeOff+len(b.m.Code)]
		in := b.in
		if in.IsSwitch() {
			to := -1
			for p, t := range in.Targets {
				if b.live[p] && to < 0 {
					to = t
				}
			}
			if to < 0 {
				to = in.Targets[0]
			}
			liveTarget := map[int]bool{to: true}
			for p, t := range in.Targets {
				if b.live[p] {
					liveTarget[t] = true
				}
			}
			p := (in.Off + 4) &^ 3
			slot := func(i int) int { // where target i's offset is stored
				switch {
				case i == 0:
					return p
				case in.Op == opTableswi:
					return p + 12 + 4*(i-1)
				}
				return p + 8 + 8*(i-1) + 4
			}
			for i, t := range in.Targets {
				if !liveTarget[t] {
					be.PutUint32(code[slot(i):], uint32(int32(to-in.Off)))
				}
			}
			continue
		}
		if in.Len != 3 {
			return nil, nil, fmt.Errorf("%s offset %d: a conditional of %d bytes", b.m.Key(), in.Off, in.Len)
		}
		two := in.Op >= opIfIcmpeq && in.Op <= opIfAcmpne
		if !b.live[1] {
			code[in.Off], code[in.Off+1], code[in.Off+2] = opPop, opNop, opNop
			if two {
				code[in.Off] = 88 // pop2
			}
			continue
		}
		// Always jumps: find the pure run that pushes the operands.
		ins, _ := b.m.Decode()
		targets := jumpTargets(b.m, ins)
		this := !b.m.IsStatic() // local 0 is this throughout
		for _, x := range ins {
			if _, def := lexLocal(b.m, x); def == 0 || x.Op == opWide {
				this = false
			}
		}
		need := 1
		if two {
			need = 2
		}
		j := b.ordinal
		for need > 0 && j > 0 {
			j--
			pop, push, ok := lexPure(a.c, ins[j])
			if !ok && ins[j].Op == opGetfield && j > 0 && ins[j-1].Op == opAload0 && this && a.c.memberRef(ins[j].Index).Class == a.c.Name {
				// aload_0; getfield: this is never null.
				d := a.c.memberRef(ins[j].Index).Desc
				pop, push, ok = 0, 1, d != "J" && d != "D"
				if d == "J" {
					pop, push, ok = 0, 2, true
				}
				j--
			}
			if !ok || push > need {
				need = -1
				break
			}
			need += pop - push
		}
		inside := false
		if need == 0 {
			for k := j + 1; k <= b.ordinal; k++ {
				inside = inside || targets[ins[k].Off] > 0
			}
			for _, h := range b.m.Handlers {
				for _, off := range []int{h.Start, h.End} {
					inside = inside || off > ins[j].Off && off <= in.Off
				}
			}
		}
		if need != 0 || inside {
			notRewritten[bi] = true
			continue
		}
		for off := ins[j].Off; off < in.Off-1; off++ {
			code[off] = opNop
		}
		code[in.Off-1] = opAconstNull
		code[in.Off] = opIfnull
	}
	return out, notRewritten, nil
}

// matchLexerDeadArms is the adapter: the analysis, the units and the rewrite.
func matchLexerDeadArms(w *World, d *AdapterDef) (*AdapterMatch, error) {
	return lexerDeadArms(w, d, nil)
}

func lexerDeadArms(w *World, d *AdapterDef, perturb func(*lexSim)) (*AdapterMatch, error) {
	if d.Args["lexer"] == "" || d.Args["entry"] == "" {
		return nil, fmt.Errorf("needs lexer=<class> and entry=<name:descriptor>")
	}
	c, ok := w.Classes[d.Args["lexer"]]
	if !ok || !c.App {
		return &AdapterMatch{Status: adapterNoMatch, Reason: "no class " + d.Args["lexer"]}, nil
	}
	entry := c.MethodBy[d.Args["entry"]]
	if entry == nil || len(entry.Code) == 0 || c.FieldBy["jjrounds:[I"] == nil || c.FieldBy["jjstateSet:[I"] == nil {
		return &AdapterMatch{Status: adapterNoMatch, Reason: "no JavaCC token manager " + c.Name + " (" + d.Args["entry"] + ", jjrounds and jjstateSet)"}, nil
	}
	a := analyseLexer(w, c, entry, perturb)
	out := &AdapterMatch{Status: adapterApplied}
	if len(a.problems) > 0 {
		sort.Strings(a.problems)
		out.Status = adapterPreconditionFailed
		out.Reason = fmt.Sprintf("%d problems; first: %s", len(a.problems), a.problems[0])
		for _, e := range a.problems {
			out.Detail = append(out.Detail, "problem\t"+e)
		}
		return out, nil
	}
	rw, notRewritten, err := lexRewrite(a)
	if err != nil {
		return nil, err
	}
	proof := map[string]int{"lexical_states": a.states, "methods_claimed": a.methods, "methods_never_run": a.methodsNeverRun,
		"states_explored": len(a.sim.seen), "char_sets": len(a.sim.sets), "branches": a.branchInsns, "outcomes": a.outcomes,
		"outcomes_dead": 0, "branches_with_dead_arm": len(a.branches), "branches_never_run": 0, "conditionals_made_fallthrough": 0,
		"conditionals_made_jump": 0, "conditionals_not_rewritten": 0, "switches_narrowed": 0, "switches_removed": 0}
	for bi, b := range a.branches {
		all, live := b.arms()
		kind := "one-way"
		switch {
		case !b.ran:
			kind = "never-run"
			proof["branches_never_run"]++
		case b.in.IsSwitch() && live > 1:
			kind = "switch-narrowed"
		}
		switch {
		case notRewritten[bi]:
			kind += ",not-rewritten"
			proof["conditionals_not_rewritten"]++
		case b.in.IsSwitch() && live > 1:
			proof["switches_narrowed"]++
		case b.in.IsSwitch():
			proof["switches_removed"]++
		case b.live[1]:
			proof["conditionals_made_jump"]++
		default:
			proof["conditionals_made_fallthrough"]++
		}
		for _, p := range all {
			if b.live[p] {
				continue
			}
			proof["outcomes_dead"]++
			out.Dead = append(out.Dead, AdapterUnit{Method: b.m, Ordinal: b.ordinal, Arm: p, Position: true})
			out.Detail = append(out.Detail, fmt.Sprintf("dead\t%s\t%d\t%d\t%d\t%s", b.m.Key(), b.ordinal, p, b.m.LineAt(b.in.Off), kind))
		}
		// The units left out: every arm of a branch the rewrite removes, and the dead
		// arms of a switch that keeps more than one. A conditional the rewrite could
		// not remove keeps both its units.
		switch {
		case notRewritten[bi]:
		case b.in.IsSwitch() && live > 1:
			for _, p := range all {
				if !b.live[p] {
					out.Units = append(out.Units, AdapterUnit{Method: b.m, Ordinal: b.ordinal, Arm: p, Position: true})
				}
			}
			out.Sites++
		default:
			out.Units = append(out.Units, AdapterUnit{Method: b.m, Ordinal: b.ordinal, Arm: -1})
			out.Sites++
		}
	}
	out.Proof = proof
	if len(out.Units) == 0 {
		out.Status, out.Reason = adapterNoMatch, "no dead branch outcome in "+c.Name
		return out, nil
	}
	out.Rewrite = map[string][]byte{c.Name: rw}
	return out, nil
}
