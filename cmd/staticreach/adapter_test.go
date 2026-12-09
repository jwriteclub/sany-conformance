// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Tests of the adapters (adapter.go, ntk.go). The plumbing is tested on the count
// fixture with two adapters that exist only here; ntk-recompute on a small parser
// written the way JavaCC writes one, and on the real builds when they are present:
//
//	.work/classes (or STATICREACH_CLASSES)  the dc6a944 jar's classes, unpacked
//	STATICREACH_CLASSES_180                 the v1.8.0 jar's classes, unpacked

func init() {
	unit := func(w *World, ordinal, arm int) []AdapterUnit {
		m, err := w.MethodByRef("fx/Lib.classify:(I)I")
		if err != nil {
			return nil
		}
		return []AdapterUnit{{Method: m, Ordinal: ordinal, Arm: arm}}
	}
	// Both arms of classify's first branch, which both ran.
	adapterImpls["fx-a"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
		return &AdapterMatch{Status: adapterApplied, Sites: 1, Units: unit(w, 1, -1), Rewrite: map[string][]byte{"fx/Lib": []byte("rewritten")}}, nil
	}
	adapterImpls["fx-failed"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
		return &AdapterMatch{Status: adapterPreconditionFailed, Reason: "the fixture says so", Sites: 1, Units: unit(w, 18, -1)}, nil
	}
	// An adapter without a rewrite, and a matcher that fails: neither may apply.
	adapterImpls["fx-a-empty"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
		return &AdapterMatch{Status: adapterApplied, Sites: 1, Units: unit(w, 1, -1)}, nil
	}
	adapterImpls["fx-error"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
		return nil, fmt.Errorf("the fixture cannot decode")
	}
}

// adapterCount runs the count on the fixture with the two fixture adapters and a gate file.
func adapterCount(t *testing.T, gate string) (map[string]any, string) {
	t.Helper()
	return adapterCountOf(t, "fx-failed,fx-a", "adapter fx-a why=Fixture A.\nadapter fx-failed why=Fixture, never applies.\n", gate)
}

