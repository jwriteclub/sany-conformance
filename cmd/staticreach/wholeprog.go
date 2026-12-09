// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"sort"
	"strings"
)

// The whole-program dead-arm engine shared by three adapters
// (docs/adapters/param-facts.md, return-facts.md, field-facts.md). It runs the
// intraprocedural engine (intra.go) over every method staticreach reaches, and feeds it
// facts that hold across methods, under a closed-world assumption that it enforces:
//
//	param-facts   the values of a method's parameters: the join of the arguments at
//	              every call site in reached code that can select the method
//	return-facts  the value of an invoke: the join of the values every target returns
//	field-facts   the value of a field: its initial value joined with every value a
//	              reached putfield or putstatic writes into it
//
// The call sites, their targets and the reached set are staticreach's own: one reach
// (reach.go) over every entry set of the scopes file, with no cut, RTA dispatch and the
// escape-gated callbacks of coverage-version 4. A site's targets are the reach's: the
// method resolution for invokestatic and invokespecial, the reach's virtual call record
// for invokevirtual and invokeinterface. The facts start at TOP (nothing known) and are
// recomputed in rounds, each round analysing every reached method with the facts of the
// round before, until nothing changes. Round 0 is sound; if round k-1's facts hold in
// every run, then round k's do, because a value is joined from every call site, return
// or write that the round-k-1 analysis does not prove unreachable. So the fixed point
// holds, and so does every decision the engine takes from it.
//
// Fail closed: anything the engine cannot see gives TOP. A method's parameters are TOP
// when it is an entry or overrides one; when it is declared in a class an outside object
// may be (an entry's class, parameter or return type, any application ancestor of one;
// the count's S5 refuses a harness class with any other application supertype); when a
// JDK supertype declares its signature, or the JDK can call it back; when any method
// handle constant in any class names its name and descriptor; when it is the caller or
// in the target class of a reflect line of scopes.conf; when a call site whose targets
// are not known has its name and descriptor; when the analysis of a method that calls
// it failed; when the reach has an edge into it that no call site this engine
// enumerated explains; and when no live call site reaches it. Escaped types (A1's set:
// references JDK code holds) are not TOP on their own: without reflection, which turns
// the engine off, JDK code calls an application method only through a signature a JDK
// supertype declares; escaped=top makes them and their ancestors TOP. An invoke's value is TOP unless every target is
// known and has a value: TOP for a JDK receiver or target, an interface receiver, a
// receiver an outside object may have, a receiver class for which an instantiated class
// selects a JDK method or is a lambda class, no target, and a target that failed or
// never returns. A field's value is TOP when it has a ConstantValue, is not an
// application field, is declared in an outside type (or an escaped one, when those are
// TOP), is named by a field handle, or is written by a put the engine cannot resolve or
// by a method it could not analyse; and every field is TOP when reached code makes a
// field updater. The whole engine is off when reached code makes a reflective call
// other than the one Class.forName(constant) of a method with a reflect line naming that
// constant's class, calls a JDK API that can invoke, instantiate or write by reflection
// (wpJDKReflective: java/lang/reflect, java/lang/invoke, Unsafe, java/beans, ...; a
// list, so a JDK factory off it, such as JAXP's newInstance, is assumed to make only JDK
// objects, as the escape gate assumes for service lookups), uses
// a dynamic constant or an invokedynamic bootstrap other than LambdaMetafactory and
// StringConcatFactory; when a reached application method is native or does not decode;
// when the JVM may run application code the reach does not reach, whose calls and writes
// no round would see (selectionGap, an invokespecial the reach resolves from another
// class than the JVM selects from, outsideInherited); and when the escape gate aborted.

// wpKinds says which whole-program facts a run feeds the engine.
type wpKinds uint8

const (
	wpParams wpKinds = 1 << iota
	wpReturns
	wpFields
)

// wpMaxRounds bounds the rounds; a run that does not settle claims nothing.
const wpMaxRounds = 64

// wpFacts are the facts one round feeds the intraprocedural engine. A nil *wpFacts, or
// an absent entry, is TOP.
type wpFacts struct {
	w *World
	// args holds a method's parameter values by method ID, one per declared parameter.
	args map[int][]intraVal
	// results holds an invoke's value by method ID << 32 | the invoke's offset.
	results map[uint64]intraVal
	// fields holds a field's value.
	fields map[*Field]intraVal
}

func (f *wpFacts) params(m *Method) []intraVal {
	if f == nil || m.ID < 0 {
		return nil
	}
	return f.args[m.ID]
}

func (f *wpFacts) result(m *Method, off int) (intraVal, bool) {
	if f == nil || m.ID < 0 {
		return intraVal{}, false
	}
	v, ok := f.results[uint64(m.ID)<<32|uint64(off)]
	return v, ok
}

func (f *wpFacts) field(ref MemberRef) (intraVal, bool) {
	if f == nil || len(f.fields) == 0 || ref.Class == "" || ref.Class[0] == '[' {
		return intraVal{}, false
	}
	fd := f.w.ResolveField(ref.Class, ref.Name+":"+ref.Desc)
	if fd == nil {
		return intraVal{}, false
	}
	v, ok := f.fields[fd]
	return v, ok
}

// wpSite is one invoke in a reached method.
type wpSite struct {
	i, off  int
	op      uint8
	ref     MemberRef
	targets []*Method
	// unknown says why the target set is not known ("" when it is).
	unknown string
	// resultTop says why the invoke's value is TOP whatever its targets return.
	resultTop string
}

