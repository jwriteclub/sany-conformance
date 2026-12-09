// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// Tests of the whole-program dead-arm adapters (wholeprog.go, paramfacts.go,
// returnfacts.go, fieldfacts.go) on small programs javac compiles here. Each negative
// case is a counterexample from the review of an earlier standalone prototype: the
// program runs the arm, and the adapters must not call it dead.

const wpMain = `package t;
import java.util.*;
import java.util.function.*;
public class Main {
	public static void main(String[] args) {
		StringBuilder out = new StringBuilder();
		// The entry's own parameter, before anything dereferences it.
		out.append(P.entryArg(args)).append(' ');
		out.append(P.pos(new Object())).append(' ');
		out.append(P.alias(new Object())).append(P.alias(null)).append(' ');
		out.append(P.posInt(1)).append(P.posInt(2)).append(' ');
		out.append(P.reachedOnly(new Object())).append(' ');
		// A call site reachable only through a JDK callback: Cb.run passes null.
		List<Runnable> l = new ArrayList<>();
		l.add(new Cb());
		l.get(0).run();
		out.append(P.cbTarget(new Object())).append(' ');
		// A method reference: mref is called with null through the Function.
		Function<Object, Integer> f = P::mref;
		out.append(f.apply(null)).append(P.mref(new Object())).append(' ');
		// An override called through an interface, with null.
		I i = new Impl();
		out.append(i.m(null)).append(new Impl().m("x")).append(' ');
		// An override called through its superclass, with null.
		Base b = args.length > 5 ? new Base() : new Sub();
		out.append(b.v(null)).append(new Base().v("x")).append(' ');
		// A JDK callback: TreeSet calls compareTo.
		TreeSet<Key> keys = new TreeSet<>();
		keys.add(new Key(1));
		keys.add(new Key(2));
		out.append(keys.size()).append(' ');
		// Return facts.
		out.append(R.fin(new R.Fin())).append(R.virt(args.length > 5 ? new R.RBase() : new R.RSub())).append(' ');
		out.append(R.iface(args.length > 5 ? (R.J) new R.J1() : new R.J2())).append(' ');
		out.append(R.jdkSel(args.length > 5 ? new R.L1() : new R.L2())).append(' ');
		// Field facts.
		out.append(F.mode()).append(F.written()).append(' ');
		out.append(Fin.run(new Object())).append(' ');
		out.append(Cb.seen);
		System.out.println(out);
	}
	static void unused() {
		P.reachedOnly(null);
		F.setMode(3);
	}
}
`

const wpP = `package t;
public class P {
	// Positive: the only caller passes a fresh object.
	static int pos(Object x) {
		if (x == null) return -1; // POS-NULL
		return 1;
	}
	// Positive: the callers pass 1 and 2.
	static int posInt(int k) {
		if (k == 3) return 9; // POS-INT
		return k;
	}
	// Positive: the null caller is in a method nothing reaches.
	static int reachedOnly(Object x) {
		if (x == null) return -1; // POS-REACHED
		return 1;
	}
	// Negative: Cb.run, reached only as a JDK callback, passes null.
	static int cbTarget(Object x) {
		if (x == null) { Cb.seen += "cb-null;"; return -1; } // NEG-CB
		return 1;
	}
	// Negative: a method reference.
	static int mref(Object x) {
		if (x == null) return 0; // NEG-MREF
		return 1;
	}
	// Negative: the argument is x as it was before (x = null); a refinement of the
	// local x on the later test must not reach the stale copy on the stack.
	static int alias(Object x) { return aliasCallee(x, (x = null) == null && x != null); }
	static int aliasCallee(Object o, boolean b) {
		if (o == null) return 0; // NEG-ALIAS
		return 1;
	}
	// Negative: an entry's parameter.
	static int entryArg(String[] a) {
		if (a == null) return -1; // NEG-ENTRYARG
		return a.length;
	}
}
`

