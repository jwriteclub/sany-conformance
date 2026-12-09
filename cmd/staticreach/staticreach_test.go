// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Ported from an earlier internal tool, with the paths of this repository, plus the tests of the graph-only mode and the count.
// Tests that need the JDK or the pinned build skip when they are absent:
//
//	JAVA_HOME (or .work/toolchain/jdk)   the pinned JDK, from scripts/toolchain
//	.work/classes (or STATICREACH_CLASSES)  the dc6a944 jar's classes, unpacked
//	.work/build/tlaplus-dc6a944429fe/tlatools/org.lamport.tlatools (or STATICREACH_TOOLS)
//	                                       its sources, for the full analysis (scripts/build-jar)

const fixtureSource = `
package fx;

import java.util.function.Supplier;

public class Main {
  public static void main(String[] args) {
    Base b = new Used();
    b.virt(1);
    Thing t = new Thing();
    System.out.println(t);
    int v = Holder.VALUE;
    Supplier<String> s = () -> "lam";
    Supplier<Named> r = Named::new;
    String joined = "x" + new Concat();
    Iface i = new Plain();
    i.dflt();
    Sub sub = new Sub();
    sub.viaInterface();
    if (Flags.off) { Flags.neverCalled(); }
    if (Flags.nothing != null) { Flags.alsoNever(); }
    cutTarget();
  }
  static void cutTarget() {
    Flags.cutAway();
  }
  void overload(int a) {}
  void overload(String a) {}
}
abstract class Base { abstract void virt(int x); void virt(String s) {} }
class Used extends Base { void virt(int x) { Overloaded.one(x); } }
class NeverNew extends Base { void virt(int x) { Overloaded.onlyCha(); } }
class Overloaded {
  static void one(int x) {}
  static void one(String x) {}
  static void onlyCha() {}
}
class Thing {
  @Override public String toString() { return Helper3.onlyFromToString(); }
  public String toString(int depth) { return "d"; }
}
class NoInstance {
  @Override public String toString() { return "n"; }
}
class Holder {
  static int VALUE = compute();
  static int compute() { return 1; }
}
class Named { Named() {} }
class Concat { @Override public String toString() { return "c"; } }
interface Iface { default void dflt() { Helper.fromDefault(); } }
class Plain implements Iface {}
class Helper { static void fromDefault() {} }
interface WithM { void viaInterface(); }
class Parent { public void viaInterface() { Helper2.fromParent(); } }
class Sub extends Parent implements WithM {}
class Helper2 { static void fromParent() {} }
class Helper3 { static String onlyFromToString() { return "t"; } }
class Flags {
  static boolean off;
  static Object nothing;
  static void neverCalled() {}
  static void alsoNever() {}
  static void cutAway() {}
}
`

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// testJDK is the pinned JDK, or skips.
func testJDK(t *testing.T) string {
	t.Helper()
	jdk := os.Getenv("JAVA_HOME")
	if jdk == "" {
		jdk = filepath.Join(repoRoot(t), ".work/toolchain/jdk")
	}
	if _, err := os.Stat(filepath.Join(jdk, "bin/javac")); err != nil {
		t.Skip("pinned JDK not present (eval \"$(scripts/toolchain)\")")
	}
	return jdk
}

