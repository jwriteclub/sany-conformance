// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Adapters (docs/adapters/). An adapter is a rule over the shape of bytecode, matched
// again on every build, never a list of sites. Coverage is always counted over stock
// units; an adapter only names stock units to leave out of the simplified figure, and
// the headline never changes.
//
// An adapter is a rewrite that cannot change behaviour, under the assumptions its page
// states. It is applied only when its precondition is proved on this build and its gate
// passed: the oracle of the rewritten jar is byte-identical to the stock one. Then its
// units leave "simplified".
//
// A scope lists its adapters (scopes.conf, adapters=). `staticreach count` matches them
// and writes the adapters and simplified blocks of coverage.json and exclusions.tsv.

// The statuses of an adapter in coverage.json.
const (
	adapterApplied            = "applied"
	adapterPreconditionFailed = "precondition-failed"
	adapterNoMatch            = "no-match"
	adapterGateFailed         = "gate-failed"
)

// The gate results of an adapter in coverage.json.
const (
	gateIdentical = "identical"
	gateDiffers   = "differs"
	gateNotRun    = "not-run"
)

// AdapterUnit names the stock units of one branch instruction that an adapter
// excludes: one arm, or every arm when Arm is -1. Arm is JaCoCo's number: 0 falls
// through and 1 jumps on a conditional, and 0 is the default of a switch. With Position
// set, Arm is instead the position of a switch target's first use among the default
// and the cases, whichever way JaCoCo numbered the arms.
type AdapterUnit struct {
	Method   *Method
	Ordinal  int
	Arm      int
	Position bool
}

// AdapterMatch is what an adapter found in one build.
type AdapterMatch struct {
	// Status is adapterApplied, adapterPreconditionFailed or adapterNoMatch; the gate
	// is not the adapter's to judge.
	Status string
	// Reason says why the status is not applied.
	Reason string
	Sites  int
	Units  []AdapterUnit
	// Dead lists the arms an adapter claims no run can take. The count checks the
	// claim against the corpus: if one of them ran, or is no unit of the scope and so
	// was not checked, the adapter is not applied.
	Dead []AdapterUnit
	// Proof holds the precondition's counters, for coverage.json.
	Proof map[string]int
	// Detail lists what the precondition examined, one line each, for `staticreach adapters`.
	Detail []string
	// Rewrite is the rewritten class file by class name (when applied).
	Rewrite map[string][]byte
	// SkipUnitless relaxes the check of Dead for an adapter that claims arms in every
	// method of its packages: a dead arm whose branch instruction has no unit in the
	// scope (its method is not reached, or a JaCoCo filter took the branch) is neither
	// checked nor excluded. One whose instruction has units, but not this arm as the
	// matcher numbers it, still fails the check.
	SkipUnitless bool
}

// adapterMatcher matches one adapter against a build.
type adapterMatcher func(w *World, d *AdapterDef) (*AdapterMatch, error)

// adapterImpls maps an adapter id to its matcher. Each adapter does one thing.
var adapterImpls = map[string]adapterMatcher{
	"assert-disabled":      matchAssertDisabled,
	"field-facts":          matchFieldFacts,
	"lexer-dead-arms":      matchLexerDeadArms,
	"ntk-recompute":        matchNtkRecompute,
	"null-after-deref":     matchNullAfterDeref,
	"param-facts":          matchParamFacts,
	"redundant-int-retest": matchRedundantIntRetest,
	"return-facts":         matchReturnFacts,
}

// GateRecord is one adapter's entry in the gate file `scripts/coverage gate` writes.
type GateRecord struct {
	ClassDigest          string `json:"class_digest"`
	RewrittenClassSHA256 string `json:"rewritten_class_sha256"`
	StockOracleSHA256    string `json:"stock_oracle_sha256"`
	RewrittenOracle      string `json:"rewritten_oracle_sha256"`
	Cases                int    `json:"cases"`
	// Tiers counts, per tier of the rubric, the cases whose oracles differ.
	Tiers     map[string]int `json:"tiers_cases_differing"`
	Identical bool           `json:"identical"`
}

