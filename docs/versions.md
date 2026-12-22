<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Versions

The cases are the same for every version. What changes is the expected output: what one particular SANY printed and returned on each case. Each TLA+ release or build I record gets its own published tree.

## Picking a version

To match SANY vX, use the tag that `VERSIONS.json` names for vX. `VERSIONS.json` is on `main`, and for each published label it gives:

- its latest tag and its branch;
- its tlaplus commit;
- the SHA-256 of its canonical oracle;
- its class digest and its rubric version;
- the coverage status and headline, when coverage was published.

```sh
jq -r '.versions["v1.7.4"].tag' VERSIONS.json     # oracle/v1.7.4-5a47802/r1
git checkout oracle/v1.7.4-5a47802/r1
scripts/verify --jar /path/to/v1.7.4/tla2tools.jar --isolate-tmp --jobs 4
```

- `main` carries the release named in `upstream/latest`, now v1.8.0.
- Each other label is on the branch `release/<label>`.
- A tag never moves. Use a tag when you need the same bytes later; use a branch to follow the latest revision of one label.

For a TLA+ build that is not a release, run `scripts/classdigest` on your jar and pick the label with the same class digest. If none matches, nothing here was recorded from your build. The digest covers `tla2sany/` and `util/` but not `pcal/`, which SANY also runs, so a matching digest is a strong hint, not a guarantee of the same output (see below).

## What a tag holds

A tag `oracle/<label>-<commit7>/r<N>` points at a commit whose tree is the corpus of `main` at the time it was published, with:

- every manifest row's `expected` replaced by what that SANY did, in the form `scripts/verify` compares;
- every manifest header's `reference` replaced by where that came from: label, tlaplus commit, jar, JVM, JVM flags, environment, rubric version, oracle SHA-256 and the exact commands;
- `expected/oracle.jsonl`, the canonical oracle, and `expected/meta.json`, its provenance;
- `expected/coverage.json`, `expected/misses.tsv` and `expected/exclusions.tsv` (the units the [adapters](adapters/README.md) leave out of the simplified figure), when coverage was published with the oracle. For a jar before v1.8.0, `coverage.json` says `unsupported`. Tags published before coverage was added hold neither file.

The harness column (`harness.*` in each row) was recorded once, at `dc6a944`. Trees for any other commit drop it, and each manifest header says so in `harness_column`. `VERSIONS.json` is only on `main`.

## Revisions

`r<N>` counts publications of one label at one tlaplus commit. A new oracle for that label and commit is published as `r<N+1>`, where N is the highest existing revision, but only if its tree differs from the tree of `r<N>`. The tree is `main`'s whole tree with the recorded output written in, so any change on `main` since `r<N>` gives a new revision the next time the label is recorded. A label is recorded again when the corpus, the rubric or the recording scripts change ([pipeline.md](pipeline.md#poll-keys)). An unchanged tree publishes nothing. If upstream moves a tag to another commit, its line in `upstream/targets.tsv` is changed by pull request, and the label starts a new series under the new `<commit7>`. Nothing is force-pushed and no tag is moved.

## Release branches

`release/<label>` holds the latest revision of that label. Its first commit has the commit of `main` it was built from as its parent. Each later commit has two parents: the previous commit on the branch and the commit of `main` it was built from. So the branch follows `main`'s corpus, and `git log` shows both histories. `main` has no release branch of its own: the label in `upstream/latest` is published straight to `main`.

## What is recorded

`upstream/targets.tsv` lists every TLA+ release and build I record.

| label | tlaplus commit | jar | why |
|---|---|---|---|
| v1.7.0 to v1.7.4 | each release's | the release asset, checked by SHA-256 | the releases before v1.8.0 |
| 2026.11.02.164701 | `dc6a944` | built from source | the corpus's first reference |
| 2026.11.06.005304, 2026.11.06.222357, 2026.11.15.002146, 2026.11.26.020825, 2026.12.03.193208 | `3ec1cc4`, `d8fb231`, `bc1b506`, `1138302`, `5073dc5` | built from source | a selection of upstream's dated tags since `dc6a944` |
| v1.8.0 | `7c00e6c` | built from source | the latest release |

Upstream has moved the `v1.8.0` tag twice. The 2026-11-03 pre-release was at `dc6a944` plus seven commits; it was re-cut on 2026-12-03 at `5073dc5`; and the final release, published 2026-12-16, is at `7c00e6c`. Between `5073dc5` and `7c00e6c` the only change under `tla2sany/` and `util/` is in three standard modules: `TLCExt.tla` drops `Trace` (upstream `3ebc60ced`), and `_TLCTrace.tla` and `_JsonTrace.tla` follow. The class digest changes with them (`330d17a0…` to `1dfe1ed8…`); the release asset has the same class digest as the source build of `7c00e6c`. The oracles recorded under `oracle/v1.8.0-5073dc5/` stay as they are; `5073dc5` is now recorded under its dated tag, `2026.12.03.193208`.

