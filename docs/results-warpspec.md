<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Results for WarpSpec

[WarpSpec](https://github.com/praveenperera/warpspec) is a TLA+ model checker in Rust by Praveen Perera, released under Apache-2.0. It compiles a spec to run on a GPU or a CPU. Its front end, `warpspec sany`, is its own Rust port of SANY's parser and its semantic and level checks, and it runs no Java. The port was written and tuned against SANY, quirks included, so I expect agreement to be very high. This corpus mostly catches regressions and gaps in the port, not independent design choices.

I build the tip of WarpSpec's `master` branch and run `warpspec sany --json` on each case's root module. From its report I read the verdict, the exit code and the position of the first error. The pipeline checks hourly and regenerates the figures below when WarpSpec's `master`, the recorded SANY output or anything else a run depends on has moved. [Other implementations](implementations.md) says how, and what each figure means.

<!-- BEGIN generated: scripts/impl page -->

| | |
|---|---|
| upstream commit | [`45344a8e32b1`](https://github.com/praveenperera/warpspec/tree/45344a8e32b1d2e0bd545d4ff63150a8468976d1) on `master` |
| commit date | 2026-12-10T16:32:32-06:00 |
| version | `warpspec 0.3.1` |
| scored against | SANY v1.8.0 (tlaplus `5073dc59fc5b`), `expected/oracle.jsonl` sha256 `53eadb75f778` |
| cases scored | 9,514 |
| verdict agreement | 9,498 of 9,514 (99.83%) |
| logical agreement | 8,889 of 9,514 (93.43%) |

| disagreement | cases |
|---|---:|
| SANY accepts, warpspec rejects | 12 |
| SANY rejects, warpspec accepts | 3 |
| both reject, first error at another position | 582 |
| both reject at the same position, another error class | 27 |
| warpspec crashed | 1 |
| warpspec ran out of time | 0 |
| warpspec gave no answer | 0 |

Each disagreement is listed in [`results/implementations/warpspec/diff.tsv.gz`](../results/implementations/warpspec/diff.tsv.gz).

<!-- END generated: scripts/impl page -->
