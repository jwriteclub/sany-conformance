<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# The pipeline

Expected output and logical coverage are recorded by GitHub Actions, with no person or model in the loop. This page covers how the recording works and how to run it yourself. What gets published is in [versions.md](versions.md).

## Overview

1. `poll.yml` runs `scripts/poll`. For each target with no successful run under the current inputs, it dispatches `oracle.yml`.
2. `oracle.yml` builds or fetches the jar, records the oracle in 6 shards, merges them, and compares the result with the oracle the corpus records.
3. If coverage supports the jar, `oracle.yml` also runs the adapter gates. It builds a rewritten jar for each gate: `ntk-recompute`, `lexer-dead-arms` and the group `intraproc-dead-arms`. The group is one jar with the rewrites of `redundant-int-retest`, `assert-disabled`, `null-after-deref`, `param-facts`, `return-facts` and `field-facts` (see [adapters](adapters/README.md)). It records each jar in the same shards and writes the gate record, `gate.json`.
4. `oracle.yml` then calls `coverage.yml` for the same commit, whether or not there is a gate. `coverage.yml` measures logical coverage in shards and merges it, and the count reads the gate record when there is one. An adapter without an identical gate is reported but not applied.
5. When both succeed and the dispatch asked for it, `oracle.yml` runs `scripts/publish`, which writes a commit, an immutable tag and `VERSIONS.json`.

## Workflows

| workflow | triggers | what it does |
|---|---|---|
| `poll.yml` | schedule (minute 17 of every third hour), push to `main` that touches the pipeline's inputs, `workflow_dispatch` | runs `scripts/poll` on a light runner, then re-enables its own schedule, which GitHub disables in a public repository after 60 days without activity |
| `oracle.yml` | `workflow_dispatch` only | `build`: toolchain, jar, and `scripts/coverage rewrite` for each adapter jar. `shard`: `scripts/oracle record` on the jar and then on each adapter jar, one job per shard, three at a time. `merge`: `scripts/oracle merge`, `expected`, `diff` for each tier, `scripts/coverage gate` for each adapter, and a job summary. `coverage`: calls `coverage.yml` after `merge`, with the gate; it runs even when the oracle failed, and then without a gate. `publish`: `scripts/publish`, only with `publish=true` |
| `coverage.yml` | `workflow_dispatch`, `workflow_call` from `oracle.yml`, and pull requests that touch the measurement | `build`: toolchain, jar, `staticreach`, `scripts/coverage prepare` and a `staticreach graph` check. `shard`: `scripts/coverage record`. `merge`: `scripts/coverage merge` and a job summary. `determinism`: `scripts/coverage selftest`, on pull requests or with `selftest` |

`oracle.yml` takes these inputs: `commit` (40 hex digits), `label`, `shards` (1 to 32, default 6), `jar_url` and `jar_sha256` (a tlaplus release asset instead of a build), `key` (the poll key, for bookkeeping) and `publish`. The key is in the run's name, which is how `poll` finds it.

