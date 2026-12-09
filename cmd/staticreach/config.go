// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	_ "embed"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

//go:embed scopes.conf
var defaultScopes string

// ScopeDef is one named set of entries and cuts.
type ScopeDef struct {
	Name    string
	Entries []string // entry set names
	Cuts    []string // cut names
	View    string   // reporting view, ViewNtkConstant or empty; never touches the map
	// Mode is ModeGraph for a scope only the graph-only modes (graph, count) compute;
	// the full analysis and its reports leave it out.
	Mode string
	// Adapters are the adapter ids `staticreach count` applies to this scope's units.
	Adapters []string
	// Callbacks is CallbacksEscape for a scope whose JDK callbacks the escape gate
	// decides (escape.go); empty gives every instantiated class its callbacks.
	Callbacks string
	Why       string
}

// CallbacksEscape gates JDK callbacks on escape.
const CallbacksEscape = "escape"

// ModeGraph marks a scope for the graph-only modes.
const ModeGraph = "graph"

// HarnessDef names extra classes loaded for a soundness comparison, with roots.
type HarnessDef struct {
	Name  string
	Dirs  []string
	Roots []string // class names or prefixes; "*" means every harness class
	Why   string
}

// RunDef holds a coverage report to its scope and harness.
type RunDef struct {
	Glob    string
	Scope   string
	Harness string
	Kind    string
	// ExtraCuts are cuts held against this report on top of its scope's.
	ExtraCuts []string
}

// Explanation accounts for a method outside its run's scope.
type Explanation struct {
	Kind   string
	Method string
	Why    string
}

// CutDef is one cut with its documentation.
type CutDef struct {
	Cut
	Flag string
}

// MethodCutDef removes one method from a scope: nothing can reach it. A line cut
// removes call sites; this removes the edge into a method whose only route is an
// assumption, such as a JDK callback.
type MethodCutDef struct {
	Name   string
	Method string // class.name:descriptor
	Flag   string
	Why    string
}

// ArmCutDef cuts one arm of each two-way branch in a method whose arm leads, in a
// basic block entered only through that arm, to a call of To. It is anchored by
// bytecode, not by source line, so it survives line moves; Count is how many arms
// it must match in this build, and any other number fails the run.
type ArmCutDef struct {
	Name   string
	Method string // class.name:descriptor
	To     string // class.name of the callee, any descriptor
	Count  int
	Flag   string
	Why    string
}

// ViewNtkConstant reports with the jj_ntk ternary treated as constant.
const ViewNtkConstant = "ntk-constant"

// AdapterDef declares one adapter (adapter.go, docs/adapters/): a rewrite that is
// equivalent for all inputs. Args are the adapter's own key=value words.
type AdapterDef struct {
	ID   string
	Args map[string]string
	Why  string
	// Root is the repository root, for an adapter whose precondition reads a file of the
	// checkout (main sets it; "" fails such a precondition).
	Root string
	// Config is the scopes file the adapter was declared in, for an adapter that needs
	// its entry sets and reflect lines (ParseConfig sets it).
	Config *Config
}

// Gate is the id of the gate the adapter's rewrite is recorded under: its own id,
// or the group named by gate=, whose one rewritten jar carries the rewrites of every
// member (adapter.go, groupRewrite).
func (d *AdapterDef) Gate() string {
	if g := d.Args["gate"]; g != "" {
		return g
	}
	return d.ID
}

