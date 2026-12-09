// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jwriteclub/prudence"
)

// The -rows mode end to end on fake cases: one start line and one row per case, with the
// row's fields mapped from prudence's answer.
func TestRowsMode(t *testing.T) {
	dir := t.TempDir()
	write := func(id, name, text string) string {
		d := filepath.Join(dir, id)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	cases := []rowCase{
		{ID: "accept", Dir: write("accept", "A.tla", "---- MODULE A ----\nx == 1\n====\n"), Root: "A.tla", Timeout: 60},
		{ID: "semantic", Dir: write("semantic", "S.tla", "---- MODULE S ----\nx == Nope\n====\n"), Root: "S.tla", Timeout: 60},
		{ID: "missing", Dir: write("missing", "M.tla", "---- MODULE M ----\nEXTENDS NoSuchModule\n====\n"), Root: "M.tla", Timeout: 60},
		{ID: "parse", Dir: write("parse", "P.tla", "---- MODULE P ----\nx == == 1\n====\n"), Root: "P.tla", Timeout: 60},
	}
	var in bytes.Buffer
	for _, c := range cases {
		b, _ := json.Marshal(c)
		in.Write(append(b, '\n'))
	}
	var out bytes.Buffer
	if rc := runRows(&in, &out, "", 2); rc != 0 {
		t.Fatalf("runRows exited %d", rc)
	}
	starts := map[string]bool{}
	rows := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		if s, ok := m["start"]; ok {
			starts[s.(string)] = true
			continue
		}
		rows[m["id"].(string)] = m
	}
	if len(starts) != len(cases) || len(rows) != len(cases) {
		t.Fatalf("%d start lines and %d rows for %d cases:\n%s", len(starts), len(rows), len(cases), out.String())
	}
	want := map[string][3]any{ // verdict, exit_error_codes, first_position
		"accept":   {"accept", 0.0, nil},
		"semantic": {"reject", 4.0, "S:2:6"},
		"missing":  {"reject", 255.0, "M:0:0"},
		"parse":    {"reject", 255.0, "P:2:6"},
	}
	for id, w := range want {
		r := rows[id]
		if r["status"] != "ok" || r["verdict"] != w[0] || r["exit_error_codes"] != w[1] || r["first_position"] != w[2] {
			t.Errorf("%s: got %v, want verdict %v, class %v, position %v", id, r, w[0], w[1], w[2])
		}
		keys := []string{"id", "status", "verdict", "exit_error_codes", "first_position", "message", "wall_s"}
		if len(r) != len(keys) {
			t.Errorf("%s: keys %v, want %v", id, r, keys)
		}
	}
}

// A bad case line stops the run with status 2.
func TestRowsModeBadInput(t *testing.T) {
	var out bytes.Buffer
	if rc := runRows(strings.NewReader("{\"id\":\"x\"}\n"), &out, "", 1); rc != 2 {
		t.Errorf("runRows exited %d on a case with no dir, want 2", rc)
	}
}

func TestMessagePosition(t *testing.T) {
	for _, tc := range []struct {
		msg       string
		line, col int
		ok        bool
	}{
		{"***Parse Error***\nWas expecting \"====\"\nEncountered \"x\" at line 2, column 1 and token \"----\"\n", 2, 1, true},
		// No column in the block: SANY names only the module; the residual trace does not count.
		{"***Parse Error***\nForm {a \\in b : c \\in d }, at line 3, is not allowed\n\nResidual stack trace follows:\nSome { } form starting at line 3, column 7.\n", 0, 0, true},
		{"Lexical {error: EOF reached, possibly open comment starting around line 7", 7, 0, true},
		{"Lexical error at line 4, column 9.  Encountered: \"`\"", 4, 9, true},
		{"Unknown operator: `x'.", 0, 0, false},
	} {
		l, c, ok := messagePosition(tc.msg)
		if l != tc.line || c != tc.col || ok != tc.ok {
			t.Errorf("messagePosition(%q) = %d, %d, %v; want %d, %d, %v", tc.msg, l, c, ok, tc.line, tc.col, tc.ok)
		}
	}
}