var wpOthers = map[string]string{
	"t/Cb.java": `package t;
public class Cb implements Runnable {
	static String seen = "";
	public void run() { P.cbTarget(null); }
}
`,
	"t/I.java":    "package t;\npublic interface I { int m(Object o); }\n",
	"t/Impl.java": "package t;\npublic class Impl implements I {\n\tpublic int m(Object o) {\n\t\tif (o == null) return 0; // NEG-IFACE\n\t\treturn 1;\n\t}\n}\n",
	"t/Base.java": "package t;\npublic class Base {\n\tint v(Object o) {\n\t\tif (o == null) return 0; // NEG-SUPER\n\t\treturn 1;\n\t}\n}\n",
	"t/Sub.java":  "package t;\npublic class Sub extends Base {\n\tint v(Object o) { return 2; }\n}\n",
	"t/Key.java": `package t;
public class Key implements Comparable<Key> {
	final int k;
	Key(int k) { this.k = k; }
	public int compareTo(Key o) {
		if (o == null) return 1; // NEG-JDK
		return Integer.compare(k, o.k);
	}
}
`,
	"t/R.java": `package t;
public class R {
	static final class Fin { final boolean ok() { return true; } }
	static class RBase { boolean ok() { return true; } }
	static class RSub extends RBase { boolean ok() { return false; } }
	interface J { boolean ok(); }
	static class J1 implements J { public boolean ok() { return true; } }
	static class J2 implements J { public boolean ok() { return true; } }
	static abstract class L extends java.util.ArrayList<Object> { }
	static class L1 extends L { public boolean isEmpty() { return false; } }
	static class L2 extends L { }
	// Positive: a final method that returns true.
	// (Never jumping: an always-jumping test of an invoke's result has no in-place rewrite.)
	static int fin(Fin f) {
		if (f.ok()) return 1; // POS-RET
		return 0;
	}
	// Negative: an override returns false.
	static int virt(RBase b) {
		if (!b.ok()) return 0; // NEG-RET-VIRT
		return 1;
	}
	// Negative: an interface receiver (a lambda or proxy could implement it).
	static int iface(J j) {
		if (!j.ok()) return 0; // NEG-RET-IFACE
		return 1;
	}
	// Negative: L2 selects ArrayList.isEmpty, which returns true here.
	static int jdkSel(L l) {
		if (l.isEmpty()) return 0; // NEG-RET-JDK
		return 1;
	}
}
`,
	"t/F.java": `package t;
public class F {
	private static int mode = 0;
	private static int other = 0;
	static void setMode(int m) { mode = m; }
	// Positive: only <clinit> writes mode in reached code.
	static int mode() {
		if (mode == 0) return 0; // POS-FIELD
		return 1;
	}
	// Negative: a reached method writes other.
	static int written() {
		other = 4;
		if (other == 0) return 0; // NEG-FIELD
		return 1;
	}
}
`,
	"t/Fin.java": `package t;
public class Fin {
	static int helper(Object x) {
		int r = 0;
		if (x == null) r = 5; // POS-BEFORE-FINALLY
		try {
			r++;
		} finally {
			if (x == null) r--; // NO-CLAIM-FINALLY
		}
		return r;
	}
	static int run(Object x) { return helper(x); }
}
`,
}

const wpScopes = `entries main t/Main.main:([Ljava/lang/String;)V
scope main entries=main cuts= mode=graph callbacks=escape adapters=param-facts,return-facts,field-facts why=Test.
adapter param-facts packages=t/ gate=wp why=Test.
adapter return-facts packages=t/ gate=wp why=Test.
adapter field-facts packages=t/ gate=wp why=Test.
`

// wpFixture compiles the test program and parses its scopes.
func wpFixture(t *testing.T, extra map[string]string, scopes string) (*World, string, *Config, map[string]string) {
	t.Helper()
	files := map[string]string{"t/Main.java": wpMain, "t/P.java": wpP}
	for k, v := range wpOthers {
		files[k] = v
	}
	for k, v := range extra {
		files[k] = v
	}
	w, classes := intraCompile(t, files)
	cfg, err := ParseConfig(scopes)
	if err != nil {
		t.Fatal(err)
	}
	return w, classes, cfg, files
}

// wpLines maps each marker to its "File.method Lline" prefix as intraDead prints it.
func wpMark(t *testing.T, files map[string]string, file, method, marker string) string {
	t.Helper()
	return fmt.Sprintf("%s.%s L%s ", file, method, lineOfMark(t, files["t/"+file+".java"], marker))
}

func wpHas(dead []string, prefix string) bool {
	for _, d := range dead {
		if strings.HasPrefix(d, prefix) {
			return true
		}
	}
	return false
}

