// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

// The redundant-int-retest adapter (docs/adapters/redundant-int-retest.md).
//
// A two-way int conditional (ifeq..ifle, if_icmpeq..if_icmple) that the int facts of the
// engine (intra.go) decide on every path: int constants and the ranges the JVM itself
// guarantees, with the tested local narrowed on each edge of an earlier conditional until
// a store or iinc to it. Every parameter, return value, field and array load is any int,
// and switches are never decided. A conditional that always jumps is decided only where
// its operands are pure pushes the rewrite can turn into nops.

func matchRedundantIntRetest(w *World, d *AdapterDef) (*AdapterMatch, error) {
	f := &intraFacts{ints: true, refine: true, allow: retestAllow}
	return intraAdapter(w, d, f)
}

// retestAllow decides int conditionals only.
func retestAllow(m *Method, insns []Insn, i int) (never, always bool) {
	if op := insns[i].Op; op < opIfeq || op > opIfIcmple {
		return false, false
	}
	return true, canMakeJump(m, insns, i)
}
