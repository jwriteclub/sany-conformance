// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// The binary carries its own Go sources, so that `staticreach srchash` can say
// which sources it was built from. scripts/coverage computes the same digest over
// the checkout (provenance "staticreach_src") and refuses to count with a binary
// built from other sources.
//
//go:embed *.go
var ownSources embed.FS

// srcHash is the sha256 of "<sha256 of file>  <name>\n" for every non-test .go
// file of the package, in name order.
func srcHash() (string, error) {
	ents, err := ownSources.ReadDir(".")
	if err != nil {
		return "", err
	}
	var names []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		data, err := ownSources.ReadFile(n)
		if err != nil {
			return "", err
		}
		h := sha256.Sum256(data)
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h[:]), n)
	}
	h := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(h[:]), nil
}
