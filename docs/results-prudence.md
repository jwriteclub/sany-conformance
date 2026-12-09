<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Results for prudence

[prudence](https://github.com/jwriteclub/prudence) is my Apache-2.0 Go port of SANY's front end: the parser, module loading, and semantic and level analysis, with no model checker. It is a library with no command of its own, so the adapter builds a small driver: this repository's `cmd/compare` in its `-rows` mode. The driver calls `prudence.Check` on every case in one process and writes prudence's answer as a row.

The table below is generated. Every hour the pipeline checks prudence's public `main` branch. When it has moved, the new commit is built, run on every case and scored against SANY's recorded output. [Other implementations](implementations.md) explains what is scored and how; the adapter is in [`implementations/prudence/`](../implementations/prudence/).

Prudence's errors are put into SANY's error classes like this:

| class | prudence error |
|---|---|
| 4 | a semantic error |
| 255 | a parse error, a missing module, a cycle, a module-loading error (a file whose name differs from its module, a PlusCal validation failure), or a semantic error at which SANY throws and stops ("Fatal errors in semantic processing"), which prudence reports as `Result.Aborted` |

The position is prudence's first error in its own order, put in SANY's terms as `cmd/compare` does. The driver finds the root file as SANY's command line does: it drops a final `.tla` from the root name, in any letter case, appends `.tla` and reads that file (`Root.txt` is read as `Root.txt.tla`). When that file does not exist, the driver does not call prudence and writes SANY's answer: a reject with class 255, no position (`:0:0`) and SANY's message `Cannot find the specified file <name>.` When prudence says it has not finished (`incomplete`), the case counts as no answer. TE.tla (`tlaplus-test-models/B-test-model-bug156-te-9a905e`) is run with `Options.MaxAcquisitionVisits` at 3,000,000, as in the November comparison below.

Prudence's public repository is a curated export of my development tree, synced from time to time, so it can trail the expected output on `main`. Since v0.2.0 (December 2026) it follows SANY v1.8.0.

<!-- BEGIN generated: scripts/impl page -->

| | |
|---|---|
| upstream commit | [`e0c07f5bb89b`](https://github.com/jwriteclub/prudence/tree/e0c07f5bb89bc491bf9ccf8e14961b0eb64d5973) on `main` |
| commit date | 2026-12-09T07:45:51-07:00 |
| version | `prudence e0c07f5bb89b (library), driver cmd/compare -rows, go1.26.10` |
| scored against | SANY v1.8.0 (tlaplus `5073dc59fc5b`), `expected/oracle.jsonl` sha256 `53eadb75f778` |
| cases scored | 9,514 |
| verdict agreement | 9,514 of 9,514 (100.00%) |
| logical agreement | 9,514 of 9,514 (100.00%) |

| disagreement | cases |
|---|---:|
| SANY accepts, prudence rejects | 0 |
| SANY rejects, prudence accepts | 0 |
| both reject, first error at another position | 0 |
| both reject at the same position, another error class | 0 |
| prudence crashed | 0 |
| prudence ran out of time | 0 |
| prudence gave no answer | 0 |

Each disagreement is listed in [`results/implementations/prudence/diff.tsv.gz`](../results/implementations/prudence/diff.tsv.gz).

<!-- END generated: scripts/impl page -->

## December 2026: prudence v0.2.1 against v1.8.0

Prudence v0.2.1 (`e0c07f5`) agrees with SANY v1.8.0 on all 9,514 cases of the 9,543-case corpus where SANY reached a verdict. I ran `scripts/compare.sh --deep-cuts` at that commit against the recorded v1.8.0 output. An earlier run at v0.2.0 reported the same totals, but one of its matches was false. compare read SANY's "Cannot find the specified file Root.txt." for `model-hunt/E-a879262c2364` as an accept. The harness now treats it as a rejection and does SANY's root-file lookup for prudence, so that case is a real match. Like the November run below, it compares the whole plain output (every error's position and text), which is stricter than the logical tier above.

| result | cases |
|---|---:|
| match | 9,513 |
| match (order-normalised) | 1 |
| mismatch | 0 |
| prudence incomplete | 0 |
| oracle unavailable (SANY crashed; not scored) | 29 |
| errors, timeouts, false complete | 0 |

The 9,514 include all 4,103 modules SANY accepts and all 4,196 scored modules from upstream projects. The one order-normalised match is still `fuzz-jazzer/D-54cb9f0ad55d`. TE.tla is still scored with the 3,000,000 acquisition-visit override.

## November 2026: prudence b801ed2 against dc6a944

In November, prudence `b801ed2` agreed with SANY on all 9,425 cases of the then 9,453-case corpus where SANY reached a verdict. This is history: I made the comparison by hand with `scripts/compare.sh`, against the recorded output of tlaplus `dc6a944` that the manifests held then, and its figures are not updated. It compares the whole plain output (every error's position and text), which is stricter than the logical tier above. Prudence v0.1.0 has the same code as `b801ed2`; later changes are to comments and documentation.

| result | cases |
|---|---:|
| match | 9,424 |
| match (order-normalised) | 1 |
| mismatch | 0 |
| prudence incomplete | 0 |
| oracle unavailable (SANY crashed; not scored) | 28 |
| errors, timeouts, false complete | 0 |

The 9,425 include all 4,106 modules SANY accepts and all 4,128 scored modules from upstream projects. Two more upstream modules crash SANY and are not scored. The one order-normalised match is `fuzz-jazzer/D-54cb9f0ad55d`. TE.tla needs 2,038,985 module-acquisition visits and is scored with the 3,000,000 override; at prudence's default budget of 1,000,000 it returns incomplete.

**This corpus was prudence's development set**, so this is not an independent test: I fixed prudence against these cases until they matched. The cases are also not a random sample of TLA+ files, and many are related (mutants are small edits of upstream specs). And only the plain output is compared; warnings, error codes and internal structures are not.

This run's report and per-case results are in [`results/prudence-b801ed2/`](../results/prudence-b801ed2/): `report.md`, and `results.jsonl.gz` (read it with `gzip -dc`).