func TestFirstPositionConventions(t *testing.T) {
	sem := func(code, msg string, off int) *firstError {
		d := prudence.Diagnostic{Phase: prudence.LevelSemantic, Severity: prudence.SeverityError, Code: code, Message: msg, Path: "Root.tla",
			Span: prudence.Span{Start: prudence.Position{ByteOffset: off}, End: prudence.Position{ByteOffset: off + 1}}}
		if off == 0 {
			d.Span = prudence.Span{}
		}
		return &firstError{Diag: Diag{Module: "Root", Line: 5, Col: 3, Msg: msg}, Raw: d, All: []prudence.Diagnostic{d}}
	}
	for _, tc := range []struct {
		name    string
		f       *firstError
		aborted bool // prudence's Result.Aborted
		pos     string
		exit    int
	}{
		{"missing module", sem("semantic/4220", "Cannot find source file for module Gone imported in module Mid.", 0), false, "Mid:0:0", 255},
		{"name differs", sem("semantic/4221", "File name 'Root' does not match the name 'Other' of the top level module it contains.", 0), false, ":0:0", 255},
		{"cycle", sem("semantic/4222", "Circular dependency among .tla files", 0), false, ":0:0", 255},
		{"pluscal", sem("semantic/4003", "An unexpected problem was encountered attempting to validate the specification for Root", 0), false, "Root:0:0", 255},
		// SANY threw (Result.Aborted): 255 whatever the text says.
		{"thrown internal error", sem("semantic/4003", "Internal error: Unexpected selector.", 40), true, "Root:5:3", 255},
		{"thrown Internal Error", sem("semantic/4003", "Internal Error: Found unexpected node kind after FindingOpName", 40), true, "Root:5:3", 255},
		{"thrown missing module", sem("semantic/4003", "Could not find module C", 40), true, "Root:5:3", 255},
		// Not thrown: the text alone no longer decides (E-3c90c1b83ace's 4003 exits 4).
		{"reported internal error", sem("semantic/4003", "Internal error: Unexpected selector.", 40), false, "Root:5:3", 4},
		{"reported no context", sem("semantic/4003", "Module C does not have a context.", 40), false, "Root:5:3", 4},
		{"other 4003", sem("semantic/4003", "Unexpected token found.", 40), false, "Root:5:3", 4},
		{"no position", sem("semantic/4200", "Unknown operator: `x'.", 0), false, ":0:0", 4},
		{"positioned", sem("semantic/4200", "Unknown operator: `x'.", 40), false, "Root:5:3", 4},
	} {
		tc.f.Aborted = tc.aborted
		if got := firstPosition(tc.f, "Root.tla"); got != tc.pos {
			t.Errorf("%s: position %s, want %s", tc.name, got, tc.pos)
		}
		if got := exitCode(ClassSemantic, tc.f.All, tc.f.Aborted); got != tc.exit {
			t.Errorf("%s: exit %d, want %d", tc.name, got, tc.exit)
		}
		r := rowFromNorm(Norm{Class: ClassSemantic}, tc.f, "Root.tla")
		if r.ExitCodes == nil || *r.ExitCodes != tc.exit {
			t.Errorf("%s: row %+v, want exit %d", tc.name, r, tc.exit)
		}
	}
	// Every non-semantic reject is 255, aborted or not.
	for _, class := range []string{ClassParse, ClassMissing, ClassCycle} {
		if exitCode(class, nil, false) != 255 || exitCode(class, nil, true) != 255 {
			t.Errorf("%s: not 255", class)
		}
	}
}

