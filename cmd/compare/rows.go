// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jwriteclub/prudence"
)

// The -rows mode is the engine of implementations/prudence/adapter.py
// (docs/implementations.md). It reads cases as JSON lines on stdin, one
// {"id", "dir", "root", "timeout"} object each, checks each with RunPrudence's code and
// writes, for each case, a line {"start": id} when it begins and then the case's row in
// the docs/implementations.md schema plus "wall_s". Nothing is compared with SANY here:
// the row is prudence's answer, with its FIRST error in prudence's own order (not sorted).
//
// After a Check is abandoned (it ignored its deadline and still runs), no new case is
// started; the cases already started finish and the process exits with rowsRestart, so
// that the caller can start a fresh process for the cases it has no row for.

// rowsRestart is the exit status that asks the caller to start a new process.
const rowsRestart = 3

// rowMessageMax is the longest message a row carries, in characters.
const rowMessageMax = 500

type rowCase struct {
	ID      string  `json:"id"`
	Dir     string  `json:"dir"`
	Root    string  `json:"root"`
	Timeout float64 `json:"timeout"`
}

// implRow is one row of docs/implementations.md, with the wall time. A nil pointer is null.
type implRow struct {
	ID            string   `json:"id"`
	Status        string   `json:"status"`
	Verdict       *string  `json:"verdict"`
	ExitCodes     *int     `json:"exit_error_codes"`
	FirstPosition *string  `json:"first_position"`
	Message       *string  `json:"message"`
	WallS         *float64 `json:"wall_s,omitempty"`
}

var (
	reImportedIn = regexp.MustCompile(`imported in module (\S+?)\.?$`)
	reValidate   = regexp.MustCompile(`validate the specification for (\S+)`)
)

// runRows is the -rows mode. It returns the process exit status.
func runRows(in io.Reader, out io.Writer, stage string, jobs int) int {
	if jobs < 1 {
		jobs = 1
	}
	var mu sync.Mutex
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	emit := func(v any) error {
		mu.Lock()
		defer mu.Unlock()
		return enc.Encode(v)
	}
	var failed error
	fail := func(err error) {
		mu.Lock()
		if failed == nil {
			failed = err
		}
		mu.Unlock()
	}
	work := make(chan rowCase)
	var wg sync.WaitGroup
	for i := 0; i < jobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range work {
				// The scanner may have handed this case over before a Check was
				// abandoned. Leave it without a row: the restarted process runs it.
				if abandonedChecks.Load() > 0 {
					continue
				}
				if err := emit(map[string]string{"start": c.ID}); err != nil {
					fail(err)
					continue
				}
				r, err := rowFor(c, stage)
				if err != nil {
					fail(err)
					continue
				}
				if err := emit(r); err != nil {
					fail(err)
				}
			}
		}()
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	restart := false
	for sc.Scan() {
		if abandonedChecks.Load() > 0 {
			restart = true
			break
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var c rowCase
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			fail(fmt.Errorf("case line %q: %v", line, err))
			break
		}
		if c.ID == "" || c.Dir == "" || c.Root == "" || c.Timeout <= 0 {
			fail(fmt.Errorf("case line %q: id, dir, root and a positive timeout are required", line))
			break
		}
		work <- c
	}
	close(work)
	wg.Wait()
	if err := sc.Err(); err != nil {
		fail(err)
	}
	if failed != nil {
		fmt.Fprintln(os.Stderr, "compare: rows: "+failed.Error())
		return 2
	}
	if restart || abandonedChecks.Load() > 0 {
		fmt.Fprintf(os.Stderr, "compare: rows: %d Check calls were abandoned; stopping for a restart\n", abandonedChecks.Load())
		return rowsRestart
	}
	return 0
}

// rowFor checks one case and puts prudence's answer in a row. The root file is found
// first, as SANY's command line finds it (lookupRoot): when it is missing, the row is
// SANY's answer for that, rootNotFoundRow, and prudence is not called.
func rowFor(c rowCase, stage string) (implRow, error) {
	visits, err := acquisitionByID(c.ID, c.Root)
	if err != nil {
		return implRow{}, err
	}
	timeout := time.Duration(c.Timeout * float64(time.Second))
	start := time.Now()
	var r implRow
	look, err := lookupRoot(c.Dir, c.Root)
	switch {
	case err != nil:
		r = implRow{Status: "crash", Message: cutMessage(err.Error())}
	case look.Unmodelled != "":
		r = implRow{Status: "crash", Message: cutMessage(look.Unmodelled)}
	case !look.Found:
		r = rootNotFoundRow(look.NotFound)
	default:
		n, first := runPrudence(c.Dir, look.File, stage, timeout, visits)
		r = rowFromNorm(n, first, look.File)
	}
	wall := time.Since(start).Seconds()
	r.ID = c.ID
	r.WallS = &wall
	return r, nil
}

