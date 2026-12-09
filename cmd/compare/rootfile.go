// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The driver stands in for SANY's command line, which finds the root file before any
// parsing; prudence never opens a file (its Request.Path is a label). At tlaplus
// 5073dc5 (SANY v1.8.0):
//
//   - SANY.java:732-734 (tla2sany/drivers) builds a SpecObj from the command-line name
//     and checks that FileUtil.createNamedInputStream(name, resolver) is not null;
//     parse then reads the root through SpecObj.findOrCreateParsedUnit
//     (modanalyzer/SpecObj.java:240-262), which makes the same call (:260, with no
//     root stream yet, so no monolith fallback).
//   - FileUtil.java:367-377 (util): a name that ends in ".tla", in any letter case,
//     loses those four characters, and the file looked for is name + ".tla". So
//     "Root.txt" is looked for as "Root.txt.tla" and "Root.TLA" as "Root.tla".
//     SimpleFilenameToStream.resolve (:254-287) repeats the rule.
//   - SimpleFilenameToStream.locate (:164-188) looks for that file in the user
//     directory (the case directory: the oracle runs SANY there) and then among the
//     standard modules in the jar (classpath:/tla2sany/StandardModules, classpath:/).
//     FilesystemResourceLocator.locate takes any path that Files.exists.
//   - If the file is not found, SANY.java:768-769 prints "Cannot find the specified
//     file <name>." with the name as given and exits with SanyExitCode.ERROR (-1, process exit 255):
//     stage start, no position.
//
// Verified with the v1.8.0 jar: root Root.txt with only Root.txt in the directory
// prints "Cannot find the specified file Root.txt." and exits 255; with a Root.txt.tla
// beside it, SANY parses Root.txt.tla; root Root.TLA or Root reads Root.tla.

// sanyRootFile is the file SANY reads for the command-line root name: the name without
// a final ".tla" in any letter case, plus ".tla".
func sanyRootFile(root string) string {
	name := root
	if strings.HasSuffix(strings.ToLower(name), ".tla") {
		name = name[:len(name)-len(".tla")]
	}
	return name + ".tla"
}

// sanyLibraryFiles are the .tla files in the v1.8.0 jar that SimpleFilenameToStream's
// standard-library locator would find for a root missing from the case directory:
// tla2sany/StandardModules/*.tla by base name, and the two .tla files at other paths
// that classpath:/ reaches by their full path.
var sanyLibraryFiles = map[string]bool{
	"Bags.tla": true, "FiniteSets.tla": true, "Integers.tla": true, "Json.tla": true, "Naturals.tla": true,
	"Randomization.tla": true, "RealTime.tla": true, "Reals.tla": true, "Sequences.tla": true, "TLC.tla": true,
	"TLCExt.tla": true, "Toolbox.tla": true, "_CBORTrace.tla": true, "_DotTrace.tla": true, "_JsonTrace.tla": true,
	"_Possible.tla": true, "_TLAPlusCounterExample.tla": true, "_TLCActionTrace.tla": true, "_TLCTESpec.tla": true,
	"_TLCTrace.tla": true, "_TLCTracePlain.tla": true,
	"tlc2/util/BufferedRandomAccessFile.tla": true, "tlc2/value/impl/SubsetValue.tla": true,
}

// rootLookup is the outcome of SANY's root-file lookup in a case directory.
type rootLookup struct {
	// File is the file to read as the root, relative to the case directory, when
	// Found; prudence gets it as Request.Path.
	File  string
	Found bool
	// NotFound is SANY's message when the file is missing: the case is a reject
	// with no position and exit 255, and prudence is not called.
	NotFound string
	// Unmodelled is set when SANY would read the root from its own jar, which the
	// driver cannot reproduce; the case is then a crash with this note.
	Unmodelled string
}

// lookupRoot does SANY's root-file lookup for root in caseDir. An error other than
// a missing file (permission, I/O) is returned as is.
func lookupRoot(caseDir, root string) (rootLookup, error) {
	file := sanyRootFile(root)
	_, err := os.Stat(filepath.Join(caseDir, file))
	switch {
	case err == nil:
		return rootLookup{File: file, Found: true}, nil
	case !errors.Is(err, os.ErrNotExist):
		return rootLookup{}, err
	case sanyLibraryFiles[file]:
		return rootLookup{Unmodelled: "driver: SANY would read the root " + file + " from its jar, which the driver does not model"}, nil
	}
	return rootLookup{NotFound: "Cannot find the specified file " + root + "."}, nil
}