// adapterCountOf runs the count on the fixture, whose jar has the class digest "d",
// with these adapters on the scope and a gate file.
func adapterCountOf(t *testing.T, adapters, decls, gate string) (map[string]any, string) {
	t.Helper()
	jdk := testJDK(t)
	fx, err := filepath.Abs("testdata/count")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	conf := string(readAll(t, filepath.Join(fx, "scopes.conf")))
	conf = strings.Replace(conf, "mode=graph why=", "mode=graph adapters="+adapters+" why=", 1) + decls
	cfg, err := ParseConfig(conf)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-scope", "fx", "-headline-root", "fx", "-branches", filepath.Join(fx, "branches.tsv"), "-methods", filepath.Join(fx, "methods.tsv"),
		"-arms", filepath.Join(fx, "arms.tsv"), "-harness", filepath.Join(fx, "harness/FxProbe.class"), "-meta", filepath.Join(tmp, "meta.json")}
	if err := os.WriteFile(filepath.Join(tmp, "meta.json"), []byte(`{"jar":{"class_digest":"d"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if gate != "" {
		g := filepath.Join(tmp, "gate.json")
		if err := os.WriteFile(g, []byte(gate), 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-gate", g)
	}
	if code := runCount(Paths{Root: repoRoot(t), ClassDir: filepath.Join(fx, "classes"), JDKHome: jdk}, cfg, tmp, args); code != 0 {
		t.Fatalf("count exit %d", code)
	}
	var cov map[string]any
	if err := json.Unmarshal(readAll(t, filepath.Join(tmp, "coverage.json")), &cov); err != nil {
		t.Fatal(err)
	}
	return cov, tmp
}

func figure(cov map[string]any, block string) string {
	h := cov[block].(map[string]any)["handwritten"].(map[string]any)
	return fmt.Sprintf("%v/%v %v", h["covered"], h["total"], h["pct"])
}

// TestAdaptersInCount: the headline and the units never move; an adapter counts in
// simplified only with an identical gate for exactly its rewrite of exactly this jar; an
// adapter that does not apply excludes nothing, and a gate file that cannot be read fails
// no count.
func TestAdaptersInCount(t *testing.T) {
	sum := sha256Hex([]byte("rewritten"))
	record := func(jar, class, stock, rewritten string, same bool, cases int, tiers string) string {
		return fmt.Sprintf(`{"fx-a":{"class_digest":%q,"rewritten_class_sha256":%q,"stock_oracle_sha256":%q,"rewritten_oracle_sha256":%q,"cases":%d,"tiers_cases_differing":%s,"identical":%v}}`,
			jar, class, stock, rewritten, cases, tiers, same)
	}
	const tiers = `{"cli":0,"logical":0}`
	gate := func(class, stock, rewritten string, same bool) string {
		return record("d", class, stock, rewritten, same, 3, tiers)
	}
	cases := []struct {
		name, gate               string
		status, result           string
		simplified, exclusionTSV string
	}{
		{"no gate file", "", adapterGateFailed, gateNotRun, "8/9 88.89", ""},
		{"identical", gate(sum, "o1", "o1", true), adapterApplied, gateIdentical, "6/7 85.71",
			"fx/Lib\tclassify\t(I)I\t1\t0\t0\t1\tfx-a\nfx/Lib\tclassify\t(I)I\t1\t1\t0\t1\tfx-a\n"},
		{"oracles differ", gate(sum, "o1", "o2", false), adapterGateFailed, gateDiffers, "8/9 88.89", ""},
		{"claims identical, hashes differ", gate(sum, "o1", "o2", true), adapterGateFailed, gateDiffers, "8/9 88.89", ""},
		{"another rewrite", gate("other", "o1", "o1", true), adapterGateFailed, gateNotRun, "8/9 88.89", ""},
		{"another jar", record("e", sum, "o1", "o1", true, 3, tiers), adapterGateFailed, gateNotRun, "8/9 88.89", ""},
		{"no cases", record("d", sum, "o1", "o1", true, 0, tiers), adapterGateFailed, gateNotRun, "8/9 88.89", ""},
		{"no tiers", record("d", sum, "o1", "o1", true, 3, `{}`), adapterGateFailed, gateNotRun, "8/9 88.89", ""},
		{"a tier differs", record("d", sum, "o1", "o1", true, 3, `{"cli":0,"logical":1}`), adapterGateFailed, gateDiffers, "8/9 88.89", ""},
		{"a gate file that is not JSON", `{"fx-a":`, adapterGateFailed, gateNotRun, "8/9 88.89", ""},
	}
	var units string
	for _, c := range cases {
		cov, dir := adapterCount(t, c.gate)
		if got := figure(cov, "headline"); got != "8/9 88.89" {
			t.Errorf("%s: headline %s moved", c.name, got)
		}
		u := string(readAll(t, filepath.Join(dir, "units.tsv.gz")))
		if units != "" && u != units {
			t.Errorf("%s: units.tsv.gz moved", c.name)
		}
		units = u
		if got := figure(cov, "simplified"); got != c.simplified {
			t.Errorf("%s: simplified %s, want %s", c.name, got, c.simplified)
		}
		if _, ok := cov["simplified_with_believed"]; ok {
			t.Errorf("%s: coverage.json has simplified_with_believed", c.name)
		}
		rows := cov["adapters"].([]any)
		if len(rows) != 2 {
			t.Fatalf("%s: adapters = %v", c.name, rows)
		}
		a, failed := rows[0].(map[string]any), rows[1].(map[string]any)
		if a["id"] != "fx-a" || a["status"] != c.status || a["gate"].(map[string]any)["result"] != c.result || a["units_matched"].(float64) != 2 || a["units_matched_hit"].(float64) != 2 {
			t.Errorf("%s: fx-a = %v", c.name, a)
		}
		if _, ok := a["class"]; ok {
			t.Errorf("%s: fx-a has a class: %v", c.name, a)
		}
		if failed["status"] != adapterPreconditionFailed || failed["units_excluded"].(float64) != 0 || failed["units_matched"].(float64) != 2 || failed["reason"] != "the fixture says so" {
			t.Errorf("%s: fx-failed = %v", c.name, failed)
		}
		{
			want := "class\tmethod\tdesc\tordinal\tarm\tgenerated\thit\tadapter\n" + c.exclusionTSV
			if got := string(readAll(t, filepath.Join(dir, "exclusions.tsv"))); got != want {
				t.Errorf("%s: exclusions.tsv:\n%s\nwant:\n%s", c.name, got, want)
			}
		}
	}
}

// TestAdapterNeverFailsTheCount: an adapter without a rewrite does not apply
// even with a gate record that matches it, and a matcher that fails is reported as an
// adapter that does not apply. The headline is counted all the same.
func TestAdapterNeverFailsTheCount(t *testing.T) {
	gate := fmt.Sprintf(`{"fx-a-empty":{"class_digest":"d","rewritten_class_sha256":%q,"stock_oracle_sha256":"o1","rewritten_oracle_sha256":"o1","cases":3,"tiers_cases_differing":{"cli":0},"identical":true}}`,
		rewriteDigest(nil))
	cov, _ := adapterCountOf(t, "fx-a-empty,fx-error", "adapter fx-a-empty why=Fixture.\nadapter fx-error why=Fixture.\n", gate)
	rows := cov["adapters"].([]any)
	empty, failed := rows[0].(map[string]any), rows[1].(map[string]any)
	if empty["status"] != adapterGateFailed || empty["reason"] != "the adapter has no rewrite to gate" || empty["units_excluded"].(float64) != 0 {
		t.Errorf("fx-a-empty = %v", empty)
	}
	if failed["status"] != adapterPreconditionFailed || failed["reason"] != "the matcher failed: the fixture cannot decode" || failed["units_matched"].(float64) != 0 {
		t.Errorf("fx-error = %v", failed)
	}
	for _, block := range []string{"headline", "simplified"} {
		if got := figure(cov, block); got != "8/9 88.89" {
			t.Errorf("%s %s", block, got)
		}
	}
	w, _ := fixtureWorld(t)
	jar := filepath.Join(t.TempDir(), "a.jar")
	if err := os.WriteFile(jar, []byte("not read"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rewriteJar(w, jar, jar+".out", nil); err == nil {
		t.Errorf("rewriteJar accepted a rewrite of no class")
	}
	if err := rewriteJar(w, jar, jar, map[string][]byte{"fx/Lib": []byte("x")}); err == nil || string(readAll(t, jar)) != "not read" {
		t.Errorf("rewriteJar wrote over its input: %v", err)
	}
}

// TestAdapterConfig: an adapter needs a matcher, and a scope can only name a declared
// adapter.
func TestAdapterConfig(t *testing.T) {
	const base = "entries e a/B.c:()V\n"
	for name, text := range map[string]string{
		"no matcher":     base + "adapter no-such-adapter why=x\n",
		"twice":          base + "adapter ntk-recompute why=x\nadapter ntk-recompute why=y\n",
		"scope names it": base + "scope s entries=e adapters=ntk-recompute why=x\n",
	} {
		if _, err := ParseConfig(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	cfg, err := ParseConfig(base + "adapter ntk-recompute parser=a/B entry=c:()V why=two words\nscope s entries=e adapters=ntk-recompute why=x\n")
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Adapter("ntk-recompute")
	if d == nil || d.Why != "two words" || d.Args["parser"] != "a/B" || d.Args["entry"] != "c:()V" || len(cfg.Scope("s").Adapters) != 1 {
		t.Errorf("adapter = %+v", d)
	}
}

// miniParser is a parser written the way JavaCC writes one: the memo, jj_ntk(),
// jj_consume_token, getToken, and productions that switch on the ternary. ACTION is a
// grammar action that runs with the memo set (its case label was chosen through the
// memo) and is followed by another read of it. CTOR runs in the constructor before it
// clears the memo, MEMBERS are more members of the parser, and OTHER is another class
// of the build. The main method is in a class of its own: the check refuses a parser
// class that creates a parser.
const miniParser = `
package np;

class Token {
  public int kind;
  public Token next;
  public Token specialToken;
  public static final Token newToken(int ofKind) {
    switch (ofKind) {
      default: return new Token();
    }
  }
}

class TM {
  int[] kinds;
  int pos, jjmatchedKind;
  TM(int[] kinds) { this.kinds = kinds; }
  protected Token jjFillToken() {
    Token t = Token.newToken(jjmatchedKind);
    t.kind = jjmatchedKind;
    return t;
  }
  public Token getNextToken() {
    jjmatchedKind = pos < kinds.length ? kinds[pos++] : 0;
    return jjFillToken();
  }
}

public class P {
  public TM token_source;
  public Token token, jj_nt;
  private int jj_ntk;
  final StringBuilder seen = new StringBuilder();

  public P(TM tm) {
    token_source = tm;
    token = new Token();
    CTOR
    jj_ntk = -1;
  }

  final private Token jj_consume_token(int kind) {
    Token oldToken;
    if ((oldToken = token).next != null) token = token.next;
    else token = token.next = token_source.getNextToken();
    jj_ntk = -1;
    if (token.kind == kind) return token;
    token = oldToken;
    throw new IllegalStateException("expected " + kind);
  }

  final public Token getToken(int index) {
    Token t = token;
    for (int i = 0; i < index; i++) {
      if (t.next != null) t = t.next;
      else t = t.next = token_source.getNextToken();
    }
    return t;
  }

  final private int jj_ntk() {
    NTKBODY
  }

  public boolean parse() {
    try {
      while (true) {
        switch ((jj_ntk==-1)?jj_ntk():jj_ntk) {
        case 0:
          jj_consume_token(0);
          return true;
        default:
          item();
        }
      }
    } catch (IllegalStateException e) {
      seen.append(" error");
      return false;
    }
  }

  void item() {
    switch ((jj_ntk==-1)?jj_ntk():jj_ntk) {
    case 1:
      jj_consume_token(1);
      seen.append('a');
      break;
    case 2:
      ACTION
      switch ((jj_ntk==-1)?jj_ntk():jj_ntk) {
      case 2:
        jj_consume_token(2);
        seen.append('b');
        break;
      default:
        jj_consume_token(3);
        seen.append('c');
      }
      break;
    default:
      jj_consume_token(1);
    }
  }

  MEMBERS
}

class Main {
  public static void main(String[] args) {
    int[] kinds = new int[args.length];
    for (int i = 0; i < args.length; i++) kinds[i] = Integer.parseInt(args[i]);
    P p = new P(new TM(kinds));
    boolean ok = p.parse();
    System.out.println(ok + " " + p.seen);
  }
}

OTHER
`

const miniNtkBody = `if ((jj_nt=token.next) == null)
      return (jj_ntk = (token.next=token_source.getNextToken()).kind);
    else
      return (jj_ntk = jj_nt.kind);`

// miniWorld compiles one variant of miniParser and matches the adapter on it.
func miniWorld(t *testing.T, action, other, ntkBody string) (*AdapterMatch, *World, string) {
	t.Helper()
	return miniWorldOf(t, strings.NewReplacer("ACTION", action, "OTHER", other, "NTKBODY", ntkBody, "CTOR", "", "MEMBERS", "").Replace(miniParser))
}

// miniWorldOf compiles a parser and matches the adapter on it.
func miniWorldOf(t *testing.T, text string) (*AdapterMatch, *World, string) {
	t.Helper()
	jdk := testJDK(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "P.java")
	if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "classes")
	if b, err := exec.Command(filepath.Join(jdk, "bin/javac"), "--release", "11", "-nowarn", "-d", out, src).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	w, err := NewWorld([]string{out}, jdk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	m, err := matchNtkRecompute(w, &AdapterDef{ID: "ntk-recompute", Args: map[string]string{"parser": "np/P", "entry": "parse:()Z"}})
	if err != nil {
		t.Fatal(err)
	}
	return m, w, out
}

// runMini runs the mini parser on token kinds, with the stock class or a rewritten one.
func runMini(t *testing.T, classes string, rewritten []byte, kinds ...string) string {
	t.Helper()
	cp := classes
	if rewritten != nil {
		cp = t.TempDir()
		for _, n := range []string{"Token.class", "TM.class", "Main.class"} {
			if err := os.MkdirAll(filepath.Join(cp, "np"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cp, "np", n), readAll(t, filepath.Join(classes, "np", n)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(cp, "np/P.class"), rewritten, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := exec.Command(filepath.Join(testJDK(t), "bin/java"), append([]string{"-Xverify:all", "-cp", cp, "np.Main"}, kinds...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, b)
	}
	return strings.TrimSpace(string(b))
}

// TestNtkRecomputeProves: on a well-behaved parser the adapter matches every ternary,
// proves the precondition, and its rewrite is valid bytecode that parses the same.
// Lookahead with the memo set (a null-guarded append) and a mutation followed by a
// reset of the memo are both fine.
func TestNtkRecomputeProves(t *testing.T) {
	for name, action := range map[string]string{
		"no action":          "",
		"lookahead":          "getToken(3);",
		"mutation and reset": "getToken(1).kind = 3; jj_ntk = -1;",
	} {
		m, w, classes := miniWorld(t, action, "", miniNtkBody)
		if m.Status != adapterApplied || m.Sites != 3 || len(m.Units) != 3 || m.Proof["memo_reads"] != 6 || m.Proof["memo_reads_unproved"] != 0 || m.Rewrite["np/P"] == nil {
			t.Fatalf("%s: %+v\n%s", name, m, strings.Join(m.Detail, "\n"))
		}
		if m.Proof["writes_outside_fresh"] != 1 || m.Proof["writes_null_guarded"] != 1 {
			t.Errorf("%s: proof = %v", name, m.Proof)
		}
		stock := w.Classes["np/P"].raw
		if len(m.Rewrite["np/P"]) != len(stock) || string(m.Rewrite["np/P"]) == string(stock) {
			t.Errorf("%s: the rewrite must change the class in place", name)
		}
		for _, in := range [][]string{{"1", "2", "2", "0"}, {"2", "3", "1", "0"}, {"2", "1", "0"}, {"1", "1"}} {
			if a, b := runMini(t, classes, nil, in...), runMini(t, classes, m.Rewrite["np/P"], in...); a != b {
				t.Errorf("%s: %v: stock says %q, the rewrite %q", name, in, a, b)
			}
		}
		// Every ternary is gone from the rewrite: nothing is left to match.
		c, err := ParseClass(m.Rewrite["np/P"])
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range c.Methods {
			if s, _ := ntkSitesOf(x); len(s) != 0 {
				t.Errorf("%s: %s still has a ternary after the rewrite", name, x.Name)
			}
		}
	}
}

// TestNtkRecomputeFailsClosed: a token changed while the memo is set, anything else
// the check cannot prove, and a build without the parser each leave the adapter
// unapplied with no rewrite. The first case is a real divergence: forcing the rewrite
// on it changes what the parser accepts.
func TestNtkRecomputeFailsClosed(t *testing.T) {
	cases := []struct{ name, action, other, body, reason string }{
		{"kind changed with the memo set", "getToken(1).kind = 3;", "", miniNtkBody, "reads jj_ntk where a token may have changed"},
		{"next relinked with the memo set", "token.next = token.next.next;", "", miniNtkBody, "reads jj_ntk where a token may have changed"},
		{"current token changed with the memo set", "token = token.next;", "", miniNtkBody, "reads jj_ntk where a token may have changed"},
		{"memo written with a computed value", "jj_ntk = token.kind;", "", miniNtkBody, "a write to jj_ntk that is not the constant -1"},
		{"another class writes the parser's token", "", "class X { static void poke(P p) { p.token = null; } }", miniNtkBody, "writes the parser's field token"},
		{"another class writes a token's kind", "", "class X { static void poke(Token t) { t.kind = 9; } }", miniNtkBody, "neither fresh nor special"},
		{"another class reads jj_nt", "", "class X { static Token peek(P p) { return p.jj_nt; } }", miniNtkBody, "reads jj_nt"},
		{"a subclass of the parser", "", "class X extends P { X() { super(null); } }", miniNtkBody, "extends np/P"},
		{"jj_ntk() is not JavaCC's", "", "", "jj_nt = getToken(1); return jj_ntk = jj_nt.kind;", "jj_ntk() is not the JavaCC method"},
	}
	for _, c := range cases {
		m, w, classes := miniWorld(t, c.action, c.other, c.body)
		if m.Status != adapterPreconditionFailed || m.Rewrite != nil || !strings.Contains(strings.Join(m.Detail, "\n"), c.reason) {
			t.Errorf("%s: status %s, reason %q, detail:\n%s", c.name, m.Status, m.Reason, strings.Join(m.Detail, "\n"))
		}
		if m.Sites != 3 {
			t.Errorf("%s: %d sites", c.name, m.Sites)
		}
		if c.name != "kind changed with the memo set" {
			continue
		}
		if stock, rewritten := forcedRewrite(t, w, classes, "2", "0"); stock != "false  error" || rewritten != "true c" {
			t.Errorf("the stale memo should show: stock %q, forced rewrite %q", stock, rewritten)
		}
	}
	// What the facts cannot see: the memo read in a constructor, another parser, a
	// guard that tests another token than the one it appends to, a write that only
	// looks like one on a special token, and a call through a method handle. The first
	// two are real divergences.
	const getNextToken = "final public Token getNextToken() { if (token.next != null) token = token.next; else token = token.next = token_source.getNextToken(); jj_ntk = -1; return token; }"
	more := []struct {
		name, action, other, ctor, members, reason string
		kinds                                      []string
		stock, forced                              string
	}{
		{name: "the memo read in a constructor", ctor: "peek();",
			members: "void peek() { switch ((jj_ntk==-1)?jj_ntk():jj_ntk) { case 0: seen.append('z'); break; default: seen.append('y'); } }",
			reason:  "reads jj_ntk in a constructor before the memo is cleared", kinds: []string{"1", "0"}, stock: "true za", forced: "true ya"},
		{name: "the parser creates another parser", action: "getToken(1).kind = 3; new P(token_source);",
			reason: "the parser class creates a parser", kinds: []string{"2", "0"}, stock: "false  error", forced: "true c"},
		{name: "a parser method called on another parser", action: "getToken(1).kind = 3; other.getNextToken();", members: "P other; " + getNextToken,
			reason: "whose receiver is not provably this"},
		{name: "the memo cleared on another parser", action: "getToken(1).kind = 3; other.jj_ntk = -1;", members: "P other;",
			reason: "a write to jj_ntk that is not the constant -1 on this parser"},
		{name: "a static method reads the memo", members: "static int peek(P p) { return p.jj_ntk; }",
			reason: "a read of jj_ntk that is not provably this parser's"},
		{name: "the guard tests another token", action: "Token q = token.next; Token r = token; if ((q.kind == 99 ? q : r).next == null) r.next = token_source.getNextToken();",
			reason: "reads jj_ntk where a token may have changed"},
		{name: "a write that is not on a special token", other: "class X { static void f(boolean flag, Token holder, Token r, Token x) { if (flag) holder.specialToken = r; r.next = x; } }",
			reason: "neither fresh nor special"},
		{name: "a method reference to a parser method", other: "class X { static Runnable f(P p) { return p::item; } }",
			reason: "holds a method handle to np/P.item:()V"},
		{name: "a lambda that calls a parser method", other: "class X { static Runnable f(P p) { return () -> p.item(); } }",
			reason: "which touches the memo and is not the entry"},
	}
	for _, c := range more {
		m, w, classes := miniWorldOf(t, strings.NewReplacer("ACTION", c.action, "OTHER", c.other, "NTKBODY", miniNtkBody, "CTOR", c.ctor, "MEMBERS", c.members).Replace(miniParser))
		if m.Status != adapterPreconditionFailed || m.Rewrite != nil || !strings.Contains(strings.Join(m.Detail, "\n"), c.reason) {
			t.Errorf("%s: status %s, reason %q, detail:\n%s", c.name, m.Status, m.Reason, strings.Join(m.Detail, "\n"))
		}
		if c.kinds == nil {
			continue
		}
		if stock, rewritten := forcedRewrite(t, w, classes, c.kinds...); stock != c.stock || rewritten != c.forced {
			t.Errorf("%s: stock %q, forced rewrite %q, want %q and %q", c.name, stock, rewritten, c.stock, c.forced)
		}
	}
	// The special-token cursor of a JavaCC token manager is excused, by its exact shape.
	m, _, _ := miniWorld(t, "", "class X { static Token f(Token special, Token matched) { matched.specialToken = special; special = (special.next = matched); return special; } }", miniNtkBody)
	if m.Status != adapterApplied || m.Proof["writes_outside_special"] != 1 {
		t.Errorf("the special-token cursor: %s (%s), proof %v", m.Status, m.Reason, m.Proof)
	}
	m, _, _ = miniWorld(t, "", "", miniNtkBody)
	if m.Status != adapterApplied {
		t.Fatalf("control: %+v", m)
	}
	w, _ := fixtureWorld(t)
	m, err := matchNtkRecompute(w, &AdapterDef{ID: "ntk-recompute", Args: map[string]string{"parser": "np/P", "entry": "parse:()Z"}})
	if err != nil || m.Status != adapterNoMatch || m.Sites != 0 || m.Rewrite != nil {
		t.Errorf("a build without the parser: %+v, %v", m, err)
	}
}

// forcedRewrite runs the mini parser stock and with every site rewritten, whatever the
// precondition says.
func forcedRewrite(t *testing.T, w *World, classes string, kinds ...string) (stock, rewritten string) {
	t.Helper()
	var sites []ntkSite
	for _, x := range w.Classes["np/P"].Methods {
		s, _ := ntkSitesOf(x)
		sites = append(sites, s...)
	}
	forced, err := ntkRewrite(w.Classes["np/P"], sites)
	if err != nil {
		t.Fatal(err)
	}
	return runMini(t, classes, nil, kinds...), runMini(t, classes, forced, kinds...)
}

// TestNtkSiteShape: a ternary that an exception range splits is not a site, and a
// field of the same name with another type is not the memo.
func TestNtkSiteShape(t *testing.T) {
	_, w, _ := miniWorld(t, "", "", miniNtkBody)
	item := w.Classes["np/P"].MethodBy["item:()V"]
	sites, err := ntkSitesOf(item)
	if err != nil || len(sites) != 2 {
		t.Fatalf("item: %d sites, %v", len(sites), err)
	}
	off := sites[0].Off
	for _, c := range []struct {
		start, end, want int
	}{{off, off + 19, 2}, {off - 1, off + 30, 2}, {off + 4, off + 30, 1}, {0, off + 12, 1}, {off + 18, off + 30, 1}} {
		item.Handlers = []Handler{{Start: c.start, End: c.end, Target: off + 19}}
		if s, _ := ntkSitesOf(item); len(s) != c.want {
			t.Errorf("a range from %+d to %+d: %d sites, want %d", c.start-off, c.end-off, len(s), c.want)
		}
	}
	item.Handlers = nil
	insns, _ := item.Decode()
	read := insns[sites[0].Index+1]
	if c := item.Class; !isField(c, read, "np/P", "jj_ntk", "I") || isField(c, read, "np/P", "jj_ntk", "B") {
		t.Errorf("isField must compare the descriptor")
	}
}

// TestNtkRecomputeOnRealBuilds: on dc6a944 and v1.8.0 the adapter matches the 130
// ternaries of TLAplusParser.java, 129 of them in methods the logical scope reaches,
// and proves the precondition: the seven grammar actions that write a token's kind
// and belchDEF, which relinks tokens and is called from nine places, run only with the
// memo clear.
func TestNtkRecomputeOnRealBuilds(t *testing.T) {
	dirs := map[string]string{"dc6a944": pinnedPaths(t).ClassDir}
	if d := os.Getenv("STATICREACH_CLASSES_180"); d != "" {
		dirs["v1.8.0"] = d
	}
	cfg, err := loadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.Scope("logical").Adapters, ","); got != "assert-disabled,field-facts,lexer-dead-arms,ntk-recompute,null-after-deref,param-facts,redundant-int-retest,return-facts" {
		t.Fatalf("logical adapters = %v", got)
	}
	for name, dir := range dirs {
		a, err := NewGraph(Paths{Root: repoRoot(t), ClassDir: dir, JDKHome: testJDK(t)}, cfg, []string{"logical"}, RTA)
		if err != nil {
			t.Fatal(err)
		}
		m, err := matchNtkRecompute(a.World, cfg.Adapter("ntk-recompute"))
		if err != nil {
			t.Fatal(err)
		}
		if m.Status != adapterApplied || m.Sites != 130 || m.Rewrite == nil {
			t.Fatalf("%s: status %s (%s), %d sites", name, m.Status, m.Reason, m.Sites)
		}
		inScope := 0
		for _, u := range m.Units {
			if a.Results["logical"][RTA].Reached[u.Method.ID] {
				inScope++
			}
		}
		if inScope != 129 {
			t.Errorf("%s: %d sites in the logical scope, want 129", name, inScope)
		}
		parser := a.World.Classes["tla2sany/parser/TLAplusParser"]
		reads, calls := 0, 0
		for _, x := range parser.Methods {
			insns, err := x.Decode()
			if err != nil {
				t.Fatal(err)
			}
			for _, in := range insns {
				if in.Op == opGetfield && isField(parser, in, parser.Name, "jj_ntk", "I") {
					reads++
				}
				if isInvoke(in.Op) && parser.memberRef(in.Index).Name == "belchDEF" {
					calls++
				}
			}
		}
		if reads != 260 || calls != 9 || m.Proof["memo_reads_outside_sites"] != 0 {
			t.Errorf("%s: %d reads of jj_ntk (want 260: every read is in a matched ternary), %d outside the sites, %d calls of belchDEF (want 9)",
				name, reads, m.Proof["memo_reads_outside_sites"], calls)
		}
		var kind, belch, other []string
		for _, l := range m.Detail {
			w := strings.Split(l, "\t")
			switch {
			case w[0] == "context" && strings.Contains(w[1], ".belchDEF:"):
				belch = append(belch, w[2])
			case w[0] != "write" || w[4] == "null-guarded":
			case strings.Contains(w[1], ".belchDEF:") && w[5] == "U":
			case w[3] == "Token.kind":
				kind = append(kind, strings.TrimPrefix(strings.SplitN(w[1], ":", 2)[0], "tla2sany/parser/TLAplusParser.")+" "+w[5])
			default:
				other = append(other, strings.TrimPrefix(strings.SplitN(w[1], ":", 2)[0], "tla2sany/parser/TLAplusParser.")+" "+w[3]+" "+w[5])
			}
		}
		// belchDEF is entered only with the memo clear, so all nine calls are.
		if strings.Join(belch, ",") != "U" {
			t.Errorf("%s: belchDEF is entered with %v, want only U", name, belch)
		}
		if got, want := strings.Join(kind, ", "), "BeginModule U, ExceptComponent U, ExtendableExpr U, Extends U, Extends U, Instantiation U, SBracketCases U"; got != want {
			t.Errorf("%s: kind writes: %s\nwant: %s", name, got, want)
		}
		// What is left are jj_consume_token's own writes, which clear the memo before any read.
		if got, want := strings.Join(other, ", "), "jj_consume_token token US, jj_consume_token Token.next US, jj_consume_token token UB, jj_consume_token token U"; got != want {
			t.Errorf("%s: other writes: %s\nwant: %s", name, got, want)
		}
		if m.Proof["memo_reads"] != 258 || m.Proof["memo_reads_unproved"] != 0 || m.Proof["writes_null_guarded"] != 4 ||
			m.Proof["writes_outside_fresh"] != 1 || m.Proof["writes_outside_special"] != 2 {
			t.Errorf("%s: proof = %v", name, m.Proof)
		}
		a.Close()
	}
	if src, err := os.ReadFile(filepath.Join(repoRoot(t), ".work/build/tlaplus-dc6a944429fe/tlatools/org.lamport.tlatools/src/tla2sany/parser/TLAplusParser.java")); err == nil {
		if n := strings.Count(string(src), "(jj_ntk==-1)?jj_ntk():jj_ntk"); n != 130 {
			t.Errorf("the dc6a944 source has %d ternaries, want 130", n)
		}
	}
}