// wpPut is one putfield or putstatic in a reached method.
type wpPut struct {
	i     int
	field *Field // nil: not resolved to an application field
	key   string // name:descriptor
}

// wpProgram is the closed world the facts are computed over.
type wpProgram struct {
	w     *World
	reach *Result
	// off says why the whole engine is off; "" when it runs.
	off string
	// noFields says why every field is TOP; "" when field facts are computed.
	noFields string
	methods  []*Method // reached application methods with code, by ID
	sites    map[int][]wpSite
	puts     map[int][]wpPut
	returns  map[int][]int // the return instructions of a method
	// topParams says why a method's parameters are TOP, by method ID.
	topParams map[int]string
	// topFields says why a field is TOP.
	topFields map[*Field]string
	// topFieldKeys holds the name:descriptor of puts the engine could not resolve.
	topFieldKeys map[string]bool
	stats        map[string]int
	// inst lists the classes the reach instantiated, by name; selCache memoises
	// jdkSelected.
	inst     []*Class
	selCache map[string]string
}

// wpFieldWriter says that a member outside ReflectionAPI and wpJDKReflective can
// write a field.
func wpFieldWriter(ref MemberRef) bool {
	switch ref.Class {
	case "sun/misc/Unsafe", "jdk/internal/misc/Unsafe",
		"java/util/concurrent/atomic/AtomicIntegerFieldUpdater",
		"java/util/concurrent/atomic/AtomicLongFieldUpdater",
		"java/util/concurrent/atomic/AtomicReferenceFieldUpdater":
		return true
	case "java/lang/invoke/MethodHandles$Lookup":
		switch ref.Name {
		case "findSetter", "findStaticSetter", "unreflectSetter", "findVarHandle", "findStaticVarHandle", "unreflectVarHandle":
			return true
		}
	}
	return false
}

// wpJDKReflective says that a JDK member can invoke application methods, instantiate
// application classes, or write application fields by reflection or by name: one in
// reached code turns the engine off.
func wpJDKReflective(ref MemberRef) bool {
	for _, p := range []string{"java/lang/reflect/", "java/lang/invoke/", "java/beans/", "javax/management/", "java/rmi/",
		"javax/naming/", "javax/script/", "java/lang/instrument/", "java/sql/", "java/util/logging/", "sun/", "com/sun/", "jdk/"} {
		if strings.HasPrefix(ref.Class, p) {
			return true
		}
	}
	switch ref.Class {
	case "java/io/ObjectInputStream", "java/io/ObjectOutputStream", "java/util/ServiceLoader", "java/util/ResourceBundle":
		return true
	case "java/lang/Class", "java/lang/ClassLoader":
		return ReflectionAPI[ref.Class][ref.Name] && ref.Name != "forName"
	}
	return false
}

// forNameOf says that the Class.forName at insns[i] takes the constant name of class
// target: the instruction before it is an ldc of that String.
func forNameOf(m *Method, insns []Insn, i int, target string) bool {
	if i == 0 {
		return false
	}
	in := insns[i-1]
	if in.Op != opLdc && in.Op != opLdcW {
		return false
	}
	e := m.Class.entry(in.Index)
	return e.tag == tagString && m.Class.utf(e.a) == strings.ReplaceAll(target, "/", ".")
}

// oddBootstrap says why an invokedynamic or dynamic constant is outside the closed
// world: any bootstrap but LambdaMetafactory and StringConcatFactory ("" for those).
func oddBootstrap(c *Class, index uint16) string {
	e := c.entry(index)
	if (e.tag != tagInvokeDynamic && e.tag != tagDynamic) || int(e.a) >= len(c.bootstraps) {
		return "a dynamic constant or invokedynamic that does not parse"
	}
	if e.tag == tagDynamic {
		return "a dynamic constant (its bootstrap can do anything)"
	}
	owner := c.memberRef(c.entry(c.bootstraps[e.a].Handle).b).Class
	if owner != "java/lang/invoke/LambdaMetafactory" && owner != "java/lang/invoke/StringConcatFactory" {
		return "an invokedynamic with the bootstrap of " + owner
	}
	return ""
}

// newWPProgram builds the closed world for the entry sets of cfg (all of them when sets
// is empty). escapedTop makes every escaped type TOP whatever reached code calls.
func newWPProgram(w *World, cfg *Config, sets []string, escapedTop bool) (*wpProgram, error) {
	if cfg == nil {
		return nil, fmt.Errorf("needs the scopes file")
	}
	if len(sets) == 0 {
		for s := range cfg.EntrySets {
			sets = append(sets, s)
		}
		sort.Strings(sets)
	}
	o := Options{Precision: RTA, Reflect: map[string]string{}, Escape: true}
	for _, r := range cfg.Reflects {
		o.Reflect[r.Caller] = r.Target
	}
	for _, s := range sets {
		refs, ok := cfg.EntrySets[s]
		if !ok {
			return nil, fmt.Errorf("no entry set %s", s)
		}
		for _, ref := range refs {
			m, err := w.MethodByRef(ref)
			if err != nil {
				return nil, fmt.Errorf("entry set %s: %w", s, err)
			}
			o.Entries = append(o.Entries, m)
		}
	}
	p := &wpProgram{w: w, sites: map[int][]wpSite{}, puts: map[int][]wpPut{}, returns: map[int][]int{},
		topParams: map[int]string{}, topFields: map[*Field]string{}, topFieldKeys: map[string]bool{}, stats: map[string]int{}}
	p.reach = Analyse(w, o)
	p.selCache = map[string]string{}
	for _, n := range p.reach.instSorted() {
		p.inst = append(p.inst, w.mustClass(n))
	}
	if e := p.reach.Escape; e == nil || !e.Applied() {
		p.off = "the escape gate did not apply, so the escaped types are not known"
		return p, nil
	}
	for _, m := range w.Methods {
		if !p.reach.Reached[m.ID] {
			continue
		}
		if m.Access&accNative != 0 {
			// JNI code can call any method and write any field.
			p.off = "a reached application method is native: " + m.Key()
			return p, nil
		}
		if len(m.Code) > 0 {
			p.methods = append(p.methods, m)
		}
	}
	if err := p.scanSites(cfg); err != nil {
		return nil, err
	}
	if p.off != "" {
		return p, nil
	}
	p.closedWorld(cfg, o.Entries, escapedTop)
	if p.off != "" {
		return p, nil
	}
	p.explainEdges()
	return p, nil
}