// fixtureWorld compiles the fixture with the pinned JDK.
func fixtureWorld(t *testing.T) (*World, string) {
	t.Helper()
	jdk := testJDK(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "Main.java")
	if err := os.WriteFile(src, []byte(fixtureSource), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "classes")
	if b, err := exec.Command(filepath.Join(jdk, "bin/javac"), "-g", "-d", out, src).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	w, err := NewWorld([]string{out}, jdk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w, src
}

func reachedFrom(t *testing.T, w *World, p Precision, cuts []Cut) *Result {
	t.Helper()
	m, err := w.MethodByRef("fx/Main.main:([Ljava/lang/String;)V")
	if err != nil {
		t.Fatal(err)
	}
	return Analyse(w, Options{Entries: []*Method{m}, Precision: p, Cuts: cuts})
}

func has(t *testing.T, w *World, r *Result, ref string) bool {
	t.Helper()
	m, err := w.MethodByRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	return r.Reached[m.ID]
}

func TestReachability(t *testing.T) {
	w, _ := fixtureWorld(t)
	cha := reachedFrom(t, w, CHA, nil)
	rta := reachedFrom(t, w, RTA, nil)
	cases := []struct {
		ref      string
		cha, rta bool
		why      string
	}{
		{"fx/Used.virt:(I)V", true, true, "instantiated subtype"},
		{"fx/NeverNew.virt:(I)V", true, false, "RTA must drop a class never instantiated"},
		{"fx/Overloaded.onlyCha:()V", true, false, "only through the class RTA drops"},
		{"fx/Overloaded.one:(I)V", true, true, "called overload"},
		{"fx/Overloaded.one:(Ljava/lang/String;)V", false, false, "the overload nobody calls"},
		{"fx/Base.virt:(Ljava/lang/String;)V", false, false, "the other overload of a virtual"},
		{"fx/Thing.toString:()Ljava/lang/String;", true, true, "JDK callback by exact signature"},
		{"fx/Thing.toString:(I)Ljava/lang/String;", false, false, "same name, not a JDK signature"},
		{"fx/NoInstance.toString:()Ljava/lang/String;", false, false, "callback needs an instance"},
		{"fx/Holder.<clinit>:()V", true, true, "class init through getstatic"},
		{"fx/Holder.compute:()I", true, true, "what the initialiser calls"},
		{"fx/Named.<init>:()V", true, true, "constructor reference"},
		{"fx/Concat.toString:()Ljava/lang/String;", true, true, "string concatenation"},
		{"fx/Iface.dflt:()V", true, true, "interface default method"},
		{"fx/Helper.fromDefault:()V", true, true, "reached from a default method"},
		{"fx/Parent.viaInterface:()V", true, true, "selection finds a superclass method for an interface call"},
		{"fx/Helper2.fromParent:()V", true, true, "reached through that selection"},
	}
	for _, c := range cases {
		if got := has(t, w, cha, c.ref); got != c.cha {
			t.Errorf("CHA %s = %v, want %v: %s", c.ref, got, c.cha, c.why)
		}
		if got := has(t, w, rta, c.ref); got != c.rta {
			t.Errorf("RTA %s = %v, want %v: %s", c.ref, got, c.rta, c.why)
		}
	}
	lambdaReached := false
	for _, m := range w.Classes["fx/Main"].Methods {
		if strings.HasPrefix(m.Name, "lambda$") && rta.Reached[m.ID] {
			lambdaReached = true
		}
	}
	if !lambdaReached {
		t.Errorf("the lambda body must be reached through its real bootstrap arguments")
	}
}

func TestChainIsAValidPath(t *testing.T) {
	w, _ := fixtureWorld(t)
	r := reachedFrom(t, w, RTA, nil)
	m, err := w.MethodByRef("fx/Helper.fromDefault:()V")
	if err != nil {
		t.Fatal(err)
	}
	chain := chainText(r.Chain(m))
	if chain != "Main.main > Iface.dflt > Helper.fromDefault" {
		t.Errorf("chain = %q", chain)
	}
}

func lineOf(t *testing.T, src, needle string) int {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range strings.Split(string(data), "\n") {
		if strings.Contains(l, needle) {
			return i + 1
		}
	}
	t.Fatalf("no line with %q", needle)
	return 0
}

func TestCutRemovesTheEdge(t *testing.T) {
	w, src := fixtureWorld(t)
	line := lineOf(t, src, "Flags.cutAway();")
	if !has(t, w, reachedFrom(t, w, RTA, nil), "fx/Flags.cutAway:()V") {
		t.Fatal("control: reachable before the cut")
	}
	cut := []Cut{{Name: "x", Class: "fx/Main", From: line, To: line}}
	if has(t, w, reachedFrom(t, w, RTA, cut), "fx/Flags.cutAway:()V") {
		t.Error("the cut edge must be gone")
	}
}

func TestMethodCutRemovesTheCallback(t *testing.T) {
	w, _ := fixtureWorld(t)
	const callback = "fx/Thing.toString:()Ljava/lang/String;"
	const callee = "fx/Helper3.onlyFromToString:()Ljava/lang/String;"
	if !has(t, w, reachedFrom(t, w, RTA, nil), callee) {
		t.Fatal("control: reachable through the JDK callback before the cut")
	}
	cut, err := w.MethodByRef(callback)
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.MethodByRef("fx/Main.main:([Ljava/lang/String;)V")
	if err != nil {
		t.Fatal(err)
	}
	r := Analyse(w, Options{Entries: []*Method{m}, Precision: RTA, CutMethods: map[int]bool{cut.ID: true}})
	if has(t, w, r, callback) {
		t.Error("the cut method must be gone")
	}
	if has(t, w, r, callee) {
		t.Error("what only the cut method reached must be gone")
	}
	if !has(t, w, r, "fx/Concat.toString:()Ljava/lang/String;") {
		t.Error("other callbacks must stay")
	}
}

// TestArmCutRemovesTheBlock: an arm cut on the fixture's if (Flags.off) guard.
func TestArmCutRemovesTheBlock(t *testing.T) {
	w, _ := fixtureWorld(t)
	m, err := w.MethodByRef("fx/Main.main:([Ljava/lang/String;)V")
	if err != nil {
		t.Fatal(err)
	}
	d := &ArmCutDef{Name: "off", Method: m.Key(), To: "fx/Flags.neverCalled", Count: 1}
	arms, err := MatchArmCut(w, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(arms) != 1 || arms[0].Arm != 0 {
		t.Fatalf("arms = %+v", arms)
	}
	r := Analyse(w, Options{Entries: []*Method{m}, Precision: RTA, ArmCuts: arms})
	if has(t, w, r, "fx/Flags.neverCalled:()V") {
		t.Error("the call behind the cut arm must be gone")
	}
	if !has(t, w, r, "fx/Flags.alsoNever:()V") || !has(t, w, r, "fx/Flags.cutAway:()V") {
		t.Error("code outside the cut block must stay reachable")
	}
	d.Count = 2
	if _, err := MatchArmCut(w, d); err == nil || !strings.Contains(err.Error(), "count=2") {
		t.Errorf("a count that does not match must fail: %v", err)
	}
	d.Count, d.To = 1, "fx/Flags.cutAway"
	if _, err := MatchArmCut(w, d); err == nil {
		t.Error("a call that no branch arm guards must not match")
	}
}

func TestConfigParsesMethodCutAndView(t *testing.T) {
	c, err := ParseConfig(defaultScopes)
	if err != nil {
		t.Fatal(err)
	}
	port := c.Scope("port")
	if port == nil || port.View != ViewNtkConstant {
		t.Fatalf("port = %+v", port)
	}
	if !c.hasCut("symboltable-tostring") {
		t.Error("the named cut must be visible in the file")
	}
	for i := range c.Scopes {
		if c.Scopes[i].Name != "port" && c.Scopes[i].View != "" {
			t.Errorf("the ternary view is default off, but %s has it", c.Scopes[i].Name)
		}
	}
	if _, err := ParseConfig(strings.Replace(defaultScopes, "symboltable-tostring view=ntk-constant", "symboltable-tostring view=other", 1)); err == nil {
		t.Error("an unknown view must fail")
	}
	if _, err := ParseConfig(strings.Replace(defaultScopes, "cuts=explorer,symboltable-tostring", "cuts=explorer,nope", 1)); err == nil {
		t.Error("a scope naming an unknown cut must fail")
	}
}

func TestConfigValidateFor(t *testing.T) {
	c, err := ParseConfig(defaultScopes)
	if err != nil {
		t.Fatal(err)
	}
	full, err := c.validateFor("all", nil)
	if err != nil {
		t.Fatal(err)
	}
	if full.Scope("logical") != nil || c.Scope("logical") == nil {
		t.Error("the full analysis must leave the graph-only scope out, and only in its copy")
	}
	if _, err := c.validateFor("count", []string{"logical"}); err != nil {
		t.Error(err)
	}
	if _, err := c.validateFor("count", []string{"nope"}); err == nil {
		t.Error("count must fail on an unknown scope")
	}
	only, err := ParseConfig("entries e a/B.m:()V\nscope logical entries=e cuts= mode=graph why=x\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := only.validateFor("graph", []string{"logical"}); err != nil {
		t.Errorf("a logical-only file must do for graph mode: %v", err)
	}
	if _, err := only.validateFor("check", nil); err == nil {
		t.Error("the full analysis must still require its scopes")
	}
	if _, err := ParseConfig("cutarm x a/B.m:()V to=a/B.n count=0 why=x\n"); err == nil {
		t.Error("cutarm count=0 must fail")
	}
	if _, err := ParseConfig("cutarm x a/B.m:()V count=1 why=x\n"); err == nil {
		t.Error("cutarm without to= must fail")
	}
}

func TestReviewAddsUpToItsHeadline(t *testing.T) {
	rows, err := parseReview(generatedReviewText)
	if err != nil {
		t.Fatal(err)
	}
	var shown, believed, ternary, unknown, blind, big int
	for _, r := range rows {
		shown += r.Shown
		believed += r.Believed
		ternary += r.Ternary
		unknown += r.Unknown
		blind += r.Blind
		big += r.Big
	}
	// The verdict table of a private review of the generated code, with the 81
	// ternary sides held apart from its 140 believed dead.
	if shown != 1097 || believed+ternary != 140 || ternary != 81 || unknown != 25 || blind != 20 || big != 8 {
		t.Errorf("shown %d believed %d ternary %d unknown %d blind %d big %d", shown, believed, ternary, unknown, blind, big)
	}
}

func TestApplyReview(t *testing.T) {
	review := []ReviewRow{{Kind: "a", Shown: 10, Believed: 2, Unknown: 1}, {Kind: "b", Shown: 1}}
	got := applyReview(review, map[string]*KindMissed{
		"a": {Kind: "a", All: 13, InScope: 9},
		"b": {Kind: "b", All: 1, InScope: 1},
	})
	if got.Shown != 7 || got.Believed != 2 || got.Unknown != 1 {
		t.Errorf("outside the scope must come off shown dead: %+v", got)
	}
	if len(got.Unreconciled) != 0 {
		t.Errorf("unexpected: %v", got.Unreconciled)
	}
	got = applyReview(review, map[string]*KindMissed{
		"a": {Kind: "a", All: 12, InScope: 12},
		"b": {Kind: "b", All: 3, InScope: 1},
		"c": {Kind: "c", All: 1, InScope: 1},
	})
	// a differs, b differs and has more outside than shown, c has no verdict.
	if len(got.Unreconciled) != 4 {
		t.Errorf("mismatches must be reported, not absorbed: %v", got.Unreconciled)
	}
}

func TestCountNtk(t *testing.T) {
	sites := []NtkSite{
		{InPort: true, Total: 2, Compute: [2]bool{true, true}, Memo: [2]bool{true, true}},
		{InPort: true, Total: 2, Compute: [2]bool{true, true}},
		{InPort: true, Total: 2, Memo: [2]bool{false, true}},
		{InPort: false, Total: 2},
	}
	n := countNtk(sites, 1, false)
	if n.Sites != 4 || n.Outcomes != 8 || n.Hit != 4 || n.Both != 1 || n.ComputeOnly != 1 || n.MemoOnly != 1 || n.Neither != 1 {
		t.Errorf("%+v", n)
	}
	if n := countNtk(sites, 0, true); n.Sites != 3 || n.Hit != 3 || n.MemoOnly != 0 || n.Neither != 1 {
		t.Errorf("%+v", n)
	}
}

func TestConstantFieldFold(t *testing.T) {
	w, _ := fixtureWorld(t)
	base := reachedFrom(t, w, RTA, nil)
	if !has(t, w, base, "fx/Flags.neverCalled:()V") || !has(t, w, base, "fx/Flags.alsoNever:()V") {
		t.Fatal("control: plain RTA must keep the guarded calls")
	}
	folded := reachedFrom(t, w, RTAConst, nil)
	if has(t, w, folded, "fx/Flags.neverCalled:()V") {
		t.Error("a never-written boolean folds its branch")
	}
	if has(t, w, folded, "fx/Flags.alsoNever:()V") {
		t.Error("a never-written reference folds its null check")
	}
	if !has(t, w, folded, "fx/Flags.cutAway:()V") {
		t.Error("code after the folded branches must stay reachable")
	}
}

func TestDescriptorParsing(t *testing.T) {
	args, ret := parseDesc("(I[Ljava/lang/String;Lfx/A;[[J)Lfx/B;")
	want := []string{"I", "[Ljava/lang/String;", "Lfx/A;", "[[J"}
	if strings.Join(args, " ") != strings.Join(want, " ") || ret != "Lfx/B;" {
		t.Errorf("args %v ret %s", args, ret)
	}
	if descClass("Lfx/A;") != "fx/A" || descClass("[Lfx/A;") != "" || descClass("I") != "" {
		t.Error("descClass")
	}
}

func TestDecodeSwitchWithoutPairs(t *testing.T) {
	// lookupswitch at offset 1, default only: padding to 4, default, npairs 0.
	code := []byte{26, opLookupswi, 0, 0, 0, 0, 0, 11, 0, 0, 0, 0, 172}
	m := &Method{Class: &Class{Name: "x"}, Name: "m", Desc: "()I", Code: code}
	insns, err := m.Decode()
	if err != nil {
		t.Fatal(err)
	}
	if len(insns) != 3 || insns[1].Targets[0] != 12 {
		t.Errorf("insns = %+v", insns)
	}
}

func TestConfigRejectsUnknownScope(t *testing.T) {
	const run = "run data/staticreach/specs-cli.xml.gz scope=port harness=none kind=spec"
	if !strings.Contains(defaultScopes, run) {
		t.Fatal("the embedded file changed; update this test")
	}
	base := strings.Replace(defaultScopes, run, strings.Replace(run, "scope=port", "scope=nope", 1), 1)
	if _, err := ParseConfig(base); err == nil {
		t.Error("a run naming an unknown scope must fail")
	}
	if _, err := ParseConfig(defaultScopes); err != nil {
		t.Errorf("the embedded file must parse: %v", err)
	}
}

func TestPct(t *testing.T) {
	for _, c := range []struct {
		c, t int
		want string
	}{{0, 0, "0.00"}, {1, 3, "33.33"}, {2, 3, "66.67"}, {1, 8, "12.50"}, {1, 200, "0.50"}, {1, 400, "0.25"}, {7, 7, "100.00"}, {1, 80000, "0.00"}, {1, 20000, "0.01"}} {
		if got := pct(c.c, c.t); got != c.want {
			t.Errorf("pct(%d, %d) = %s, want %s", c.c, c.t, got, c.want)
		}
	}
}

// pinnedPaths locates the pinned build, or skips.
func pinnedPaths(t *testing.T) Paths {
	t.Helper()
	root := repoRoot(t)
	classes := os.Getenv("STATICREACH_CLASSES")
	if classes == "" {
		classes = filepath.Join(root, ".work/classes")
	}
	p := Paths{Root: root, ClassDir: classes, JDKHome: testJDK(t)}
	if _, err := os.Stat(filepath.Join(classes, "tla2sany/drivers/SANY.class")); err != nil {
		t.Skipf("%s not present (unpack the dc6a944 jar there)", classes)
	}
	return p
}

// pinnedAnalysis loads the real build with the full analysis, or skips when it or
// its reports are absent.
func pinnedAnalysis(t *testing.T) *Analysis {
	t.Helper()
	p := pinnedPaths(t)
	p.Tools = os.Getenv("STATICREACH_TOOLS")
	if p.Tools == "" {
		p.Tools = filepath.Join(p.Root, ".work/build/tlaplus-dc6a944429fe/tlatools/org.lamport.tlatools")
	}
	for _, f := range []string{p.SpecsXML(), p.UnionXML(), filepath.Join(p.Sources(), "tla2sany/parser/TLAplusParser.java")} {
		if _, err := os.Stat(f); err != nil {
			t.Skipf("%s not present", f)
		}
	}
	cfg, err := loadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err = cfg.validateFor("all", nil); err != nil {
		t.Fatal(err)
	}
	a, err := NewAnalysis(p, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// TestTernaryViewOnlyMovesNumbers: per instruction, and the map is untouched.
func TestTernaryViewOnlyMovesNumbers(t *testing.T) {
	a := pinnedAnalysis(t)
	raw := a.tallyScopeView("port", RTA, false)
	view := a.tallyScopeView("port", RTA, true)
	sites := a.ntkSites()
	n, nu := countNtk(sites, 0, true), countNtk(sites, 1, true)
	if view.Gen.Branches != raw.Gen.Branches-n.Outcomes || view.Gen.Specs != raw.Gen.Specs-n.Hit || view.Gen.Union != raw.Gen.Union-nu.Hit {
		t.Errorf("raw %+v view %+v sites %+v", raw.Gen, view.Gen, n)
	}
	if view.Hand != raw.Hand {
		t.Error("the ternary is generated code: handwritten numbers must not move")
	}
	if view.Gen.Methods != raw.Gen.Methods {
		t.Error("the view must not change which methods are in scope")
	}
	if got := a.TallyScope("cli-noexp", RTA); got.View || got.NtkTotal != 0 {
		t.Errorf("default off: %+v", got)
	}
}

// TestSoundnessCanFail is the positive control: the check passes on the real
// scopes and fails on a scope that cannot have produced the run.
func TestSoundnessCanFail(t *testing.T) {
	a := pinnedAnalysis(t)
	if rep := a.CheckSoundness(); rep.Unexplained != 0 {
		t.Errorf("real scopes: %s", rep.Text())
	}
	wrong := *a.Cfg
	wrong.Runs = []RunDef{{Glob: "data/staticreach/specs-cli.xml.gz", Scope: "parse", Harness: "none", Kind: "spec"}}
	b := *a
	b.Cfg = &wrong
	if rep := b.CheckSoundness(); rep.Unexplained == 0 {
		t.Error("a command-line run held to the parse scope must fail: the driver ran")
	}
}

// TestMethodCutCheckCanFail is the positive control for the cut: if a report ran the
// method, the check must fail.
func TestMethodCutCheckCanFail(t *testing.T) {
	a := pinnedAnalysis(t)
	wrong := *a.Cfg
	wrong.MethodCut = []MethodCutDef{{Name: "x", Method: "tla2sany/SANY.main:([Ljava/lang/String;)V"}}
	wrong.Runs = []RunDef{{Glob: "data/staticreach/specs-cli.xml.gz", Scope: "cli-nodebug", Harness: "none", Kind: "spec"}}
	b := *a
	b.Cfg = &wrong
	if rep := b.CheckSoundness(); rep.Unexplained == 0 {
		t.Error("a cut method that ran must fail the check")
	}
}

func TestExplorerHasOneCreator(t *testing.T) {
	a := pinnedAnalysis(t)
	_, creators := a.ExplorerReferences()
	if len(creators) != 1 || !strings.HasPrefix(creators[0].Caller, "tla2sany/drivers/SANY.SANYmain0") || creators[0].Line != 760 {
		t.Errorf("creators = %+v", creators)
	}
}

// TestOutputIsDeterministic builds everything twice in fresh worlds.
func TestOutputIsDeterministic(t *testing.T) {
	a := pinnedAnalysis(t)
	first, err := a.reportMD(a.CheckSoundness())
	if err != nil {
		t.Fatal(err)
	}
	firstMap := a.mapTSV()
	b := pinnedAnalysis(t)
	second, err := b.reportMD(b.CheckSoundness())
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Error("report differs between runs")
	}
	if firstMap != b.mapTSV() {
		t.Error("map differs between runs")
	}
}

// pinnedLogical is the graph-only logical scope on the pinned build.
func pinnedLogical(t *testing.T) *Analysis {
	t.Helper()
	p := pinnedPaths(t)
	cfg, err := loadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err = cfg.validateFor("count", []string{"logical"}); err != nil {
		t.Fatal(err)
	}
	a, err := NewGraph(p, cfg, []string{"logical"}, RTA)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// TestLogicalGraphOnPinnedBuild: the cut rows the line-based cuts gave on the pinned build, re-anchored by
// bytecode, and no graph errors.
func TestLogicalGraphOnPinnedBuild(t *testing.T) {
	a := pinnedLogical(t)
	if errs := a.graphErrors("logical", RTA); len(errs) != 0 {
		t.Errorf("graph errors: %v", errs)
	}
	rows, err := a.cutRows("logical", RTA)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, strings.Join([]string{r.Cut, r.Class, r.Name, itoa(r.Ordinal), itoa(r.Line), r.Arm}, " "))
	}
	want := []string{
		"tla-print-arm tla2sany/modanalyzer/ParseUnit parseFile 226 368 0",
		"tla-print-arm tla2sany/modanalyzer/ParseUnit parseFile 238 371 0",
		"plain-formulae-arm tla2sany/semantic/SemanticNode toString 10 484 0",
		"symboltable-tostring tla2sany/semantic/SymbolTable toString -1 0 all",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("cut rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// 1884 with escape-gated callbacks (coverage-version 4); 1900 with plain RTA.
	if n := len(a.reachedKeys("logical", RTA)); n != 1884 {
		t.Errorf("logical reaches %d methods on dc6a944, want 1884", n)
	}
	for _, ref := range []string{"tla2sany/drivers/SANY.SANYmain0:([Ljava/lang/String;)V", "tla2sany/modanalyzer/ParseUnit.writeParseTreeToFile:(ZLtla2sany/semantic/Errors;Ltla2sany/output/SanyOutput;)V"} {
		m, err := a.World.MethodByRef(ref)
		if err != nil {
			t.Fatal(err)
		}
		if a.Results["logical"][RTA].Reached[m.ID] {
			t.Errorf("%s must not be reached from SANY.parse with the debug arms cut", ref)
		}
	}
}

// TestLogicalEntriesAreTheHarnessCalls: the logical scope's entries are exactly the
// stock methods tools/harness/LogicalProbe.java invokes (rule S5).
func TestLogicalEntriesAreTheHarnessCalls(t *testing.T) {
	a := pinnedLogical(t)
	dir := t.TempDir()
	src := filepath.Join(repoRoot(t), "tools/harness/LogicalProbe.java")
	cmd := exec.Command(filepath.Join(a.Paths.JDK(), "bin/javac"), "--release", "17", "-encoding", "UTF-8", "-nowarn", "-cp", a.Paths.Classes(), "-d", dir, src)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	calls, err := HarnessCalls(a.World, filepath.Join(dir, "LogicalProbe.class"))
	if err != nil {
		t.Fatal(err)
	}
	onlyH, onlyE := diffSets(calls, a.Cfg.scopeEntries("logical"))
	if len(onlyH)+len(onlyE) > 0 {
		t.Errorf("harness calls not in entries: %v; entries not called: %v", onlyH, onlyE)
	}
	if len(calls) != 9 {
		t.Errorf("calls = %v", calls)
	}
}

// TestLogicalSoundnessCanFail: a METHODS row that says SANYmain0 ran must fail S1.
func TestLogicalSoundnessCanFail(t *testing.T) {
	a := pinnedLogical(t)
	const k = "tla2sany/drivers/SANY.SANYmain0:([Ljava/lang/String;)V"
	if _, err := a.World.MethodByRef(k); err != nil {
		t.Fatal(err)
	}
	in := &countInput{Scope: "logical", Root: "tla2sany", Branches: ProbeTable{}, Arms: ArmTable{},
		Methods: []MethodRow{{Class: "tla2sany/drivers/SANY", Name: "SANYmain0", Desc: "([Ljava/lang/String;)V", Instr: 10, InstrHit: 1}}}
	_, errs := a.count(in)
	found := false
	for _, e := range errs {
		if strings.HasPrefix(e, "S1 ") && strings.Contains(e, "SANYmain0") {
			found = true
		}
	}
	if !found {
		t.Errorf("want an S1 failure for SANYmain0, got %v", errs)
	}
}

// fixtureCount runs `staticreach count` on the committed count fixture.
func fixtureCount(t *testing.T, branches, methods, arms, out string) int {
	t.Helper()
	jdk := testJDK(t)
	fx, err := filepath.Abs("testdata/count")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(filepath.Join(fx, "scopes.conf"))
	if err != nil {
		t.Fatal(err)
	}
	p := Paths{Root: repoRoot(t), ClassDir: filepath.Join(fx, "classes"), JDKHome: jdk}
	return runCount(p, cfg, out, []string{"-scope", "fx", "-headline-root", "fx", "-branches", branches, "-methods", methods,
		"-arms", arms, "-harness", filepath.Join(fx, "harness/FxProbe.class")})
}

// reversedCopy writes a file's lines in reverse order, as if shards came the other way.
func reversedCopy(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	sort.Sort(sort.Reverse(sort.StringSlice(lines)))
	if err := os.WriteFile(dst, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readAll(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestCountIsDeterministic: the same tables in another row order give the same bytes,
// and the fixture's number is what the arms say.
func TestCountIsDeterministic(t *testing.T) {
	fx := "testdata/count"
	tmp := t.TempDir()
	one, two := filepath.Join(tmp, "one"), filepath.Join(tmp, "two")
	if code := fixtureCount(t, filepath.Join(fx, "branches.tsv"), filepath.Join(fx, "methods.tsv"), filepath.Join(fx, "arms.tsv"), one); code != 0 {
		t.Fatalf("count exit %d", code)
	}
	for _, n := range []string{"branches.tsv", "methods.tsv", "arms.tsv"} {
		reversedCopy(t, filepath.Join(fx, n), filepath.Join(tmp, n))
	}
	if code := fixtureCount(t, filepath.Join(tmp, "branches.tsv"), filepath.Join(tmp, "methods.tsv"), filepath.Join(tmp, "arms.tsv"), two); code != 0 {
		t.Fatalf("count exit %d", code)
	}
	for _, n := range []string{"coverage.json", "units.tsv.gz", "misses.tsv"} {
		if string(readAll(t, filepath.Join(one, n))) != string(readAll(t, filepath.Join(two, n))) {
			t.Errorf("%s differs with the input rows in another order", n)
		}
	}
	var cov map[string]any
	if err := json.Unmarshal(readAll(t, filepath.Join(one, "coverage.json")), &cov); err != nil {
		t.Fatal(err)
	}
	h := cov["headline"].(map[string]any)["handwritten"].(map[string]any)
	// classify: 2+4+2+2 arms, less the cut debug arm; 8 of the 9 left ran. dump is only
	// reached through the cut arm and unused is never called, so neither counts.
	if h["covered"].(float64) != 8 || h["total"].(float64) != 9 || h["pct"] != "88.89" {
		t.Errorf("headline handwritten = %v", h)
	}
	if n := cov["scope"].(map[string]any)["methods_reached"].(float64); n != 2 {
		t.Errorf("methods reached = %v, want classify and debug", n)
	}
	z, err := os.Open(filepath.Join(one, "units.tsv.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	head := make([]byte, 10)
	if _, err := io.ReadFull(z, head); err != nil {
		t.Fatal(err)
	}
	if head[3] != 0 || head[4]|head[5]|head[6]|head[7] != 0 {
		t.Errorf("gzip header carries a name or a time: % x", head)
	}
	z.Seek(0, 0)
	gz, err := gzip.NewReader(z)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(gz)
	if !strings.Contains(string(body), "fx/Lib\tclassify\t(I)I\t13\t1\t0\t1\n") || strings.Contains(string(body), "\t13\t0\t") {
		t.Errorf("units: the cut arm must be gone and its sibling kept:\n%s", body)
	}
}

// TestCountFailsClosed: a cut arm that ran, a row from another build, a cut arm on a
// row that is not a two-way conditional, and a harness that calls something the scope
// does not list each stop the count with no output.
func TestCountFailsClosed(t *testing.T) {
	fx := "testdata/count"
	tmp := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	branches := string(readAll(t, filepath.Join(fx, "branches.tsv")))
	methods := string(readAll(t, filepath.Join(fx, "methods.tsv")))
	arms := string(readAll(t, filepath.Join(fx, "arms.tsv")))
	cases := map[string][3]string{
		"cut arm ran": {strings.Replace(branches, "\t13\t153\t25\t2\t1\n", "\t13\t153\t25\t2\t0,1\n", 1),
			strings.Replace(methods, "classify\t(I)I\t23\t19\t10\t8", "classify\t(I)I\t23\t19\t10\t9", 1), arms},
		"ordinal drift": {strings.Replace(branches, "\t18\t164\t", "\t17\t164\t", 1), methods, arms},
		"sum mismatch":  {branches, strings.Replace(methods, "classify\t(I)I\t23\t19\t10\t8", "classify\t(I)I\t23\t19\t10\t7", 1), arms},
		"unused ran":    {branches, strings.Replace(methods, "unused\t(I)I\t6\t0", "unused\t(I)I\t6\t1", 1), arms},
		// The cut arm's row numbered otherwise than {0,1}: arm 0 no longer means fall-through.
		"cut row not two-way": {strings.Replace(branches, "\t13\t153\t25\t2\t1\n", "\t13\t153\t25\t2\t2\n", 1), methods,
			strings.Replace(arms, "\t13\t0,1\n", "\t13\t0,2\n", 1)},
	}
	for name, c := range cases {
		out := filepath.Join(tmp, strings.ReplaceAll(name, " ", "-"))
		code := fixtureCount(t, write("b.tsv", c[0]), write("m.tsv", c[1]), write("a.tsv", c[2]), out)
		if code != 1 {
			t.Errorf("%s: exit %d, want 1", name, code)
		}
		if _, err := os.Stat(filepath.Join(out, "coverage.json")); err == nil {
			t.Errorf("%s: coverage.json written", name)
		}
	}
}

// TestSrcHashIsTheCheckout: the digest the binary embeds is the one scripts/coverage
// computes from the checkout (provenance "staticreach_src").
func TestSrcHashIsTheCheckout(t *testing.T) {
	got, err := srcHash()
	if err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range ents {
		n := e.Name()
		if strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			h := sha256.Sum256(readAll(t, n))
			fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h[:]), n)
		}
	}
	h := sha256.Sum256([]byte(b.String()))
	if want := hex.EncodeToString(h[:]); got != want {
		t.Errorf("srcHash = %s, the checkout gives %s", got, want)
	}
}
