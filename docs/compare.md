<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Comparing and verifying

This page covers comparing another implementation with SANY's recorded output, and checking that a SANY build still gives it.

## Compare an implementation

To score an implementation against the output this checkout records, use `scripts/impl`. It builds the implementation from a checkout, runs it over every case through a small adapter, and scores the answers. That is what runs every hour, and [implementations.md](implementations.md#running-locally) shows how to run it yourself.

`scripts/compare.sh` is the older, fixed comparison. Its report shows every error on both sides. It runs each case through prudence (`prudence.Check`) at the commit in `cmd/compare/prudence.pin` (v0.2.1, from December 2026), compares the answer with SANY's recorded output, and writes a report. It needs Go and a clean prudence checkout at that commit. Set `PRUDENCE_DIR` if the checkout is not at `../prudence`. The script refuses any other prudence commit, and a checkout with local changes. Nothing is downloaded.

That prudence predates v1.8.0, so on `main` every case where v1.8.0 changed SANY's output shows as a mismatch. To compare with the `dc6a944` output the November numbers used, check out `release/2026.11.02.164701`.

```sh
scripts/compare.sh --set tlaplus-syntax-corpus --limit 100                    # 100 cases from one set
scripts/compare.sh --jobs 4                                                   # every case in sets/ (5,779)
scripts/compare.sh --deep-cuts --jobs 4                                       # sets/ and deep-cuts/ (9,549)
scripts/compare.sh --java --jar .work/jars/v1.8.0/tla2tools.jar --limit 20    # run stock SANY again too
```

By default the SANY side is the output recorded in each `manifest.jsonl`. With `--java --jar J`, the script runs stock SANY again (`java -cp J tla2sany.SANY <root>`) in a private copy of each case. `scripts/setup release` fetches the v1.8.0 release asset, which has the same class digest as the source build `main` was recorded from, and `--javabin` picks the `java` binary. The other options:

| option | what it does |
|---|---|
| `--set NAME` | one set |
| `--limit N` | the first N cases of each set, in manifest order (not a random sample) |
| `--ids FILE` | only the case ids in FILE, one per line |
| `--stage S` | `syntax` or `semantic`; the default is prudence's full check, semantic and level |
| `--jobs N`, `--out DIR` (default `compare-out`), `--pull` | parallelism, output directory, and git pull first |
| `--timeout DUR` | per-case timeout for each side (default `300s`) |
| `--info` | keep prudence's non-error diagnostics, such as the reason it stopped, in `results.jsonl` |
| `--no-3d` | turn normalization rule 3d off, so a nested-module error stays where rule 3c puts it |

The [November prudence numbers](results-prudence.md#november-2026-prudence-b801ed2-against-dc6a944) use `--no-3d`; the hourly ones on that page do not.

The script exits nonzero only when the harness itself fails. Cases that differ do not change the exit status.

`cmd/compare` is written for prudence. The calls into prudence, and the conversion of its answers into the form the scorer compares, are in `cmd/compare/prudence.go`; another implementation would need its own version of that file. Its tests need a prudence checkout joined to it through a `go.work` (as `implementations/prudence/build.sh` makes one), so CI does not run them. Run them locally with `GOWORK` pointing at such a file.

### The November run

These are November figures, kept for history. The [November prudence numbers](results-prudence.md#november-2026-prudence-b801ed2-against-dc6a944) compare with the `dc6a944` recording on the 9,453 cases of the November corpus, which `main` carried then. The pipeline's first recording of `dc6a944` (`oracle/2026.11.02.164701-dc6a944/r1`) is identical to it in canonical form, and `release/2026.11.02.164701` carries the same build on the current corpus. I ran the compare binary directly with these flags; this command does the same:

```sh
scripts/compare.sh --deep-cuts --jobs 32 --timeout 120s --info --no-3d
```

## Reading the report

`compare.sh` writes two files to `--out`:

- `report.md`: what was compared, a summary table per set, then each mismatch with both sides.
- `results.jsonl`: one row per case, with both sides as the scorer saw them, prudence's completion and level, and the result.

Each case gets one result:

| result | meaning |
|---|---|
| match | same class (accepted, parse error, semantic error, missing module, module cycle), same number of errors, and each error has the same line, column, module and message text |
| match (order-normalised) | a match except that a 4332 "declares extra parameter(s)" list names the same parameters in a different order (rule 8). Counted on its own, never as a match |
| mismatch | anything else. The kind says how: `class`, `position` (same class, different places) or `text` (same places, different words) |
| prudence incomplete | prudence stopped before deciding, and SANY did not reject the case at parsing |
| oracle unavailable | SANY crashed on the case, so there is no verdict to compare with. Never scored as a match |
| errors, timeouts | prudence returned an error, or ran out of time |
| false complete | a separate count: prudence says it finished and found no error, but SANY reported one |

Only what SANY's plain output shows is compared: accept or reject, the stage, and each error's module, line, column and text. The report's header lists every normalization, and that list is complete. In short:

1. SANY's parse output is split into one error per record its parser logged.
2. SANY reprints its accumulated semantic errors after each module; repeats are dropped. Warnings are not compared.
3. Prudence's positions are converted to SANY's: line numbering per module, tab stops of eight, columns in UTF-16 units, and the module SANY would name (rules 3a to 3e).
   - Rule 3c puts a semantic error in the innermost module that contains it, numbered the way SANY numbers it: from the top of the file for the first top-level module, from its own header for a later one. A nested module counts as its top-level ancestor, in name and in line numbering.
   - Rule 3d makes prudence's copies line up with SANY's for nested modules reached by `EXTENDS` or `INSTANCE`. SANY prints an error inside such a module N twice, once in the enclosing module (3c numbering) and once "of module N" with lines counted from N's header. Prudence reports both copies at the same place, so the second copy is moved into N's numbering. If that is ambiguous (a duplicated or unclosed module, deeper nesting, three or more copies), nothing moves and the case carries a note saying why.
4. Runs of whitespace in a message become one space.
5. A SANY error with no position (a missing module, for example) is matched by its text. SANY's `Cannot find the specified file X.` for a missing root file is such an error, of class `missing-module`. Prudence never opens a file, so `cmd/compare` finds the root as SANY's command line does (the name plus `.tla` unless it ends in `.tla`) and, when that file is missing, gives SANY's answer without calling prudence.
6. A SANY crash is `oracle-unavailable`.
7. Nothing else is changed, apart from rule 8.
8. The one exception: SANY prints the names in a 4332 extra-parameter list by iterating a `HashSet`, so their order is arbitrary. Two such lists with the same distinct names in a different order count as match (order-normalised).

**Not compared:** the syntax tree, the semantic graph and UIDs, error and warning codes, end positions, and anything on stderr. A match means the two agree on accept or reject, and on where the errors are and what they say. It does not mean their internal structures agree.

`cmd/compare/overrides.go` holds a recorded table that can raise prudence's module-acquisition visit budget for a named case. It has one entry: TE.tla (`tlaplus-test-models/B-test-model-bug156-te-9a905e`) at 3,000,000. That case is scored normally, and its row and a report footnote show the value.

The scoring rule itself is `Compare` in `cmd/compare/compare.go`. Its doc comment states the rule in full.

## How to verify

`scripts/verify` runs a `tla2tools.jar` over every case and compares its output with the recorded output. You need Python 3.8 or later, a JVM and the jar. `verify` itself needs no network and no other tool; `scripts/setup` needs network once, to fetch or build the jars.

```sh
scripts/setup release      # once, needs network: v1.7.4 and v1.8.0, checked against pinned hashes
scripts/setup reference    # once, needs network, git and Ant: builds tlaplus at dc6a944, the corpus's first reference
scripts/verify --jar .work/jars/v1.8.0/tla2tools.jar --java /path/to/java --jobs 4
scripts/verify --jar J --sets sets/tla-project            # one part of the tree
scripts/verify --jar J --only '^A-err-'                   # by id
scripts/verify --jar J --show A-err-e4200                 # one case, both sides
scripts/verify --jar J --report mismatches.tsv            # every difference
```

It prints matches and mismatches per set and exits 1 on any mismatch. A mismatch is a difference from the recorded output, not necessarily a bug. The report says when a case is already known to depend on platform, flags, stack size or charset.

Use the jar of the version the checkout records: on `main` that is v1.8.0, and `dc6a944` differs from it on 111 cases. To check a build against another version's output, check out that version's tag first (see [versions.md](versions.md)).

`verify` does not apply the rubric's JVM flags or environment; the recorder does. These results are from November, against the `dc6a944` recording on the 9,453 cases of the November corpus:

- From a fresh clone on the reference machine: 9,453 match, 0 mismatch.
- On macOS arm64 (APFS): 9,452 match. The one mismatch is `D-5ac9249fe910`, which differs on any case-insensitive file system (see [The stock check](reference.md#the-stock-check)).
- A full run took about 12 minutes at 24 jobs on a loaded 40-thread Xeon, and about 14 minutes at one job without `-error-codes` on an M-series laptop.

A build of `dc6a944` from source gives the same class files as the recorded jar, but not the same SHA-256: only `META-INF/MANIFEST.MF` differs, by build date (checked). So the pipeline names a jar by its class digest (`scripts/classdigest`). The v1.8.0 release asset has the same class digest as the pipeline's source build of `5073dc5`. The digest covers `tla2sany/` and `util/` but not `pcal/`, so the same digest does not guarantee the same output ([versions.md](versions.md#what-is-recorded)).

For a jar without `-error-codes`, `verify` reads the verdict from the text alone. For every jar that has the switch, the recorder checks that the text agrees with the exit code on every case, and a disagreement fails the recording.

For v1.7.4, add `--isolate-tmp` if `--jobs` is above 1: that jar unpacks standard modules into one shared directory.

SANY leaves an empty `tlc-*` directory in `java.io.tmpdir` for each JVM. `verify` removes the new ones unless you pass `--keep-tmp`.

`scripts/regenerate` needs git and Go. It clones the pinned repositories, rebuilds the upstream sets, the mutants and the grammar sentences, and compares them with the tree. At the current pins it reports 7,502 same, 43 differ and 41 not produced, and exits 1. The 84 that do not match are 78 mutants, all made from the corpus before the tlaplus sets moved to v1.8.0 and kept with their bytes, and six upstream cases (`test208`, `test209` and `test210`, each in `tlaplus-other` and `tlaplus-test-models`) whose committed support modules `cmd/extract` no longer writes.

`cmd/casemap` answers questions about coverage:

```sh
go run ./cmd/casemap case A-err-e4200                # what one case reaches, and why it is here
go run ./cmd/casemap who OpApplNode.levelCheck       # which cases reach a method
go run ./cmd/casemap who TLAplusParser.java:5551     # a line, with its arms
go run ./cmd/casemap who AssumeProve                 # a grammar production
go run ./cmd/casemap who token:BOXASSUME             # a token kind
go run ./cmd/casemap grammar -prod AssumeProve
go run ./cmd/casemap sources
go run ./cmd/casemap select                          # recompute every why
go run ./cmd/casemap prove                           # the coverage proof: coverage.md, "Coverage kept"
go run ./cmd/staticreach -jdk "$JAVA_HOME"           # the static map; first scripts/regenerate, scripts/setup reference, scripts/maintainer/unpack-classes
```

## Where the expected output comes from

Each manifest row's `expected` is what stock SANY printed and returned on that case. On `main` it is the release named in `upstream/latest`, now v1.8.0. Other tlaplus versions are on `release/<label>` branches and immutable tags; [versions.md](versions.md) says which tag matches which SANY.

CI records the values; nobody types them in. `scripts/oracle record` runs `java <flags> -cp tla2tools.jar tla2sany.SANY Root.tla`, then the same with `-error-codes`, in a private copy of each case with its own `java.io.tmpdir`. `rubric/` fixes the JDK, the JVM flags, the environment and the timeout, and the recorder refuses to run on a JVM that does not report what `rubric/env.expect` says. A timeout or any other failure to get SANY's answer fails the whole recording, so nothing is partly recorded. `scripts/publish` then writes the result into every manifest and into `expected/oracle.jsonl`, the canonical form. [pipeline.md](pipeline.md) has the details.

The canonical form drops what is not SANY's answer: progress lines, the banner, trailing spaces, blank-line runs, Java stack frames, and all of `stderr` for a `StackOverflowError`, whose trace varies from run to run. The manifests keep the full text, with paths mapped to `$CASE`, `$TMP` and `$JAR`.