// scanSites decodes every reached method: its invokes with their targets, its puts, its
// returns, and the reflective calls the closed world forbids.
func (p *wpProgram) scanSites(cfg *Config) error {
	w, r := p.w, p.reach
	for _, m := range p.methods {
		insns, err := m.Decode()
		if err != nil {
			p.off = "a reached method does not decode: " + err.Error()
			return nil
		}
		reflective := 0
		for i, in := range insns {
			switch {
			case in.Op >= opIreturn && in.Op < opReturn:
				p.returns[m.ID] = append(p.returns[m.ID], i)
			case in.Op == opPutfield || in.Op == opPutstatic:
				ref := m.Class.memberRef(in.Index)
				put := wpPut{i: i, key: ref.Name + ":" + ref.Desc}
				if ref.Class != "" && ref.Class[0] != '[' {
					if f := w.ResolveField(ref.Class, put.key); f != nil && f.Class.App {
						put.field = f
					}
				}
				if put.field == nil {
					p.topFieldKeys[put.key] = true
				}
				p.puts[m.ID] = append(p.puts[m.ID], put)
			case in.Op == opInvokedyn || (in.Op == opLdc || in.Op == opLdcW) && m.Class.entry(in.Index).tag == tagDynamic:
				if why := oddBootstrap(m.Class, in.Index); why != "" {
					p.off = fmt.Sprintf("%s offset %d: %s", m.Key(), in.Off, why)
					return nil
				}
			case in.Op >= opInvokevirt && in.Op <= opInvokeifc:
				ref := m.Class.memberRef(in.Index)
				if ReflectionAPI[ref.Class][ref.Name] {
					// A reflect line resolves a method, not a site: the engine takes
					// only a method whose one reflective call is Class.forName, which
					// initialises the class the line names and calls nothing else.
					reflective++
					switch {
					case cfg.reflectFor(m.Key()) == nil:
						p.off = fmt.Sprintf("unresolved reflective site in reached code: %s offset %d: %s.%s", m.Key(), in.Off, ref.Class, ref.Name)
					case ref.Class != "java/lang/Class" || ref.Name != "forName" || ref.Desc != "(Ljava/lang/String;)Ljava/lang/Class;":
						p.off = fmt.Sprintf("reached code calls %s.%s%s (%s), which a reflect line does not model", ref.Class, ref.Name, ref.Desc, m.Key())
					case !forNameOf(m, insns, i, cfg.reflectFor(m.Key()).Target):
						p.off = fmt.Sprintf("%s calls Class.forName on something other than the constant name of its reflect line's class", m.Key())
					case reflective > 1:
						p.off = fmt.Sprintf("%s has more than one reflective call, and its reflect line names one class", m.Key())
					}
					if p.off != "" {
						return nil
					}
				}
				if wpJDKReflective(ref) {
					// Such an API can call any method, make any object, or write any
					// field, whatever the escape gate saw.
					p.off = fmt.Sprintf("reached code calls %s.%s (%s), which can invoke or write by reflection", ref.Class, ref.Name, m.Key())
					return nil
				}
				if wpFieldWriter(ref) {
					p.noFields = fmt.Sprintf("reached code calls %s.%s (%s)", ref.Class, ref.Name, m.Key())
				}
				p.sites[m.ID] = append(p.sites[m.ID], p.site(m, i, in, ref, r))
				if p.off != "" {
					return nil
				}
			}
		}
	}
	return nil
}