// rootNotFoundRow is SANY's answer when the root file is missing (SANY.java:768-769 at
// 5073dc5, see rootfile.go): a reject at stage start with exit 255 and no position,
// which the oracle records as first_position ":0:0" (expected/oracle.jsonl,
// E-a879262c2364), and SANY's message.
func rootNotFoundRow(msg string) implRow {
	verdict, exit, pos := "reject", 255, ":0:0"
	return implRow{Status: "ok", Verdict: &verdict, ExitCodes: &exit, FirstPosition: &pos, Message: cutMessage(msg)}
}

// acquisitionByID is the case's Options.MaxAcquisitionVisits from acquisitionOverrides,
// matched by id (the -rows input carries no set name); an entry whose root differs is
// an error, as in applyAcquisitionOverrides.
func acquisitionByID(id, root string) (int, error) {
	for _, o := range acquisitionOverrides {
		if o.ID != id {
			continue
		}
		if o.Root != root {
			return 0, fmt.Errorf("acquisition override %s/%s names root %s, the case has %s", o.Set, o.ID, o.Root, root)
		}
		return o.Visits, nil
	}
	return 0, nil
}

// rowFromNorm maps a prudence answer to a row:
//
//	ok                                     status ok, accept, exit 0
//	semantic-error                         status ok, reject, exit 4 (255 when exitCode says so)
//	parse-error, missing-module, cycle     status ok, reject, exit 255
//	crash, timeout                         that status, the note as message
//	incomplete                             status no-answer (prudence has not decided)
//
// The position and message are the first error's, in prudence's order.
func rowFromNorm(n Norm, first *firstError, root string) implRow {
	str := func(s string) *string { return &s }
	num := func(i int) *int { return &i }
	switch n.Class {
	case ClassOK:
		return implRow{Status: "ok", Verdict: str("accept"), ExitCodes: num(0)}
	case ClassSemantic, ClassParse, ClassMissing, ClassCycle:
		if first == nil {
			return implRow{Status: "crash", Message: str("prudence reported class " + n.Class + " with no error diagnostic")}
		}
		return implRow{Status: "ok", Verdict: str("reject"), ExitCodes: num(exitCode(n.Class, first.All, first.Aborted)),
			FirstPosition: str(firstPosition(first, root)), Message: cutMessage(first.Diag.Msg)}
	case ClassTimeout:
		return implRow{Status: "timeout", Message: cutMessage(n.Note)}
	case ClassIncomp:
		return implRow{Status: "no-answer", Message: cutMessage("prudence incomplete: " + n.Note)}
	case ClassCrash:
		return implRow{Status: "crash", Message: cutMessage(n.Note)}
	}
	return implRow{Status: "crash", Message: str("unknown prudence class " + n.Class)}
}

// fatalCodes are the module-loading errors SANY reports while parsing, before any semantic
// analysis (cannot find source file, file name differs from module name, circular
// dependency): its -error-codes exit for them is 255 though prudence's Phase is semantic.
var fatalCodes = map[string]bool{"semantic/4220": true, "semantic/4221": true, "semantic/4222": true}

// fatalLoading reports whether a diagnostic is a module-loading error for which SANY's
// -error-codes exit is 255 though prudence's Phase is semantic: a fatalCodes code, or the
// PlusCal validation failure (4003, "An unexpected problem was encountered attempting to
// validate the specification for M").
func fatalLoading(d prudence.Diagnostic) bool {
	return fatalCodes[d.Code] || (d.Code == "semantic/4003" && reValidate.MatchString(d.Message))
}

// exitCode is SANY's -error-codes exit for a reject: 255 for a parse error, a missing
// module or a cycle; for a semantic error, 255 when SANY threw during semantic processing
// (aborted, prudence's Result.Aborted: SANY prints "Fatal errors in semantic processing")
// or a module-loading error is among the diagnostics (fatalLoading), else 4. Neither the
// code nor the text of a diagnostic says whether SANY threw: the same 4003 is thrown in
// one place and only reported in another (E-64f3fd08d44d's "Could not find module C"
// exits 255, E-3c90c1b83ace's "Module C does not have a context." exits 4).
func exitCode(class string, all []prudence.Diagnostic, aborted bool) int {
	if class != ClassSemantic || aborted {
		return 255
	}
	for _, d := range all {
		if fatalLoading(d) {
			return 255
		}
	}
	return 4
}

// noPosition reports whether prudence gives a semantic diagnostic no source position: an
// empty span at the start of the root path and no unit (prudence api.go, Request).
func noPosition(d prudence.Diagnostic) bool {
	return d.Phase != prudence.LevelLexical && d.Phase != prudence.LevelSyntax && d.Unit == nil &&
		d.Span.Start == d.Span.End && d.Span.Start.ByteOffset == 0
}

var (
	reOpenComment = regexp.MustCompile(`Lexical \{error: EOF reached, possibly open comment starting around line (\d+)`)
	reResidual    = regexp.MustCompile(`Residual stack trace follows:`)
)

const parseErrorHeader = "***Parse Error***"

