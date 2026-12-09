// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The assert-disabled adapter (docs/adapters/assert-disabled.md).
//
// javac compiles `assert e` in class C to `getstatic C.$assertionsDisabled:Z; ifne L`
// and the assertion body. C.<clinit> sets the field, first thing, to
// !X.class.desiredAssertionStatus(), which is false unless the JVM runs with -ea or -esa
// or code calls a set*AssertionStatus method first. So under the rubric's JVM flags the
// ifne always jumps, and the body is dead, once the field is set. The adapter decides
// that ifne (and nothing else) and so claims the arms only the body reaches; the rewrite
// turns the ifne into ifge, which jumps on 0 and 1 alike and leaves the getstatic in
// place. It is a claim about the rubric as well as the jar: the precondition, checked on
// every run, fails closed unless
//
//	(a) C declares $assertionsDisabled:Z static, final and synthetic, and the getstatic
//	    names C's own field, inside a method of C;
//	(b) C.<clinit> begins with exactly `ldc X.class; invokevirtual
//	    Class.desiredAssertionStatus()Z; ifne; iconst_1; goto; iconst_0; putstatic`
//	    of that field, nothing else jumps into it, no handler covers it, and nothing
//	    else in the build writes the field or holds a handle to write it;
//	(c) no method of C can run before that putstatic: rapid type analysis from the
//	    static initialisers of C's supertypes in the build (which the JVM runs before
//	    C.<clinit>, and which could otherwise re-enter C while C is being initialised)
//	    reaches no method declared in C and no reflection;
//	(d) the rubric's JVM flags (rubric=, rubric/oracle.conf) turn on no assertions and
//	    load no options file, agent (-Xrun included), system class loader or security
//	    manager, add no module or boot class path and patch no module, and its
//	    environment sets none of the JVM's option variables;
//	(e) no class of the build names a set*AssertionStatus or clearAssertionStatus
//	    method, or Unsafe's staticFieldOffset or staticFieldBase.
//
// (a)-(c) are per class: a class that fails one keeps its assertions undecided. (d) and
// (e) are global: either fails the whole adapter. A setter reached by a name built at
// run time needs a reflective call, and the count's check S3 refuses the reflective APIs
// it lists (ReflectionAPI) in reached code unless scopes.conf resolves them: the same
// closed-world assumption the reach analysis rests on.

// assertField is the name and descriptor javac gives the field.
const assertField = "$assertionsDisabled:Z"

// assertSetters are the members that could make desiredAssertionStatus true, or write a
// static final field, after the JVM started.
var assertSetters = map[string]bool{
	"setDefaultAssertionStatus": true, "setPackageAssertionStatus": true, "setClassAssertionStatus": true,
	"clearAssertionStatus": true, "staticFieldOffset": true, "staticFieldBase": true,
}

// assertRubricProblems is precondition (d).
func assertRubricProblems(d *AdapterDef) []string {
	rel := d.Args["rubric"]
	if d.Root == "" || rel == "" {
		return []string{"no rubric file to check the JVM flags in (rubric=, and the repository root)"}
	}
	path := filepath.Join(d.Root, rel)
	f, err := os.Open(path)
	if err != nil {
		return []string{err.Error()}
	}
	defer f.Close()
	var out []string
	flags := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// As scripts/oracle reads it: key and value split at the first tab, each trimmed.
		key, val, _ := strings.Cut(line, "\t")
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		switch key {
		case "jvm-flag":
			flags++
			if assertFlagProblem(val) {
				out = append(out, fmt.Sprintf("%s: jvm-flag %s can turn assertions on", rel, val))
			}
		case "env":
			name, _, _ := strings.Cut(val, "=")
			if name == "JAVA_TOOL_OPTIONS" || name == "_JAVA_OPTIONS" || name == "JDK_JAVA_OPTIONS" {
				out = append(out, fmt.Sprintf("%s: env %s can pass the JVM any flag", rel, name))
			}
		}
	}
	if err := sc.Err(); err != nil {
		out = append(out, err.Error())
	}
	if flags == 0 && len(out) == 0 {
		out = append(out, rel+": no jvm-flag lines; is this the rubric?")
	}
	return out
}