// site resolves one invoke as the reach did (reach.go, invoke and virtual).
func (p *wpProgram) site(m *Method, i int, in Insn, ref MemberRef, r *Result) wpSite {
	w := p.w
	s := wpSite{i: i, off: in.Off, op: in.Op, ref: ref}
	sig := ref.Name + ":" + ref.Desc
	if ref.Class == "" || ref.Class[0] == '[' {
		// Array methods (clone and Object's): the JDK's, never an application method.
		s.resultTop = "an array receiver"
		return s
	}
	owner := w.mustClass(ref.Class)
	switch in.Op {
	case opInvokestat, opInvokespec:
		if in.Op == opInvokespec && ref.Name != "<init>" && ref.Class != m.Class.Name && ref.Class != m.Class.Super && !owner.IsInterface() {
			// The JVM selects a super call from the direct superclass up; the reach
			// resolves from the named class, so only the direct superclass is the same.
			// The method selected may be one the reach does not reach.
			s.unknown = "invokespecial of a class other than the caller's or its direct superclass"
			s.resultTop = s.unknown
			p.off = fmt.Sprintf("%s offset %d: %s", m.Key(), in.Off, s.unknown)
			return s
		}
		t := w.ResolveMethod(ref.Class, sig)
		switch {
		case t == nil:
			s.unknown = "the method does not resolve"
		case !t.Class.App:
			s.resultTop = "a JDK method"
		case in.Op == opInvokespec && t.IsAbstract():
			s.unknown = "invokespecial of an abstract method"
		default:
			s.targets = []*Method{t}
		}
		if s.unknown != "" {
			s.resultTop = s.unknown
		}
		return s
	}
	if !owner.App {
		// Its application targets are methods a JDK supertype declares, whose
		// parameters are TOP; the signature is made TOP too, in case.
		s.unknown = "a JDK receiver"
		s.resultTop = s.unknown
		return s
	}
	if why := p.selectionGap(ref.Class, sig); why != "" {
		// The JVM may select a method the reach does not reach, whose calls and
		// writes no round sees: making the signature TOP is not enough.
		p.off = fmt.Sprintf("%s offset %d: %s.%s: %s", m.Key(), in.Off, ref.Class, sig, why)
		s.unknown, s.resultTop = why, why
		return s
	}
	v := r.vcalls[ref.Class+" "+sig]
	if v == nil {
		p.off = fmt.Sprintf("%s offset %d: the reach has no record of the virtual call %s.%s", m.Key(), in.Off, ref.Class, sig)
		s.unknown = "the reach has no record of the virtual call"
		s.resultTop = s.unknown
		return s
	}
	s.targets = append([]*Method(nil), v.targets...)
	switch {
	case owner.IsInterface():
		s.resultTop = "an interface receiver"
	case len(s.targets) == 0:
		s.resultTop = "no target"
	default:
		s.resultTop = p.jdkSelected(ref.Class, sig)
	}
	return s
}

// selectionGap says why the target set the reach records for a virtual call may miss
// the method the JVM selects (JVMS 5.4.6) for some object, where World.Select does not
// follow selection: the call resolves to a package-private method that a subclass in
// another package redeclares (that declaration does not override it, so a method between
// the two may be selected), or, for a class the reach instantiated, World.Select picks a
// private method other than the resolved one (a private method overrides nothing, so the
// JVM goes on to a superclass or a default method).
func (p *wpProgram) selectionGap(class, sig string) string {
	key := "gap " + class + " " + sig
	if why, ok := p.selCache[key]; ok {
		return why
	}
	why := ""
	pkgOf := func(n string) string { return n[:strings.LastIndex(n, "/")+1] }
	res := p.w.ResolveMethod(class, sig)
	if res != nil && res.Class.App && res.IsPackagePrivate() && !res.IsStatic() {
		for _, n := range p.w.AppNames {
			c := p.w.Classes[n]
			if c == res.Class || pkgOf(n) == pkgOf(res.Class.Name) || !contains(p.w.Ancestors(c), res.Class.Name) {
				continue
			}
			if o := c.MethodBy[sig]; o != nil && !o.IsStatic() {
				why = "it resolves to a package-private method that " + n + ", in another package, redeclares"
				break
			}
		}
	}
	if why == "" && (res == nil || !res.IsPrivate()) {
		for _, k := range p.inst {
			if !contains(p.w.Ancestors(k), class) {
				continue
			}
			for _, t := range p.w.Select(k, sig) {
				if t.IsPrivate() && t != res {
					why = "for " + k.Name + " the reach selects the private " + t.Key() + ", which overrides nothing"
				}
			}
			if why != "" {
				break
			}
		}
	}
	p.selCache[key] = why
	return why
}

// jdkSelected says why a virtual call on an application class may select a method
// that is not the application's (a JDK superclass's, or none), for some class the
// reach instantiated: then its targets do not hold every method that can run.
func (p *wpProgram) jdkSelected(class, sig string) string {
	key := class + " " + sig
	if why, ok := p.selCache[key]; ok {
		return why
	}
	why := ""
	for _, k := range p.inst {
		if !contains(p.w.Ancestors(k), class) {
			continue
		}
		if k.Lambda {
			why = "a lambda class may be the receiver"
			break
		}
		for _, t := range p.w.Select(k, sig) {
			if !t.Class.App {
				why = "a JDK method may be selected for " + k.Name
			}
		}
		if why != "" {
			break
		}
	}
	p.selCache[key] = why
	return why
}

