// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func msg(args []any) string {
	if len(args) == 0 {
		return ""
	}
	if f, ok := args[0].(string); ok {
		return ": " + fmt.Sprintf(f, args[1:]...)
	}
	return ": " + fmt.Sprint(args...)
}

func check(t *testing.T, ok bool, args ...any) {
	t.Helper()
	if !ok {
		t.Error("check failed" + msg(args))
	}
}

func must(t *testing.T, ok bool, args ...any) {
	t.Helper()
	if !ok {
		t.Fatal("requirement failed" + msg(args))
	}
}

func mustNoErr(t *testing.T, err error, args ...any) {
	t.Helper()
	if err != nil {
		t.Fatalf("%v%s", err, msg(args))
	}
}

func checkEqual(t *testing.T, want, got any, args ...any) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Errorf("want %v, got %v%s", want, got, msg(args))
	}
}

// escapeFixture compiles testdata/escape with the pinned JDK and loads it.
func escapeFixture(t *testing.T) (*World, string, string) {
	t.Helper()
	jdk := testJDK(t)
	srcs, err := filepath.Glob("testdata/escape/src/esc/*.java")
	mustNoErr(t, err)
	must(t, len(srcs) > 0)
	out := filepath.Join(t.TempDir(), "classes")
	args := append([]string{"--release", "17", "-nowarn", "-d", out}, srcs...)
	if b, err := exec.Command(filepath.Join(jdk, "bin/javac"), args...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	w, err := NewWorld([]string{out}, jdk)
	mustNoErr(t, err)
	t.Cleanup(w.Close)
	return w, out, jdk
}

func entries(t *testing.T, w *World, refs ...string) []*Method {
	t.Helper()
	var out []*Method
	for _, ref := range refs {
		m, err := w.MethodByRef(ref)
		mustNoErr(t, err)
		out = append(out, m)
	}
	return out
}

// callbackRef turns "Class.method" as the fixture prints it into a method reference.
func callbackRef(t *testing.T, w *World, short string) string {
	t.Helper()
	dot := strings.Index(short, ".")
	must(t, dot > 0, short)
	c := w.Classes["esc/"+short[:dot]]
	must(t, c != nil, short)
	for _, m := range c.Methods {
		if m.Name == short[dot+1:] {
			return m.Key()
		}
	}
	t.Fatalf("no method %s", short)
	return ""
}

// TestEscapeGateChannels: each channel by which a reference reaches the JDK keeps
// the callbacks it must keep, and objects that never escape lose theirs.
func TestEscapeGateChannels(t *testing.T) {
	w, _, _ := escapeFixture(t)
	main := entries(t, w, "esc/Main.main:([Ljava/lang/String;)V")
	rta := Analyse(w, Options{Entries: main, Precision: RTA})
	gated := Analyse(w, Options{Entries: main, Precision: RTA, Escape: true})
	must(t, gated.Escape != nil)
	must(t, gated.Escape.Applied(), gated.Escape.Aborted)
	check(t, rta.Escape == nil)

	keep := []struct{ cb, why string }{
		{"KeepLambda.toString", "a lambda body returns it to the JDK (MethodHandle channel)"},
		{"KeepMethodRef.toString", "a method reference returns it to the JDK"},
		{"KeepCtorRef.toString", "a constructor reference makes it for the JDK"},
		{"KeepArrayElem.toString", "an array constructor reference: the element type escapes"},
		{"KeepComponent.toString", "a record component: ObjectMethods reads the field"},
		{"KeepJdkArg.toString", "an argument of a JDK method"},
		{"KeepJdkField.toString", "stored into an Object field"},
		{"KeepArrayStore.toString", "stored into an array"},
		{"KeepReturned.toString", "returned as Object"},
		{"KeepThrown.toString", "thrown, and a JDK superclass"},
		{"KeepJdkSuper.size", "a JDK superclass runs with this"},
		{"KeepInherited.hashCode", "a virtual call that selects Object.toString"},
		{"KeepIterator.next", "a call that selects the JDK default forEachRemaining"},
		{"KeepSamArg.toString", "an argument of a call a lambda object answers"},
		{"KeepCaptured.toString", "a lambda capture (invokedynamic operand)"},
		{"KeepClassConst.toString", "a class constant"},
		{"KeepMerged.toString", "merged with a String, then given to the JDK"},
		{"KeepVarArg.toString", "a varargs array element"},
		{"KeepSuperCall.hashCode", "super.toString() resolves statically to Object.toString"},
		{"KeepConcat.toString", "a string concatenation operand"},
		{"KeepProxyArg.toString", "an argument of a call a JDK proxy may answer"},
		{"KeepElem.toString", "returned to the JDK by a callback (through the bridge's Object return)"},
	}
	for _, k := range keep {
		ref := callbackRef(t, w, k.cb)
		check(t, has(t, w, rta, ref), "RTA keeps %s", k.cb)
		check(t, has(t, w, gated, ref), "the gate must keep %s: %s", k.cb, k.why)
	}
	for _, l := range []string{"Local1.toString", "Local2.toString", "Local3.toString", "Local5.toString", "LocalSub.toString"} {
		ref := callbackRef(t, w, l)
		check(t, has(t, w, rta, ref), "RTA keeps %s", l)
		check(t, !has(t, w, gated, ref), "the gate must withhold %s: it never escapes (%s)", l, gated.Escape.Types["esc/"+strings.Split(l, ".")[0]])
	}
	withheld := map[string]bool{}
	for _, m := range gated.Escape.Withheld {
		withheld[m.Key()] = true
	}
	check(t, withheld[callbackRef(t, w, "Local1.toString")], "withheld callbacks are reported")
	check(t, strings.Contains(gated.Escape.Types["esc/KeepLambda"], "return type"), "%q lacks %q", gated.Escape.Types["esc/KeepLambda"], "return type")
	check(t, strings.Contains(gated.Escape.Types["esc/KeepCtorRef"], "constructed class"), "%q lacks %q", gated.Escape.Types["esc/KeepCtorRef"], "constructed class")
	check(t, strings.Contains(gated.Escape.Types["esc/KeepComponent"], "ObjectMethods"), "%q lacks %q", gated.Escape.Types["esc/KeepComponent"], "ObjectMethods")
	check(t, strings.Contains(gated.Escape.Types["esc/KeepJdkSuper"], "jdk-superclass"), "%q lacks %q", gated.Escape.Types["esc/KeepJdkSuper"], "jdk-superclass")
	check(t, strings.Contains(gated.Escape.Status(), "escape gate"), "%q lacks %q", gated.Escape.Status(), "escape gate")
}

// TestEscapeGateKeepsWhatRuns runs the fixture: every callback that ran must be
// reached under the gate (S1 on the fixture).
func TestEscapeGateKeepsWhatRuns(t *testing.T) {
	w, out, jdk := escapeFixture(t)
	main := entries(t, w, "esc/Main.main:([Ljava/lang/String;)V")
	gated := Analyse(w, Options{Entries: main, Precision: RTA, Escape: true})
	must(t, gated.Escape.Applied(), gated.Escape.Aborted)
	b, err := exec.Command(filepath.Join(jdk, "bin/java"), "-cp", out, "esc.Main").CombinedOutput()
	mustNoErr(t, err, string(b))
	ran := strings.Fields(string(b))
	must(t, len(ran) >= 15, "the fixture must exercise the callbacks: %v", ran)
	for _, cb := range ran {
		check(t, !strings.HasPrefix(cb, "Local"), "%s ran: the fixture's never-escaping classes must not be stringified", cb)
		check(t, has(t, w, gated, callbackRef(t, w, cb)), "%s ran but the gate drops it", cb)
	}
}

// TestEscapeGateExternalHarness: a call an external subclass of a constructor
// entry's class may override hands it the arguments; a final class's call does not.
func TestEscapeGateExternalHarness(t *testing.T) {
	w, out, _ := escapeFixture(t)
	es := entries(t, w, "esc/Ext.run:(Lesc/ExtOut;Lesc/FinalOut;)V", "esc/ExtOut.<init>:()V", "esc/FinalOut.<init>:()V",
		"esc/Ext.runAll:([Lesc/ArrOut;)V", "esc/Ext.entry:()V")
	gated := Analyse(w, Options{Entries: es, Precision: RTA, Escape: true})
	must(t, gated.Escape.Applied(), gated.Escape.Aborted)
	check(t, has(t, w, gated, "esc/KeepExtArg.toString:()Ljava/lang/String;"), "an external override of ExtOut.log gets the argument")
	check(t, !has(t, w, gated, "esc/LocalExtArg.toString:()Ljava/lang/String;"), "FinalOut is final: its log is its own")
	check(t, has(t, w, gated, "esc/KeepArrArg.toString:()Ljava/lang/String;"), "an array entry parameter's element may be a harness object")
	// Only native code makes a KeepNativeResult, so even RTA has no instance of it;
	// the gate still puts the type in E.
	check(t, strings.Contains(gated.Escape.Types["esc/KeepNativeResult"], "result of"), "a native method's result escapes: %q", gated.Escape.Types["esc/KeepNativeResult"])
	check(t, strings.HasPrefix(gated.Escape.Types["esc/Ext"], "entry esc/Ext.entry"), "the receiver of an instance entry escapes: %q", gated.Escape.Types["esc/Ext"])
	checkEqual(t, []string{"esc/ArrOut", "esc/Ext", "esc/ExtOut", "esc/FinalOut"}, gated.Escape.External)

	good, err := HarnessSupers(w, filepath.Join(out, "esc/GoodProbe.class"))
	mustNoErr(t, err)
	checkEqual(t, []string{"esc/ExtOut"}, good)
	bad, err := HarnessSupers(w, filepath.Join(out, "esc/BadProbe.class"))
	mustNoErr(t, err)
	checkEqual(t, []string{"esc/ExtOut", "esc/Hidden"}, bad, "count fails a harness with a supertype outside External")
	_, err = HarnessCalls(w, filepath.Join(out, "esc/FieldProbe.class"))
	check(t, err != nil && strings.Contains(err.Error(), "uses field esc/ExtOut.last"), "S5 refuses a harness that reads an application field: %v", err)
}

// TestEscapeGateFailsClosed: bytecode the analysis does not model turns the gate
// off for the scope, visibly, and every callback comes back.
func TestEscapeGateFailsClosed(t *testing.T) {
	w, _, _ := escapeFixture(t)
	main := entries(t, w, "esc/Main.main:([Ljava/lang/String;)V")
	rta := Analyse(w, Options{Entries: main, Precision: RTA})
	m, err := w.MethodByRef("esc/Local1.work:()V")
	mustNoErr(t, err)
	saved, savedInsns := m.Code, m.insns
	t.Cleanup(func() { m.Code, m.insns = saved, savedInsns })
	for _, c := range []struct {
		name string
		code []byte
		why  string
	}{
		{"jsr", []byte{opJsr, 0, 4, opReturn, opReturn}, "jsr/ret"},
		{"underflow", []byte{87, opReturn}, "stack underflow"}, // pop on an empty stack
		{"falls off", []byte{0}, "falls off"},
	} {
		m.Code, m.insns = c.code, nil
		gated := Analyse(w, Options{Entries: main, Precision: RTA, Escape: true})
		must(t, gated.Escape != nil, c.name)
		check(t, !gated.Escape.Applied(), c.name)
		check(t, strings.Contains(gated.Escape.Aborted, c.why), "%s: %q lacks %q", c.name, gated.Escape.Aborted, c.why)
		check(t, strings.Contains(gated.Escape.Status(), "ABORTED"), "%s: %q lacks %q", c.name, gated.Escape.Status(), "ABORTED")
		check(t, strings.Contains(gated.Escape.tsv(), "aborted\t"), "%s: %q lacks %q", c.name, gated.Escape.tsv(), "aborted\t")
		checkEqual(t, rta.Reached, gated.Reached, "%s: an aborted gate is plain RTA", c.name)
	}
}

// TestEscapeConstantDynamicAborts: condy is never modelled.
func TestEscapeConstantDynamicAborts(t *testing.T) {
	w, _, _ := escapeFixture(t)
	m, err := w.MethodByRef("esc/Local1.work:()V")
	mustNoErr(t, err)
	c := m.Class
	saved := c.cp
	t.Cleanup(func() { c.cp = saved })
	c.cp = append(append([]cpEntry(nil), saved...), cpEntry{tag: tagDynamic})
	idx := byte(len(c.cp) - 1)
	fake := &Method{Class: c, Name: "condy", Desc: "()V", Code: []byte{opLdc, idx, 87, opReturn}, ID: -1}
	s := &escapeState{w: w, E: map[string]string{}, ext: map[string]bool{}}
	_, err = s.method(fake)
	must(t, err != nil)
	check(t, strings.Contains(err.Error(), "constant dynamic"), "%q lacks %q", err.Error(), "constant dynamic")
}

// TestEscapeNarrowAndWiden: checkcast keeps only types the object can have, and a
// store into an application slot escapes the types that are not subtypes.
func TestEscapeNarrowAndWiden(t *testing.T) {
	w, _, _ := escapeFixture(t)
	s := &escapeState{w: w, E: map[string]string{}, ext: map[string]bool{}}
	it := &interp{s: s, m: w.Classes["esc/Main"].MethodBy["main:([Ljava/lang/String;)V"], record: true}
	v := aval{kind: vRef, set: []string{"esc/LocalSub", "esc/Local1"}}
	checkEqual(t, []string{"esc/LocalBase", "esc/LocalSub"}, it.narrow(v, "esc/LocalBase").set)
	check(t, len(it.narrow(v, "[Lesc/LocalBase;").set) == 0, "an array holds no unescaped object")
	checkEqual(t, v.set, it.narrow(v, "java/lang/Object").set, "a JDK cast keeps the set")
	it.widen(v, "Lesc/LocalBase;", Insn{}, "test")
	must(t, len(it.escs) == 1, "%v", it.escs)
	checkEqual(t, "esc/Local1", it.escs[0].typ, "Local1 is not a LocalBase: an interface-style store escapes it")
	it.escs = nil
	it.widen(v, "Ljava/lang/Object;", Insn{}, "test")
	check(t, len(it.escs) == 2, "%v", it.escs)
}

// TestEscapeInvokespecialIsStatic: a super call naming the abstract superclass
// (javac names Object; other compilers may not) still runs Object.toString, though
// every concrete subtype of the owner overrides toString. invokespecial resolves
// statically, never by selection over subtypes.
func TestEscapeInvokespecialIsStatic(t *testing.T) {
	w, _, _ := escapeFixture(t)
	c := w.Classes["esc/KeepSuperCall"]
	m := c.MethodBy["viaSuper:()Ljava/lang/String;"]
	must(t, m != nil)
	insns, err := m.Decode()
	mustNoErr(t, err)
	base := -1
	for i, e := range c.cp {
		if e.tag == tagClass && c.utf(e.a) == "esc/SuperCallBase" {
			base = i
		}
	}
	must(t, base > 0, "no class constant for SuperCallBase")
	patched := false
	for _, in := range insns {
		if in.Op == opInvokespec && c.memberRef(in.Index).Name == "toString" {
			c.cp[c.cp[in.Index].a].a = c.cp[base].a // the Methodref's class now names SuperCallBase
			patched = true
		}
	}
	must(t, patched, "no super.toString() call")
	must(t, c.memberRef(insns[1].Index).Class == "esc/SuperCallBase", "patch did not take: %v", c.memberRef(insns[1].Index))
	main := entries(t, w, "esc/Main.main:([Ljava/lang/String;)V")
	gated := Analyse(w, Options{Entries: main, Precision: RTA, Escape: true})
	must(t, gated.Escape.Applied(), gated.Escape.Aborted)
	check(t, has(t, w, gated, "esc/KeepSuperCall.hashCode:()I"), "Object.toString runs with this and calls hashCode")
	check(t, strings.Contains(gated.Escape.Types["esc/KeepSuperCall"], "special call outside"), "%q", gated.Escape.Types["esc/KeepSuperCall"])
}

// TestEscapeConstantsAndHandles: a method type constant escapes its types, and a
// handle given to an unmodelled bootstrap escapes inherited field types too.
func TestEscapeConstantsAndHandles(t *testing.T) {
	w, _, _ := escapeFixture(t)
	c := w.Classes["esc/Local1"]
	saved := c.cp
	t.Cleanup(func() { c.cp = saved })
	c.cp = append(append([]cpEntry(nil), saved...), cpEntry{tag: tagUtf8, s: "(Lesc/Local2;)Lesc/Local3;"})
	c.cp = append(c.cp, cpEntry{tag: tagMethodType, a: uint16(len(c.cp) - 1)})
	idx := byte(len(c.cp) - 1)
	fake := &Method{Class: c, Name: "mt", Desc: "()V", Code: []byte{opLdc, idx, 87, opReturn}, ID: -1}
	s := &escapeState{w: w, E: map[string]string{}, ext: map[string]bool{}}
	escs, err := s.method(fake)
	mustNoErr(t, err)
	got := map[string]bool{}
	for _, e := range escs {
		got[e.typ] = true
	}
	checkEqual(t, map[string]bool{"esc/Local2": true, "esc/Local3": true}, got, "a method type constant")

	it := &interp{s: s, m: fake, record: true}
	it.handleAll(MemberRef{Class: "esc/FieldSub", Name: "m", Desc: "()V"}, Insn{}, "test")
	got = map[string]bool{}
	for _, e := range it.escs {
		got[e.typ] = true
	}
	check(t, got["esc/HandleFieldType"], "the inherited field's type escapes: %v", got)
	check(t, got["esc/FieldSub"], "the handle's class escapes: %v", got)
}