// ReadGates reads a gate file: a JSON object of GateRecord by adapter id.
func ReadGates(path string) (map[string]GateRecord, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]GateRecord{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// rewriteDigest names a rewrite: the sha256 of "<sha256 of class file>  <class>\n" for
// each rewritten class in name order (of the one class file, when there is only one).
func rewriteDigest(rw map[string][]byte) string {
	names := make([]string, 0, len(rw))
	for n := range rw {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 1 {
		return sha256Hex(rw[names[0]])
	}
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "%s  %s\n", sha256Hex(rw[n]), n)
	}
	return sha256Hex([]byte(b.String()))
}

// adapterReport is one adapter's row of coverage.json.
type adapterReport struct {
	Def    *AdapterDef
	Match  *AdapterMatch
	Status string
	Reason string
	// Gate: the result and the record it came from, if any, and the
	// rewrite the record must be of (the adapter's own, or its gate group's).
	Gate        string
	GateRecord  *GateRecord
	GateRewrite map[string][]byte
	// Matched counts the adapter's units that are units of the scope; Excluded counts
	// those it removes from a simplified figure: none, or all that no adapter before
	// it already removed.
	SitesInScope          int
	Matched, MatchedHit   int
	Excluded, ExcludedHit int
	// Refuted lists the arms the adapter calls dead that ran.
	Refuted []Unit
}

// judgeGate decides an adapter's gate from the gate file. The adapter must have
// a rewrite (rw: its own, or its gate group's), and the record must be for this jar (the
// class digest the count was given), for exactly this rewrite, and of a recording with
// cases in every tier it names.
func judgeGate(rw map[string][]byte, g *GateRecord, classDigest string) (result, why string) {
	differ := false
	if g != nil {
		for _, n := range g.Tiers {
			differ = differ || n != 0
		}
	}
	switch {
	case len(rw) == 0:
		return gateNotRun, "the adapter has no rewrite to gate"
	case g == nil:
		return gateNotRun, "no gate record for this adapter"
	case classDigest == "":
		return gateNotRun, "the count was not told the jar's class digest (-meta), so no gate record can be for it"
	case g.ClassDigest != classDigest:
		return gateNotRun, "the gate record is for another jar (class digest " + g.ClassDigest + ")"
	case g.RewrittenClassSHA256 != rewriteDigest(rw):
		return gateNotRun, "the gate record is for another rewrite (class sha256 " + g.RewrittenClassSHA256 + ")"
	case g.Cases <= 0 || len(g.Tiers) == 0:
		return gateNotRun, "the gate record names no cases or no tiers"
	case !g.Identical || differ || g.StockOracleSHA256 == "" || g.StockOracleSHA256 != g.RewrittenOracle:
		return gateDiffers, "the oracle of the rewritten jar differs from the stock oracle"
	}
	return gateIdentical, ""
}