The heavy jobs (`build`, `shard`, and coverage's `merge`, which needs the pinned JDK) run on the self-hosted runners. `poll`, the oracle's `merge`, `publish` and the determinism job run on a light runner, GitHub-hosted by default: `ubuntu-24.04` unless the repository variable `LIGHT_RUNS_ON` names another. Oracle and coverage jobs run with `LC_ALL=C.UTF-8` and `TZ=UTC`. Actions are pinned by commit.

Artifacts: the jar and the shards are kept 7 days; the merged `oracle-<label>-<commit>` and `coverage-<label>-<commit>` are kept 90 days. The merged oracle holds `oracle.jsonl`, `diagnostics.jsonl.gz`, `meta.json`, `corpus-expected.jsonl`, `diff-<tier>.tsv` and `diff-<tier>.json` for each tier, and `gate.json` when an adapter jar was recorded in full. A failed build or a failed or missing recording of an adapter jar never fails the oracle; it leaves no gate record for that adapter.

## The rubric

Everything that decides a recorded value is in `rubric/`, and changes only by pull request.

| file | what it decides |
|---|---|
| `VERSION` | the rubric version recorded in every oracle. Bumped when `oracle.conf`, `env.expect`, `tiers.conf`, `quarantine.tsv` or the `jdk` and `ant` lines of `toolchain.lock` change. `coverage-version` in `coverage.conf` covers the coverage files |
| `toolchain.lock` | every tool, pinned by hash: Temurin 17.0.21+9, Apache Ant 1.10.15, and the JaCoCo 0.8.15 agent, Ant task and CLI jars |
| `oracle.conf` | the JVM flags (`-Xss1m -Xmx2g -XX:+UseSerialGC -XX:-UsePerfData -Dfile.encoding=UTF-8 -Duser.timezone=UTC`), the environment (`LC_ALL=C.UTF-8`, `TZ=UTC`) and the timeout (300 s) |
| `env.expect` | what the JVM must report (vendor, runtime version, architecture, encodings, timezone) before anything is recorded |
| `tiers.conf` | which oracle fields each tier compares: `logical`, `cli`, `shape` |
| `quarantine.tsv` | cases skipped, with a reason. Only for a case that cannot give a deterministic answer. An entry `<id>@<commit>` applies only to jars built from that tlaplus commit. Today one: the 268 MB `ColumnWrap` case on v1.7.0, which hangs there |
| `coverage.conf` | the coverage version, the seven `SanySettings`, the discard pins, the `staticreach` scope, the headline package, the timeout and the sample |
| `coverage-sample.txt` | the 300 cases `scripts/coverage selftest` records |

The oracle's provenance (`meta.json`) records the digests of `VERSION`, `oracle.conf`, `env.expect`, `tiers.conf`, `quarantine.tsv` and the `jdk` and `ant` lines of `toolchain.lock`. Coverage's files are not among them, so a change to how coverage is measured never changes a recorded oracle. Coverage's provenance records every rubric file.

## Scripts

| script | job |
|---|---|
| `scripts/toolchain` | fetch the tools in `rubric/toolchain.lock` into `.work/toolchain/`, check each hash, and print shell assignments for `JAVA_HOME`, `ANT_HOME`, `JACOCO_AGENT`, `JACOCO_ANT`, `JACOCO_CLI` and `PATH`. `--check` only checks. Linux x86_64 only |
| `scripts/build-jar COMMIT` | build `tla2tools.jar` from tlaplus at one full commit with the pinned toolchain, into `.work/jars/<commit12>/`, with `jar.json` beside it |
| `scripts/get-jar COMMIT URL SHA256 DEST` | put the jar and `jar.json` in DEST: built by `build-jar` when URL is empty, otherwise a tlaplus release asset checked against SHA256 |
| `scripts/classdigest JAR` | describe a jar by what SANY runs: the SHA-256 of the sorted entry hashes under `tla2sany/` and `util/`. It does not cover `pcal/`, which SANY also runs, so equal digests do not guarantee equal output (see [versions.md](versions.md#what-is-recorded)). Two builds of one commit differ in their jar hash (the manifest holds the build date) but not in their class digest |
| `scripts/oracle` | `record`, `merge`, `expected`, `diff`, `env-check`, `summary`. See below |
| `scripts/coverage` | `api-check`, `prepare`, `record`, `merge`, `count`, `summary`, `selftest`, `leak`, and `rewrite` and `gate` for the adapters. See [coverage.md](coverage.md#logical-coverage-v1) and [adapters](adapters/README.md) |
| `scripts/poll [--dry-run]` | work out each target's key and dispatch what is missing |
| `scripts/publish --label L --result DIR [--coverage DIR] [--push]` | turn a merged oracle into a commit, a tag and a `VERSIONS.json` entry. Without `--push` it is a dry run |
| `tools/harness/LogicalProbe.java` | the coverage harness: `SANY.parse` under each of the seven settings |
| `cmd/staticreach` | static reachability over the jar's classes. `graph` writes a scope's call graph and fails if an entry or a cut does not resolve; `count` checks soundness, applies the cuts and the adapters and writes the coverage outputs; `adapters` prints what each adapter matched and proved; `rewrite` writes an adapter's jar; `srchash` prints the digest of its own Go sources |

### `scripts/oracle`

`record --jar J --java JAVA --out DIR [--shard I/N] [--jobs N]` runs every case, or the cases whose id hashes to I mod N. Each case runs in a private copy with its own `java.io.tmpdir`: first the plain command, then with `-error-codes` when the jar has it. `record` first checks the JVM against `rubric/env.expect` and the environment against `rubric/oracle.conf`, and exits 2 on a mismatch. `env-check` runs the same check alone. A timeout, a lost temporary file, a disagreement between the verdict text and the `-error-codes` exit, or any other failure to get SANY's answer is retried once; if it fails again, `record` exits 3 and writes no oracle. It writes `oracle.jsonl` (sorted by id, one compact JSON object per line), `diagnostics.jsonl.gz` (raw output, never compared) and `meta.json`.

`merge --out DIR SHARD...` requires a complete set of shards, recorded under identical settings, covering every case in the manifests. `expected --out FILE` writes the manifests' recorded output in canonical form. `diff A B --tier T [--report R.tsv] [--summary S.json]` compares two oracles on one tier's fields. `summary` prints the Markdown the workflow puts in the job summary.

## Poll keys

A target is a line of `upstream/targets.tsv`, or the tip of tlaplus `master` when it is not already a target. Each target gets a key: the first 16 hex digits of a SHA-256 over its label, commit, jar URL, jar SHA-256, whether it will be published, and an inputs digest.

The inputs digest covers everything that decides an oracle or a coverage number:

- `scripts/oracle`, `scripts/verify`, `scripts/build-jar`, `scripts/get-jar`, `scripts/classdigest`, `scripts/coverage`;
- `tools/harness/LogicalProbe.java`, `.github/workflows/oracle.yml`, `.github/workflows/coverage.yml`;
- every file in `rubric/` and under `cmd/staticreach/`;
- the corpus identity, a digest of every manifest with its recorded output and provenance taken out. Case bytes count toward it (through each row's file hashes), but publishing an oracle does not change it.

`poll` lists the oracle workflow's runs and dispatches a target when no run with its key is queued, running or successful. A key that has failed twice is reported and not retried; cancelled runs do not count.

Changing any input changes every key, so every target is recorded again, and `poll` cancels the queued or running runs left with an old key (publish would refuse them). In the publish job only a push that lost the race on `main` (`scripts/publish` exit 75) is retried. A stale corpus or any other refusal fails at once.

A published tree is `main`'s whole tree with the recorded output written in, so a new revision appears whenever `main` changed since the label's last tag; if nothing did, publishing does nothing.

Repository variables: `POLL_PUBLISH=1` makes dispatched runs publish. `POLL_NO_MASTER` (any non-empty value) leaves `master` out. `master` is never published, and `scripts/publish` refuses any label that is not in `upstream/targets.tsv`.

## Publishing

`scripts/publish` checks that the oracle is for the commit `upstream/targets.tsv` gives the label, that it was recorded on this corpus (by corpus identity), and that the coverage, if given, was measured on the same jar (by class digest) and that an applied adapter was gated against this oracle. It then:

1. rewrites every manifest in a copy of `main`'s tree: each row's `expected` from the oracle, each header's `reference` from its provenance, and the harness column dropped unless the commit is the one it was recorded at;
2. adds `expected/oracle.jsonl`, `expected/meta.json`, and `expected/coverage.json`, `expected/misses.tsv` and `expected/exclusions.tsv` when coverage was given;
3. commits the tree to `main` (for the label in `upstream/latest`) or to `release/<label>`, and tags it `oracle/<label>-<commit7>/r<N>`, unless the last tag already has this tree;
4. updates `VERSIONS.json` on `main`: the headline, and with adapters each one's status and gate and the simplified figure.

The push is atomic: the tag, the branch and `main` land together or not at all. If `main` moved meanwhile, the workflow fetches and tries again, up to 20 times. Nothing is force-pushed and no tag is moved.

## Running locally

The recorder needs Linux x86_64, Python 3.8 or later, git, curl and network access for the toolchain and the tlaplus sources. Coverage also needs Go 1.23. Everything goes under `.work/`.

```sh
eval "$(scripts/toolchain)"                        # pinned JDK, Ant and JaCoCo
export LC_ALL=C.UTF-8 TZ=UTC                       # rubric/oracle.conf's environment
scripts/oracle env-check --java "$JAVA_HOME/bin/java"

commit=5073dc59fc5b1e90558b178f034f910a0d1aab2d   # v1.8.0
scripts/get-jar "$commit" "" "" .work/jar          # builds with scripts/build-jar

scripts/oracle record --jar .work/jar/tla2tools.jar --java "$JAVA_HOME/bin/java" --out .work/oracle
scripts/oracle expected --out .work/corpus-expected.jsonl
scripts/oracle diff .work/corpus-expected.jsonl .work/oracle/oracle.jsonl --tier logical --report .work/diff.tsv
sha256sum .work/oracle/oracle.jsonl                # compare with oracle_sha256 in expected/meta.json
```

On `main`, the diff should be empty and the hash should equal the one in `expected/meta.json`. `--shard I/N` and `--jobs N` split the work; the merged `oracle.jsonl` is the same.

Coverage, for a jar that has the `SanySettings` API (`dc6a944` and later; among releases, v1.8.0 on):

```sh
go build -o .work/staticreach ./cmd/staticreach
scripts/coverage prepare --jar .work/jar/tla2tools.jar --out .work/prep --staticreach .work/staticreach
scripts/coverage record --prep .work/prep --java "$JAVA_HOME/bin/java" --out .work/cshard
scripts/coverage merge --prep .work/prep --java "$JAVA_HOME/bin/java" --out .work/coverage .work/cshard
scripts/coverage summary --label v1.8.0 --commit "$commit" .work/coverage
scripts/coverage selftest --prep .work/prep --java "$JAVA_HOME/bin/java" --work .work/selftest
```

Without `--gate`, `merge` reports the adapters as `gate-failed` and `simplified` equals the headline. To run the gate locally, record the oracle on both jars and count again:

```sh
scripts/coverage rewrite --jar .work/jar/tla2tools.jar --staticreach .work/staticreach --adapter ntk-recompute --out .work/jar-ntk
scripts/oracle record --jar .work/jar-ntk/tla2tools.jar --java "$JAVA_HOME/bin/java" --out .work/oracle-ntk
scripts/coverage gate --adapter ntk-recompute --stock .work/oracle --rewritten .work/oracle-ntk --out .work/gate.json
scripts/coverage count --prep .work/prep --gate .work/gate.json .work/coverage
```

The same three commands with `--adapter lexer-dead-arms`, or with `--adapter intraproc-dead-arms` (the gate group of the six intraprocedural and whole-program adapters), and their own directories add those records to the gate file.

`prepare` prints `supported=false` and writes an `unsupported` `coverage.json` for an older jar. `record` runs every case, or one shard with `--shard`, or a subset with `--cases FILE` or `--only RX`. A complete set of shards merges as it is; `merge` needs `--cases` or `--partial` only after `record --cases` or `--only`.

To try a publish without pushing, from a clean checkout of `main` with tags fetched:

```sh
scripts/publish --label v1.8.0 --result .work/oracle --coverage .work/coverage
```

## Security of the self-hosted runners

The heavy jobs run on self-hosted runners that start a fresh, ephemeral microVM for each job and discard it afterwards. Nothing persists from one job to the next except uploaded artifacts and the cache of toolchain downloads, which `scripts/toolchain` checks by hash on every use.

- The runners take jobs only for `workflow_dispatch`, `schedule` and `push` events on `main`. That is enforced on the runner side, before a job is accepted, so editing a workflow in a pull request cannot route a job to them.
- In the workflows themselves, only `workflow_dispatch` runs (and `oracle.yml`'s call to `coverage.yml`) use the self-hosted label. Pull requests get only the determinism job, on a light runner.
- Pull requests from forks need a maintainer's approval before any workflow runs.
- The workflow token has read access only, except in `poll` (which may dispatch workflows) and `publish` (which may push). Neither of those runs on the self-hosted runners. Every checkout except `publish`'s uses `persist-credentials: false`.
- Inputs that reach a shell are checked first: the commit must be 40 hex digits, the label must match `[A-Za-z0-9._-]{1,64}`, the shard count must be 1 to 32, and a jar URL must be a tlaplus release asset with a SHA-256.
