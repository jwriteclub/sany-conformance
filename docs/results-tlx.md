<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Results for tlx

[tlx](https://github.com/tlaplus-x/tlx) is a TLA+ model checker written in Rust, with its own parser (built on tree-sitter-tlaplus) and its own semantic checks. It has no command that only parses and checks a module: `tlx parse` skips imports and names, and `tlx check` goes on to model checking. So I score it through [`tools/tlxcheck`](../tools/tlxcheck/), a small wrapper that calls tlx's own `Program::load`, the same call its `check` example makes, and prints the errors as JSON. `implementations/tlx/build.sh` builds the wrapper against each new commit on tlx's `main`, with tlx's `Cargo.lock`.

The figures below are regenerated automatically, at most hourly, whenever tlx's `main` or the recorded SANY output moves. [Other implementations](implementations.md) describes how cases are run and scored.

<!-- BEGIN generated: scripts/impl page -->

| | |
|---|---|
| upstream commit | [`b230c47c5faa`](https://github.com/tlaplus-x/tlx/tree/b230c47c5faa2d01e880012864e34a5590f6a111) on `main` |
| commit date | 2026-12-09T20:53:59-08:00 |
| version | `tlx 0.2.1 b230c47c5faa via tlxcheck (rustc 1.100.1)` |
| scored against | SANY v1.8.0 (tlaplus `5073dc59fc5b`), `expected/oracle.jsonl` sha256 `53eadb75f778` |
| cases scored | 9,514 |
| verdict agreement | 9,184 of 9,514 (96.53%) |
| logical agreement | 6,271 of 9,514 (65.91%) |

| disagreement | cases |
|---|---:|
| SANY accepts, tlx rejects | 162 |
| SANY rejects, tlx accepts | 168 |
| both reject, first error at another position | 2,864 |
| both reject at the same position, another error class | 49 |
| tlx crashed | 0 |
| tlx ran out of time | 0 |
| tlx gave no answer | 0 |

Each disagreement is listed in [`results/implementations/tlx/diff.tsv.gz`](../results/implementations/tlx/diff.tsv.gz).

<!-- END generated: scripts/impl page -->

## Known systematic differences

These account for most of the disagreements, and they change slowly, so I describe them here rather than in the generated section. The counts are from tlx `9c73c93` (December 2026).

Syntax errors land in different places. tlx reports the start of the tree-sitter error node, which is often the start of the enclosing definition or expression; SANY reports the token it could not accept. Both usually name the same line but a different column: of the 2,864 position disagreements at `9c73c93`, 1,896 are on SANY's line.

Some checks happen earlier in tlx. Its grammar rejects at parse time some constructs SANY parses and then rejects as semantic errors, so those cases get class 255 from tlx and 4 from SANY, and usually different positions too.

tlx has no error codes, so the adapter infers the class. An error is a parse error (255) when its file fails tlx's parser on its own, or when it is a missing or unreadable module, a misnamed file or a cycle of modules. Anything else is a semantic error (4). A few checks tlx makes in its parser are semantic in SANY, and those map to 4 (`SEMANTIC_IN_PARSER` in `implementations/tlx/adapter.py`).

tlx refuses to read files that are not UTF-8, so the adapter reports the root module at `0:0`. SANY decodes them and reports a real position. That is 191 position disagreements.

tlx compiles the standard modules and 36 CommunityModules into its binary and falls back to them after the case's own directory. A case that imports a CommunityModules module without linking it could be accepted by tlx where SANY cannot find the file. No case does this at `9c73c93`.

tlx counts columns in bytes. The adapter converts them to characters, as SANY counts, before comparing.
