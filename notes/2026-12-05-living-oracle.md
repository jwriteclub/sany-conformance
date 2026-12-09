<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Notes: the living oracle (2026-12-05)

These are design notes, written at the start of the work that made this repository record SANY's output for every listed upstream version.

## What I wanted

- **Answer "conformance to what".** Until now the expected output came from one build, tlaplus `dc6a944`, recorded in November 2026. Upstream moved on. The v1.8.0 release (re-cut on 2026-12-03 at `5073dc59f`) gives a different result on 77 cases: SUBSET, UNION and DOMAIN changed precedence, and `@` is no longer accepted as a name.
- **main follows the latest release.** Each other version has its own branch, and every publication gets a tag that never moves (`docs/versions.md`).
- **Determinism.** Given a tlaplus commit, scripts with no human or model judgement produce the oracle and a coverage number. Recording again with the same jar, toolchain and corpus gives the same bytes. Anything that decides a recorded value lives in `rubric/` and changes only by pull request.

## Decisions

- **Tiers.** Comparisons are made in tiers (`rubric/tiers.conf`):
  - `logical`: accept or reject, the first error's position, and the class of error. Any TLA+ front end should match it.
  - `cli`: adds what the command line prints.
  - `shape`: adds what follows SANY's Java structure, such as the stage it stopped in and crash details.
  - Output that forces SANY's parser architecture (the TLA-Print tree dump, the syntax tree and semantic graph hashes) is never part of the headline.
- **Logical coverage.**
  - It counts JaCoCo branch outcomes of the unmodified classes.
  - The scope is what is statically reachable from `SANY.parse` under a fixed set of seven `SanySettings`. Command-line flag handling is out of scope.
  - The headline is `tla2sany` only, with handwritten and generated code reported separately.
  - Cuts match code shape, never a list of sites, and fail if they no longer match.
- **The `jj_ntk` memo ternary.**
  - "Dead code" is the wrong word for it. Of 130 sites, 48 take both arms.
  - The exclusion argued for in `FINDINGS.md` rests on the memo never being stale, not on branches being unreachable.
  - A source-level dataflow analysis matches the corpus counters site by site. It will count for something only once it is ported to bytecode and rerun on every jar.
- **What is never removed automatically.** A claim that one particular branch cannot be reached, or a "believed dead" reading. Such claims belong in occasional reports and never move a number.
- **Older releases.** v1.7.0 to v1.7.4 are recorded from their published jars, pinned by SHA-256. Coverage needs the `SanySettings` API, so those versions report it as unsupported.
- **Stack overflow.** The one case that overflows the stack gives different coverage on each run. Its oracle row is kept, its coverage is discarded, and the case is pinned by name in `rubric/coverage.conf`.

## What was measured

- **The re-recording reproduces the reference.** The pipeline's recording of `dc6a944` is byte-identical, in canonical form, to the November reference recorded on another machine: 0 differences in every tier.
- **Identical oracles.** Several upstream builds gave the same oracle on the corpus as it stood then (9,453 cases):
  - `dc6a944` and `3ec1cc4`;
  - `d8fb231` and `bc1b506`;
  - `1138302` and v1.8.0;
  - v1.7.1 to v1.7.4, whose SANY classes are also identical.
- **Logical coverage** (`tla2sany`, local runs):

  | | handwritten | generated |
  |---|---|---|
  | `dc6a944` | 3,055 of 3,475 (87.91%) | 5,270 of 6,507 (80.99%) |
  | v1.8.0 | 3,052 of 3,471 (87.93%) | 5,291 of 6,531 (81.01%) |