// closedWorld marks what code outside the program may call or write.
func (p *wpProgram) closedWorld(cfg *Config, entries []*Method, escapedTop bool) {
	w := p.w
	top := func(m *Method, why string) {
		if m.ID < 0 || !m.Class.App {
			return
		}
		if _, ok := p.topParams[m.ID]; !ok {
			p.topParams[m.ID] = why
			p.stats["top_"+strings.SplitN(why, " ", 2)[0]]++
		}
	}
	topSig := func(sig, why string) {
		for _, m := range w.Methods {
			if m.Sig() == sig {
				top(m, why)
			}
		}
	}
	// Types an outside object may have: an entry's class and the application types its
	// descriptor names, with their application ancestors; and every escaped type, with
	// its application ancestors.
	outside := map[string]string{}
	addAncestors := func(name, why string) {
		c := w.mustClass(name)
		if !c.App {
			return
		}
		for _, a := range w.Ancestors(c) {
			if w.mustClass(a).App {
				if _, ok := outside[a]; !ok {
					outside[a] = why
				}
			}
		}
	}
	for _, m := range entries {
		top(m, "entry")
		addAncestors(m.Class.Name, "outside entry class")
		for _, d := range parseDescAll(m.Desc) {
			d = strings.TrimLeft(d, "[")
			if len(d) > 2 && d[0] == 'L' {
				addAncestors(d[1:len(d)-1], "outside entry type")
			}
		}
		if !m.IsStatic() && m.Name != "<init>" {
			for _, o := range w.Methods {
				if o.Sig() == m.Sig() && contains(w.Ancestors(o.Class), m.Class.Name) {
					top(o, "entry override")
				}
			}
		}
	}
	// An escaped object is one JDK code holds. JDK code calls its methods virtually,
	// through signatures a JDK supertype declares (TOP below), and otherwise only by
	// reflection, which application code has to start, and any reached call of a JDK
	// API that reflects turned the engine off: so escaped types are TOP only when the
	// adapter asks for it (escaped=top).
	if escapedTop {
		for t := range p.reach.Escape.Types {
			addAncestors(t, "escaped type")
		}
	}
	for _, n := range w.AppNames {
		c := w.Classes[n]
		if why, ok := outside[n]; ok {
			for _, m := range c.Methods {
				top(m, why)
			}
			for _, f := range c.Fields {
				p.topFields[f] = why
			}
		}
		jdk := map[string]bool{}
		for _, s := range w.JDKSignatures(c) {
			jdk[s] = true
		}
		for _, m := range c.Methods {
			if !m.IsStatic() && jdk[m.Sig()] {
				top(m, "jdk-declared signature")
			}
		}
		if !c.IsInterface() {
			for _, m := range w.Callbacks(c) {
				top(m, "jdk callback")
			}
		}
		for _, f := range c.Fields {
			if f.HasConst {
				p.topFields[f] = "a ConstantValue attribute"
			}
		}
		// Every method handle constant of every class, reached or not.
		for idx, e := range c.cp {
			if e.tag != tagMethodHandle {
				continue
			}
			ref := c.memberRef(e.b)
			sig := ref.Name + ":" + ref.Desc
			if e.a <= refPutStatic {
				for _, k := range w.AppNames {
					for _, f := range w.Classes[k].Fields {
						if f.Name+":"+f.Desc == sig {
							p.topFields[f] = "a field handle"
						}
					}
				}
				continue
			}
			topSig(sig, fmt.Sprintf("handle constant #%d of %s", idx, n))
		}
	}
	for _, rd := range cfg.Reflects {
		if m, err := w.MethodByRef(rd.Caller); err == nil {
			top(m, "reflect caller")
		}
		if c, ok := w.Classes[rd.Target]; ok && c.App {
			for _, m := range c.Methods {
				top(m, "reflect target")
			}
		}
	}
	for _, id := range p.reach.roots {
		top(w.Methods[id], "root")
	}
	// An outside object may override a method of a type it may have, so a virtual
	// call on such a receiver may run code outside the program.
	for _, m := range p.methods {
		ss := p.sites[m.ID]
		for i := range ss {
			if ss[i].op != opInvokestat && ss[i].op != opInvokespec && ss[i].resultTop == "" {
				if _, ok := outside[ss[i].ref.Class]; ok {
					ss[i].resultTop = "a receiver an outside object may have"
				}
			}
		}
	}
	p.outsideInherited(outside)
	for _, m := range p.methods {
		for _, s := range p.sites[m.ID] {
			if s.unknown != "" {
				p.stats["sites_unknown"]++
				topSig(s.ref.Name+":"+s.ref.Desc, "unknown site: "+s.unknown)
			}
		}
	}
}

// outsideInherited turns the engine off when an outside object may run application code
// the reach does not reach: a harness class may extend a non-final outside class, or
// implement an outside interface, and inherit its methods, which then run when application code calls them on the harness
// object, or when the JDK calls them back, without any instantiation the reach saw. Their
// parameters are TOP, but their own calls and writes would be in no round.
func (p *wpProgram) outsideInherited(outside map[string]string) {
	w := p.w
	byClass := map[string][]string{} // receiver class: the signatures reached code calls on it
	for _, m := range p.methods {
		for _, s := range p.sites[m.ID] {
			if s.op != opInvokestat && s.op != opInvokespec && s.ref.Class != "" && s.ref.Class[0] != '[' {
				byClass[s.ref.Class] = append(byClass[s.ref.Class], s.ref.Name+":"+s.ref.Desc)
			}
		}
	}
	for _, n := range w.AppNames {
		k := w.Classes[n]
		if _, ok := outside[n]; !ok || k.Access&accFinal != 0 {
			continue
		}
		var runs []*Method
		for _, a := range w.Ancestors(k) {
			for _, sig := range byClass[a] {
				runs = append(runs, w.Select(k, sig)...)
			}
		}
		runs = append(runs, w.Callbacks(k)...)
		for _, t := range runs {
			if t.Class.App && t.ID >= 0 && !p.reach.Reached[t.ID] {
				p.off = fmt.Sprintf("a harness subclass of the outside class %s would run %s, which the reach does not reach", n, t.Key())
				return
			}
		}
	}
}