// GateMembers lists, by id, the adapters recorded under gate id g.
func (c *Config) GateMembers(g string) []*AdapterDef {
	var out []*AdapterDef
	for i := range c.Adapters {
		if d := &c.Adapters[i]; d.Gate() == g {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Config is the parsed scopes file.
type Config struct {
	EntrySets map[string][]string
	Cuts      []CutDef
	MethodCut []MethodCutDef
	ArmCut    []ArmCutDef
	Scopes    []ScopeDef
	Harnesses []HarnessDef
	Runs      []RunDef
	Explains  []Explanation
	Reflects  []ReflectDef
	Adapters  []AdapterDef
	Text      string
}

// ReflectDef resolves one reflective call site by hand: the method that holds it
// initialises this class when it runs.
type ReflectDef struct {
	Caller string
	Target string
	Why    string
}

// reflectFor finds the resolution of a reflective site in a method.
func (c *Config) reflectFor(caller string) *ReflectDef {
	for i := range c.Reflects {
		if c.Reflects[i].Caller == caller {
			return &c.Reflects[i]
		}
	}
	return nil
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// keyValues reads key=value words; why= takes the rest of the line.
func keyValues(words []string) map[string]string {
	out := map[string]string{}
	for i, w := range words {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			continue
		}
		if k == "why" {
			out[k] = strings.Join(append([]string{v}, words[i+1:]...), " ")
			break
		}
		out[k] = v
	}
	return out
}

// ParseConfig reads the scopes file format described at its top.
func ParseConfig(text string) (*Config, error) {
	c := &Config{EntrySets: map[string][]string{}, Text: text}
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		w := strings.Fields(line)
		fail := func(msg string) error { return fmt.Errorf("scopes line %d: %s: %s", n+1, msg, line) }
		switch w[0] {
		case "entries":
			if len(w) != 3 {
				return nil, fail("want: entries <set> <method>")
			}
			c.EntrySets[w[1]] = append(c.EntrySets[w[1]], w[2])
		case "cut":
			if len(w) < 5 {
				return nil, fail("want: cut <name> <class> <from> <to>")
			}
			from, err1 := strconv.Atoi(w[3])
			to, err2 := strconv.Atoi(w[4])
			if err1 != nil || err2 != nil || from > to {
				return nil, fail("bad line range")
			}
			kv := keyValues(w[5:])
			c.Cuts = append(c.Cuts, CutDef{Cut: Cut{Name: w[1], Class: w[2], From: from, To: to, Why: kv["why"]}, Flag: kv["flag"]})
		case "cutmethod":
			if len(w) < 3 {
				return nil, fail("want: cutmethod <name> <class.name:desc> flag=... why=...")
			}
			kv := keyValues(w[3:])
			c.MethodCut = append(c.MethodCut, MethodCutDef{Name: w[1], Method: w[2], Flag: kv["flag"], Why: kv["why"]})
		case "cutarm":
			if len(w) < 3 {
				return nil, fail("want: cutarm <name> <class.name:desc> to=<class.name> count=<n> flag=... why=...")
			}
			kv := keyValues(w[3:])
			n, err := strconv.Atoi(kv["count"])
			if err != nil || n < 1 || kv["to"] == "" || !strings.Contains(kv["to"], ".") {
				return nil, fail("cutarm needs to=<class.name> and count=<n>, n at least 1")
			}
			c.ArmCut = append(c.ArmCut, ArmCutDef{Name: w[1], Method: w[2], To: kv["to"], Count: n, Flag: kv["flag"], Why: kv["why"]})
		case "scope":
			if len(w) < 2 {
				return nil, fail("want: scope <name> ...")
			}
			kv := keyValues(w[2:])
			if v := kv["view"]; v != "" && v != ViewNtkConstant {
				return nil, fail("unknown view")
			}
			if v := kv["mode"]; v != "" && v != ModeGraph {
				return nil, fail("unknown mode")
			}
			if v := kv["callbacks"]; v != "" && v != CallbacksEscape {
				return nil, fail("unknown callbacks")
			}
			c.Scopes = append(c.Scopes, ScopeDef{Name: w[1], Entries: splitList(kv["entries"]), Cuts: splitList(kv["cuts"]), View: kv["view"], Mode: kv["mode"], Adapters: splitList(kv["adapters"]), Callbacks: kv["callbacks"], Why: kv["why"]})
		case "adapter":
			if len(w) < 2 {
				return nil, fail("want: adapter <id> [key=value ...] why=...")
			}
			kv := keyValues(w[2:])
			if _, ok := adapterImpls[w[1]]; !ok {
				return nil, fail("no adapter with this id in adapter.go")
			}
			d := AdapterDef{ID: w[1], Why: kv["why"], Args: kv}
			delete(kv, "why")
			c.Adapters = append(c.Adapters, d)
		case "harness":
			if len(w) < 2 {
				return nil, fail("want: harness <name> ...")
			}
			kv := keyValues(w[2:])
			c.Harnesses = append(c.Harnesses, HarnessDef{Name: w[1], Dirs: splitList(kv["dirs"]), Roots: splitList(kv["roots"]), Why: kv["why"]})
		case "run":
			if len(w) < 2 {
				return nil, fail("want: run <glob> ...")
			}
			kv := keyValues(w[2:])
			c.Runs = append(c.Runs, RunDef{Glob: w[1], Scope: kv["scope"], Harness: kv["harness"], Kind: kv["kind"], ExtraCuts: splitList(kv["extracuts"])})
		case "explain":
			if len(w) < 3 {
				return nil, fail("want: explain <kind> <method> why=...")
			}
			kv := keyValues(w[3:])
			c.Explains = append(c.Explains, Explanation{Kind: w[1], Method: w[2], Why: kv["why"]})
		case "reflect":
			if len(w) < 3 {
				return nil, fail("want: reflect <method> <class> why=...")
			}
			kv := keyValues(w[3:])
			c.Reflects = append(c.Reflects, ReflectDef{Caller: w[1], Target: w[2], Why: kv["why"]})
		default:
			return nil, fail("unknown directive")
		}
	}
	for i := range c.Adapters {
		c.Adapters[i].Config = c
	}
	return c, c.validate()
}

// requiredScopes are named by the full report's comparisons. A custom file for the
// full analysis must keep them; it can change what they contain, and add others.
var requiredScopes = []string{"cli", "cli-noexp", "cli+xml-noexp", "cli+xml-nodebug", "parse-noexp", "port"}

// validateFor checks what one mode needs beyond a well-formed file. The full
// analysis (all, check, view) needs the scopes its report compares and returns a
// copy without the graph-only scopes; graph and count need only the scopes they name.
func (c *Config) validateFor(mode string, scopes []string) (*Config, error) {
	switch mode {
	case "all", "check", "view":
		out := *c
		out.Scopes = nil
		for _, s := range c.Scopes {
			if s.Mode != ModeGraph {
				out.Scopes = append(out.Scopes, s)
			}
		}
		for _, name := range requiredScopes {
			if out.Scope(name) == nil {
				return nil, fmt.Errorf("scopes file must define scope %s", name)
			}
		}
		for _, r := range out.Runs {
			if out.Scope(r.Scope) == nil {
				return nil, fmt.Errorf("run %s: scope %s is graph-only", r.Glob, r.Scope)
			}
		}
		return &out, nil
	case "graph", "count":
		if len(scopes) == 0 {
			return nil, fmt.Errorf("%s: no scope named", mode)
		}
		for _, name := range scopes {
			if c.Scope(name) == nil {
				return nil, fmt.Errorf("%s: scopes file has no scope %s", mode, name)
			}
		}
		return c, nil
	}
	return nil, fmt.Errorf("unknown command %q", mode)
}

func (c *Config) validate() error {
	seen := map[string]bool{}
	for _, s := range c.Scopes {
		if seen[s.Name] {
			return fmt.Errorf("scope %s defined twice", s.Name)
		}
		seen[s.Name] = true
	}
	for _, s := range c.Scopes {
		for _, e := range s.Entries {
			if len(c.EntrySets[e]) == 0 {
				return fmt.Errorf("scope %s: no entry set %s", s.Name, e)
			}
		}
		for _, name := range s.Cuts {
			if !c.hasCut(name) {
				return fmt.Errorf("scope %s: no cut %s", s.Name, name)
			}
		}
		for _, id := range s.Adapters {
			if c.Adapter(id) == nil {
				return fmt.Errorf("scope %s: no adapter %s", s.Name, id)
			}
		}
	}
	for i := range c.Adapters {
		d := &c.Adapters[i]
		for j := 0; j < i; j++ {
			if c.Adapters[j].ID == d.ID {
				return fmt.Errorf("adapter %s defined twice", d.ID)
			}
		}
		if g := d.Args["gate"]; g != "" {
			if c.Adapter(g) != nil {
				return fmt.Errorf("adapter %s: gate %s is the id of an adapter", d.ID, g)
			}
		}
	}
	for _, r := range c.Runs {
		if c.Scope(r.Scope) == nil {
			return fmt.Errorf("run %s: no scope %s", r.Glob, r.Scope)
		}
		if c.Harness(r.Harness) == nil {
			return fmt.Errorf("run %s: no harness %s", r.Glob, r.Harness)
		}
		for _, name := range r.ExtraCuts {
			if !c.hasCut(name) {
				return fmt.Errorf("run %s: no cut %s", r.Glob, name)
			}
		}
	}
	return nil
}

// CutsNamed lists the cuts with a name.
func (c *Config) CutsNamed(name string) []Cut {
	var out []Cut
	for _, d := range c.Cuts {
		if d.Name == name {
			out = append(out, d.Cut)
		}
	}
	return out
}

// hasCut says that a name is a line cut or a method cut.
func (c *Config) hasCut(name string) bool {
	if len(c.CutsNamed(name)) > 0 {
		return true
	}
	for i := range c.MethodCut {
		if c.MethodCut[i].Name == name {
			return true
		}
	}
	for i := range c.ArmCut {
		if c.ArmCut[i].Name == name {
			return true
		}
	}
	return false
}

// Scope finds a scope by name.
func (c *Config) Scope(name string) *ScopeDef {
	for i := range c.Scopes {
		if c.Scopes[i].Name == name {
			return &c.Scopes[i]
		}
	}
	return nil
}

// Adapter finds an adapter by id.
func (c *Config) Adapter(id string) *AdapterDef {
	for i := range c.Adapters {
		if c.Adapters[i].ID == id {
			return &c.Adapters[i]
		}
	}
	return nil
}

// Harness finds a harness by name.
func (c *Config) Harness(name string) *HarnessDef {
	for i := range c.Harnesses {
		if c.Harnesses[i].Name == name {
			return &c.Harnesses[i]
		}
	}
	return nil
}

// loadConfig reads a scopes file, or the embedded one when path is empty. It checks
// the file's form; Config.validateFor checks what a mode needs.
func loadConfig(path string) (*Config, error) {
	text := defaultScopes
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		text = string(b)
	}
	return ParseConfig(text)
}

// scopeOptions turns a scope into analysis options for a world.
func scopeOptions(c *Config, w *World, s *ScopeDef, p Precision) (Options, error) {
	return scopeOptionsExtra(c, w, s, p, nil)
}

// scopeOptionsExtra adds further cuts by name, for a run held to more than its scope.
func scopeOptionsExtra(c *Config, w *World, s *ScopeDef, p Precision, extra []string) (Options, error) {
	o := Options{Precision: p, Reflect: map[string]string{}, Escape: s.Callbacks == CallbacksEscape}
	for _, r := range c.Reflects {
		o.Reflect[r.Caller] = r.Target
	}
	for _, set := range s.Entries {
		for _, ref := range c.EntrySets[set] {
			m, err := w.MethodByRef(ref)
			if err != nil {
				return o, fmt.Errorf("scope %s: %w", s.Name, err)
			}
			o.Entries = append(o.Entries, m)
		}
	}
	for _, name := range append(append([]string(nil), s.Cuts...), extra...) {
		o.Cuts = append(o.Cuts, c.CutsNamed(name)...)
		for i := range c.MethodCut {
			if c.MethodCut[i].Name != name {
				continue
			}
			m, err := w.MethodByRef(c.MethodCut[i].Method)
			if err != nil {
				return o, fmt.Errorf("cutmethod %s: %w", name, err)
			}
			if o.CutMethods == nil {
				o.CutMethods = map[int]bool{}
			}
			o.CutMethods[m.ID] = true
		}
		for i := range c.ArmCut {
			if c.ArmCut[i].Name != name {
				continue
			}
			arms, err := MatchArmCut(w, &c.ArmCut[i])
			if err != nil {
				return o, err
			}
			o.ArmCuts = append(o.ArmCuts, arms...)
		}
	}
	return o, nil
}