Releases before v1.8.0 use their published jars. Building 2020 to 2024 sources with today's toolchain is a risk that buys nothing. Each asset is pinned by SHA-256, so an asset that moves fails the run instead of changing what is recorded. For a release asset, the commit is the `X-Git-Revision` in the jar's manifest; for v1.7.1 that is `cdddf55`, not the tag's commit.

The tip of tlaplus `master` is also recorded, as label `master`, whenever it is not already a target. It is never published.

Some targets give identical oracles on the current corpus (9,549 cases), byte for byte:

- `dc6a944` and `3ec1cc4`;
- `d8fb231` and `bc1b506`;
- v1.7.1, v1.7.2, v1.7.3 and v1.7.4, which also have the same class digest.

`1138302` and `5073dc5` (2026.12.03.193208, the earlier v1.8.0 cut) have the same class digest but not the same oracle. They differ on one case, `B-test-model-pcal-github1524-661988`, whose stdout has a PlusCal warning under `1138302` and not under `5073dc5`. That difference comes from `pcal/`, which the class digest does not cover. In the logical tier the two match.

On the current corpus `5073dc5` differs from `dc6a944` on 111 cases in the logical tier and on 112 in the `cli` and `shape` tiers (the extra one is the PlusCal case above). In the logical tier, 64 differ in verdict (62 accepted by `dc6a944` and rejected by `5073dc5`, 2 the other way), 105 in first position and 103 in the `-error-codes` exit. On the 9,453 cases of the November corpus the figure was 77. The final v1.8.0, `7c00e6c`, differs from `5073dc5` on 18 cases: 16 in verdict (accepted by `5073dc5` and rejected by `7c00e6c`, which no longer has `TLCExt!Trace`), one more in first position and one more in its printed output only. v1.7.4 differs from `dc6a944` in verdict on 442 cases. v1.7.x has no `-error-codes` switch, so its rows have no `exit_error_codes` and its verdict comes from SANY's text alone.

To see how two versions differ, compare their canonical oracles:

```sh
git show oracle/2026.11.02.164701-dc6a944/r1:expected/oracle.jsonl > a.jsonl
git show oracle/v1.8.0-5073dc5/r1:expected/oracle.jsonl > b.jsonl
scripts/oracle diff a.jsonl b.jsonl --tier logical --report diff.tsv --summary diff.json
```

## Adding an upstream release

I add a new upstream release by pull request:

1. Add a line to `upstream/targets.tsv`: the label, the full 40-digit commit, and `-` `-` to build from source (or a release asset URL and its SHA-256).
2. If it is the newest release, put its label in `upstream/latest`.

Once that is merged, `poll` sees a target with no oracle and dispatches the oracle workflow for it, which records and measures coverage. It also publishes when the repository variable `POLL_PUBLISH` is `1` ([pipeline.md](pipeline.md#poll-keys)). The label in `upstream/latest` is published to `main`; any other label to `release/<label>`. The previous latest label keeps its tags, but its `VERSIONS.json` entry names `main` as its branch until that label is published again.

## What "deterministic" means here

The same jar, the same toolchain, the same rubric and the same corpus give the same bytes: `expected/oracle.jsonl`, and for coverage `coverage.json`, `units.tsv.gz` and `misses.tsv`. That holds however the cases are split into shards and jobs. The recorder refuses to run unless the JVM reports what `rubric/env.expect` says. The jar is identified by its class digest, the SHA-256 of its `tla2sany/` and `util/` entries, so two builds of the same commit that differ only in their build date count as the same jar. The digest does not cover `pcal/`, so two jars with the same digest can still give different output: `1138302` and `5073dc5` do, on one case.

What would vary between runs is kept out of the oracle: wall time, paths, the environment, progress lines, the banner and Java stack frames. Raw output is kept in `diagnostics.jsonl.gz`, which is never compared.

Nothing depends on judgment. No person or model decides a recorded value. A run that cannot get SANY's answer for every case fails and records nothing. Everything that decides a value is in `rubric/` and changes only by pull request: the toolchain, the JVM flags and environment, the timeout, the tiers, the quarantine list and the coverage settings.

This holds in practice, too. The pipeline's first recording of `dc6a944` (r1, on the 9,453 cases of the November corpus) was byte-identical (oracle SHA-256 `2133cb87…`) to the canonical form of the November reference, which was recorded on another machine with other JVM flags and another locale.

## Tiers

A tier says which fields a comparison uses. The tiers are in `rubric/tiers.conf`.

| tier | compares |
|---|---|
| `logical` | `status`, `verdict`, `first_position`, `exit_error_codes`: what any TLA+ front end should match |
| `cli` | `logical`, plus `exit_plain`, `stdout` and `stderr` as the canonical form keeps them |
| `shape` | `cli`, plus `stage` and a crash's exception, kind and frame: what follows SANY's Java structure |

Every tier also compares `case_sha256`, so a changed case never matches by accident.
