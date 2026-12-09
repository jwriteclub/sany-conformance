// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

// The field-facts adapter (docs/adapters/field-facts.md).
//
// A conditional the whole-program engine (wholeprog.go) decides once each field
// carries its initial value joined with every value reached code writes into it, on top
// of the parameter and return facts, and that those alone do not decide.

func matchFieldFacts(w *World, d *AdapterDef) (*AdapterMatch, error) {
	return wpAdapter(w, d, wpParams|wpReturns|wpFields, wpParams|wpReturns)
}
