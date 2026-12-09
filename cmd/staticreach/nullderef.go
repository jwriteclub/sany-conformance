// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

// The null-after-deref adapter (docs/adapters/null-after-deref.md).
//
// A null test (ifnull, ifnonnull, or if_acmpeq/if_acmpne of a null against a non-null
// value) that the nullness facts of the engine (intra.go) decide on every path: a
// reference is non-null after an instruction that dereferenced it completed normally,
// or when it comes from an allocation, a String/Class/MethodType/MethodHandle constant,
// `this`, a caught exception, a string concatenation or lambda, or StringBuilder and
// StringBuffer append and toString; aconst_null is null. Ints are not tracked. Only a
// test that never jumps is decided, so the rewrite is always pop (pop2) and two nops.

func matchNullAfterDeref(w *World, d *AdapterDef) (*AdapterMatch, error) {
	f := &intraFacts{nulls: true, deref: true, allow: nullAllow}
	return intraAdapter(w, d, f)
}

// nullAllow decides reference tests, and only that they never jump.
func nullAllow(m *Method, insns []Insn, i int) (never, always bool) {
	switch insns[i].Op {
	case opIfnull, opIfnonnull, opIfAcmpeq, opIfAcmpne:
		return true, false
	}
	return false, false
}