// messagePosition reads a parse error's position from its text as scripts/verify
// first_position reads SANY's: in the "***Parse Error***" block (cut at "Residual stack
// trace follows:") the "Encountered ... at line L, column C", else the first "line L,
// col C"; elsewhere "Lexical error at line L, column C", the open-comment error (line
// only, column 0) and the fairness error; the earliest one wins. A message with the
// header and no position is 0:0, as SANY then names only the module. ok is false when
// the message is not in SANY's form at all.
func messagePosition(msg string) (line, col int, ok bool) {
	best := -1
	consider := func(at int, l, c string) {
		if best >= 0 && at > best {
			return
		}
		best = at
		line, _ = strconv.Atoi(l)
		col, _ = strconv.Atoi(c)
	}
	h := strings.Index(msg, parseErrorHeader)
	if h >= 0 {
		at := h + len(parseErrorHeader)
		block := msg[at:]
		if r := reResidual.FindStringIndex(block); r != nil {
			block = block[:r[0]]
		}
		rx := reEncountered
		if !rx.MatchString(block) {
			rx = reAnyPos
		}
		if m := rx.FindStringSubmatchIndex(block); m != nil {
			consider(at+m[0], block[m[2]:m[3]], block[m[4]:m[5]])
		}
	}
	if m := reLexical.FindStringSubmatchIndex(msg); m != nil {
		consider(m[0], msg[m[2]:m[3]], msg[m[4]:m[5]])
	}
	if m := reOpenComment.FindStringSubmatchIndex(msg); m != nil {
		consider(m[0], msg[m[2]:m[3]], "0")
	}
	if m := reFairness.FindStringSubmatchIndex(msg); m != nil {
		consider(m[0], msg[m[2]:m[3]], msg[m[4]:m[5]])
	}
	if best >= 0 {
		return line, col, true
	}
	return 0, 0, h >= 0
}

// firstPosition is module:line:col of the first error in SANY's convention
// (scripts/verify first_position), decided by that error alone:
//   - a missing module (4220) is "<importing module>:0:0", as SANY's "In module M";
//   - a file whose name differs from its module (4221) and a cycle (4222) are ":0:0",
//     SANY's "Unknown location";
//   - the PlusCal validation failure (4003) is "<M>:0:0", as SANY's "In module M";
//   - prudence's own module-acquisition errors ("module/..."): as 4220, or ":0:0" for a
//     cycle;
//   - a parse error is named for the module SANY "could not parse": the unit prudence
//     reports (Diagnostic.Unit) when the error is in a module SANY's monolith extractor
//     took from the root text, else the file's name without .tla; it is at the position
//     its SANY-form message gives (messagePosition), else where projectDiag puts it
//     (the unit's own line and column when there is a unit);
//   - any other error prudence gives no position is ":0:0";
//   - any other error is "<module>:line:col" as projectDiag puts it, with the file's
//     module when projectDiag finds no module header around the line.
func firstPosition(f *firstError, root string) string {
	d, code := f.Diag, f.Raw.Code
	msg := strings.TrimSpace(f.Raw.Message)
	importer := func() string {
		if m := reImportedIn.FindStringSubmatch(msg); m != nil {
			return m[1] + ":0:0"
		}
		return moduleOfFile(f.Raw.Path, root) + ":0:0"
	}
	switch {
	case code == "semantic/4220":
		return importer()
	case code == "semantic/4221" || code == "semantic/4222":
		return ":0:0"
	case code == "semantic/4003" && reValidate.MatchString(msg):
		return reValidate.FindStringSubmatch(msg)[1] + ":0:0"
	case strings.HasPrefix(code, "module/") && strings.Contains(code, "cycl"):
		return ":0:0"
	case strings.HasPrefix(code, "module/") && strings.Contains(code, "not-found"):
		return importer()
	case f.Raw.Phase == prudence.LevelLexical || f.Raw.Phase == prudence.LevelSyntax:
		mod := moduleOfFile(f.Raw.Path, root)
		if d.Unit {
			mod = strings.ReplaceAll(d.Module, ":", "_")
		}
		line, col := d.Line, d.Col
		if l, c, ok := messagePosition(msg); ok {
			line, col = l, c
		}
		return fmt.Sprintf("%s:%d:%d", mod, nonNeg(line), nonNeg(col))
	case noPosition(f.Raw):
		return ":0:0"
	}
	mod := d.Module
	if mod == "" {
		mod = moduleOfFile(f.Raw.Path, root)
	}
	return fmt.Sprintf("%s:%d:%d", strings.ReplaceAll(mod, ":", "_"), nonNeg(d.Line), nonNeg(d.Col))
}

// moduleOfFile is the module name SANY expects in a file: its base name without .tla.
func moduleOfFile(path, root string) string {
	if path == "" {
		path = root
	}
	return strings.ReplaceAll(strings.TrimSuffix(filepath.Base(path), ".tla"), ":", "_")
}

func nonNeg(i int) int {
	if i < 0 {
		return 0
	}
	return i
}

// cutMessage trims a message to rowMessageMax characters; "" is null.
func cutMessage(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if r := []rune(s); len(r) > rowMessageMax {
		s = string(r[:rowMessageMax])
	}
	return &s
}
