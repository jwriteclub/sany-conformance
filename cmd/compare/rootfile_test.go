// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// SANY's root name rule (FileUtil.java:367-377): a final ".tla" in any letter case is
// dropped, then ".tla" is appended.
func TestSanyRootFile(t *testing.T) {
	for root, want := range map[string]string{
		"Root.tla":          "Root.tla",
		"Root.txt":          "Root.txt.tla",
		"Root.TLA":          "Root.tla",
		"Root.Tla":          "Root.tla",
		"Root":              "Root.tla",
		"Root.tla.tla":      "Root.tla.tla",
		"m/--unknown--.tla": "m/--unknown--.tla",
		"sub/Root.txt":      "sub/Root.txt.tla",
		".tla":              ".tla",
	} {
		if got := sanyRootFile(root); got != want {
			t.Errorf("sanyRootFile(%q) = %q, want %q", root, got, want)
		}
	}
}

func TestLookupRoot(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("---- MODULE X ----\n====\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Root.txt")
	write("Other.tla")
	for _, tc := range []struct {
		root string
		want rootLookup
	}{
		{"Root.txt", rootLookup{NotFound: "Cannot find the specified file Root.txt."}},
		{"Other.tla", rootLookup{File: "Other.tla", Found: true}},
		{"Other.TLA", rootLookup{File: "Other.tla", Found: true}},
		{"Other", rootLookup{File: "Other.tla", Found: true}},
		{"Gone.tla", rootLookup{NotFound: "Cannot find the specified file Gone.tla."}},
		{"Naturals", rootLookup{Unmodelled: "driver: SANY would read the root Naturals.tla from its jar, which the driver does not model"}},
		{"TLC.tla", rootLookup{Unmodelled: "driver: SANY would read the root TLC.tla from its jar, which the driver does not model"}},
	} {
		got, err := lookupRoot(dir, tc.root)
		if err != nil || got != tc.want {
			t.Errorf("lookupRoot(%q) = %+v, %v; want %+v", tc.root, got, err, tc.want)
		}
	}
	// A file beside it with SANY's name is the root, and the case directory comes first.
	write("Root.txt.tla")
	write("Naturals.tla")
	for root, file := range map[string]string{"Root.txt": "Root.txt.tla", "Naturals": "Naturals.tla"} {
		if got, err := lookupRoot(dir, root); err != nil || got != (rootLookup{File: file, Found: true}) {
			t.Errorf("lookupRoot(%q) with %s present = %+v, %v", root, file, got, err)
		}
	}
}

// The v1.8.0 output for E-a879262c2364 (the oracle's stdout, banner as recorded).
const rootNotFoundStdout = "\n****** SANY2 Version 2.2 created 08 July 2020\n\nCannot find the specified file Root.txt.\n"

func TestNormalizeSanyRootNotFound(t *testing.T) {
	got := NormalizeSany(rootNotFoundStdout)
	want := Norm{Class: ClassMissing, Diags: []Diag{{Msg: "Cannot find the specified file Root.txt."}}}
	if got.Class != want.Class || len(got.Diags) != 1 || got.Diags[0] != want.Diags[0] {
		t.Errorf("NormalizeSany = %+v, want %+v", got, want)
	}
	// Not the rule: the sentence inside a line, or an output where SANY parsed a file.
	for name, out := range map[string]string{
		"inside a line": "\n****** SANY2\n\nParse: Cannot find the specified file Root.txt.\n",
		"after parsing": "\n****** SANY2\n\nParsing file /c/Root.tla\nCannot find the specified file Root.txt.\n",
		"no full stop":  "\n****** SANY2\n\nCannot find the specified file Root.txt\n",
	} {
		if _, ok := rootNotFound(out); ok {
			t.Errorf("%s: rootNotFound fired on %q", name, out)
		}
	}
	// Against prudence: the driver's answer matches; an accept, another class or other
	// text does not.
	pru := Norm{Class: ClassMissing, Diags: []Diag{{Msg: "Cannot find the specified file Root.txt."}}, Note: noteRootNotFound}
	if r, k, _ := Compare(got, pru); r != "match" {
		t.Errorf("driver's answer: %s %s, want match", r, k)
	}
	for name, p := range map[string]Norm{
		"accept":     {Class: ClassOK, Completion: "complete"},
		"parse":      {Class: ClassParse, Diags: []Diag{{Line: 1, Col: 1, Msg: "x"}}},
		"other text": {Class: ClassMissing, Diags: []Diag{{Msg: "Cannot find the specified file Root.tla."}}},
	} {
		if r, _, _ := Compare(got, p); r != "mismatch" {
			t.Errorf("%s: %s, want mismatch", name, r)
		}
	}
}