// explainEdges makes TOP every reached method with a reach edge into it that no
// enumerated call site explains: a callback, a lambda, a handle, a string
// concatenation, or anything else this engine does not model as a call.
func (p *wpProgram) explainEdges() {
	explained := map[uint64]bool{}
	for _, m := range p.methods {
		for _, s := range p.sites[m.ID] {
			for _, t := range s.targets {
				explained[uint64(m.ID)<<32|uint64(t.ID)] = true
			}
		}
	}
	for from, tos := range p.reach.edges {
		for _, to := range tos {
			if explained[uint64(from)<<32|uint64(to)] {
				continue
			}
			if _, ok := p.topParams[to]; !ok {
				p.topParams[to] = "an edge no call site explains"
				p.stats["top_edge"]++
			}
		}
	}
}

// narrowTo is a value stored into, or returned as, a slot of descriptor d: the JVM may
// narrow an int to the slot's type, so a value outside the type's range is any int.
func narrowTo(v intraVal, d string) intraVal {
	v.origin = -1
	if v.kind != avInt {
		return v
	}
	var lo, hi int64
	switch d[0] {
	case 'Z':
		lo, hi = 0, 1
	case 'B':
		lo, hi = -128, 127
	case 'C':
		lo, hi = 0, 65535
	case 'S':
		lo, hi = -32768, 32767
	default:
		return v
	}
	if v.lo < lo || v.hi > hi {
		return avIntTop()
	}
	return v
}

// defaultValue is the value of a field before any write: zero, null, or other.
func defaultValue(d string) intraVal {
	v, _ := descValue(d)
	switch v.kind {
	case avInt:
		v.lo, v.hi = 0, 0
	case avRef:
		v.nul = nulNull
	}
	return v
}

// wpOutcome is one run of the engine with some kinds of facts, at its fixed point.
type wpOutcome struct {
	kinds  wpKinds
	facts  *wpFacts
	rounds int
	// off says why the run claims nothing; "" when it settled.
	off string
	// results holds the final analysis of each method keep selected, by method ID;
	// failed lists the methods whose analysis failed.
	results map[int]*wpKept
	failed  map[int]string
	known   map[string]int
}

// wpKept is what a run keeps of one method's final analysis: its decisions and the arms
// it calls dead.
type wpKept struct {
	r    *intraMethod // in and plain dropped
	dead []intraArm
}

// wpBaseFacts are the intraprocedural facts every whole-program run uses, and the
// decisions it may take: ints and nullness, refined on branch edges, and dereferences.
func wpBaseFacts(inter *wpFacts) *intraFacts {
	return &intraFacts{ints: true, refine: true, nulls: true, deref: true, nullRefine: true, inter: inter, allow: wpAllow}
}

// wpAllow decides int and reference conditionals: never jumping always, always jumping
// where the operands are pure pushes the rewrite can turn into nops.
func wpAllow(m *Method, insns []Insn, i int) (never, always bool) {
	switch op := insns[i].Op; {
	case op >= opIfeq && op <= opIfAcmpne, op == opIfnull, op == opIfnonnull:
		return true, canMakeJump(m, insns, i)
	}
	return false, false
}

