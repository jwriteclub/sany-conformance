// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Tests of the intraprocedural dead-arm adapters (intra.go, retest.go, assertoff.go,
// nullderef.go) on small classes javac compiles here, and of their shared gate.

// intraCompile compiles Java sources (path under the source root -> text) and returns
// the world and the classes directory.
func intraCompile(t *testing.T, files map[string]string) (*World, string) {
	t.Helper()
	jdk := testJDK(t)
	dir := t.TempDir()
	var srcs []string
	for name, text := range files {
		p := filepath.Join(dir, "src", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, p)
	}
	sort.Strings(srcs)
	out := filepath.Join(dir, "classes")
	if b, err := exec.Command(filepath.Join(jdk, "bin/javac"), append([]string{"--release", "11", "-nowarn", "-d", out}, srcs...)...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	w, err := NewWorld([]string{out}, jdk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w, out
}

// intraDead lists an adapter's dead arms as "Class.method ordinal arm why", sorted, with
// the source line of the branch.
func intraDead(m *AdapterMatch) []string {
	var out []string
	for _, l := range m.Detail {
		f := strings.Split(l, "\t")
		if f[0] != "dead" {
			continue
		}
		key := f[1][:strings.Index(f[1], ":")]
		key = key[strings.LastIndex(key, "/")+1:]
		out = append(out, fmt.Sprintf("%s L%s arm%s %s", key, f[4], f[3], f[5]))
	}
	sort.Strings(out)
	return out
}

// intraRun runs t.Main with the stock classes, or with rewritten ones in their place,
// under -Xverify:all and any extra JVM flags.
func intraRun(t *testing.T, classes string, rewritten map[string][]byte, flags ...string) string {
	t.Helper()
	cp := classes
	if rewritten != nil {
		cp = t.TempDir()
		err := filepath.Walk(classes, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(classes, p)
			data := readAll(t, p)
			if rw, ok := rewritten[strings.TrimSuffix(rel, ".class")]; ok {
				data = rw
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(cp, rel)), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(cp, rel), data, 0o644)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	args := append(append([]string{"-Xverify:all"}, flags...), "-cp", cp, "t.Main")
	b, err := exec.Command(filepath.Join(testJDK(t), "bin/java"), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, b)
	}
	return strings.TrimSpace(string(b))
}

// lineOfMark is the 1-based line of the source line holding marker.
func lineOfMark(t *testing.T, src, marker string) string {
	t.Helper()
	for i, l := range strings.Split(src, "\n") {
		if strings.Contains(l, marker) {
			return fmt.Sprint(i + 1)
		}
	}
	t.Fatalf("no %q", marker)
	return ""
}

const retestSrc = `package t;
public class R {
	static boolean flag = true;
	// Positive: the second test of temp repeats the first, with no store between.
	public static int retest(int temp) {
		if (temp > 1) return 1;
		int x = 0;
		if (temp > 1) { x = 5; } // RETEST
		return x;
	}
	// Positive: a boolean local set once to true.
	public static boolean once(boolean b) {
		boolean ret = true;
		return b && ret; // ONCE
	}
	// Positive: i2c gives [0, 65535].
	public static int narrowed(int c) {
		int x = (char) c;
		if (x < 0) return -1; // I2C
		return x;
	}
	// Negative: a store between the tests.
	public static int stored(int temp) {
		if (temp > 1) return 1;
		temp = temp * 3;
		if (temp > 1) return 2; // STORED
		return 0;
	}
	// Negative: iinc between the tests.
	public static int incremented(int temp) {
		if (temp > 1) return 1;
		temp++;
		if (temp > 1) return 2; // INCREMENTED
		return 0;
	}
	// Negative: a char parameter is any int (only javac narrows what callers pass).
	public static int param(char c) {
		if (c < 0) return -1; // PARAM
		return c;
	}
	// Negative: a boolean field is any int.
	public static int field() {
		if (flag) return 1; // FIELD
		return 0;
	}
	// Negative: a handler sees every state of its range.
	public static int handler(String s) {
		int t = 0;
		try {
			t = 1;
			s.length();
			t = 2;
		} catch (RuntimeException e) {
			if (t == 0) return 7; // HANDLER
		}
		return t;
	}
	// Negative: a finally block; the method is left alone.
	public static int fin(int temp) {
		try {
			if (temp > 1) return 1;
			if (temp > 1) return 2; // FINALLY
			return 0;
		} finally {
			flag = !flag;
		}
	}
	// Negative: a loop counter.
	public static int loop() {
		int n = 0;
		for (int i = 0; i < 10; i++) n += i; // LOOP
		return n;
	}
	// Negative: a switch is never decided.
	public static int sw() {
		int k = 2;
		switch (k) { case 1: return 10; case 2: return 20; default: return 30; } // SWITCH
	}
}
`

const retestMain = `package t;
public class Main {
	public static void main(String[] a) {
		StringBuilder b = new StringBuilder();
		for (int i = -3; i < 4; i++) {
			b.append(R.retest(i)).append(R.stored(i)).append(R.incremented(i)).append(R.fin(i)).append(R.narrowed(i * 40000)).append(' ');
		}
		b.append(R.once(true)).append(R.once(false)).append(R.param('x')).append(R.field()).append(R.handler(null)).append(R.handler("s")).append(R.loop()).append(R.sw());
		System.out.println(b);
	}
}
`

// TestRedundantIntRetest: the adapter decides exactly the positive cases, and its
// rewrite is valid bytecode that computes the same.
func TestRedundantIntRetest(t *testing.T) {
	w, classes := intraCompile(t, map[string]string{"t/R.java": retestSrc, "t/Main.java": retestMain})
	d := &AdapterDef{ID: "redundant-int-retest", Args: map[string]string{"packages": "t/"}}
	m, err := matchRedundantIntRetest(w, d)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterApplied || m.Proof["methods_failed"] != 0 || m.Proof["methods_finally"] != 1 {
		t.Fatalf("status %s %s, proof %v", m.Status, m.Reason, m.Proof)
	}
	want := []string{
		"R.narrowed L" + lineOfMark(t, retestSrc, "I2C") + " arm0 decided",
		"R.once L" + lineOfMark(t, retestSrc, "ONCE") + " arm1 decided",
		"R.retest L" + lineOfMark(t, retestSrc, "RETEST") + " arm0 decided",
	}
	if got := intraDead(m); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("dead arms:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if m.Sites != 3 || len(m.Units) != 3 || len(m.Dead) != 3 || !m.SkipUnitless {
		t.Errorf("sites %d, units %d, dead %d", m.Sites, len(m.Units), len(m.Dead))
	}
	stock := intraRun(t, classes, nil)
	if got := intraRun(t, classes, m.Rewrite); got != stock {
		t.Errorf("rewritten: %s\nstock: %s", got, stock)
	}
	if len(m.Rewrite) != 1 || m.Rewrite["t/R"] == nil {
		t.Errorf("rewrites %d classes", len(m.Rewrite))
	}
}

const nullSrc = `package t;
public class N {
	String f = "f";
	static String get(int i) { return i > 0 ? "s" + i : null; }
	static int use(String s) { return s == null ? 0 : 1; }
	// Positive: dereferenced, then tested.
	public static int deref(int i) {
		String s = get(i);
		int n = s.length();
		if (s != null) n++; // DEREF
		return n;
	}
	// Positive: freshly allocated.
	public static int fresh() {
		Object o = new Object();
		if (o != null) return 1; // FRESH
		return -1;
	}
	// Negative: passed to a static method is no dereference.
	public static int passed(int i) {
		String s = get(i);
		int n = use(s);
		if (s != null) n++; // PASSED
		return n;
	}
	// Negative: a store between the dereference and the test.
	public static int stored(int i) {
		String s = get(i);
		int n = s.length();
		s = get(-i);
		if (s != null) n++; // STORED
		return n;
	}
	// Negative: the handler of a dereference that threw.
	public static int handler(int i) {
		String s = get(i);
		try {
			return s.length();
		} catch (NullPointerException e) {
			if (s == null) return -1; // HANDLER
			return -2;
		}
	}
	// Negative: a field is read again; another thread or call may have changed it.
	public int field() {
		int n = f.length();
		if (f != null) n++; // FIELD
		return n;
	}
	// Negative: the dereference is on one path only.
	public static int onePath(int i) {
		String s = get(i);
		int n = 0;
		if (i > 5) n = s.length();
		if (s != null) n++; // ONEPATH
		return n;
	}
}
`

const nullMain = `package t;
public class Main {
	public static void main(String[] a) {
		StringBuilder b = new StringBuilder();
		for (int i = 1; i < 4; i++) b.append(N.deref(i)).append(N.passed(i)).append(N.passed(-i)).append(N.handler(i)).append(N.handler(-i)).append(N.onePath(i)).append(' ');
		try { N.stored(1); } catch (NullPointerException e) { b.append("npe "); }
		try { N.deref(-1); } catch (NullPointerException e) { b.append("npe "); }
		b.append(N.fresh()).append(new N().field());
		System.out.println(b);
	}
}
`

// TestNullAfterDeref: only a test of a dereferenced (or fresh) local is decided.
func TestNullAfterDeref(t *testing.T) {
	w, classes := intraCompile(t, map[string]string{"t/N.java": nullSrc, "t/Main.java": nullMain})
	d := &AdapterDef{ID: "null-after-deref", Args: map[string]string{"packages": "t/"}}
	m, err := matchNullAfterDeref(w, d)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterApplied || m.Proof["methods_failed"] != 0 {
		t.Fatalf("status %s %s, proof %v", m.Status, m.Reason, m.Proof)
	}
	want := []string{
		"N.deref L" + lineOfMark(t, nullSrc, "DEREF") + " arm1 decided",
		"N.fresh L" + lineOfMark(t, nullSrc, "FRESH") + " arm1 decided",
	}
	if got := intraDead(m); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("dead arms:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Only tests that never jump are decided.
	if m.Proof["conditionals_always_jump"] != 0 {
		t.Errorf("an always-jump decision: %v", m.Proof)
	}
	stock := intraRun(t, classes, nil)
	if got := intraRun(t, classes, m.Rewrite); got != stock {
		t.Errorf("rewritten: %s\nstock: %s", got, stock)
	}
}

const assertSrc = `package t;
public class A {
	final Object x, y;
	A(Object x, Object y) {
		this.x = x;
		this.y = y;
		assert x == null || y != null : "y needed"; // ASSERT
	}
	static int check(int v) {
		assert v > 0; // SIMPLE
		return v;
	}
}
`

const assertMain = `package t;
public class Main {
	public static void main(String[] a) {
		StringBuilder b = new StringBuilder();
		try { new A("x", null); b.append("no-assert "); } catch (AssertionError e) { b.append("assert "); }
		try { A.check(-1); b.append("no-assert "); } catch (AssertionError e) { b.append("assert "); }
		b.append(A.check(3));
		System.out.println(b);
	}
}
`

// assertDef is the adapter with a rubric holding these lines, under a temporary root.
func assertDef(t *testing.T, rubric string) *AdapterDef {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "oracle.conf"), []byte(rubric), 0o644); err != nil {
		t.Fatal(err)
	}
	return &AdapterDef{ID: "assert-disabled", Root: root, Args: map[string]string{"packages": "t/", "rubric": "oracle.conf"}}
}

const goodRubric = "# rubric\njvm-flag\t-Xss1m\njvm-flag\t-Xmx2g\nenv\tLC_ALL=C.UTF-8\n"

// TestAssertDisabled: assertion bodies are dead under a rubric without -ea, the rewrite
// behaves as stock without -ea (and, as it must, not with it), and the precondition
// fails closed on the rubric, on assertion-status setters and per class on the
// initialisation window.
func TestAssertDisabled(t *testing.T) {
	w, classes := intraCompile(t, map[string]string{"t/A.java": assertSrc, "t/Main.java": assertMain})
	m, err := matchAssertDisabled(w, assertDef(t, goodRubric))
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterApplied || m.Proof["classes_qualified"] != 1 || m.Proof["classes_refused"] != 0 {
		t.Fatalf("status %s %s, proof %v", m.Status, m.Reason, m.Proof)
	}
	la, ls := lineOfMark(t, assertSrc, "ASSERT"), lineOfMark(t, assertSrc, "SIMPLE")
	want := []string{
		"A.<init> L" + la + " arm0 decided", "A.<init> L" + la + " arm0 unreached", "A.<init> L" + la + " arm0 unreached",
		"A.<init> L" + la + " arm1 unreached", "A.<init> L" + la + " arm1 unreached",
		"A.check L" + ls + " arm0 decided", "A.check L" + ls + " arm0 unreached", "A.check L" + ls + " arm1 unreached",
	}
	if got := intraDead(m); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("dead arms:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	stock := intraRun(t, classes, nil)
	if stock != "no-assert no-assert 3" {
		t.Fatalf("stock run: %s", stock)
	}
	if got := intraRun(t, classes, m.Rewrite); got != stock {
		t.Errorf("rewritten: %s, stock: %s", got, stock)
	}
	if got := intraRun(t, classes, m.Rewrite, "-ea"); got != stock {
		t.Errorf("rewritten with -ea: %s (the rewrite removes the assertions)", got)
	}
	if got := intraRun(t, classes, nil, "-ea"); got != "assert assert 3" {
		t.Errorf("stock with -ea: %s", got)
	}
	for _, bad := range []string{"jvm-flag\t-ea\n", "jvm-flag\t-enableassertions:t...\n", "jvm-flag\t-esa\n", "jvm-flag\t@more.args\n",
		"jvm-flag\t-javaagent:x.jar\n", "jvm-flag\t-Xrunjdwp:transport=dt_socket\n", "jvm-flag\t--patch-module=java.base=p\n",
		"jvm-flag\t-Xbootclasspath/a:x.jar\n", "jvm-flag\t-p\n", "jvm-flag\t-Djava.security.manager=t.M\n",
		"jvm-flag \t-ea\n", "jvm-flag\t-Djava.system.class.loader=t.L\n", "env\tJAVA_TOOL_OPTIONS=-ea\n", "# nothing\n"} {
		m, err := matchAssertDisabled(w, assertDef(t, goodRubric+bad))
		if bad == "# nothing\n" {
			m, err = matchAssertDisabled(w, assertDef(t, bad))
		}
		if err != nil {
			t.Fatal(err)
		}
		if m.Status != adapterPreconditionFailed || m.Rewrite != nil || len(m.Units) != 0 {
			t.Errorf("rubric %q: status %s", bad, m.Status)
		}
	}
	if m, err := matchAssertDisabled(w, &AdapterDef{ID: "assert-disabled", Args: map[string]string{"packages": "t/", "rubric": "oracle.conf"}}); err != nil || m.Status != adapterPreconditionFailed {
		t.Errorf("no root: %v %v", m, err)
	}
}

// TestAssertDisabledFailsClosed: a setter anywhere in the build fails the adapter; a
// class whose supertype's static initialiser can run it before its field is set, or
// whose field is not javac's, keeps its assertions.
func TestAssertDisabledFailsClosed(t *testing.T) {
	setter := `package t;
public class S { static void on() { ClassLoader.getSystemClassLoader().setDefaultAssertionStatus(true); } }
`
	w, _ := intraCompile(t, map[string]string{"t/A.java": assertSrc, "t/S.java": setter})
	m, err := matchAssertDisabled(w, assertDef(t, goodRubric))
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterPreconditionFailed || !strings.Contains(m.Reason, "setDefaultAssertionStatus") {
		t.Errorf("setter: %s %s", m.Status, m.Reason)
	}
	window := map[string]string{
		"t/Base.java": `package t;
public class Base { static Object made = new Sub(); }
`,
		"t/Sub.java": `package t;
public class Sub extends Base { Sub() { assert made != null; } }
`,
		"t/Main.java": `package t;
public class Main { public static void main(String[] a) { try { new Sub(); System.out.println("ok"); } catch (AssertionError e) { System.out.println("assertion ran: " + e); } } }
`,
		"t/Fake.java": `package t;
public class Fake {
	static final boolean $assertionsDisabled = Boolean.getBoolean("t.fake");
	static int f(int v) { if (!$assertionsDisabled) { if (v < 0) return -1; } return v; }
}
`,
	}
	w, classes := intraCompile(t, window)
	m, err = matchAssertDisabled(w, assertDef(t, goodRubric))
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterNoMatch || m.Proof["classes_refused"] != 2 || m.Proof["classes_qualified"] != 0 {
		t.Errorf("status %s, proof %v, detail %v", m.Status, m.Proof, m.Detail)
	}
	// The counterexample is real: without -ea, Sub's assertion runs (and fails) in the
	// window, because Base.<clinit> constructs a Sub before Sub's field is set.
	if got := intraRun(t, classes, nil); got != "assertion ran: java.lang.AssertionError" {
		t.Errorf("window: %s", got)
	}
	var reasons []string
	for _, l := range m.Detail {
		if strings.HasPrefix(l, "refused\t") {
			reasons = append(reasons, l)
		}
	}
	if len(reasons) != 2 || !strings.Contains(reasons[0], "t/Fake\t(a)") || !strings.Contains(reasons[1], "t/Sub\t(c)") {
		t.Errorf("refusals: %v", reasons)
	}
}

// TestIntraEngineEdges: what the engine refuses or keeps apart.
func TestIntraEngineEdges(t *testing.T) {
	// A conditional whose jump goes to the next instruction has arms JaCoCo counts apart
	// that go to the same place; it is never decided. javac does not emit one, so the
	// method is patched: `iconst_1; ifeq +3; return` in a method body `return;`.
	if cmpDecide(0, 1, 1, 1, 1) != 1 || cmpDecide(1, 1, 1, 1, 1) != 0 || cmpDecide(2, 0, 3, 4, 9) != 1 || cmpDecide(4, 0, 3, 3, 9) != 0 || cmpDecide(3, 0, 3, 2, 9) != -1 {
		t.Error("cmpDecide")
	}
	if lo, hi, ok := relRange(2, intMin); !ok || lo <= hi {
		t.Errorf("x < MIN is empty: %d %d", lo, hi)
	}
	// Joins: unlike sizes give other; origins survive only when equal.
	a := intraVal{kind: avInt, size: 1, lo: 1, hi: 1, origin: 3}
	b := intraVal{kind: avInt, size: 1, lo: 5, hi: 5, origin: 3}
	if j := a.join(b); j.lo != 1 || j.hi != 5 || j.origin != 3 {
		t.Errorf("join %v", j)
	}
	if j := a.join(avOtherOf(2)); j.kind != avOther {
		t.Errorf("join of sizes %v", j)
	}
	if j := a.join(avRefTop()); j.kind != avOther || j.origin != -1 {
		t.Errorf("join of kinds %v", j)
	}
	// A long store over a slot clears the origin of an int loaded from its second slot.
	s := &intraState{f: &intraFacts{ints: true}, loc: []intraVal{avIntTop(), avIntTop(), avIntTop()}}
	s.push(s.loc[1].withOrigin(1))
	s.push(avOtherOf(2))
	s.store(0, s.pop())
	if s.stack[0].origin != -1 || s.loc[1].kind != avOther {
		t.Errorf("long store: stack %v locals %v", s.stack, s.loc)
	}
	// A store into the second slot of a long breaks the long.
	s = &intraState{f: &intraFacts{}, loc: []intraVal{avOtherOf(2), avOtherOf(1), avIntTop()}}
	s.store(1, avIntTop())
	if s.loc[0].size != 1 {
		t.Errorf("broken long %v", s.loc)
	}

	src := `package t;
public class E {
	static int next(int v) { return v; }
}
`
	w, _ := intraCompile(t, map[string]string{"t/E.java": src})
	m := w.Classes["t/E"].MethodBy["next:(I)I"]
	// Each negation keeps its type: ineg an int, lneg and dneg two slots, fneg one.
	for op, want := range map[uint8]intraVal{116: avIntTop(), 117: avOtherOf(2), 118: avOtherOf(1), 119: avOtherOf(2)} {
		st := &intraState{m: m, f: &intraFacts{ints: true}}
		st.push(intraVal{kind: avOther, size: want.size, origin: -1})
		st.exec(Insn{Op: op})
		if st.err != nil || len(st.stack) != 1 || st.stack[0] != want {
			t.Errorf("negation %d: %v %v", op, st.stack, st.err)
		}
	}
	// iload_0; ireturn -> iconst_1; ifeq +3; ... rebuilt as: iconst_1 ifeq(+3) iload_0 ireturn
	m.Code = []byte{0x04, 0x99, 0x00, 0x03, 0x1a, 0xac}
	m.insns = nil
	f := &intraFacts{ints: true, allow: func(*Method, []Insn, int) (bool, bool) { return true, true }}
	r, err := intraAnalyse(m, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.decided) != 0 || len(r.deadArms()) != 0 {
		t.Errorf("a jump to the next instruction was decided: %v", r.decided)
	}
	// The same with a real target is decided (ifeq on 1 never jumps).
	m.Code = []byte{0x04, 0x99, 0x00, 0x05, 0x1a, 0xac, 0x1a, 0xac}
	m.insns = nil
	if r, err = intraAnalyse(m, f); err != nil || r.decided[1] != 0 {
		t.Errorf("decided %v %v", r.decided, err)
	}
	// jsr fails the method.
	m.Code = []byte{0xa8, 0x00, 0x03, 0xb1}
	m.insns = nil
	if _, err := intraAnalyse(m, f); err == nil {
		t.Error("jsr analysed")
	}
	// The stack map parser: in javac's code every frame sits on a jump or handler target.
	w2, _ := intraCompile(t, map[string]string{"t/R.java": retestSrc})
	frames := 0
	for _, m := range w2.Classes["t/R"].Methods {
		insns, err := m.Decode()
		if err != nil {
			t.Fatal(err)
		}
		offs, err := m.FrameOffsets()
		if err != nil {
			t.Fatal(err)
		}
		targets := jumpTargets(m, insns)
		for _, off := range offs {
			frames++
			if targets[off] == 0 {
				t.Errorf("%s: a frame at %d, which is no target", m.Key(), off)
			}
		}
	}
	if frames < 10 {
		t.Errorf("only %d frames parsed", frames)
	}
}

func init() {
	// Two members of one gate group and a third that conflicts with the first, on the
	// count fixture's class fx/Lib.
	patched := func(w *World, at int) map[string][]byte {
		c := w.Classes["fx/Lib"]
		b := append([]byte(nil), c.raw...)
		b[at] ^= 0xff
		return map[string][]byte{"fx/Lib": b}
	}
	unit := func(w *World, ordinal, arm int) []AdapterUnit {
		m, err := w.MethodByRef("fx/Lib.classify:(I)I")
		if err != nil {
			return nil
		}
		return []AdapterUnit{{Method: m, Ordinal: ordinal, Arm: arm}}
	}
	adapterImpls["fx-g1"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
		return &AdapterMatch{Status: adapterApplied, Sites: 1, Units: unit(w, 1, -1), Rewrite: patched(w, 20)}, nil
	}
	adapterImpls["fx-g2"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
		if d.Args["fail"] != "" {
			return &AdapterMatch{Status: adapterPreconditionFailed, Reason: "told to", Units: unit(w, 5, 3)}, nil
		}
		return &AdapterMatch{Status: adapterApplied, Sites: 1, Units: unit(w, 5, 3), Rewrite: patched(w, 30)}, nil
	}
	adapterImpls["fx-g3"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
		return &AdapterMatch{Status: adapterApplied, Sites: 1, Units: unit(w, 5, 3), Rewrite: patched(w, 20)}, nil
	}
}

// TestGateGroup: the members of a gate group are gated by one record of one jar that
// carries every applied member's rewrite: identical applies all of them, anything else
// none; members may not change the same byte.
func TestGateGroup(t *testing.T) {
	fx, err := filepath.Abs("testdata/count")
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWorld([]string{filepath.Join(fx, "classes")}, testJDK(t))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	decls := "adapter fx-g1 gate=fx-group why=G1.\nadapter fx-g2 gate=fx-group why=G2.\n"
	cfg, err := ParseConfig(strings.Replace(string(readAll(t, filepath.Join(fx, "scopes.conf"))), "mode=graph why=", "mode=graph adapters=fx-g1,fx-g2 why=", 1) + decls)
	if err != nil {
		t.Fatal(err)
	}
	matches := matchAll(w, cfg, []*AdapterDef{cfg.Adapter("fx-g1")})
	if len(matches) != 2 {
		t.Fatalf("matched %d, want both members", len(matches))
	}
	rw, err := gateRewrite(w, cfg, cfg.Adapter("fx-g1"), matches)
	if err != nil {
		t.Fatal(err)
	}
	stock := w.Classes["fx/Lib"].raw
	got := rw["fx/Lib"]
	if len(rw) != 1 || got[20] == stock[20] || got[30] == stock[30] {
		t.Fatal("the group rewrite lacks a member's patch")
	}
	digest := rewriteDigest(rw)
	record := func(id, digest string) string {
		return fmt.Sprintf(`{%q:{"class_digest":"d","rewritten_class_sha256":%q,"stock_oracle_sha256":"o","rewritten_oracle_sha256":"o","cases":3,"tiers_cases_differing":{"cli":0},"identical":true}}`, id, digest)
	}
	for _, c := range []struct {
		name, gate, decls, status string
		excluded                  float64
	}{
		{"group record", record("fx-group", digest), decls, adapterApplied, 2},
		{"no record", "", decls, adapterGateFailed, 0},
		{"a member's own record is not the group's", record("fx-g1", rewriteDigest(matches["fx-g1"].Rewrite)), decls, adapterGateFailed, 0},
		{"the rewrite changed (a member fails)", record("fx-group", digest), strings.Replace(decls, "fx-g2", "fx-g2 fail=1", 1), adapterGateFailed, 0},
	} {
		cov, _ := adapterCountOf(t, "fx-g1,fx-g2", c.decls, c.gate)
		rows := cov["adapters"].([]any)
		g1 := rows[0].(map[string]any)
		if g1["id"] != "fx-g1" || g1["status"] != c.status || g1["units_excluded"].(float64) != c.excluded || g1["gate"].(map[string]any)["group"] != "fx-group" {
			t.Errorf("%s: fx-g1 = %v", c.name, g1)
		}
	}
	// A conflict: two members change one byte.
	cfg3, err := ParseConfig(string(readAll(t, filepath.Join(fx, "scopes.conf"))) + "adapter fx-g1 gate=fx-group why=G1.\nadapter fx-g3 gate=fx-group why=G3.\n")
	if err != nil {
		t.Fatal(err)
	}
	m3 := matchAll(w, cfg3, []*AdapterDef{cfg3.Adapter("fx-g1")})
	if _, err := gateRewrite(w, cfg3, cfg3.Adapter("fx-g1"), m3); err == nil || !strings.Contains(err.Error(), "both change byte 20") {
		t.Errorf("conflict: %v", err)
	}
	// The config refuses a gate named like an adapter.
	for _, bad := range []string{"adapter fx-g1 gate=fx-g2 why=x.\nadapter fx-g2 why=y.\n"} {
		if _, err := ParseConfig(string(readAll(t, filepath.Join(fx, "scopes.conf"))) + bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// TestIntraAdaptersOnV180: on the v1.8.0 classes (STATICREACH_CLASSES_180), the three
// adapters claim exactly the arms an earlier standalone ASM prototype (DeadArms.java) claimed, as
// far as JaCoCo has the branch: the decided ifne of an assertion is filtered by JaCoCo.
func TestIntraAdaptersOnV180(t *testing.T) {
	dir := os.Getenv("STATICREACH_CLASSES_180")
	if dir == "" {
		t.Skip("STATICREACH_CLASSES_180 not set")
	}
	w, err := NewWorld([]string{dir}, testJDK(t))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	root := repoRoot(t)
	sel := "tla2sany/semantic/Generator.selectorToNode:(Ltla2sany/semantic/Generator$Selector;IZZLtla2sany/semantic/ModuleNode;)Ltla2sany/semantic/LevelNode;"
	thm := "tla2sany/semantic/TheoremNode.<init>:(Ltla2sany/st/TreeNode;Ltla2sany/semantic/LevelNode;Ltla2sany/semantic/ModuleNode;Ltla2sany/semantic/ProofNode;Ltla2sany/semantic/ThmOrAssumpDefNode;)V"
	for _, c := range []struct {
		id    string
		match func(*World, *AdapterDef) (*AdapterMatch, error)
		args  map[string]string
		units int
		has   []string
	}{
		{"redundant-int-retest", matchRedundantIntRetest, map[string]string{"packages": "tla2sany/"}, 5, []string{
			sel + " 1309 0", sel + " 1317 0", sel + " 1317 1", "tla2sany/semantic/LabelNode.levelCheck:(ILtla2sany/semantic/Errors;)Z 40 1",
			"tla2sany/parser/TLAplusParser.SBracketCases:()Ltla2sany/parser/SyntaxTreeNode; 521 1"}},
		{"assert-disabled", matchAssertDisabled, map[string]string{"packages": "tla2sany/", "rubric": "rubric/oracle.conf"}, 31, []string{thm + " 37 0", thm + " 37 1"}},
		{"null-after-deref", matchNullAfterDeref, map[string]string{"packages": "tla2sany/"}, 1, []string{
			"tla2sany/drivers/SANY.frontEndSemanticAnalysis:(Ltla2sany/modanalyzer/SpecObj;Ltla2sany/output/SanyOutput;Ltla2sany/drivers/SanySettings;)V 70 1"}},
	} {
		m, err := c.match(w, &AdapterDef{ID: c.id, Root: root, Args: c.args})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, u := range m.Units {
			got[fmt.Sprintf("%s %d %d", u.Method.Key(), u.Ordinal, u.Arm)] = true
		}
		if m.Status != adapterApplied || len(m.Units) != c.units {
			t.Errorf("%s: %s %s, %d units", c.id, m.Status, m.Reason, len(m.Units))
		}
		for _, h := range c.has {
			if !got[h] {
				t.Errorf("%s: no %s", c.id, h)
			}
		}
	}
}

// TestRunnersStripJVMOptions: assert-disabled relies on the runners removing the JVM's
// option variables from the environment, and on the harness setting no assertion
// status; this keeps both true.
func TestRunnersStripJVMOptions(t *testing.T) {
	root := repoRoot(t)
	for _, f := range []string{"scripts/oracle", "scripts/verify"} {
		if !strings.Contains(string(readAll(t, filepath.Join(root, f))), `("JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS", "CLASSPATH")`) {
			t.Errorf("%s no longer strips the JVM option variables", f)
		}
	}
	probe := string(readAll(t, filepath.Join(root, "tools/harness/LogicalProbe.java")))
	for s := range assertSetters {
		if strings.Contains(probe, s) {
			t.Errorf("LogicalProbe names %s", s)
		}
	}
}