// The rule fires on exactly one recorded SANY output in the corpus, E-a879262c2364's,
// in the manifests and in expected/oracle.jsonl alike.
func TestRootNotFoundCorpus(t *testing.T) {
	repo := filepath.Join("..", "..")
	cases, _, err := loadCases(repo, "", 0, true, "")
	if err != nil {
		t.Fatal(err)
	}
	var hits []string
	for _, c := range cases {
		if _, ok := rootNotFound(c.Stdout); ok {
			hits = append(hits, c.ID)
		}
		if c.ID != "E-a879262c2364" && strings.Contains(c.Stdout, "Cannot find the specified file") {
			t.Errorf("%s: the phrase appears in a recorded output the rule should not need", c.ID)
		}
	}
	if len(hits) != 1 || hits[0] != "E-a879262c2364" {
		t.Errorf("manifests: rule fires on %v, want [E-a879262c2364]", hits)
	}
	f, err := os.Open(filepath.Join(repo, "expected", "oracle.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<30)
	hits = nil
	for sc.Scan() {
		var row struct {
			ID     string `json:"id"`
			Stdout string `json:"stdout"`
		}
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		if _, ok := rootNotFound(row.Stdout); ok {
			hits = append(hits, row.ID)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0] != "E-a879262c2364" {
		t.Errorf("oracle: rule fires on %v, want [E-a879262c2364]", hits)
	}
}

// E-a879262c2364 end to end: compare mode matches recorded SANY without calling
// prudence, and the -rows row is the oracle's (reject, 255, ":0:0").
func TestRootNotFoundCase(t *testing.T) {
	c := recordedCase(t, "model-hunt", "E-a879262c2364")
	pru := RunPrudence(c.Dir, c.Root, "", time.Minute, 0)
	if pru.Class != ClassMissing || pru.Note != noteRootNotFound {
		t.Errorf("prudence side: %s", Show(pru))
	}
	if r, k, _ := Compare(NormalizeSany(c.Stdout), pru); r != "match" {
		t.Errorf("compare: %s %s\nSANY: %s\nprudence: %s", r, k, Show(NormalizeSany(c.Stdout)), Show(pru))
	}
	r, err := rowFor(rowCase{ID: c.ID, Dir: c.Dir, Root: c.Root, Timeout: 60}, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "ok" || *r.Verdict != "reject" || *r.ExitCodes != 255 || *r.FirstPosition != ":0:0" ||
		*r.Message != "Cannot find the specified file Root.txt." {
		t.Errorf("row %+v", r)
	}

	// With SANY's file beside it, that file is the root and prudence checks it.
	dir := t.TempDir()
	text, err := os.ReadFile(filepath.Join(c.Dir, c.Root))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Root.txt", "Root.txt.tla"} {
		if err := os.WriteFile(filepath.Join(dir, name), text, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pru = RunPrudence(dir, "Root.txt", "", time.Minute, 0)
	sany := NormalizeSany(rootTxtTlaStdout)
	if r, k, _ := Compare(sany, pru); r != "match" || pru.Note == noteRootNotFound {
		t.Errorf("Root.txt.tla present: %s %s\nSANY: %s\nprudence: %s", r, k, Show(sany), Show(pru))
	}
	r, err = rowFor(rowCase{ID: c.ID, Dir: dir, Root: "Root.txt", Timeout: 60}, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "ok" || *r.Verdict != "reject" || *r.ExitCodes != 255 || *r.FirstPosition != ":0:0" {
		t.Errorf("Root.txt.tla present: row %+v", r)
	}
}

// SANY v1.8.0 on root Root.txt with E-a879262c2364's text in Root.txt.tla beside it
// (probed with the jar: java -cp tla2tools.jar tla2sany.SANY -error-codes Root.txt,
// exit 255; the directory in the "Parsing file" line is shortened).
const rootTxtTlaStdout = `
****** SANY2 Version 2.2 created 08 July 2020

Parsing file /case/Root.txt.tla

Fatal errors while parsing TLA+ spec in file Root.txt

Unknown location

File name 'Root.txt' does not match the name 'Root' of the top level module it contains.
*** Errors: 1

Unknown location

File name 'Root.txt' does not match the name 'Root' of the top level module it contains.



`