// run computes the facts of kinds to their fixed point; keep says which methods' final
// analyses to keep.
func (p *wpProgram) run(kinds wpKinds, keep func(*Method) bool) *wpOutcome {
	out := &wpOutcome{kinds: kinds, results: map[int]*wpKept{}, failed: map[int]string{}, known: map[string]int{}}
	if p.off != "" {
		out.off = p.off
		return out
	}
	facts := &wpFacts{w: p.w, args: map[int][]intraVal{}, results: map[uint64]intraVal{}, fields: map[*Field]intraVal{}}
	failedTop := map[int]bool{} // callees of a failed analysis, TOP from then on
	failedFields := map[*Field]bool{}
	for round := 1; ; round++ {
		if round > wpMaxRounds {
			out.off = fmt.Sprintf("no fixed point after %d rounds", wpMaxRounds)
			return out
		}
		var inter *wpFacts
		if kinds != 0 {
			inter = facts
		}
		f := wpBaseFacts(inter)
		args := map[int][]intraVal{}
		rets := map[int]intraVal{}
		retTop := map[int]bool{}
		puts := map[*Field]intraVal{}
		results := map[int]*wpKept{}
		out.failed = map[int]string{}
		for _, m := range p.methods {
			r, err := intraAnalyse(m, f)
			if err != nil {
				out.failed[m.ID] = err.Error()
				for _, s := range p.sites[m.ID] {
					for _, t := range s.targets {
						failedTop[t.ID] = true
					}
				}
				for _, pt := range p.puts[m.ID] {
					if pt.field != nil {
						failedFields[pt.field] = true
					}
				}
				retTop[m.ID] = true
				continue
			}
			if keep(m) {
				results[m.ID] = &wpKept{r: &intraMethod{m: m, insns: r.insns, decided: r.decided}, dead: r.deadArms()}
			}
			if kinds&wpParams != 0 {
				for _, s := range p.sites[m.ID] {
					in := r.in[s.i]
					if in == nil || len(s.targets) == 0 {
						continue
					}
					desc, _ := parseDesc(s.ref.Desc)
					if len(in.stack) < len(desc) {
						// A live call whose arguments are not on the stack: its
						// targets' parameters are not known, rather than this call
						// left out of the join.
						for _, t := range s.targets {
							failedTop[t.ID] = true
						}
						continue
					}
					vals := in.stack[len(in.stack)-len(desc):]
					for _, t := range s.targets {
						if _, ok := p.topParams[t.ID]; ok || failedTop[t.ID] {
							continue
						}
						tdesc, _ := parseDesc(t.Desc)
						if len(tdesc) != len(vals) {
							failedTop[t.ID] = true
							continue
						}
						cur, seen := args[t.ID]
						if !seen {
							cur = make([]intraVal, len(vals))
							for k, v := range vals {
								cur[k] = narrowTo(v, tdesc[k])
							}
						} else {
							for k, v := range vals {
								cur[k] = cur[k].join(narrowTo(v, tdesc[k]))
							}
						}
						args[t.ID] = cur
					}
				}
			}
			if kinds&wpReturns != 0 {
				_, ret := parseDesc(m.Desc)
				for _, i := range p.returns[m.ID] {
					in := r.in[i]
					if in == nil {
						continue
					}
					if len(in.stack) == 0 {
						// A live return with no value on the stack: the method's
						// value is not known, rather than this return left out.
						retTop[m.ID] = true
						continue
					}
					v := narrowTo(in.stack[len(in.stack)-1], ret)
					if cur, ok := rets[m.ID]; ok {
						v = cur.join(v)
					}
					rets[m.ID] = v
				}
			}
			if kinds&wpFields != 0 && p.noFields == "" {
				for _, pt := range p.puts[m.ID] {
					in := r.in[pt.i]
					if in == nil || pt.field == nil {
						continue
					}
					if len(in.stack) == 0 {
						// A live put with no value on the stack: the field is not
						// known, rather than this write left out.
						failedFields[pt.field] = true
						continue
					}
					v := narrowTo(in.stack[len(in.stack)-1], pt.field.Desc)
					if cur, ok := puts[pt.field]; ok {
						v = cur.join(v)
					}
					puts[pt.field] = v
				}
			}
		}
		next := &wpFacts{w: p.w, args: map[int][]intraVal{}, results: map[uint64]intraVal{}, fields: map[*Field]intraVal{}}
		for id, vals := range args {
			if failedTop[id] {
				continue
			}
			next.args[id] = vals
		}
		if kinds&wpReturns != 0 {
			for _, m := range p.methods {
				for _, s := range p.sites[m.ID] {
					if s.unknown != "" || s.resultTop != "" || len(s.targets) == 0 {
						continue
					}
					var v intraVal
					ok := true
					for k, t := range s.targets {
						rv, has := rets[t.ID]
						if !has || retTop[t.ID] {
							ok = false
							break
						}
						if k == 0 {
							v = rv
						} else {
							v = v.join(rv)
						}
					}
					if ok {
						next.results[uint64(m.ID)<<32|uint64(s.off)] = v
					}
				}
			}
		}
		if kinds&wpFields != 0 && p.noFields == "" {
			for _, n := range p.w.AppNames {
				for _, fd := range p.w.Classes[n].Fields {
					if _, ok := p.topFields[fd]; ok || failedFields[fd] || p.topFieldKeys[fd.Name+":"+fd.Desc] {
						continue
					}
					v := defaultValue(fd.Desc)
					if pv, ok := puts[fd]; ok {
						v = v.join(pv)
					}
					next.fields[fd] = v
				}
			}
		}
		same := wpSameFacts(facts, next)
		facts = next
		if same {
			out.facts, out.rounds, out.results = facts, round, results
			out.known["params"] = len(facts.args)
			out.known["results"] = len(facts.results)
			out.known["fields"] = len(facts.fields)
			return out
		}
	}
}

// wpSameFacts says that two rounds have the same facts.
func wpSameFacts(a, b *wpFacts) bool {
	if len(a.args) != len(b.args) || len(a.results) != len(b.results) || len(a.fields) != len(b.fields) {
		return false
	}
	for k, v := range a.args {
		w, ok := b.args[k]
		if !ok || len(v) != len(w) {
			return false
		}
		for i := range v {
			if v[i] != w[i] {
				return false
			}
		}
	}
	for k, v := range a.results {
		if w, ok := b.results[k]; !ok || v != w {
			return false
		}
	}
	for k, v := range a.fields {
		if w, ok := b.fields[k]; !ok || v != w {
			return false
		}
	}
	return true
}

// finallyBound is the offset from which a method may hold copies of a finally block:
// the first instruction a catch-any handler covers or starts at (javac puts every copy
// in or after the try block it ends). JaCoCo merges the copies, so an arm of one is no
// unit of its own; the whole-program adapters claim no arm at or after the bound.
func finallyBound(m *Method) int {
	bound := len(m.Code)
	for _, h := range m.Handlers {
		if h.Catch == "" {
			bound = min(bound, h.Start, h.Target)
		}
	}
	return bound
}

// wpShared is the engine's memo for one configuration of one world: the closed world
// and every run made on it.
type wpShared struct {
	// cfg is the scopes file the memo key names by address; holding it keeps the
	// address from being reused by another scopes file while the world lives.
	cfg      *Config
	prog     *wpProgram
	err      error
	outcomes map[wpKinds]*wpOutcome
}

