// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The count: one coverage number from BranchProbes output and one graph-only scope,
// with no judgement in it. Units are JaCoCo branch outcomes (class, method,
// descriptor, instruction ordinal, arm) of methods the scope reaches; an arm is
// JaCoCo's own arm number, from the ARMS table. Every check
// fails closed: on any failure nothing is written and the exit status is 1.
//
//	S1 every method that ran (covered instructions) is reached by the scope
//	S2 nothing a cut removes ran
//	S3 the scope's graph checks pass (reflection, method cuts, stale cuts)
//	S4 every BRANCHES row lines up with a branch instruction of the same opcode
//	S5 the harness invokes exactly the scope's entries
//
// and BRANCHES sums to the METHODS counters for every method, and ARMS gives each
// BRANCHES row exactly its branch count of arms, covered ones among them.

// MethodRow is one METHODS row of BranchProbes report.
type MethodRow struct {
	Class, Name, Desc string
	Instr, InstrHit   int
	Branch, BranchHit int
}

// Key names the method.
func (r *MethodRow) Key() string { return r.Class + "." + r.Name + ":" + r.Desc }

// ReadMethodRows reads BranchProbes' METHODS table.
func ReadMethodRows(path string) ([]MethodRow, error) {
	f, err := openData(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []MethodRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
	for sc.Scan() {
		w := strings.Split(sc.Text(), "\t")
		if len(w) != 7 {
			return nil, fmt.Errorf("%s: bad row %q", path, sc.Text())
		}
		r := MethodRow{Class: w[0], Name: w[1], Desc: w[2]}
		for i, p := range []*int{&r.Instr, &r.InstrHit, &r.Branch, &r.BranchHit} {
			if *p, err = strconv.Atoi(w[3+i]); err != nil {
				return nil, fmt.Errorf("%s: bad row %q", path, sc.Text())
			}
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

// ArmTable is BranchProbes' ARMS table: every arm number of each branch
// instruction, by method key and ordinal, sorted.
type ArmTable map[string]map[int][]int

// ReadArms reads BranchProbes' ARMS table.
func ReadArms(path string) (ArmTable, error) {
	f, err := openData(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := ArmTable{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
	for sc.Scan() {
		w := strings.Split(sc.Text(), "\t")
		if len(w) != 5 {
			return nil, fmt.Errorf("%s: bad row %q", path, sc.Text())
		}
		k := w[0] + "." + w[1] + ":" + w[2]
		ord, err := strconv.Atoi(w[3])
		if err != nil || w[4] == "-" {
			return nil, fmt.Errorf("%s: bad row %q", path, sc.Text())
		}
		var arms []int
		for _, a := range strings.Split(w[4], ",") {
			n, err := strconv.Atoi(a)
			if err != nil || len(arms) > 0 && n <= arms[len(arms)-1] {
				return nil, fmt.Errorf("%s: bad row %q", path, sc.Text())
			}
			arms = append(arms, n)
		}
		if out[k] == nil {
			out[k] = map[int][]int{}
		}
		if out[k][ord] != nil {
			return nil, fmt.Errorf("%s: %s ordinal %d twice", path, k, ord)
		}
		out[k][ord] = arms
	}
	return out, sc.Err()
}

// The switch opcodes; every other branch opcode is a two-way conditional.
const (
	opTableswitch  = 0xaa
	opLookupswitch = 0xab
)

func hasInt(xs []int, x int) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// Unit is one branch outcome.
type Unit struct {
	Class, Name, Desc string
	Ordinal, Arm      int
	Generated, Hit    bool
	// Adapter names the applied adapter that excludes the unit from the simplified
	// figure; it is not part of units.tsv.gz.
	Adapter string
}

func (u *Unit) less(v *Unit) bool {
	if u.Class != v.Class {
		return u.Class < v.Class
	}
	if u.Name != v.Name {
		return u.Name < v.Name
	}
	if u.Desc != v.Desc {
		return u.Desc < v.Desc
	}
	if u.Ordinal != v.Ordinal {
		return u.Ordinal < v.Ordinal
	}
	return u.Arm < v.Arm
}

func (u *Unit) row() string {
	b := func(x bool) string {
		if x {
			return "1"
		}
		return "0"
	}
	return fmt.Sprintf("%s\t%s\t%s\t%d\t%d\t%s\t%s\n", u.Class, u.Name, u.Desc, u.Ordinal, u.Arm, b(u.Generated), b(u.Hit))
}

// countInput is everything a count reads besides the classes and the scope.
type countInput struct {
	Scope    string
	Root     string // headline root package, e.g. tla2sany
	Methods  []MethodRow
	Branches ProbeTable
	Arms     ArmTable
	// Harness is the invoke set of the harness class; nil skips S5 (tests only).
	Harness []string
	// HarnessSupers are the application supertypes of the harness class.
	HarnessSupers []string
	// Gates is the gate file's records by adapter id, and GateProblem why it could not
	// be read; ClassDigest is the jar's, when known.
	Gates       map[string]GateRecord
	GateProblem string
	ClassDigest string
}

// cutApplied is one row of coverage.json's cuts_applied.
type cutApplied struct {
	Cut, Class, Name, Desc string
	Ordinal                int
	Arm                    string
	Units                  int
}

// countOutput is the result of a count that passed every check.
type countOutput struct {
	Units          []Unit
	Cuts           []cutApplied
	MethodsReached int
	Reached        []*Method
	Adapters       []*adapterReport
}

// HarnessCalls lists what a harness class invokes in the classes of the world, as
// class.name:descriptor, sorted. Any other use of a world class (a static field, a
// method handle, a lambda, a string concatenation of one) is an error: the scope's
// entries could not describe it.
func HarnessCalls(w *World, classFile string) ([]string, error) {
	data, err := os.ReadFile(classFile)
	if err != nil {
		return nil, err
	}
	c, err := ParseClass(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", classFile, err)
	}
	stock := func(name string) bool {
		k, ok := w.Classes[name]
		return ok && k.App
	}
	set := map[string]bool{}
	var bad []string
	for _, m := range c.Methods {
		insns, err := m.Decode()
		if err != nil {
			return nil, err
		}
		// Reading or writing an instance field of a world class is a use no entry
		// describes (and the escape gate would not see what it hands over).
		for _, in := range insns {
			if in.Op == opGetfield || in.Op == opPutfield {
				if ref := c.memberRef(in.Index); stock(ref.Class) {
					bad = append(bad, fmt.Sprintf("%s uses field %s.%s other than by a call", m.Name, ref.Class, ref.Name))
				}
			}
		}
		events, err := m.Events()
		if err != nil {
			return nil, err
		}
		for _, ev := range events {
			switch ev.Kind {
			case EvInvoke:
				if stock(ev.Ref.Class) {
					set[ev.Ref.Class+"."+ev.Ref.Name+":"+ev.Ref.Desc] = true
				}
			case EvNew:
				// The constructor call that follows is an invoke, held to the entries.
			case EvConcat:
				for _, t := range ev.Args {
					if stock(t) {
						bad = append(bad, fmt.Sprintf("%s concatenates a %s (calls its toString)", m.Name, t))
					}
				}
			default:
				if stock(ev.Ref.Class) {
					bad = append(bad, fmt.Sprintf("%s uses %s.%s other than by a call", m.Name, ev.Ref.Class, ev.Ref.Name))
				}
			}
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return nil, fmt.Errorf("harness %s: %s", classFile, strings.Join(bad, "; "))
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// HarnessSupers lists the application classes and interfaces a harness class
// extends or implements, directly or not, sorted.
func HarnessSupers(w *World, classFile string) ([]string, error) {
	data, err := os.ReadFile(classFile)
	if err != nil {
		return nil, err
	}
	c, err := ParseClass(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", classFile, err)
	}
	set := map[string]bool{}
	for _, s := range c.supers() {
		for _, a := range w.Ancestors(w.mustClass(s)) {
			if w.mustClass(a).App {
				set[a] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// scopeEntries lists a scope's entry references, sorted and unique.
func (c *Config) scopeEntries(scope string) []string {
	set := map[string]bool{}
	for _, e := range c.Scope(scope).Entries {
		for _, ref := range c.EntrySets[e] {
			set[ref] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// diffSets says what is in only one of two sorted lists.
func diffSets(a, b []string) (onlyA, onlyB []string) {
	in := func(xs []string, s string) bool {
		i := sort.SearchStrings(xs, s)
		return i < len(xs) && xs[i] == s
	}
	for _, x := range a {
		if !in(b, x) {
			onlyA = append(onlyA, x)
		}
	}
	for _, x := range b {
		if !in(a, x) {
			onlyB = append(onlyB, x)
		}
	}
	return onlyA, onlyB
}

// count runs every check and builds the unit set. Errors are sorted; any error
// means there is no number.
func (a *Analysis) count(in *countInput) (*countOutput, []string) {
	res := a.Results[in.Scope][RTA]
	var errs []string
	fail := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }

	// S3.
	for _, e := range a.graphErrors(in.Scope, RTA) {
		fail("S3 %s", e)
	}
	// S5.
	if in.Harness != nil {
		onlyH, onlyE := diffSets(in.Harness, a.Cfg.scopeEntries(in.Scope))
		for _, x := range onlyH {
			fail("S5 the harness calls %s, which is not an entry of scope %s", x, in.Scope)
		}
		for _, x := range onlyE {
			fail("S5 entry %s of scope %s is not called by the harness", x, in.Scope)
		}
		// The escape gate treats calls on the types an external object may have as
		// leaving the application; the harness must not have any other.
		if res.Escape.Applied() {
			for _, x := range in.HarnessSupers {
				if !contains(res.Escape.External, x) {
					fail("S5 the harness extends or implements %s, which no entry names: the escape gate cannot see calls into its overrides", x)
				}
			}
		}
	}
	// S1, and the METHODS rows must describe these classes.
	byKey := map[string]*MethodRow{}
	for i := range in.Methods {
		r := &in.Methods[i]
		if byKey[r.Key()] != nil {
			fail("METHODS lists %s twice", r.Key())
			continue
		}
		byKey[r.Key()] = r
		m, err := a.World.MethodByRef(r.Key())
		if err != nil {
			fail("METHODS row for a method not in these classes (another build?): %s", r.Key())
			continue
		}
		if r.InstrHit > 0 && !res.Reached[m.ID] {
			fail("S1 %s ran (%d instructions) but scope %s does not reach it", r.Key(), r.InstrHit, in.Scope)
		}
	}
	// S4, and BRANCHES sums to METHODS.
	keys := make([]string, 0, len(in.Branches))
	for k := range in.Branches {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rowAt := map[string]map[int]*ProbeRow{}
	for _, k := range keys {
		rows := in.Branches[k]
		mr := byKey[k]
		if mr == nil {
			fail("BRANCHES rows for %s, which METHODS does not list", k)
			continue
		}
		m, err := a.World.MethodByRef(k)
		if err != nil {
			fail("BRANCHES rows for a method not in these classes: %s", k)
			continue
		}
		insns, err := m.Decode()
		if err != nil {
			fail("%v", err)
			continue
		}
		at := map[int]*ProbeRow{}
		total, hit := 0, 0
		for _, r := range rows {
			if at[r.Ordinal] != nil {
				fail("BRANCHES lists %s ordinal %d twice", k, r.Ordinal)
				continue
			}
			at[r.Ordinal] = r
			total += r.Total
			hit += r.HitCount()
			if r.Ordinal < 0 || r.Ordinal >= len(insns) {
				fail("S4 ordinal drift: %s ordinal %d, the method has %d instructions", k, r.Ordinal, len(insns))
				continue
			}
			x := insns[r.Ordinal]
			if !(x.IsConditional() || x.IsSwitch()) || int(x.Op) != r.Opcode {
				fail("S4 ordinal drift: %s ordinal %d is opcode %d here, JaCoCo says branch opcode %d", k, r.Ordinal, x.Op, r.Opcode)
			}
			all := in.Arms[k][r.Ordinal]
			if len(all) != r.Total {
				fail("ARMS gives %s ordinal %d %d arms, BRANCHES says %d", k, r.Ordinal, len(all), r.Total)
			}
			for _, arm := range r.Arms() {
				if !hasInt(all, arm) {
					fail("BRANCHES %s ordinal %d: covered arm %d is not among its arms %v", k, r.Ordinal, arm, all)
				}
			}
		}
		rowAt[k] = at
		if total != mr.Branch || hit != mr.BranchHit {
			fail("BRANCHES for %s sum to %d/%d, METHODS says %d/%d", k, hit, total, mr.BranchHit, mr.Branch)
		}
	}
	for k, mr := range byKey {
		if mr.Branch > 0 && len(in.Branches[k]) == 0 {
			fail("METHODS gives %s %d branches, BRANCHES has none", k, mr.Branch)
		}
	}
	for k, ords := range in.Arms {
		for ord := range ords {
			if rowAt[k][ord] == nil {
				fail("ARMS row for %s ordinal %d, which BRANCHES does not list", k, ord)
			}
		}
	}

	// Units of reached methods.
	out := &countOutput{Reached: a.reachedKeys(in.Scope, RTA)}
	out.MethodsReached = len(out.Reached)
	type uk struct {
		key      string
		ord, arm int
	}
	units := map[uk]*Unit{}
	for _, m := range out.Reached {
		k := m.Key()
		gen := IsGenerated(m.Class)
		for _, r := range in.Branches[k] {
			for _, arm := range in.Arms[k][r.Ordinal] {
				units[uk{k, r.Ordinal, arm}] = &Unit{Class: m.Class.Name, Name: m.Name, Desc: m.Desc, Ordinal: r.Ordinal, Arm: arm, Generated: gen, Hit: r.Has(arm)}
			}
		}
	}

	// Cuts, S2.
	cuts, err := a.cutRows(in.Scope, RTA)
	if err != nil {
		fail("%v", err)
	}
	for _, c := range cuts {
		k := c.Class + "." + c.Name + ":" + c.Desc
		ca := cutApplied{Cut: c.Cut, Class: c.Class, Name: c.Name, Desc: c.Desc, Ordinal: c.Ordinal, Arm: c.Arm}
		if c.Ordinal < 0 {
			mr := byKey[k]
			if mr == nil {
				fail("cut %s: JaCoCo reports no method %s (stale cut?)", c.Cut, k)
				continue
			}
			if mr.InstrHit > 0 {
				fail("S2 cut %s: %s ran (%d instructions)", c.Cut, k, mr.InstrHit)
			}
			for key := range units {
				if key.key == k {
					delete(units, key)
					ca.Units++
				}
			}
			out.Cuts = append(out.Cuts, ca)
			continue
		}
		r := rowAt[k][c.Ordinal]
		if r == nil {
			fail("cut %s: no BRANCHES row for %s ordinal %d (filtered by JaCoCo, or stale)", c.Cut, k, c.Ordinal)
			continue
		}
		var arms []int
		if c.Arm == "all" {
			arms = in.Arms[k][c.Ordinal]
		} else {
			// A numbered arm is only meaningful on a plain two-way conditional, where
			// JaCoCo's arm 0 falls through and arm 1 jumps. A switch, or a branch a
			// filter replaced, numbers its arms otherwise.
			n, _ := strconv.Atoi(c.Arm)
			got := in.Arms[k][c.Ordinal]
			if r.Total != 2 || len(got) != 2 || got[0] != 0 || got[1] != 1 || r.Opcode == opTableswitch || r.Opcode == opLookupswitch {
				fail("cut %s: %s ordinal %d is not a two-way conditional with arms [0 1] (opcode %d, arms %v)", c.Cut, k, c.Ordinal, r.Opcode, got)
				continue
			}
			if !hasInt(got, n) {
				fail("cut %s: %s ordinal %d has arms %v, no arm %d", c.Cut, k, c.Ordinal, got, n)
				continue
			}
			arms = []int{n}
		}
		for _, arm := range arms {
			if r.Has(arm) {
				fail("S2 cut %s: %s ordinal %d arm %d ran", c.Cut, k, c.Ordinal, arm)
			}
			if _, ok := units[uk{k, c.Ordinal, arm}]; ok {
				delete(units, uk{k, c.Ordinal, arm})
				ca.Units++
			}
		}
		out.Cuts = append(out.Cuts, ca)
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return nil, errs
	}
	for _, u := range units {
		out.Units = append(out.Units, *u)
	}
	sort.Slice(out.Units, func(i, j int) bool { return out.Units[i].less(&out.Units[j]) })
	// Adapters name units to leave out of the simplified figures. An adapter that does
	// not apply is reported, not an error; the units and the headline never change.
	out.Adapters = applyAdapters(a.World, a.Cfg, in.Scope, out.Units, in.Gates, in.GateProblem, in.ClassDigest)
	return out, nil
}

// pct is covered/total as a percentage with two decimals, rounded half up, in
// integer arithmetic so that no float formatting is involved.
func pct(covered, total int) string {
	if total == 0 {
		return "0.00"
	}
	n := (int64(covered)*20000 + int64(total)) / (2 * int64(total))
	return fmt.Sprintf("%d.%02d", n/100, n%100)
}

type tally struct{ covered, total int }

func (t *tally) add(hit bool) {
	t.total++
	if hit {
		t.covered++
	}
}

func (t tally) json() map[string]any {
	return map[string]any{"covered": t.covered, "total": t.total, "pct": pct(t.covered, t.total)}
}

func topPackage(class string) string {
	if i := strings.Index(class, "/"); i >= 0 {
		return class[:i]
	}
	return ""
}

// summary builds coverage.json's measured part, everything the units decide.
func (a *Analysis) summary(in *countInput, out *countOutput, unitsText, missesText, exclusionsText string, misses, exclusions int) map[string]any {
	inRoot := func(class string) bool { return strings.HasPrefix(class, in.Root+"/") }
	var hand, gen, all tally
	// simp leaves out the units of applied adapters.
	var simp [3]tally
	other := map[string]*tally{}
	otherMethods := map[string]int{}
	var otherAll tally
	type classTally struct {
		gen     bool
		methods int
		t       tally
	}
	classes := map[string]*classTally{}
	headMethods := 0
	for _, m := range out.Reached {
		ct := classes[m.Class.Name]
		if ct == nil {
			ct = &classTally{gen: IsGenerated(m.Class)}
			classes[m.Class.Name] = ct
		}
		ct.methods++
		if inRoot(m.Class.Name) {
			headMethods++
		} else {
			p := topPackage(m.Class.Name)
			otherMethods[p]++
			if other[p] == nil {
				other[p] = &tally{}
			}
		}
	}
	for i := range out.Units {
		u := &out.Units[i]
		classes[u.Class].t.add(u.Hit)
		if inRoot(u.Class) {
			all.add(u.Hit)
			which := 0
			if u.Generated {
				gen.add(u.Hit)
				which = 1
			} else {
				hand.add(u.Hit)
			}
			if u.Adapter == "" {
				simp[which].add(u.Hit)
				simp[2].add(u.Hit)
			}
		} else {
			other[topPackage(u.Class)].add(u.Hit)
			otherAll.add(u.Hit)
		}
	}
	var pkgs []any
	names := make([]string, 0, len(other))
	for p := range other {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		pkgs = append(pkgs, map[string]any{"package": p, "methods_reached": otherMethods[p], "covered": other[p].covered, "total": other[p].total, "pct": pct(other[p].covered, other[p].total)})
	}
	var cls []any
	cnames := make([]string, 0, len(classes))
	for c := range classes {
		cnames = append(cnames, c)
	}
	sort.Strings(cnames)
	for _, c := range cnames {
		ct := classes[c]
		cls = append(cls, map[string]any{"class": c, "headline": inRoot(c), "generated": ct.gen, "methods_reached": ct.methods, "covered": ct.t.covered, "total": ct.t.total})
	}
	var cuts []any
	var cutNames []string
	seenCut := map[string]bool{}
	for _, c := range out.Cuts {
		arm, ord := c.Arm, any(c.Ordinal)
		if c.Ordinal < 0 {
			ord = "method"
		}
		cuts = append(cuts, map[string]any{"cut": c.Cut, "class": c.Class, "method": c.Name, "desc": c.Desc, "ordinal": ord, "arm": arm, "units": c.Units})
	}
	for _, name := range a.Cfg.Scope(in.Scope).Cuts {
		if !seenCut[name] {
			seenCut[name] = true
			cutNames = append(cutNames, name)
		}
	}
	sum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	adapters := []any{}
	applied := []string{}
	for _, r := range out.Adapters {
		adapters = append(adapters, r.json())
		if r.Status == adapterApplied {
			applied = append(applied, r.Def.ID)
		}
	}
	figure := func(t [3]tally, note string, ids []string) map[string]any {
		return map[string]any{"root": in.Root, "note": note, "adapters": ids, "handwritten": t[0].json(), "generated": t[1].json(), "all": t[2].json()}
	}
	precision := "RTA"
	callbacks := map[string]any{"gate": "none", "note": "every instantiated class has all its JDK callbacks"}
	if e := a.Results[in.Scope][RTA].Escape; e != nil {
		withheld := []string{}
		for _, m := range e.Withheld {
			withheld = append(withheld, m.Key())
		}
		if e.Applied() {
			precision = "RTA+escape"
			callbacks = map[string]any{"gate": "escape", "escaped_types": len(e.Types), "rounds": e.Rounds, "withheld": withheld,
				"note": "a class has its JDK callbacks only if it or one of its ancestors is in the escaped set: a reference to an object of that type may reach code outside the application (docs/coverage.md)"}
		} else {
			callbacks = map[string]any{"gate": "aborted", "aborted": e.Aborted,
				"note": "the escape analysis failed closed: every instantiated class has all its JDK callbacks"}
		}
	}
	return map[string]any{
		"schema": "sany-coverage/2",
		"status": "ok",
		"unit":   "JaCoCo branch outcome (class, method, descriptor, instruction ordinal, arm) of a stock class",
		"scope": map[string]any{
			"name": in.Scope, "precision": precision, "callbacks": callbacks, "entries": a.Cfg.scopeEntries(in.Scope), "cuts": cutNames,
			"methods_reached": out.MethodsReached, "methods_reached_headline": headMethods,
		},
		"headline": map[string]any{
			"root": in.Root, "handwritten": hand.json(), "generated": gen.json(), "all": all.json(),
		},
		"adapters":   adapters,
		"simplified": figure(simp, "the headline without the units of the applied adapters (docs/adapters/README.md)", applied),
		"exclusions": map[string]any{"count": exclusions, "sha256": sum(exclusionsText)},
		"other_reached": map[string]any{
			"note": "reached from the same entries but outside the headline root; never part of the headline", "packages": pkgs, "all": otherAll.json(),
		},
		"classes":      cls,
		"cuts_applied": cuts,
		"misses":       map[string]any{"count": misses, "sha256": sum(missesText)},
		"units":        map[string]any{"count": len(out.Units), "sha256": sum(unitsText)},
	}
}

// writeGz writes gzip with an empty header (no name, no time) at level 9.
func writeGz(path, text string) error {
	var b bytes.Buffer
	z, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := z.Write([]byte(text)); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// marshal writes JSON with sorted keys, one-space indent and no HTML escaping.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", " ")
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// runCount is `staticreach count`.
func runCount(p Paths, cfg *Config, dir string, args []string) int {
	fs := flag.NewFlagSet("count", flag.ContinueOnError)
	scope := fs.String("scope", "logical", "the graph-only scope to count against")
	branches := fs.String("branches", "", "BranchProbes BRANCHES table (.tsv or .tsv.gz)")
	methods := fs.String("methods", "", "BranchProbes METHODS table (.tsv or .tsv.gz)")
	arms := fs.String("arms", "", "BranchProbes ARMS table (.tsv or .tsv.gz)")
	harness := fs.String("harness", "", "the harness class file, for S5")
	meta := fs.String("meta", "", "JSON object of provenance to put in coverage.json beside the measured fields")
	gate := fs.String("gate", "", "the gate file of the adapters (scripts/coverage gate); without it none of them applies")
	root := fs.String("headline-root", "tla2sany", "the package the headline counts; other reached packages are reported apart")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *branches == "" || *methods == "" || *arms == "" || *harness == "" {
		fmt.Fprintln(os.Stderr, "staticreach count: -branches, -methods, -arms and -harness are required")
		return 2
	}
	outputs := []string{"coverage.json", "units.tsv.gz", "misses.tsv", "exclusions.tsv"}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fatalf("%v", err)
	}
	for _, f := range outputs {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) {
			fatalf("%v", err)
		}
	}
	failed := func(errs ...string) int {
		for _, e := range errs {
			fmt.Fprintf(os.Stderr, "ERROR %s\n", e)
		}
		fmt.Fprintf(os.Stderr, "COUNT FAILED: %d errors; nothing written\n", len(errs))
		return 1
	}
	cfg, err := cfg.validateFor("count", []string{*scope})
	if err != nil {
		return failed(err.Error())
	}
	base := map[string]any{}
	if *meta != "" {
		b, err := os.ReadFile(*meta)
		if err != nil {
			fatalf("%v", err)
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&base); err != nil {
			fatalf("%s: %v", *meta, err)
		}
	}
	a, err := NewGraph(p, cfg, []string{*scope}, RTA)
	if err != nil {
		return failed(err.Error())
	}
	defer a.Close()
	in := &countInput{Scope: *scope, Root: *root}
	if in.Methods, err = ReadMethodRows(*methods); err != nil {
		return failed(err.Error())
	}
	if in.Branches, err = ReadProbes(*branches); err != nil {
		return failed(err.Error())
	}
	if in.Arms, err = ReadArms(*arms); err != nil {
		return failed(err.Error())
	}
	if in.Harness, err = HarnessCalls(a.World, *harness); err != nil {
		return failed("S5 " + err.Error())
	}
	if in.Harness == nil {
		in.Harness = []string{}
	}
	if in.HarnessSupers, err = HarnessSupers(a.World, *harness); err != nil {
		return failed("S5 " + err.Error())
	}
	if *gate != "" {
		// A gate file that cannot be read gates nothing; it never fails the count.
		if in.Gates, err = ReadGates(*gate); err != nil {
			in.Gates, in.GateProblem = nil, "the gate file could not be read: "+err.Error()
		}
	}
	if jar, ok := base["jar"].(map[string]any); ok {
		in.ClassDigest, _ = jar["class_digest"].(string)
	}
	out, errs := a.count(in)
	if len(errs) > 0 {
		return failed(errs...)
	}
	var units, misses, exclusions strings.Builder
	const header = "class\tmethod\tdesc\tordinal\tarm\tgenerated\thit\n"
	units.WriteString(header)
	misses.WriteString(header)
	// exclusions.tsv: the stock units the applied adapters leave out, each with its adapter.
	exclusions.WriteString(strings.TrimSuffix(header, "\n") + "\tadapter\n")
	nm, nx := 0, 0
	for i := range out.Units {
		u := &out.Units[i]
		r := u.row()
		units.WriteString(r)
		if !u.Hit {
			misses.WriteString(r)
			nm++
		}
		if u.Adapter != "" {
			exclusions.WriteString(strings.TrimSuffix(r, "\n") + "\t" + u.Adapter + "\n")
			nx++
		}
	}
	measured := a.summary(in, out, units.String(), misses.String(), exclusions.String(), nm, nx)
	for k, v := range measured {
		if _, ok := base[k]; ok {
			return failed(fmt.Sprintf("-meta sets %q, which the count decides", k))
		}
		base[k] = v
	}
	js, err := marshal(base)
	if err != nil {
		fatalf("%v", err)
	}
	if err := writeGz(filepath.Join(dir, "units.tsv.gz"), units.String()); err != nil {
		fatalf("%v", err)
	}
	if err := writeFile(filepath.Join(dir, "misses.tsv"), misses.String()); err != nil {
		fatalf("%v", err)
	}
	if err := writeFile(filepath.Join(dir, "exclusions.tsv"), exclusions.String()); err != nil {
		fatalf("%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coverage.json"), js, 0o644); err != nil {
		fatalf("%v", err)
	}
	h := measured["headline"].(map[string]any)
	fmt.Printf("count %s: %d methods reached; %s handwritten %s, generated %s, all %s\n", *scope, out.MethodsReached, *root,
		frac(h["handwritten"]), frac(h["generated"]), frac(h["all"]))
	if e := a.Results[*scope][RTA].Escape; e != nil {
		fmt.Printf("count %s %s\n", *scope, e.Status())
		if !e.Applied() {
			fmt.Fprintf(os.Stderr, "WARNING count %s: %s\n", *scope, e.Status())
		}
	}
	for _, r := range out.Adapters {
		why := ""
		if r.Reason != "" {
			why = ": " + r.Reason
		}
		fmt.Printf("adapter %s: %s%s; %d sites in scope, %d units excluded, %d of them hit\n", r.Def.ID, r.Status, why,
			r.SitesInScope, r.Excluded, r.ExcludedHit)
	}
	s := measured["simplified"].(map[string]any)
	fmt.Printf("simplified: handwritten %s, generated %s, all %s\n", frac(s["handwritten"]), frac(s["generated"]), frac(s["all"]))
	return 0
}

func frac(v any) string {
	m := v.(map[string]any)
	return fmt.Sprintf("%d/%d (%s%%)", m["covered"], m["total"], m["pct"])
}