// assertFlagProblem says that a JVM flag can turn assertions on, or bring in flags,
// code or a class loader the check cannot see.
func assertFlagProblem(v string) bool {
	for _, p := range []string{"-ea:", "-enableassertions:", "@", "-XX:VMOptionsFile", "-XX:Flags", "-javaagent", "-agentlib", "-agentpath", "-Xrun",
		"--patch-module", "--upgrade-module-path", "--module-path", "-Xbootclasspath", "-Djava.system.class.loader", "-Djava.security.manager"} {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	switch v {
	case "-ea", "-enableassertions", "-esa", "-enablesystemassertions", "-p":
		return true
	}
	return false
}

// assertSetterProblems is precondition (e): a scan of every constant pool of the build,
// which covers calls, method handles and the names a reflective lookup would use.
func assertSetterProblems(w *World) []string {
	var out []string
	for _, n := range w.AppNames {
		c := w.Classes[n]
		for _, e := range c.cp {
			if e.tag == tagUtf8 && assertSetters[e.s] {
				out = append(out, fmt.Sprintf("%s names %s", n, e.s))
			}
		}
	}
	return out
}

// assertCheck decides (a)-(c) per class, once.
type assertCheck struct {
	w      *World
	why    map[*Class]string // "" when the class qualifies
	writes map[*Field]int    // putstatic of each $assertionsDisabled field, and write handles
}

func newAssertCheck(w *World) *assertCheck {
	a := &assertCheck{w: w, why: map[*Class]string{}, writes: map[*Field]int{}}
	name, desc, _ := strings.Cut(assertField, ":")
	for _, m := range w.Methods {
		insns, err := m.Decode()
		if err != nil {
			continue
		}
		for _, in := range insns {
			if in.Op != opPutstatic && in.Op != opPutfield {
				continue
			}
			ref := m.Class.memberRef(in.Index)
			if ref.Name != name || ref.Desc != desc {
				continue
			}
			if f := w.ResolveField(ref.Class, assertField); f != nil {
				a.writes[f]++
			}
		}
	}
	for _, n := range w.AppNames {
		c := w.Classes[n]
		for _, e := range c.cp {
			if e.tag != tagMethodHandle || (e.a != refPutStatic && e.a != refPutField) {
				continue
			}
			ref := c.memberRef(e.b)
			if ref.Name != name || ref.Desc != desc {
				continue
			}
			if f := w.ResolveField(ref.Class, assertField); f != nil {
				a.writes[f] += 2 // never the one write (b) allows
			}
		}
	}
	return a
}

// reads1 says that a getstatic in m reads 1: m's class qualifies and the getstatic names
// its own field.
func (a *assertCheck) reads1(m *Method, ref MemberRef) bool {
	return ref.Class == m.Class.Name && ref.Name+":"+ref.Desc == assertField && a.qualifies(m.Class) == ""
}

// allow decides only `getstatic C.$assertionsDisabled; ifne` that nothing else enters,
// as always jumping.
func (a *assertCheck) allow(m *Method, insns []Insn, i int) (never, always bool) {
	if insns[i].Op != opIfne || i == 0 || insns[i-1].Op != opGetstatic || !a.reads1(m, m.Class.memberRef(insns[i-1].Index)) {
		return false, false
	}
	return false, jumpTargets(m, insns)[insns[i].Off] == 0
}

// makeJump turns the ifne into ifge, one byte. The getstatic stays, so whatever it does
// (on a class whose initialisation failed, it throws) it still does; the field is a
// boolean, 0 or 1 (JVMS putstatic narrows a boolean), so ifge jumps whatever it holds.
func (a *assertCheck) makeJump(m *Method, insns []Insn, i int, code []byte) error {
	if insns[i].Op != opIfne {
		return fmt.Errorf("%s offset %d: not an ifne", m.Key(), insns[i].Off)
	}
	code[insns[i].Off] = opIfge
	return nil
}

// qualifies checks (a)-(c) for class c and returns why it fails, or "".
func (a *assertCheck) qualifies(c *Class) string {
	if why, ok := a.why[c]; ok {
		return why
	}
	why := a.check(c)
	a.why[c] = why
	return why
}

func (a *assertCheck) check(c *Class) string {
	f := c.FieldBy[assertField]
	const want = accStatic | accFinal | accSynthetic
	if f == nil || f.Access&want != want {
		return "(a) no static final synthetic " + assertField
	}
	cl := c.MethodBy["<clinit>:()V"]
	if cl == nil {
		return "(b) no <clinit>"
	}
	insns, err := cl.Decode()
	if err != nil || len(insns) < 7 {
		return "(b) <clinit> does not begin with the javac initialisation"
	}
	ldc := insns[0].Op == opLdc || insns[0].Op == opLdcW
	ok := ldc && c.entry(insns[0].Index).tag == tagClass &&
		insns[1].Op == opInvokevirt && c.memberRef(insns[1].Index) == MemberRef{Class: "java/lang/Class", Name: "desiredAssertionStatus", Desc: "()Z"} &&
		insns[2].Op == opIfne && insns[2].Targets[0] == insns[5].Off &&
		insns[3].Op == opIconstM1+2 && // iconst_1
		insns[4].Op == opGoto && insns[4].Targets[0] == insns[6].Off &&
		insns[5].Op == opIconstM1+1 && // iconst_0
		insns[6].Op == opPutstatic && c.memberRef(insns[6].Index) == MemberRef{Class: c.Name, Name: "$assertionsDisabled", Desc: "Z"}
	if !ok {
		return "(b) <clinit> does not begin with the javac initialisation"
	}
	targets := jumpTargets(cl, insns)
	for j := 0; j <= 6; j++ {
		want := 0
		if j == 5 || j == 6 {
			want = 1
		}
		if targets[insns[j].Off] != want {
			return "(b) a jump or handler enters the initialisation of the field"
		}
	}
	for _, h := range cl.Handlers {
		if h.Start <= insns[6].Off && h.End > insns[0].Off {
			return "(b) a handler covers the initialisation of the field"
		}
	}
	if a.writes[f] != 1 {
		return fmt.Sprintf("(b) the build writes the field %d times, or holds a handle to write it", a.writes[f])
	}
	return a.initWindow(c)
}

// initWindow is (c).
func (a *assertCheck) initWindow(c *Class) string {
	var roots []*Method
	seen := map[string]bool{}
	var walk func(name string)
	walk = func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		k := a.w.Classes[name]
		if k == nil || !k.App {
			return
		}
		if k != c {
			if cl := k.MethodBy["<clinit>:()V"]; cl != nil && len(cl.Code) > 0 {
				roots = append(roots, cl)
			}
		}
		walk(k.Super)
		for _, i := range k.Interfaces {
			walk(i)
		}
	}
	walk(c.Name)
	if len(roots) == 0 {
		return ""
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].Key() < roots[j].Key() })
	r := Analyse(a.w, Options{Entries: roots, Precision: RTA, Reflect: map[string]string{}})
	for _, m := range a.w.Methods {
		if !r.Reached[m.ID] {
			continue
		}
		if m.Class == c {
			return fmt.Sprintf("(c) a supertype's static initialiser can reach %s before the field is set", m.Key())
		}
		events, err := m.Events()
		if err != nil {
			return "(c) " + err.Error()
		}
		for _, ev := range events {
			if ev.Kind == EvInvoke && ReflectionAPI[ev.Ref.Class][ev.Ref.Name] {
				return fmt.Sprintf("(c) a supertype's static initialiser can reach reflection in %s", m.Key())
			}
		}
	}
	return ""
}