// applyAdapters matches a scope's adapters against the build and tags the units each
// applied adapter excludes. Adapters go by id, so that a unit two
// adapters name is excluded by the first; what an adapter matched and what ran of it
// are counted whoever excludes the unit. units is sorted and is tagged in place.
// Nothing here fails the count: an adapter whose matcher fails, or whose gate file
// could not be read (gateProblem), is reported and not applied.
func applyAdapters(w *World, cfg *Config, scope string, units []Unit, gates map[string]GateRecord, gateProblem, classDigest string) []*adapterReport {
	var defs []*AdapterDef
	for _, id := range cfg.Scope(scope).Adapters {
		defs = append(defs, cfg.Adapter(id))
	}
	sort.SliceStable(defs, func(i, j int) bool { return defs[i].ID < defs[j].ID })
	type uk struct {
		key      string
		ord, arm int
	}
	index := map[uk]int{}
	arms := map[string][]int{}
	for i := range units {
		u := &units[i]
		k := u.Class + "." + u.Name + ":" + u.Desc
		index[uk{k, u.Ordinal, u.Arm}] = i
		bk := fmt.Sprintf("%s#%d", k, u.Ordinal)
		arms[bk] = append(arms[bk], u.Arm)
	}
	matches := matchAll(w, cfg, defs)
	var out []*adapterReport
	for _, d := range defs {
		m := matches[d.ID]
		r := &adapterReport{Def: d, Match: m, Status: m.Status, Reason: m.Reason}
		if m.Status == adapterApplied {
			var g *GateRecord
			if rec, ok := gates[d.Gate()]; ok {
				g = &rec
			}
			var why string
			rw, err := gateRewrite(w, cfg, d, matches)
			if err != nil {
				r.Gate, why = gateNotRun, err.Error()
			} else {
				r.GateRewrite = rw
				r.Gate, why = judgeGate(rw, g, classDigest)
				if g == nil && d.Args["gate"] != "" {
					why = "no gate record for the gate group " + d.Gate()
				}
			}
			r.GateRecord = g
			if g == nil && gateProblem != "" {
				why = gateProblem
			}
			if r.Gate != gateIdentical {
				r.Status, r.Reason = adapterGateFailed, why
			}
		} else {
			r.Gate = gateNotRun
		}
		// resolve finds the scope's units an AdapterUnit names.
		resolve := func(au AdapterUnit) (found []int) {
			k := au.Method.Key()
			all := arms[fmt.Sprintf("%s#%d", k, au.Ordinal)]
			which, ok := plainArms(au, all)
			if !ok {
				return nil
			}
			for _, arm := range which {
				if i, ok := index[uk{k, au.Ordinal, arm}]; ok {
					found = append(found, i)
				}
			}
			return found
		}
		// An adapter that calls arms dead is checked against the run: an arm that ran
		// refutes the analysis on this build, and the adapter excludes nothing.
		unchecked, first := 0, ""
		for _, au := range m.Dead {
			found := resolve(au)
			if m.SkipUnitless && len(arms[fmt.Sprintf("%s#%d", au.Method.Key(), au.Ordinal)]) == 0 {
				continue
			}
			if len(found) != 1 {
				if unchecked++; first == "" {
					first = fmt.Sprintf("%s ordinal %d arm %d", au.Method.Key(), au.Ordinal, au.Arm)
				}
			}
			for _, i := range found {
				if units[i].Hit {
					r.Refuted = append(r.Refuted, units[i])
				}
			}
		}
		live := r.Status == adapterApplied || r.Status == adapterGateFailed
		if len(r.Refuted) > 0 && live {
			u := r.Refuted[0]
			r.Status = adapterPreconditionFailed
			r.Reason = fmt.Sprintf("%d of the %d arms the adapter calls dead ran; first: %s.%s:%s ordinal %d arm %d", len(r.Refuted), len(m.Dead), u.Class, u.Name, u.Desc, u.Ordinal, u.Arm)
		} else if unchecked > 0 && live {
			// A dead arm that is no unit of the scope was not checked against the
			// run: the self-check is incomplete, and the adapter excludes nothing.
			r.Status = adapterPreconditionFailed
			r.Reason = fmt.Sprintf("%d of the %d arms the adapter calls dead are not units of the scope, so the run does not check them; first: %s", unchecked, len(m.Dead), first)
		}
		sites := map[string]bool{}
		var matched []int
		for _, au := range m.Units {
			for _, i := range resolve(au) {
				sites[fmt.Sprintf("%s#%d", au.Method.Key(), au.Ordinal)] = true
				matched = append(matched, i)
				r.Matched++
				if units[i].Hit {
					r.MatchedHit++
				}
			}
		}
		if r.Status == adapterApplied {
			for _, i := range matched {
				if units[i].Adapter != "" {
					continue
				}
				units[i].Adapter = d.ID
				r.Excluded++
				if units[i].Hit {
					r.ExcludedHit++
				}
			}
		}
		r.SitesInScope = len(sites)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Def.ID < out[j].Def.ID })
	return out
}

