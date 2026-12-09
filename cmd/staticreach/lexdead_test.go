// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Tests of the lexer-dead-arms adapter (lexsim.go, lexdead.go) on a token manager that
// JavaCC 4.0 generated from testdata/lexer/Mini.jj, and on the real builds when they
// are present (see adapter_test.go).

var lexMiniDef = &AdapterDef{ID: "lexer-dead-arms", Args: map[string]string{"lexer": "mini/MiniTokenManager", "entry": "getNextToken:()Lmini/Token;"}}

// lexMini compiles the fixture token manager (testdata/lexer), with edits to
// MiniTokenManager.java and extra source files, and returns its world and classes.
func lexMini(t *testing.T, edit map[string]string, extra map[string]string) (*World, string) {
	t.Helper()
	jdk := testJDK(t)
	dir := t.TempDir()
	srcs, err := filepath.Glob("testdata/lexer/src/mini/*.java")
	if err != nil || len(srcs) == 0 {
		t.Fatalf("no fixture sources: %v", err)
	}
	var files []string
	for _, s := range srcs {
		text := string(readAll(t, s))
		if filepath.Base(s) == "MiniTokenManager.java" {
			for old, new := range edit {
				if !strings.Contains(text, old) {
					t.Fatalf("the fixture has no %q", old)
				}
				text = strings.Replace(text, old, new, 1)
			}
		}
		f := filepath.Join(dir, filepath.Base(s))
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	for name, text := range extra {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	out := filepath.Join(dir, "classes")
	if b, err := exec.Command(filepath.Join(jdk, "bin/javac"), append([]string{"--release", "11", "-nowarn", "-d", out}, files...)...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	w, err := NewWorld([]string{out}, jdk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w, out
}

// lexMiniUnits lists the units of the fixture's claimed methods as JaCoCo numbers them,
// hit where the analysis of the stock class says some input takes the arm.
func lexMiniUnits(t *testing.T, w *World) []Unit {
	t.Helper()
	c := w.Classes["mini/MiniTokenManager"]
	a := analyseLexer(w, c, c.MethodBy["getNextToken:()Lmini/Token;"], nil)
	if len(a.problems) > 0 {
		t.Fatal(a.problems)
	}
	var units []Unit
	for _, m := range c.Methods {
		insns, err := m.Decode()
		if err != nil {
			t.Fatal(err)
		}
		lm := a.sim.methods[m]
		for i, in := range insns {
			n := 0
			if in.IsConditional() {
				n = 2
			} else if in.IsSwitch() {
				n = len(in.Targets)
			}
			for p := 0; p < n; p++ {
				first := true
				for q := 0; q < p && in.IsSwitch(); q++ {
					first = first && in.Targets[q] != in.Targets[p]
				}
				if first {
					units = append(units, Unit{Class: c.Name, Name: m.Name, Desc: m.Desc, Ordinal: i, Arm: p, Generated: true, Hit: lm != nil && lm.arms[i][p]})
				}
			}
		}
	}
	sort.Slice(units, func(i, j int) bool { return units[i].less(&units[j]) })
	return units
}

const lexMiniAlphabet = "IN-=>(*) aF1\u03b2T\u21d2S"

// lexMiniRun runs the fixture's driver on every string over the alphabet up to four
// characters, with the stock token manager or a rewritten one, under -Xverify:all.
func lexMiniRun(t *testing.T, classes string, rewritten []byte, flags ...string) string {
	t.Helper()
	cp := classes
	if rewritten != nil {
		cp = t.TempDir()
		names, err := filepath.Glob(filepath.Join(classes, "mini/*.class"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(cp, "mini"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			data := readAll(t, n)
			if filepath.Base(n) == "MiniTokenManager.class" {
				data = rewritten
			}
			if err := os.WriteFile(filepath.Join(cp, "mini", filepath.Base(n)), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	args := append(append([]string{"-Xverify:all"}, flags...), "-cp", cp, "mini.Main", lexMiniAlphabet, "4")
	b, err := exec.Command(filepath.Join(testJDK(t), "bin/java"), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, b)
	}
	return strings.TrimSpace(string(b))
}

// TestLexerDeadArmsOnFixture: on a token manager JavaCC 4.0 generated, the adapter
// applies, finds the dead outcomes, and its rewrite is valid bytecode that lexes every
// string over a small alphabet as the stock class does.
func TestLexerDeadArmsOnFixture(t *testing.T) {
	w, classes := lexMini(t, nil, nil)
	m, err := matchLexerDeadArms(w, lexMiniDef)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != adapterApplied || m.Rewrite == nil {
		t.Fatalf("status %s (%s)", m.Status, m.Reason)
	}
	want := map[string]int{"lexical_states": 2, "outcomes": 262, "outcomes_dead": 48, "branches_with_dead_arm": 40, "branches_never_run": 7,
		"conditionals_made_fallthrough": 26, "conditionals_made_jump": 1, "conditionals_not_rewritten": 7, "switches_narrowed": 5, "switches_removed": 1}
	for k, v := range want {
		if m.Proof[k] != v {
			t.Errorf("proof[%s] = %d, want %d", k, m.Proof[k], v)
		}
	}
	if len(m.Dead) != 48 || m.Sites != 33 {
		t.Errorf("%d dead arms at %d sites, want 48 at 33", len(m.Dead), m.Sites)
	}
	// The same class twice gives the same answer, counters and all.
	again, err := matchLexerDeadArms(w, lexMiniDef)
	if err != nil || !reflect.DeepEqual(again.Proof, m.Proof) || !reflect.DeepEqual(again.Detail, m.Detail) || rewriteDigest(again.Rewrite) != rewriteDigest(m.Rewrite) {
		t.Errorf("a second run differs: %v", err)
	}
	stock := lexMiniRun(t, classes, nil)
	if got := lexMiniRun(t, classes, m.Rewrite["mini/MiniTokenManager"]); got != stock || !strings.HasPrefix(stock, "69905 ") {
		t.Errorf("the rewritten class lexes differently: %s, stock %s", got, stock)
	}

	// In the count: with an identical gate the adapter applies and leaves out every unit
	// of a removed branch and the dead arms of a narrowed switch.
	units := lexMiniUnits(t, w)
	cfg := &Config{Scopes: []ScopeDef{{Name: "s", Adapters: []string{"lexer-dead-arms"}}}, Adapters: []AdapterDef{*lexMiniDef}}
	gate := map[string]GateRecord{"lexer-dead-arms": {ClassDigest: "d", RewrittenClassSHA256: rewriteDigest(m.Rewrite), StockOracleSHA256: "o",
		RewrittenOracle: "o", Cases: 1, Tiers: map[string]int{"logical": 0}, Identical: true}}
	r := applyAdapters(w, cfg, "s", units, gate, "", "d")[0]
	if r.Status != adapterApplied || len(r.Refuted) != 0 || r.SitesInScope != 33 {
		t.Fatalf("in the count: %s (%s), %d refuted, %d sites", r.Status, r.Reason, len(r.Refuted), r.SitesInScope)
	}
	// 27 conditionals and one switch are removed, 7 of the conditionals never ran; five
	// switches lose a dead arm each or more.
	dead, hit := 0, 0
	for _, u := range units {
		if u.Adapter == "lexer-dead-arms" && !u.Hit {
			dead++
		} else if u.Adapter != "" {
			hit++
		}
	}
	if r.Excluded != dead+hit || r.ExcludedHit != hit || dead != 48-7 || hit != 27-7+1 {
		t.Errorf("excluded %d (%d hit); %d dead and %d hit units tagged", r.Excluded, r.ExcludedHit, dead, hit)
	}
	if r := applyAdapters(w, cfg, "s", lexMiniUnits(t, w), nil, "", "d")[0]; r.Status != adapterGateFailed || r.Excluded != 0 {
		t.Errorf("without a gate: %s, %d excluded", r.Status, r.Excluded)
	}
}

// TestLexerDeadArmsSelfCheck: an analysis that goes wrong calls a live arm dead. Here
// the tables the interpreter read from <clinit> are changed behind its back, so that
// it explores a token manager that is not the one in the class. The count compares the
// dead arms with what ran and refuses the adapter.
func TestLexerDeadArmsSelfCheck(t *testing.T) {
	w, _ := lexMini(t, nil, nil)
	units := lexMiniUnits(t, w)
	cfg := &Config{Scopes: []ScopeDef{{Name: "s", Adapters: []string{"lexer-dead-arms"}}}, Adapters: []AdapterDef{*lexMiniDef}}
	stock := adapterImpls["lexer-dead-arms"]
	defer func() { adapterImpls["lexer-dead-arms"] = stock }()
	for name, perturb := range map[string]func(s *lexSim){
		"the non-ASCII class is empty": func(s *lexSim) {
			for i := range s.tables[s.statics["jjbitVec0:[J"]] {
				s.tables[s.statics["jjbitVec0:[J"]][i] = 0
			}
		},
		"nothing is skipped": func(s *lexSim) {
			for i := range s.tables[s.statics["jjtoSkip:[J"]] {
				s.tables[s.statics["jjtoSkip:[J"]][i] = 0
			}
		},
		"no token switches the lexical state": func(s *lexSim) {
			for i := range s.tables[s.statics["jjnewLexState:[I"]] {
				s.tables[s.statics["jjnewLexState:[I"]][i] = -1
			}
		},
		"every kind is a token": func(s *lexSim) {
			for i := range s.tables[s.statics["jjtoToken:[J"]] {
				s.tables[s.statics["jjtoToken:[J"]][i] = -1
			}
		},
	} {
		var match *AdapterMatch
		adapterImpls["lexer-dead-arms"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
			m, err := lexerDeadArms(w, d, perturb)
			match = m
			return m, err
		}
		us := append([]Unit(nil), units...)
		// Even a gate that passed does not save it.
		r0 := applyAdapters(w, cfg, "s", us, nil, "", "d")[0]
		gate := map[string]GateRecord{"lexer-dead-arms": {ClassDigest: "d", RewrittenClassSHA256: rewriteDigest(match.Rewrite), StockOracleSHA256: "o",
			RewrittenOracle: "o", Cases: 1, Tiers: map[string]int{"logical": 0}, Identical: true}}
		r := applyAdapters(w, cfg, "s", us, gate, "", "d")[0]
		for _, r := range []*adapterReport{r0, r} {
			if r.Status != adapterPreconditionFailed || len(r.Refuted) == 0 || r.Excluded != 0 || !strings.Contains(r.Reason, "arms the adapter calls dead ran") {
				t.Errorf("%s: %s (%s), %d refuted, %d excluded; the self-check must refuse it", name, r.Status, r.Reason, len(r.Refuted), r.Excluded)
			}
		}
		for _, u := range us {
			if u.Adapter != "" {
				t.Errorf("%s: a unit was tagged", name)
				break
			}
		}
	}
}

// TestLexerDeadArmsSelfCheckIsComplete (must-fail): a dead arm that is no unit of the
// scope was not checked against the run, and the adapter is refused.
func TestLexerDeadArmsSelfCheckIsComplete(t *testing.T) {
	w, _ := lexMini(t, nil, nil)
	units := lexMiniUnits(t, w)
	cfg := &Config{Scopes: []ScopeDef{{Name: "s", Adapters: []string{"lexer-dead-arms"}}}, Adapters: []AdapterDef{*lexMiniDef}}
	m, err := matchLexerDeadArms(w, lexMiniDef)
	if err != nil || len(m.Dead) == 0 {
		t.Fatalf("%v, %v", m, err)
	}
	// Leave out the units of the last dead arm's branch.
	last := m.Dead[len(m.Dead)-1]
	var us []Unit
	for _, u := range units {
		if u.Class+"."+u.Name+":"+u.Desc != last.Method.Key() || u.Ordinal != last.Ordinal {
			us = append(us, u)
		}
	}
	if len(us) == len(units) {
		t.Fatal("the dead arm is no unit of the fixture")
	}
	gate := map[string]GateRecord{"lexer-dead-arms": {ClassDigest: "d", RewrittenClassSHA256: rewriteDigest(m.Rewrite), StockOracleSHA256: "o",
		RewrittenOracle: "o", Cases: 1, Tiers: map[string]int{"logical": 0}, Identical: true}}
	r := applyAdapters(w, cfg, "s", us, gate, "", "d")[0]
	if r.Status != adapterPreconditionFailed || r.Excluded != 0 || !strings.Contains(r.Reason, "are not units of the scope") {
		t.Errorf("%s (%s), %d excluded; an unchecked dead arm must refuse the adapter", r.Status, r.Reason, r.Excluded)
	}
	if r := applyAdapters(w, cfg, "s", units, gate, "", "d")[0]; r.Status != adapterApplied {
		t.Errorf("with every unit: %s (%s)", r.Status, r.Reason)
	}
}

// TestLexerDeadArmsFailsClosed: a class that does not keep what the interpreter takes
// as given, or does something it does not model, is not analysed at all.
func TestLexerDeadArmsFailsClosed(t *testing.T) {
	type edit = map[string]string
	other := func(body string) map[string]string {
		return map[string]string{"Other.java": "package mini;\nclass Other {\n" + body + "\n}\n"}
	}
	for _, c := range []struct {
		name  string
		edit  edit
		extra map[string]string
		want  string
	}{
		{"another class writes the lexical state", nil, other("static void f(MiniTokenManager t) { t.curLexState = 1; }"), "writes the token manager's field curLexState"},
		{"another class reads a table", nil, other("static int f() { return MiniTokenManager.jjnextStates[0]; }"), "reads the token manager's array jjnextStates"},
		{"a subclass", nil, other("static class Sub extends MiniTokenManager { Sub() { super(null); } }"), "extends the token manager"},
		{"SwitchTo does not check its argument", edit{"if (lexState >= 2 || lexState < 0)": "if (lexState >= 2 && lexState < 0)"}, nil, "SwitchTo is not JavaCC's"},
		{"a public method sets a lexical state out of range", edit{"public void SwitchTo(int lexState)": "public void go() { curLexState = 7; }\npublic void SwitchTo(int lexState)"}, nil,
			"writes a lexical state that is not a constant in range"},
		{"jjround is written elsewhere", edit{"jjmatchedKind = kind;": "jjround = 0; jjmatchedKind = kind;"}, nil, "writes jjround, and not as"},
		{"jjrounds holds another value", edit{"jjrounds[state] = jjround;": "jjrounds[state] = jjround - 1;"}, nil, "uses jjrounds other than"},
		{"ReInitRounds leaves entries", edit{"for (i = 22; i-- > 0;)": "for (i = 21; i-- > 0;)"}, nil, "writes jjrounds or jjstateSet"},
		{"a table is written", edit{"jjmatchedKind = kind;": "jjnextStates[0] = 3; jjmatchedKind = kind;"}, nil, "a store into a static table"},
		{"a table is replaced", edit{"static int depth = 0;": "static int depth = 0; static void swap() { jjnextStates = new int[4]; }", "static final int[] jjnextStates": "static int[] jjnextStates"}, nil,
			"writes a static table outside <clinit>"},
		{"a handler for every exception", edit{"catch(java.io.IOException e) { return pos + 1; }": "catch(Exception e) { return pos + 1; }"}, nil, "has a handler for"},
		{"this escapes", edit{"image.append(input_stream.GetSuffix(": "image.append(this); image.append(input_stream.GetSuffix("}, nil, "passed to java/lang/StringBuffer"},
		{"the state set escapes", edit{"jjmatchedKind = kind;": "java.util.Arrays.fill(jjstateSet, 0); jjmatchedKind = kind;"}, nil, "passed to java/util/Arrays"},
		{"an action sets a lexical state the interpreter cannot bound", edit{"depth = 1;": "depth = 1; curLexState = depth;"}, nil, "not known to be a lexical state"},
		{"an instruction the interpreter does not know", edit{"depth = 1;": "depth = 1 / jjmatchedPos;"}, nil, "does not know"},
		{"SwitchTo stores a state out of range before it throws", edit{
			"throw new TokenMgrError(\"Error: Ignoring invalid lexical state": "{ curLexState = 7; throw new TokenMgrError(\"Error: Ignoring invalid lexical state",
			"TokenMgrError.INVALID_LEXICAL_STATE);":                           "TokenMgrError.INVALID_LEXICAL_STATE); }"}, nil,
			"writes a lexical state that is not a constant in range"},
		{"SwitchTo reads a table", edit{"State unchanged.\"": "State unchanged.\" + jjnextStates[0]"}, nil,
			"an entry-side method uses the NFA's arrays or a static table"},
		{"a public method stores a state out of range on one of two paths", edit{"public void SwitchTo(int lexState)": "public void go(boolean f) { curLexState = f ? 7 : 0; }\npublic void SwitchTo(int lexState)"}, nil,
			"writes a lexical state that is not a constant in range"},
		{"a finalizer", edit{"public void SwitchTo(int lexState)": "protected void finalize() { curLexState = 0; }\npublic void SwitchTo(int lexState)"}, nil, "overrides Object's finalize"},
		{"an interface with a method", edit{"implements MiniConstants": "implements MiniConstants, Runnable", "public void SwitchTo(int lexState)": "public void run() { }\npublic void SwitchTo(int lexState)"}, nil,
			"implements java/lang/Runnable"},
	} {
		w, _ := lexMini(t, c.edit, c.extra)
		m, err := matchLexerDeadArms(w, lexMiniDef)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if m.Status != adapterPreconditionFailed || m.Rewrite != nil || len(m.Units) != 0 || len(m.Dead) != 0 || !strings.Contains(strings.Join(m.Detail, "\n"), c.want) {
			t.Errorf("%s: %s (%s), %d units; want precondition-failed with %q", c.name, m.Status, m.Reason, len(m.Units), c.want)
		}
	}
	// A method that another class calls may run at any time: nothing is claimed in it or
	// in what it calls, and the rest still stands.
	w, _ := lexMini(t, nil, other("static void f(MiniTokenManager t) { t.SkipLexicalActions(null); }"))
	m, err := matchLexerDeadArms(w, lexMiniDef)
	if err != nil || m.Status != adapterApplied || m.Proof["outcomes_dead"] != 47 || strings.Contains(strings.Join(m.Detail, "\n"), "SkipLexicalActions") {
		t.Errorf("with an outside call of SkipLexicalActions: %v, %v", m, err)
	}
	// Not a token manager at all.
	w, _ = lexMini(t, nil, nil)
	m, err = matchLexerDeadArms(w, &AdapterDef{ID: "lexer-dead-arms", Args: map[string]string{"lexer": "mini/Token", "entry": "getNextToken:()Lmini/Token;"}})
	if err != nil || m.Status != adapterNoMatch {
		t.Errorf("mini/Token: %v, %v", m, err)
	}
}

// TestLexerDeadArmsAgainstJaCoCo measures the fixture with the pinned JaCoCo on every
// string over an alphabet up to four characters and on every prefix of the long tokens
// followed by two more. No arm the adapter calls dead may be covered, line by line; and
// what is missed and not called dead is only what the page says it leaves alone.
func TestLexerDeadArmsAgainstJaCoCo(t *testing.T) {
	jdk := testJDK(t)
	agent, cli := os.Getenv("JACOCO_AGENT"), os.Getenv("JACOCO_CLI")
	if agent == "" || cli == "" {
		agent = filepath.Join(repoRoot(t), ".work/toolchain/jacoco-agent/jacoco-agent.jar")
		cli = filepath.Join(repoRoot(t), ".work/toolchain/jacoco-cli/jacoco-cli.jar")
	}
	for _, f := range []string{agent, cli} {
		if _, err := os.Stat(f); err != nil {
			t.Skip("pinned JaCoCo not present (eval \"$(scripts/toolchain)\")")
		}
	}
	w, classes := lexMini(t, nil, nil)
	m, err := matchLexerDeadArms(w, lexMiniDef)
	if err != nil || m.Status != adapterApplied {
		t.Fatalf("%v, %v", m, err)
	}
	dir := t.TempDir()
	execFile, xml := filepath.Join(dir, "mini.exec"), filepath.Join(dir, "mini.xml")
	alphabet := lexMiniAlphabet + "\t[\u0371\u2100"
	for _, args := range [][]string{{alphabet, "4"}, {"after", alphabet + "ELM", "INSTANCE", "THEOREM", "LEMMA", "------", "x(*(*a*)*)"}} {
		cmd := append([]string{"-javaagent:" + agent + "=destfile=" + execFile + ",append=true", "-cp", classes, "mini.Main"}, args...)
		if b, err := exec.Command(filepath.Join(jdk, "bin/java"), cmd...).CombinedOutput(); err != nil {
			t.Fatalf("java: %v\n%s", err, b)
		}
	}
	if b, err := exec.Command(filepath.Join(jdk, "bin/java"), "-jar", cli, "report", execFile, "--classfiles", classes, "--xml", xml).CombinedOutput(); err != nil {
		t.Fatalf("jacoco report: %v\n%s", err, b)
	}
	report := string(readAll(t, xml))
	start := strings.Index(report, `<sourcefile name="MiniTokenManager.java">`)
	if start < 0 {
		t.Fatal("no MiniTokenManager.java in the report")
	}
	report = report[start : start+strings.Index(report[start:], "</sourcefile>")]
	missed := map[int]int{}
	for _, l := range regexp.MustCompile(`<line nr="(\d+)" mi="\d+" ci="\d+" mb="(\d+)" cb="\d+"/>`).FindAllStringSubmatch(report, -1) {
		missed[atoi(l[1])] = atoi(l[2])
	}
	dead := map[int]int{}
	for _, u := range m.Dead {
		insns, _ := u.Method.Decode()
		dead[u.Method.LineAt(insns[u.Ordinal].Off)]++
	}
	source := strings.Split(string(readAll(t, "testdata/lexer/src/mini/MiniTokenManager.java")), "\n")
	var left []string
	total := 0
	for line := 1; line <= len(source); line++ {
		total += missed[line]
		if dead[line] > missed[line] {
			t.Errorf("line %d: %d arms called dead, JaCoCo missed only %d: %s", line, dead[line], missed[line], source[line-1])
		}
		if dead[line] < missed[line] {
			left = append(left, fmt.Sprintf("%d %s", missed[line]-dead[line], strings.TrimSpace(source[line-1])))
		}
	}
	// Left alone: jjround's overflow, the two entry-side methods, and the error path,
	// where the character is no longer known.
	want := []string{"1 if (++jjround == 0x7fffffff)", "2 for (i = 22; i-- > 0;)", "2 if (lexState >= 2 || lexState < 0)", "2 if (curChar == '\\n' || curChar == '\\r') {"}
	if !reflect.DeepEqual(left, want) || total != len(m.Dead)+7 {
		t.Errorf("JaCoCo missed %d outcomes, %d are called dead; missed and not called dead:\n%s\nwant:\n%s", total, len(m.Dead), strings.Join(left, "\n"), strings.Join(want, "\n"))
	}
}

// TestLexerDeadArmsOnRealBuilds: on dc6a944 and v1.8.0, whose token managers are the
// same class, the adapter applies and calls 641 outcomes dead. With the units of a
// full run (STATICREACH_UNITS and STATICREACH_UNITS_180, a units.tsv.gz each) none of
// them ran, and an analysis of changed tables is refused.
func TestLexerDeadArmsOnRealBuilds(t *testing.T) {
	dirs := map[string][2]string{"dc6a944": {pinnedPaths(t).ClassDir, os.Getenv("STATICREACH_UNITS")}}
	if d := os.Getenv("STATICREACH_CLASSES_180"); d != "" {
		dirs["v1.8.0"] = [2]string{d, os.Getenv("STATICREACH_UNITS_180")}
	}
	cfg, err := loadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	def := cfg.Adapter("lexer-dead-arms")
	for name, in := range dirs {
		w, err := NewWorld([]string{in[0]}, testJDK(t))
		if err != nil {
			t.Fatal(err)
		}
		m, err := matchLexerDeadArms(w, def)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int{"lexical_states": 6, "outcomes": 3248, "outcomes_dead": 641, "branches_with_dead_arm": 423, "branches_never_run": 136,
			"conditionals_made_fallthrough": 331, "conditionals_made_jump": 81, "conditionals_not_rewritten": 2, "switches_narrowed": 9, "switches_removed": 0}
		if m.Status != adapterApplied || m.Rewrite == nil || m.Sites != 421 || len(m.Dead) != 641 {
			t.Fatalf("%s: status %s (%s), %d sites, %d dead", name, m.Status, m.Reason, m.Sites, len(m.Dead))
		}
		for k, v := range want {
			if m.Proof[k] != v {
				t.Errorf("%s: proof[%s] = %d, want %d", name, k, m.Proof[k], v)
			}
		}
		if in[1] != "" {
			units := lexRealUnits(t, in[1])
			one := &Config{Scopes: []ScopeDef{{Name: "s", Adapters: []string{"lexer-dead-arms"}}}, Adapters: []AdapterDef{*def}}
			r := applyAdapters(w, one, "s", units, nil, "", "d")[0]
			if r.Status != adapterGateFailed || len(r.Refuted) != 0 || r.Matched != 2*(331+81)+91 || r.MatchedHit != 331+81-136 {
				t.Errorf("%s: against the run: %s (%s), %d refuted, %d units matched, %d of them hit", name, r.Status, r.Reason, len(r.Refuted), r.Matched, r.MatchedHit)
			}
			stock := adapterImpls["lexer-dead-arms"]
			adapterImpls["lexer-dead-arms"] = func(w *World, d *AdapterDef) (*AdapterMatch, error) {
				return lexerDeadArms(w, d, func(s *lexSim) { s.tables[s.statics["jjbitVec2:[J"]][0] = 0 })
			}
			r = applyAdapters(w, one, "s", units, nil, "", "d")[0]
			adapterImpls["lexer-dead-arms"] = stock
			if r.Status != adapterPreconditionFailed || len(r.Refuted) == 0 {
				t.Errorf("%s: with a changed table: %s (%s), %d refuted", name, r.Status, r.Reason, len(r.Refuted))
			}
		}
		w.Close()
	}
}

// lexRealUnits reads a units.tsv.gz.
func lexRealUnits(t *testing.T, path string) []Unit {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	var units []Unit
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n")[1:] {
		w := strings.Split(l, "\t")
		units = append(units, Unit{Class: w[0], Name: w[1], Desc: w[2], Ordinal: atoi(w[3]), Arm: atoi(w[4]), Generated: w[5] == "1", Hit: w[6] == "1"})
	}
	return units
}
