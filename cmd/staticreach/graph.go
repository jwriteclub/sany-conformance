// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// NewGraph loads the classes and runs only the named scopes, at one precision. It
// reads no coverage report and no sources, so it works for any build: the
// graph-only mode behind `staticreach graph` and `staticreach count`.
func NewGraph(p Paths, cfg *Config, scopes []string, prec Precision) (*Analysis, error) {
	w, err := NewWorld([]string{p.Classes()}, p.JDK())
	if err != nil {
		return nil, err
	}
	a := &Analysis{Paths: p, Cfg: cfg, World: w, Results: map[string]map[Precision]*Result{}, worlds: map[string]*World{}}
	for _, name := range scopes {
		s := cfg.Scope(name)
		if s == nil {
			w.Close()
			return nil, fmt.Errorf("no scope %s", name)
		}
		// An entry missing from this build fails here (MethodByRef), and so does an
		// arm cut that matches the wrong number of arms (MatchArmCut).
		o, err := scopeOptions(cfg, w, s, prec)
		if err != nil {
			w.Close()
			return nil, err
		}
		a.Results[name] = map[Precision]*Result{prec: Analyse(w, o)}
	}
	return a, nil
}

// ArmCut is one arm an arm cut removes: the branch instruction by ordinal (real
// opcodes, as BranchProbes counts them), the arm (0 falls through, 1 jumps) and the
// bytecode offsets [From, To) of the basic block behind it.
type ArmCut struct {
	Name     string
	Method   *Method
	Ordinal  int
	Arm      int
	Line     int
	From, To int
}

func isInvoke(op uint8) bool { return op >= opInvokevirt && op <= opInvokeifc }

// endsFlow says that control never falls through to the next instruction.
func endsFlow(op uint8) bool {
	return (op >= opIreturn && op <= opReturn) || op == opAthrow || op == opGoto || op == opGotoW ||
		op == opRet || op == opTableswi || op == opLookupswi
}