// matchAll matches each of defs, and every member of its gate group, once. A matcher that fails is reported as precondition-failed.
func matchAll(w *World, cfg *Config, defs []*AdapterDef) map[string]*AdapterMatch {
	out := map[string]*AdapterMatch{}
	match := func(d *AdapterDef) {
		if _, ok := out[d.ID]; ok {
			return
		}
		m, err := adapterImpls[d.ID](w, d)
		if err != nil {
			m = &AdapterMatch{Status: adapterPreconditionFailed, Reason: "the matcher failed: " + err.Error()}
		}
		out[d.ID] = m
	}
	for _, d := range defs {
		match(d)
		for _, o := range cfg.GateMembers(d.Gate()) {
			match(o)
		}
	}
	return out
}

// gateRewrite is the rewrite an adapter's gate records. Without gate= it is the
// adapter's own. With gate=G it is one rewrite of every member of G that applies (by its
// own matcher) on this build: each rewritten class carries the changed bytes of every
// member that changed it. Members may not change the same byte, so each member's
// patch lands on the stock bytes it was proved for. One record then gates the group:
// identical applies every member, anything else applies none.
func gateRewrite(w *World, cfg *Config, d *AdapterDef, matches map[string]*AdapterMatch) (map[string][]byte, error) {
	if d.Args["gate"] == "" {
		return matches[d.ID].Rewrite, nil
	}
	merged := map[string][]byte{}
	owner := map[string][]string{} // class name -> the member that changed each byte
	for _, o := range cfg.GateMembers(d.Gate()) {
		m := matches[o.ID]
		if m == nil || m.Status != adapterApplied {
			continue
		}
		names := make([]string, 0, len(m.Rewrite))
		for n := range m.Rewrite {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			data := m.Rewrite[name]
			c := w.Classes[name]
			if c == nil || len(c.raw) != len(data) {
				return nil, fmt.Errorf("gate %s: adapter %s rewrites %s to another length", d.Gate(), o.ID, name)
			}
			cur, ok := merged[name]
			if !ok {
				cur = append([]byte(nil), c.raw...)
				merged[name] = cur
				owner[name] = make([]string, len(cur))
			}
			for i := range data {
				if data[i] == c.raw[i] {
					continue
				}
				if prev := owner[name][i]; prev != "" {
					return nil, fmt.Errorf("gate %s: adapters %s and %s both change byte %d of %s", d.Gate(), prev, o.ID, i, name)
				}
				owner[name][i] = o.ID
				cur[i] = data[i]
			}
		}
	}
	if len(merged) == 0 {
		return nil, nil
	}
	return merged, nil
}

// plainArms says that JaCoCo's arms of the unit's branch are the instruction's own, so
// that a numbered arm means what the matcher meant: 0 falls through and 1 jumps on a
// conditional, and 0 is the default on a switch. A switch has one arm per distinct
// target, numbered as BranchProbes documents: 0 to n-1, or by the position of the
// target's first use among the default and the cases. Where a JaCoCo filter replaced
// the branches the arms are others, and the unit is not matched. arms is ascending.
// It returns JaCoCo's numbers of the arms the unit names.
func plainArms(au AdapterUnit, arms []int) ([]int, bool) {
	insns, err := au.Method.Decode()
	if err != nil || au.Ordinal >= len(insns) {
		return nil, false
	}
	in := insns[au.Ordinal]
	var dense, positional []int
	seen := map[int]bool{}
	for i, t := range in.Targets {
		if in.IsSwitch() && !seen[t] {
			seen[t] = true
			dense, positional = append(dense, len(dense)), append(positional, i)
		}
	}
	if in.IsConditional() {
		dense, positional = []int{0, 1}, []int{0, 1}
	}
	if len(arms) == 0 || !slices.Equal(arms, dense) && !slices.Equal(arms, positional) {
		return nil, false
	}
	switch {
	case au.Arm < 0:
		return arms, true
	case !au.Position:
		return []int{au.Arm}, true
	}
	if i := slices.Index(positional, au.Arm); i >= 0 {
		return arms[i : i+1], true
	}
	return nil, true
}

