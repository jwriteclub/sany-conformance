// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

// The param-facts adapter (docs/adapters/param-facts.md).
//
// A conditional the whole-program engine (wholeprog.go) decides once each method's
// parameters carry the join of the arguments at every live call site of the closed
// world, and that the intraprocedural facts alone do not decide.

func matchParamFacts(w *World, d *AdapterDef) (*AdapterMatch, error) {
	return wpAdapter(w, d, wpParams, 0)
}