// MatchArmCut finds the arms an arm cut names in this build. An arm matches when
// the basic block it enters calls the cut's callee before the block ends. A match
// whose block can be entered another way, or that holds a branch of its own, is an
// error: cutting it would remove code that can still run. So is any number of
// matches other than the cut's count.
func MatchArmCut(w *World, d *ArmCutDef) ([]ArmCut, error) {
	m, err := w.MethodByRef(d.Method)
	if err != nil {
		return nil, fmt.Errorf("cutarm %s: %w", d.Name, err)
	}
	insns, err := m.Decode()
	if err != nil {
		return nil, fmt.Errorf("cutarm %s: %w", d.Name, err)
	}
	leaders := map[int]bool{0: true}
	entered := map[int]int{} // explicit ways into an offset: jumps, switches, handlers
	for _, in := range insns {
		if in.IsConditional() || in.IsSwitch() || in.Op == opGoto || in.Op == opGotoW || in.Op == opJsr || in.Op == opJsrW {
			seen := map[int]bool{}
			for _, t := range in.Targets {
				leaders[t] = true
				if !seen[t] {
					seen[t] = true
					entered[t]++
				}
			}
		}
		if in.IsConditional() || endsFlow(in.Op) || in.Op == opJsr || in.Op == opJsrW {
			leaders[in.Off+in.Len] = true
		}
	}
	for _, h := range m.Handlers {
		leaders[h.Target] = true
		entered[h.Target]++
	}
	index := map[int]int{}
	for i, in := range insns {
		index[in.Off] = i
	}
	var out []ArmCut
	var problems []string
	for ord, in := range insns {
		if !in.IsConditional() {
			continue
		}
		for arm, start := range []int{in.Off + in.Len, in.Targets[0]} {
			first, ok := index[start]
			if !ok || start == in.Off+in.Len && arm == 1 {
				continue
			}
			end := first + 1
			for end < len(insns) && !leaders[insns[end].Off] {
				end++
			}
			hit := false
			branchy := false
			for _, x := range insns[first:end] {
				if isInvoke(x.Op) {
					ref := m.Class.memberRef(x.Index)
					if ref.Class+"."+ref.Name == d.To {
						hit = true
					}
				}
				if x.IsConditional() || x.IsSwitch() {
					branchy = true
				}
			}
			if !hit {
				continue
			}
			exclusive := entered[start] == 0
			if arm == 1 {
				exclusive = entered[start] == 1 && first > 0 && endsFlow(insns[first-1].Op)
			}
			where := fmt.Sprintf("ordinal %d arm %d (line %d)", ord, arm, m.LineAt(in.Off))
			switch {
			case !exclusive:
				problems = append(problems, where+": its block can be entered another way")
			case branchy:
				problems = append(problems, where+": its block holds a branch")
			}
			to := len(m.Code)
			if end < len(insns) {
				to = insns[end].Off
			}
			out = append(out, ArmCut{Name: d.Name, Method: m, Ordinal: ord, Arm: arm, Line: m.LineAt(in.Off), From: start, To: to})
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("cutarm %s: %s: %s", d.Name, d.Method, strings.Join(problems, "; "))
	}
	if len(out) != d.Count {
		var at []string
		for _, c := range out {
			at = append(at, fmt.Sprintf("ordinal %d arm %d", c.Ordinal, c.Arm))
		}
		return nil, fmt.Errorf("cutarm %s: %s: want count=%d arms that call %s, found %d [%s]", d.Name, d.Method, d.Count, d.To, len(out), strings.Join(at, ", "))
	}
	return out, nil
}

// graphErrors are the checks that need no report: reflection, method cuts and
// stale line cuts. Arm cuts were checked when the scope was built.
func (a *Analysis) graphErrors(scope string, prec Precision) []string {
	var errs []string
	res := a.Results[scope][prec]
	for _, m := range a.World.Methods {
		if !res.Reached[m.ID] {
			continue
		}
		events, err := m.Events()
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		for j := range events {
			ev := &events[j]
			if ev.Kind != EvInvoke && ev.Kind != EvHandle && ev.Kind != EvLambda {
				continue
			}
			if !ReflectionAPI[ev.Ref.Class][ev.Ref.Name] || res.cutAway(m, ev.Line) || res.cutAt(m, ev.Off) {
				continue
			}
			if a.Cfg.reflectFor(m.Key()) == nil {
				errs = append(errs, fmt.Sprintf("unresolved reflective site in reached code: %s line %d: %s.%s", m.Key(), ev.Line, ev.Ref.Class, ev.Ref.Name))
			}
		}
	}
	for _, name := range a.Cfg.Scope(scope).Cuts {
		for i := range a.Cfg.MethodCut {
			mc := &a.Cfg.MethodCut[i]
			if mc.Name != name {
				continue
			}
			calls, concats, err := a.directUses(mc.Method)
			if err != nil {
				errs = append(errs, err.Error())
			} else if calls+concats > 0 {
				errs = append(errs, fmt.Sprintf("cut %s: %s has %d direct calls and %d string concatenations", mc.Name, mc.Method, calls, concats))
			}
		}
	}
	// A line cut that matches no instruction in this build is stale.
	for _, name := range a.Cfg.Scope(scope).Cuts {
		for _, c := range a.Cfg.CutsNamed(name) {
			found := false
			for _, m := range a.World.Methods {
				if m.Class.Name != c.Class {
					continue
				}
				insns, err := m.Decode()
				if err != nil {
					continue
				}
				for _, in := range insns {
					if l := m.LineAt(in.Off); l >= c.From && l <= c.To {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				errs = append(errs, fmt.Sprintf("cut %s: no instruction on %s lines %d-%d in this build", c.Name, c.Class, c.From, c.To))
			}
		}
	}
	sort.Strings(errs)
	return errs
}

// CutRow is one row of cuts.tsv: a branch arm, a whole branch ("all") or a method
// ("method" in Name's place of the descriptor columns).
type CutRow struct {
	Cut     string
	Class   string
	Name    string
	Desc    string
	Ordinal int // -1 for a method cut
	Line    int
	Arm     string // 0, 1 or all
}

// cutRows lists every cut a scope makes in this build, sorted.
func (a *Analysis) cutRows(scope string, prec Precision) ([]CutRow, error) {
	res := a.Results[scope][prec]
	var out []CutRow
	cutName := func(m *Method, line int) string {
		for i := range res.Opts.Cuts {
			c := &res.Opts.Cuts[i]
			if c.Class == m.Class.Name && line >= c.From && line <= c.To {
				return c.Name
			}
		}
		return ""
	}
	for _, m := range a.World.Methods {
		if !m.Class.App || !res.Reached[m.ID] || len(res.Opts.Cuts) == 0 {
			continue
		}
		insns, err := m.Decode()
		if err != nil {
			return nil, err
		}
		for ord, in := range insns {
			if conditionalOutcomes(in) == 0 {
				continue
			}
			line := m.LineAt(in.Off)
			row := func(name, arm string) {
				out = append(out, CutRow{Cut: name, Class: m.Class.Name, Name: m.Name, Desc: m.Desc, Ordinal: ord, Line: line, Arm: arm})
			}
			if c := cutName(m, line); c != "" {
				row(c, "all")
				continue
			}
			if !in.IsConditional() {
				continue
			}
			if c := cutName(m, m.LineAt(in.Off+in.Len)); c != "" {
				row(c, "0")
			} else if c := cutName(m, m.LineAt(in.Targets[0])); c != "" {
				row(c, "1")
			}
		}
	}
	for _, c := range res.Opts.ArmCuts {
		out = append(out, CutRow{Cut: c.Name, Class: c.Method.Class.Name, Name: c.Method.Name, Desc: c.Method.Desc, Ordinal: c.Ordinal, Line: c.Line, Arm: fmt.Sprint(c.Arm)})
	}
	for _, name := range a.Cfg.Scope(scope).Cuts {
		for i := range a.Cfg.MethodCut {
			mc := &a.Cfg.MethodCut[i]
			if mc.Name == name {
				m, err := a.World.MethodByRef(mc.Method)
				if err != nil {
					return nil, err
				}
				out = append(out, CutRow{Cut: name, Class: m.Class.Name, Name: m.Name, Desc: m.Desc, Ordinal: -1, Arm: "all"})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Class != y.Class {
			return x.Class < y.Class
		}
		if x.Name != y.Name {
			return x.Name < y.Name
		}
		if x.Desc != y.Desc {
			return x.Desc < y.Desc
		}
		if x.Ordinal != y.Ordinal {
			return x.Ordinal < y.Ordinal
		}
		if x.Arm != y.Arm {
			return x.Arm < y.Arm
		}
		return x.Cut < y.Cut
	})
	return out, nil
}

// reachedKeys lists the reached application methods of a scope, sorted by key.
func (a *Analysis) reachedKeys(scope string, prec Precision) []*Method {
	res := a.Results[scope][prec]
	var out []*Method
	for _, m := range a.World.Methods {
		if m.ID >= 0 && m.Class.App && res.Reached[m.ID] {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// writeGraph writes methods.tsv and cuts.tsv for one scope.
func (a *Analysis) writeGraph(dir, scope string, prec Precision) error {
	var ms, cs strings.Builder
	ms.WriteString("class\tname\tdescriptor\tgenerated\tbytecode_outcomes\n")
	cs.WriteString("cut\tclass\tname\tdescriptor\tordinal\tline\tarm\n")
	reached := a.reachedKeys(scope, prec)
	for _, m := range reached {
		insns, err := m.Decode()
		if err != nil {
			return err
		}
		outcomes := 0
		for _, in := range insns {
			outcomes += conditionalOutcomes(in)
		}
		gen := "0"
		if IsGenerated(m.Class) {
			gen = "1"
		}
		fmt.Fprintf(&ms, "%s\t%s\t%s\t%s\t%d\n", m.Class.Name, m.Name, m.Desc, gen, outcomes)
	}
	rows, err := a.cutRows(scope, prec)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Ordinal < 0 {
			fmt.Fprintf(&cs, "%s\t%s.%s:%s\tmethod\t-\t-\t-\tall\n", r.Cut, r.Class, r.Name, r.Desc)
			continue
		}
		fmt.Fprintf(&cs, "%s\t%s\t%s\t%s\t%d\t%d\t%s\n", r.Cut, r.Class, r.Name, r.Desc, r.Ordinal, r.Line, r.Arm)
	}
	d := filepath.Join(dir, scope)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(d, "methods.tsv"), ms.String()); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(d, "cuts.tsv"), cs.String()); err != nil {
		return err
	}
	fmt.Printf("%s %s: %d methods reached\n", scope, prec, len(reached))
	if e := a.Results[scope][prec].Escape; e != nil {
		if err := writeFile(filepath.Join(d, "escapes.tsv"), e.tsv()); err != nil {
			return err
		}
		fmt.Printf("%s %s\n", scope, e.Status())
	}
	return nil
}