// json is the adapter's row in coverage.json: integers and strings only.
func (r *adapterReport) json() map[string]any {
	o := map[string]any{
		"id": r.Def.ID, "status": r.Status, "why": r.Def.Why,
		"doc":   "docs/adapters/" + r.Def.ID + ".md",
		"sites": r.Match.Sites, "sites_in_scope": r.SitesInScope,
		"units_matched": r.Matched, "units_matched_hit": r.MatchedHit,
		"units_excluded": r.Excluded, "units_excluded_hit": r.ExcludedHit,
	}
	if r.Reason != "" {
		o["reason"] = r.Reason
	}
	if r.Match.Dead != nil {
		refuted := []any{}
		for _, u := range r.Refuted {
			refuted = append(refuted, map[string]any{"class": u.Class, "name": u.Name, "descriptor": u.Desc, "ordinal": u.Ordinal, "arm": u.Arm})
		}
		o["refuted"] = refuted
	}
	if r.Match.Proof != nil {
		p := map[string]any{}
		for k, v := range r.Match.Proof {
			p[k] = v
		}
		o["precondition"] = p
	}
	g := map[string]any{"result": r.Gate}
	if r.Def.Args["gate"] != "" {
		g["group"] = r.Def.Gate()
	}
	switch {
	case r.GateRewrite != nil:
		g["rewritten_class_sha256"] = rewriteDigest(r.GateRewrite)
	case r.Match.Rewrite != nil && r.Def.Args["gate"] == "":
		g["rewritten_class_sha256"] = rewriteDigest(r.Match.Rewrite)
	}
	if r.GateRecord != nil && r.Gate != gateNotRun {
		g["stock_oracle_sha256"] = r.GateRecord.StockOracleSHA256
		g["rewritten_oracle_sha256"] = r.GateRecord.RewrittenOracle
		g["cases"] = r.GateRecord.Cases
	}
	o["gate"] = g
	return o
}

// runAdapters is `staticreach adapters`: match every adapter of the scopes file against
// the classes and print what each found. -v adds what the preconditions examined.
func runAdapters(p Paths, cfg *Config, args []string) int {
	fs := flag.NewFlagSet("adapters", flag.ContinueOnError)
	verbose := fs.Bool("v", false, "also print every line of the preconditions' detail")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	w, err := NewWorld([]string{p.Classes()}, p.JDK())
	if err != nil {
		fatalf("%v", err)
	}
	defer w.Close()
	var defs []*AdapterDef
	for i := range cfg.Adapters {
		defs = append(defs, &cfg.Adapters[i])
	}
	matches := matchAll(w, cfg, defs)
	groups := map[string]bool{}
	for _, d := range defs {
		m := matches[d.ID]
		if strings.HasPrefix(m.Reason, "the matcher failed: ") {
			fatalf("adapter %s: %s", d.ID, strings.TrimPrefix(m.Reason, "the matcher failed: "))
		}
		fmt.Printf("adapter\t%s\t%s\tsites=%d\tunits=%d\t%s\n", d.ID, m.Status, m.Sites, len(m.Units), m.Reason)
		keys := make([]string, 0, len(m.Proof))
		for k := range m.Proof {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("precondition\t%s\t%s\t%d\n", d.ID, k, m.Proof[k])
		}
		if m.Rewrite != nil {
			fmt.Printf("rewrite\t%s\t%s\n", d.ID, rewriteDigest(m.Rewrite))
		}
		if *verbose {
			for _, l := range m.Detail {
				fmt.Printf("%s\n", l)
			}
		}
		if g := d.Args["gate"]; g != "" && !groups[g] {
			groups[g] = true
			rw, err := gateRewrite(w, cfg, d, matches)
			switch {
			case err != nil:
				fmt.Printf("gate\t%s\tconflict\t%v\n", g, err)
			case rw != nil:
				fmt.Printf("rewrite\t%s\t%s\n", g, rewriteDigest(rw))
			}
		}
	}
	return 0
}

