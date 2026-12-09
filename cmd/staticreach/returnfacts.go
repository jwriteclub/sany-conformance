// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

// The return-facts adapter (docs/adapters/return-facts.md).
//
// A conditional the whole-program engine (wholeprog.go) decides once each invoke
// carries the join of the values every target can return, on top of the parameter
// facts, and that the parameter facts alone do not decide.

func matchReturnFacts(w *World, d *AdapterDef) (*AdapterMatch, error) {
	return wpAdapter(w, d, wpParams|wpReturns, wpParams)
}