// TestWholeProgramAdapters: positives are claimed by the adapter whose fact decides them,
// negatives by none, and the group's rewrite runs as the stock classes do.
func TestWholeProgramAdapters(t *testing.T) {
	w, classes, cfg, files := wpFixture(t, nil, wpScopes)
	stock := intraRun(t, classes, nil)
	// The counterexamples are real: each negative arm runs.
	if !strings.Contains(stock, "cb-null;") || !strings.HasPrefix(strings.Fields(stock)[6], "01") || strings.Fields(stock)[2] != "10" {
		t.Fatalf("the program does not run the negative arms: %q", stock)
	}
	dead := map[string][]string{}
	matches := map[string]*AdapterMatch{}
	for _, id := range []string{"param-facts", "return-facts", "field-facts"} {
		m, err := adapterImpls[id](w, cfg.Adapter(id))
		if err != nil {
			t.Fatal(err)
		}
		if m.Status != adapterApplied {
			t.Fatalf("%s: %s %s %v", id, m.Status, m.Reason, m.Detail)
		}
		matches[id] = m
		dead[id] = intraDead(m)
	}
	for _, c := range []struct{ id, file, method, marker string }{
		{"param-facts", "P", "pos", "POS-NULL"},
		{"param-facts", "P", "posInt", "POS-INT"},
		{"param-facts", "P", "reachedOnly", "POS-REACHED"},
		{"return-facts", "R", "fin", "POS-RET"},
		{"field-facts", "F", "mode", "POS-FIELD"},
		{"param-facts", "Fin", "helper", "POS-BEFORE-FINALLY"},
	} {
		if !wpHas(dead[c.id], wpMark(t, files, c.file, c.method, c.marker)) {
			t.Errorf("%s does not claim %s: %v", c.id, c.marker, dead[c.id])
		}
	}
	for _, c := range []struct{ file, method, marker string }{
		{"P", "cbTarget", "NEG-CB"}, {"P", "aliasCallee", "NEG-ALIAS"}, {"P", "mref", "NEG-MREF"}, {"Impl", "m", "NEG-IFACE"}, {"Base", "v", "NEG-SUPER"},
		{"Key", "compareTo", "NEG-JDK"}, {"P", "entryArg", "NEG-ENTRYARG"}, {"R", "virt", "NEG-RET-VIRT"},
		{"R", "iface", "NEG-RET-IFACE"}, {"R", "jdkSel", "NEG-RET-JDK"}, {"F", "written", "NEG-FIELD"},
		{"Fin", "helper", "NO-CLAIM-FINALLY"},
	} {
		for id, d := range dead {
			if wpHas(d, wpMark(t, files, c.file, c.method, c.marker)) {
				t.Errorf("%s claims %s: %v", id, c.marker, d)
			}
		}
	}
	// Each adapter claims only what its own fact adds: no arm twice.
	seen := map[string]string{}
	for id, d := range dead {
		for _, a := range d {
			if prev, ok := seen[a]; ok {
				t.Errorf("%s and %s both claim %s", prev, id, a)
			}
			seen[a] = id
		}
	}
	// The group's rewrite: one jar, valid bytecode, the same output.
	rw, err := gateRewrite(w, cfg, cfg.Adapter("param-facts"), matches)
	if err != nil {
		t.Fatal(err)
	}
	if got := intraRun(t, classes, rw); got != stock {
		t.Errorf("rewritten: %q, stock: %q", got, stock)
	}
	// escaped=top only removes claims.
	cfgTop, err := ParseConfig(strings.ReplaceAll(wpScopes, "gate=wp", "gate=wp escaped=top"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := matchParamFacts(w, cfgTop.Adapter("param-facts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range intraDead(m) {
		if !wpHas(dead["param-facts"], strings.Join(strings.Fields(a)[:2], " ")+" ") {
			t.Errorf("escaped=top claims more: %s", a)
		}
	}
}

// TestWholeProgramClosedWorld: what turns the engine, or the field facts, off.
func TestWholeProgramClosedWorld(t *testing.T) {
	refl := `package t;
public class Refl {
	static Object load() throws Exception { return Class.forName("t.P"); }
	static Object named(String n) throws Exception { return Class.forName(n); }
	static Object two() throws Exception { Class.forName("t.P"); return Class.forName("t.P"); }
	static Object field(Object o) throws Exception { return o.getClass().getDeclaredField("k").get(o); }
	static Object beans(Object o) throws Exception { return java.beans.Introspector.getBeanInfo(o.getClass()); }
	static native int nat();
}
`
	const (
		load  = "reflect t/Refl.load:()Ljava/lang/Object; t/P why=Test.\n"
		named = "reflect t/Refl.named:(Ljava/lang/String;)Ljava/lang/Object; t/P why=Test.\n"
		two   = "reflect t/Refl.two:()Ljava/lang/Object; t/P why=Test.\n"
		field = "reflect t/Refl.field:(Ljava/lang/Object;)Ljava/lang/Object; t/Key why=Test.\n"
	)
	for _, c := range []struct {
		name, calls, reflect string
		param, field         string // the status of param-facts and of field-facts
	}{
		{"Class.forName of its reflect line's constant", `Refl.load();`, load, adapterApplied, adapterApplied},
		{"an unresolved reflective call turns everything off", `Refl.load();`, "", adapterPreconditionFailed, adapterPreconditionFailed},
		{"Class.forName of a name not constant", `Refl.named("t.P");`, named, adapterPreconditionFailed, adapterPreconditionFailed},
		{"two reflective calls under one reflect line", `Refl.two();`, two, adapterPreconditionFailed, adapterPreconditionFailed},
		{"reflection other than Class.forName, even resolved", `Refl.field(new Key(1));`, field, adapterPreconditionFailed, adapterPreconditionFailed},
		{"a JDK API that reflects turns everything off", `Refl.beans(new Key(1));`, "", adapterPreconditionFailed, adapterPreconditionFailed},
		{"a reached native method turns everything off", `Refl.nat();`, "", adapterPreconditionFailed, adapterPreconditionFailed},
	} {
		main := strings.Replace(wpMain, "System.out.println(out);", "try { "+c.calls+" } catch (Exception e) { }\n\t\tSystem.out.println(out);", 1)
		w, _, cfg, _ := wpFixture(t, map[string]string{"t/Refl.java": refl, "t/Main.java": main}, wpScopes+c.reflect)
		for id, want := range map[string]string{"param-facts": c.param, "field-facts": c.field} {
			m, err := adapterImpls[id](w, cfg.Adapter(id))
			if err != nil {
				t.Fatal(err)
			}
			if m.Status != want {
				t.Errorf("%s: %s is %s (%s), want %s", c.name, id, m.Status, m.Reason, want)
			}
		}
	}
	// No scopes file: the matcher fails, and so the adapter is not applied.
	w, _, _, _ := wpFixture(t, nil, wpScopes)
	if _, err := matchParamFacts(w, &AdapterDef{ID: "param-facts", Args: map[string]string{"packages": "t/"}}); err == nil {
		t.Error("matched without the scopes file")
	}
}

// TestWholeProgramFacts: the value rules the soundness argument leans on.
func TestWholeProgramFacts(t *testing.T) {
	// The JVM narrows a boolean (and may narrow byte, char, short) stored into a field or
	// returned: a value outside the type's range is any int.
	two := intraVal{kind: avInt, size: 1, lo: 2, hi: 2, origin: 4}
	if v := narrowTo(two, "Z"); v.lo != intMin || v.hi != intMax || v.origin != -1 {
		t.Errorf("boolean 2: %v", v)
	}
	if v := narrowTo(two, "B"); v.lo != 2 || v.hi != 2 {
		t.Errorf("byte 2: %v", v)
	}
	if v := narrowTo(intraVal{kind: avInt, size: 1, lo: 0, hi: 70000}, "C"); v.lo != intMin {
		t.Errorf("char 70000: %v", v)
	}
	if v := defaultValue("Ljava/lang/Object;"); v.nul != nulNull {
		t.Errorf("default reference %v", v)
	}
	if v := defaultValue("I"); v.lo != 0 || v.hi != 0 {
		t.Errorf("default int %v", v)
	}
	if b := finallyBound(&Method{Code: make([]byte, 40), Handlers: []Handler{{Start: 10, End: 20, Target: 30, Catch: "java/lang/Exception"}, {Start: 12, End: 20, Target: 25}}}); b != 12 {
		t.Errorf("finally bound %d", b)
	}
	for ref, want := range map[MemberRef]bool{
		{Class: "java/lang/reflect/Method", Name: "invoke"}:      true,
		{Class: "java/beans/Introspector", Name: "getBeanInfo"}:  true,
		{Class: "java/util/logging/Logger", Name: "getLogger"}:   true,
		{Class: "java/sql/DriverManager", Name: "getConnection"}: true,
		{Class: "com/sun/jndi/ldap/LdapCtx", Name: "lookup"}:     true,
		{Class: "jdk/jshell/JShell", Name: "create"}:             true,
		{Class: "java/lang/Class", Name: "getDeclaredMethod"}:    true,
		{Class: "java/lang/Class", Name: "forName"}:              false,
		{Class: "java/lang/ClassLoader", Name: "getResource"}:    false,
		{Class: "java/util/ArrayList", Name: "add"}:              false,
	} {
		if wpJDKReflective(ref) != want {
			t.Errorf("wpJDKReflective(%v) = %v", ref, !want)
		}
	}
}

// TestWholeProgramOnV180: on the v1.8.0 classes (STATICREACH_CLASSES_180), the three
// adapters claim the units an earlier standalone prototype found (IPARAM, IRET) and the field fact
// of ToolIO.mode, with the scopes file of the repository.
func TestWholeProgramOnV180(t *testing.T) {
	dir := os.Getenv("STATICREACH_CLASSES_180")
	if dir == "" {
		t.Skip("STATICREACH_CLASSES_180 not set")
	}
	w, err := NewWorld([]string{dir}, testJDK(t))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	cfg, err := loadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	pu := "tla2sany/modanalyzer/ParseUnit."
	for _, c := range []struct {
		id  string
		has []string
	}{
		{"param-facts", []string{
			pu + "<init>:(Ltla2sany/modanalyzer/SpecObj;Lutil/NamedInputStream;)V 27 1",
			pu + "handleExtensions:(Ltla2sany/modanalyzer/ModulePointer;Ltla2sany/modanalyzer/ModulePointer;)V 1 0",
			"tla2sany/semantic/StandardModules.isDefinedInStandardModule:(Ltla2sany/semantic/SemanticNode;)Z 1 1",
			"tla2sany/semantic/ThmOrAssumpDefNode.construct:(ZLtla2sany/semantic/LevelNode;Ltla2sany/semantic/ModuleNode;Ltla2sany/semantic/SymbolTable;[Ltla2sany/semantic/FormalParamNode;)V 18 0"}},
		{"return-facts", []string{"tla2sany/semantic/NewSymbNode.levelCheck:(ILtla2sany/semantic/Errors;)Z 58 1"}},
		{"field-facts", []string{pu + "parseFile:(Ltla2sany/semantic/Errors;ZLjava/lang/String;Ltla2sany/modanalyzer/ParseUnit;Ltla2sany/output/SanyOutput;)V 40 1"}},
	} {
		m, err := adapterImpls[c.id](w, cfg.Adapter(c.id))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, u := range m.Units {
			got[fmt.Sprintf("%s %d %d", u.Method.Key(), u.Ordinal, u.Arm)] = true
		}
		if m.Status != adapterApplied {
			t.Errorf("%s: %s %s", c.id, m.Status, m.Reason)
		}
		for _, h := range c.has {
			if !got[h] {
				t.Errorf("%s: no %s", c.id, h)
			}
		}
		// ModuleNode.getExtendedModuleSet(false) is called by the XML export, which an
		// entry set reaches: its arm is live in the jar and never claimed.
		for u := range got {
			if strings.HasPrefix(u, "tla2sany/semantic/ModuleNode.getExtendedModuleSet:(Z)") {
				t.Errorf("%s claims %s", c.id, u)
			}
		}
	}
}

// TestWholeProgramPackagePrivate: a package-private PA.m, overridden by PB.m in the same
// package, and redeclared (not overridden) by PC.m in another package. On a PC object,
// a call of PA.m or PB.m selects PB.m (JVMS 5.4.6), which neither World.Select nor the
// reach's resolved extra target names for the PA.m call: PB.m's parameter must not be
// taken from the PB.m call alone.
func TestWholeProgramPackagePrivate(t *testing.T) {
	pa := "package t;\npublic class PA { int m(Object o) { return 0; } }\n"
	pb := "package t;\npublic class PB extends PA {\n\tint m(Object o) {\n\t\tif (o == null) return 7; // NEG-PKG\n\t\treturn 1;\n\t}\n}\n"
	pc := "package t.q;\npublic class PC extends t.PB { public int m(Object o) { return 2; } }\n"
	main := strings.Replace(wpMain, "System.out.println(out);",
		"PA pa = new t.q.PC();\n\t\tPB pb = new t.q.PC();\n\t\tout.append(' ').append(pb.m(new Object())).append(pa.m(null));\n\t\tSystem.out.println(out);", 1)
	w, classes, cfg, files := wpFixture(t, map[string]string{"t/PA.java": pa, "t/PB.java": pb, "t/q/PC.java": pc, "t/Main.java": main}, wpScopes)
	files["t/PB.java"] = pb
	if out := intraRun(t, classes, nil); !strings.HasSuffix(strings.TrimSpace(out), " 17") {
		t.Fatalf("PA.m on a PC does not select PB.m: %q", out)
	}
	for _, id := range []string{"param-facts", "return-facts", "field-facts"} {
		m, err := adapterImpls[id](w, cfg.Adapter(id))
		if err != nil {
			t.Fatal(err)
		}
		if d := intraDead(m); wpHas(d, wpMark(t, files, "PB", "m", "NEG-PKG")) {
			t.Errorf("%s claims the null arm of PB.m: %v", id, d)
		}
		// PB.m could as well be reached by nothing else, its calls and writes then in
		// no round: the engine is off, not just the signature TOP.
		if m.Status != adapterPreconditionFailed || !strings.Contains(m.Reason, "package-private") {
			t.Errorf("%s: %s (%s), want the precondition failed on the package-private call", id, m.Status, m.Reason)
		}
	}
}

// TestWholeProgramSelectionGaps: where the JVM may run application code the reach does
// not reach, the engine is off, since that code's calls and writes are in no round.
func TestWholeProgramSelectionGaps(t *testing.T) {
	// A private A.m overrides nothing: on a B, I.m's default runs (and writes G.g),
	// though World.Select picks A.m.
	priv := map[string]string{
		"t/G.java":   "package t;\npublic class G {\n\tstatic int g = 0;\n\tstatic int read() {\n\t\tif (G.g == 0) return 0; // NEG-PRIV\n\t\treturn 1;\n\t}\n}\n",
		"t/PI.java":  "package t;\npublic interface PI { default void m() { G.g = 1; } }\n",
		"t/PA2.java": "package t;\npublic class PA2 { private void m() { } }\n",
		"t/PB2.java": "package t;\npublic class PB2 extends PA2 implements PI { }\n",
	}
	priv["t/Main.java"] = strings.Replace(wpMain, "System.out.println(out);",
		"PI pi = new PB2();\n\t\tpi.m();\n\t\tout.append(' ').append(G.read());\n\t\tSystem.out.println(out);", 1)
	w, classes, cfg, _ := wpFixture(t, priv, wpScopes)
	if out := intraRun(t, classes, nil); !strings.HasSuffix(strings.TrimSpace(out), " 1") {
		t.Fatalf("I.m's default does not run on a PB2: %q", out)
	}
	m, err := matchFieldFacts(w, cfg.Adapter("field-facts"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterPreconditionFailed || !strings.Contains(m.Reason, "private") {
		t.Errorf("private selection: %s (%s) %v", m.Status, m.Reason, intraDead(m))
	}

	// An entry takes an Out, which nothing instantiates: a harness subclass of Out
	// inherits Out.put, which runs (and writes H.h) though the reach does not reach it.
	out := map[string]string{
		"t/H.java":   "package t;\npublic class H {\n\tstatic int h = 0;\n\tstatic int read() {\n\t\tif (H.h == 0) return 0;\n\t\treturn 1;\n\t}\n}\n",
		"t/Out.java": "package t;\npublic class Out { void put() { H.h = 1; } }\n",
		"t/Ent.java": "package t;\npublic class Ent { public static int run(Out o) { o.put(); return H.read(); } }\n",
	}
	w, _, cfg, _ = wpFixture(t, out, "entries ent t/Ent.run:(Lt/Out;)I\n"+wpScopes)
	m, err = matchFieldFacts(w, cfg.Adapter("field-facts"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterPreconditionFailed || !strings.Contains(m.Reason, "harness subclass") {
		t.Errorf("outside inheritance: %s (%s) %v", m.Status, m.Reason, intraDead(m))
	}
}