// runRewrite is `staticreach rewrite`: write the jar an adapter's gate records,
// the stock jar with only the rewritten classes replaced. Every other entry is copied
// as it is, compressed bytes and all. Exit 3 means the adapter does not apply to this
// build (no match, or its precondition failed) and nothing was written.
func runRewrite(p Paths, cfg *Config, args []string) int {
	fs := flag.NewFlagSet("rewrite", flag.ContinueOnError)
	id := fs.String("adapter", "", "the adapter, or gate group, to apply")
	in := fs.String("jar", "", "the stock jar; -classes must be its classes, unpacked")
	out := fs.String("o", "", "the jar to write")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	d := cfg.Adapter(*id)
	members := cfg.GateMembers(*id)
	if d == nil && len(members) > 0 {
		d = members[0] // the group: any member stands for it in gateRewrite
	}
	if d == nil || *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "staticreach rewrite: -adapter <an adapter or gate group>, -jar and -o are required")
		return 2
	}
	w, err := NewWorld([]string{p.Classes()}, p.JDK())
	if err != nil {
		fatalf("%v", err)
	}
	defer w.Close()
	var rw map[string][]byte
	sites := 0
	if d.ID == *id {
		m, err := adapterImpls[d.ID](w, d)
		if err != nil {
			fatalf("adapter %s: %v", d.ID, err)
		}
		if m.Status != adapterApplied {
			fmt.Printf("adapter\t%s\t%s\t%s\n", d.ID, m.Status, m.Reason)
			return 3
		}
		rw, sites = m.Rewrite, m.Sites
	} else {
		matches := matchAll(w, cfg, members)
		for _, o := range members {
			m := matches[o.ID]
			if strings.HasPrefix(m.Reason, "the matcher failed: ") {
				fatalf("adapter %s: %s", o.ID, strings.TrimPrefix(m.Reason, "the matcher failed: "))
			}
			fmt.Printf("adapter\t%s\t%s\tsites=%d\t%s\n", o.ID, m.Status, m.Sites, m.Reason)
			if m.Status == adapterApplied {
				sites += m.Sites
			}
		}
		if rw, err = gateRewrite(w, cfg, d, matches); err != nil {
			fatalf("%v", err)
		}
		if rw == nil {
			fmt.Printf("gate\t%s\tno member applies\n", *id)
			return 3
		}
	}
	if err := rewriteJar(w, *in, *out, rw); err != nil {
		fatalf("%v", err)
	}
	fmt.Printf("adapter\t%s\tapplied\tsites=%d\nrewrite\t%s\t%s\n", *id, sites, *id, rewriteDigest(rw))
	return 0
}

// rewriteJar copies a jar with some class files replaced. The stock entry of each
// replaced class must be the class file the adapter matched. It refuses a rewrite of
// no class, and to write over the jar it reads.
func rewriteJar(w *World, in, out string, rw map[string][]byte) error {
	if len(rw) == 0 {
		return fmt.Errorf("the adapter rewrites no class")
	}
	a, errA := filepath.Abs(in)
	b, errB := filepath.Abs(out)
	si, errIn := os.Stat(in)
	so, errOut := os.Stat(out)
	if errA != nil || errB != nil || errIn != nil || a == b || errOut == nil && os.SameFile(si, so) {
		return fmt.Errorf("%s: cannot rewrite the jar onto itself, or it cannot be read", in)
	}
	zr, err := zip.OpenReader(in)
	if err != nil {
		return err
	}
	defer zr.Close()
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	done := 0
	for _, e := range zr.File {
		data, ok := rw[strings.TrimSuffix(e.Name, ".class")]
		if !ok || !strings.HasSuffix(e.Name, ".class") {
			if err := zw.Copy(e); err != nil {
				return err
			}
			continue
		}
		rc, err := e.Open()
		if err != nil {
			return err
		}
		stock, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return err
		}
		if !bytes.Equal(stock, w.Classes[strings.TrimSuffix(e.Name, ".class")].raw) {
			return fmt.Errorf("%s: %s is not the class file under -classes", in, e.Name)
		}
		h := e.FileHeader
		h.CRC32, h.CompressedSize, h.CompressedSize64, h.UncompressedSize, h.UncompressedSize64 = 0, 0, 0, 0, 0
		dst, err := zw.CreateHeader(&h)
		if err != nil {
			return err
		}
		if _, err := dst.Write(data); err != nil {
			return err
		}
		done++
	}
	if done != len(rw) {
		return fmt.Errorf("%s: %d of the %d rewritten classes are in the jar", in, done, len(rw))
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return f.Close()
}