// wpAdapter runs the engine with kinds and claims, in the methods of packages=, the
// arms it calls dead that the run with only prev does not, and rewrites the conditionals
// it decides that that run does not. Each whole-program adapter adds one kind of fact
// to the one before it (prev is 0 for the first, which is then measured against the
// intraprocedural facts alone), so no two of them claim the same arm or patch the same
// conditional, and none claims what the intraprocedural engine decides on its own.
func wpAdapter(w *World, d *AdapterDef, kinds, prev wpKinds) (*AdapterMatch, error) {
	pkgs := splitList(d.Args["packages"])
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("needs packages=<prefix,...>")
	}
	if d.Config == nil {
		return nil, fmt.Errorf("needs the scopes file it was declared in")
	}
	sets := splitList(d.Args["entries"])
	escapedTop := false
	switch d.Args["escaped"] {
	case "":
	case "top":
		escapedTop = true
	default:
		return nil, fmt.Errorf("escaped=%s: want top or nothing", d.Args["escaped"])
	}
	inPkg := func(m *Method) bool {
		for _, p := range pkgs {
			if strings.HasPrefix(m.Class.Name, p) {
				return true
			}
		}
		return false
	}
	key := fmt.Sprintf("%p|%s|%s|%v", d.Config, strings.Join(sets, ","), strings.Join(pkgs, ","), escapedTop)
	if w.wholeprog == nil {
		w.wholeprog = map[string]*wpShared{}
	}
	sh := w.wholeprog[key]
	if sh == nil {
		sh = &wpShared{cfg: d.Config, outcomes: map[wpKinds]*wpOutcome{}}
		sh.prog, sh.err = newWPProgram(w, d.Config, sets, escapedTop)
		w.wholeprog[key] = sh
	}
	if sh.err != nil {
		return nil, sh.err
	}
	p := sh.prog
	outcome := func(k wpKinds) *wpOutcome {
		o := sh.outcomes[k]
		if o == nil {
			o = p.run(k, inPkg)
			sh.outcomes[k] = o
		}
		return o
	}
	failed := func(why string) (*AdapterMatch, error) {
		return &AdapterMatch{Status: adapterPreconditionFailed, Reason: why, SkipUnitless: true}, nil
	}
	if p.off != "" {
		return failed("the closed world does not hold: " + p.off)
	}
	if kinds&wpFields != 0 && p.noFields != "" {
		return failed("field writes outside the bytecode are possible: " + p.noFields)
	}
	cur, base := outcome(kinds), outcome(prev)
	if cur.off != "" {
		return failed(cur.off)
	}
	if base.off != "" {
		return failed("the run it is measured against: " + base.off)
	}
	out := &AdapterMatch{Status: adapterApplied, SkipUnitless: true}
	proof := map[string]int{"rounds": cur.rounds, "methods_reached": len(p.methods), "methods_failed": len(cur.failed),
		"params_known": cur.known["params"], "results_known": cur.known["results"], "fields_known": cur.known["fields"],
		"params_top": len(p.topParams), "conditionals_never_jump": 0, "conditionals_always_jump": 0, "arms_decided": 0, "arms_unreached": 0}
	for k, v := range p.stats {
		proof[k] = v
	}
	type armKey struct {
		ordinal, arm int
		pos          bool
	}
	ids := make([]int, 0, len(cur.results))
	for id := range cur.results {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var rewrite []*intraMethod
	for _, id := range ids {
		c, b := cur.results[id], base.results[id]
		if b == nil {
			continue
		}
		m := c.r.m
		before := map[armKey]bool{}
		for _, a := range b.dead {
			before[armKey{a.ordinal, a.arm, a.pos}] = true
		}
		bound := finallyBound(m)
		var arms []intraArm
		for _, a := range c.dead {
			if !before[armKey{a.ordinal, a.arm, a.pos}] && c.r.insns[a.ordinal].Off < bound {
				arms = append(arms, a)
			}
		}
		if len(arms) == 0 {
			continue
		}
		mine := &intraMethod{m: m, insns: c.r.insns, decided: map[int]int{}}
		for i, dd := range c.r.decided {
			if bd, ok := b.r.decided[i]; ok && bd == dd {
				continue
			}
			mine.decided[i] = dd
			in := c.r.insns[i]
			kind := "never-jumps"
			if dd == 1 {
				kind = "always-jumps"
				proof["conditionals_always_jump"]++
			} else {
				proof["conditionals_never_jump"]++
			}
			out.Sites++
			out.Detail = append(out.Detail, fmt.Sprintf("site\t%s\t%d\t%d\t%s", m.Key(), i, m.LineAt(in.Off), kind))
		}
		if len(mine.decided) == 0 {
			// Only a decision removes code, so a newly dead arm is owed to one.
			return nil, fmt.Errorf("%s: arms newly dead with no new decision", m.Key())
		}
		rewrite = append(rewrite, mine)
		for _, a := range arms {
			proof["arms_"+a.why]++
			u := AdapterUnit{Method: a.m, Ordinal: a.ordinal, Arm: a.arm, Position: a.pos}
			out.Dead = append(out.Dead, u)
			out.Units = append(out.Units, u)
			out.Detail = append(out.Detail, fmt.Sprintf("dead\t%s\t%d\t%d\t%d\t%s", a.m.Key(), a.ordinal, a.arm, a.m.LineAt(c.r.insns[a.ordinal].Off), a.why))
		}
	}
	sort.Strings(out.Detail)
	out.Proof = proof
	if len(out.Units) == 0 {
		out.Status, out.Reason = adapterNoMatch, "no conditional is newly decided"
		return out, nil
	}
	rw, err := intraRewrite(rewrite, &intraFacts{})
	if err != nil {
		return nil, err
	}
	out.Rewrite = rw
	return out, nil
}