// A lexical or syntax error with a Diagnostic.Unit (a module SANY's monolith extractor
// took from the root text) is named for that unit, at the position its SANY-form message
// gives, else at the unit's own line and column; without a Unit, for the file.
func TestFirstPositionParseUnit(t *testing.T) {
	const msg = "***Parse Error***\nWas expecting \"==== or more Module body\"\nEncountered \"<EOF>\" at line 4, column 5 and token \"====\"\n"
	raw := prudence.Diagnostic{Phase: prudence.LevelSyntax, Severity: prudence.SeverityError, Code: "syntax/x", Message: msg, Path: "Root.tla"}
	for _, tc := range []struct {
		name string
		diag Diag
		msg  string
		want string
	}{
		{"unit, message position", Diag{Module: "Etl2", Line: 4, Col: 5, Unit: true}, msg, "Etl2:4:5"},
		{"unit, no message position", Diag{Module: "Etl2", Line: 3, Col: 7, Unit: true}, "Something odd", "Etl2:3:7"},
		{"no unit", Diag{Line: 9, Col: 5}, msg, "Root:4:5"},
	} {
		r := raw
		r.Message = tc.msg
		if got := firstPosition(&firstError{Diag: tc.diag, Raw: r, All: []prudence.Diagnostic{r}}, "Root.tla"); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestRowFromNormStatuses(t *testing.T) {
	for _, tc := range []struct {
		class, status string
	}{
		{ClassCrash, "crash"}, {ClassTimeout, "timeout"}, {ClassIncomp, "no-answer"},
	} {
		r := rowFromNorm(Norm{Class: tc.class, Note: strings.Repeat("é", 600)}, nil, "A.tla")
		if r.Status != tc.status || r.Verdict != nil || r.ExitCodes != nil || r.FirstPosition != nil {
			t.Errorf("%s: %+v", tc.class, r)
		}
		if r.Message == nil || len([]rune(*r.Message)) != rowMessageMax {
			t.Errorf("%s: message not cut to %d characters", tc.class, rowMessageMax)
		}
	}
}

// The TE override is found by id, and a stale root is an error.
func TestAcquisitionByID(t *testing.T) {
	if v, err := acquisitionByID("B-test-model-bug156-te-9a905e", "TE.tla"); err != nil || v != 3000000 {
		t.Errorf("TE: %d, %v", v, err)
	}
	if _, err := acquisitionByID("B-test-model-bug156-te-9a905e", "Other.tla"); err == nil {
		t.Error("a different root is not refused")
	}
	if v, err := acquisitionByID("A-perr-001", "Test.tla"); err != nil || v != 0 {
		t.Errorf("ordinary case: %d, %v", v, err)
	}
}

// The four cases the poller scored as disagreements for prudence v0.2.0, and a control,
// agree with expected/oracle.jsonl on the logical tier and in compare mode with real
// prudence: E-5ff90b9a8b1b and E-64f3fd08d44d (SANY throws in semantic processing,
// Result.Aborted, exit 255), E-3c90c1b83ace (the same 4003 code reported, not thrown,
// exit 4), U-80476a74a4e6 (a parse error in a monolith-extracted unit, Diagnostic.Unit)
// and E-a879262c2364 (a missing root file, the driver's lookup).
func TestPollerDisagreementsAgree(t *testing.T) {
	repo := filepath.Join("..", "..")
	want := map[string]bool{"E-5ff90b9a8b1b": true, "E-64f3fd08d44d": true, "E-3c90c1b83ace": true, "U-80476a74a4e6": true, "E-a879262c2364": true}
	ids := filepath.Join(t.TempDir(), "ids.txt")
	var list []string
	for id := range want {
		list = append(list, id)
	}
	if err := os.WriteFile(ids, []byte(strings.Join(list, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases, _, err := loadCases(repo, "", 0, true, ids)
	if err != nil || len(cases) != len(want) {
		t.Fatalf("loadCases: %v, %d cases", err, len(cases))
	}
	oracle := map[string]implRow{}
	b, err := os.ReadFile(filepath.Join(repo, "expected", "oracle.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var o implRow
		if err := json.Unmarshal([]byte(line), &o); err != nil {
			t.Fatal(err)
		}
		if want[o.ID] {
			oracle[o.ID] = o
		}
	}
	show := func(p *string) string {
		if p == nil {
			return "null"
		}
		return *p
	}
	showInt := func(p *int) string {
		if p == nil {
			return "null"
		}
		return strconv.Itoa(*p)
	}
	for _, c := range cases {
		o := oracle[c.ID]
		r, err := rowFor(rowCase{ID: c.ID, Dir: c.Dir, Root: c.Root, Timeout: 120}, "")
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != "ok" || r.Verdict == nil || o.Verdict == nil || *r.Verdict != *o.Verdict ||
			r.ExitCodes == nil || o.ExitCodes == nil || *r.ExitCodes != *o.ExitCodes || show(r.FirstPosition) != show(o.FirstPosition) {
			t.Errorf("%s: row %s %s %s %s (%s), oracle %s %s %s", c.ID, r.Status, show(r.Verdict), showInt(r.ExitCodes), show(r.FirstPosition), show(r.Message),
				show(o.Verdict), showInt(o.ExitCodes), show(o.FirstPosition))
		}
		pru := RunPrudence(c.Dir, c.Root, "", 2*time.Minute, 0)
		if res, k, _ := Compare(NormalizeSany(c.Stdout), pru); res != "match" {
			t.Errorf("%s: compare %s %s\nSANY: %s\nprudence: %s", c.ID, res, k, Show(NormalizeSany(c.Stdout)), Show(pru))
		}
	}
}