func matchAssertDisabled(w *World, d *AdapterDef) (*AdapterMatch, error) {
	if d.Args["packages"] == "" {
		return nil, fmt.Errorf("needs packages=<prefix,...>")
	}
	var problems []string
	problems = append(problems, assertRubricProblems(d)...)
	problems = append(problems, assertSetterProblems(w)...)
	if len(problems) > 0 {
		out := &AdapterMatch{Status: adapterPreconditionFailed, Reason: fmt.Sprintf("%d problems; first: %s", len(problems), problems[0])}
		for _, p := range problems {
			out.Detail = append(out.Detail, "problem\t"+p)
		}
		return out, nil
	}
	a := newAssertCheck(w)
	f := &intraFacts{assertsOff: a.reads1, allow: a.allow, makeJump: a.makeJump}
	out, err := intraAdapter(w, d, f)
	if err != nil {
		return nil, err
	}
	out.Proof["classes_qualified"], out.Proof["classes_refused"] = 0, 0
	for c, why := range a.why {
		if why == "" {
			out.Proof["classes_qualified"]++
			continue
		}
		out.Proof["classes_refused"]++
		out.Detail = append(out.Detail, "refused\t"+c.Name+"\t"+why)
	}
	sort.Strings(out.Detail)
	return out, nil
}
