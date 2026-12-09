<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Other implementations

I also run the corpus against other TLA+ front ends: prudence, manyan, tlx and WarpSpec. Every hour the pipeline checks each one's upstream branch. When it has moved, or the expected output on `main` has, the pipeline builds the new commit, runs it over the corpus and scores it against SANY's recorded output. The results are on each implementation's page ([prudence](results-prudence.md), [manyan](results-manyan.md), [tlx](results-tlx.md), [WarpSpec](results-warpspec.md)) and in `results/implementations/<name>/`.

A disagreement says only that the two differ. I use SANY as the reference because it is what TLC and the Toolbox use, not because it is always right.

## What is scored

Each implementation is run on every case in `sets/` and `deep-cuts/`, and its answer is reduced to the fields of the logical tier (`rubric/tiers.conf`): accept or reject, the first error's position (`module:line:col`), and the class of error that SANY's `-error-codes` exit would report (4 for a semantic or level error, 255 for a parse error, a missing module or a cycle). The scorer compares those fields with `expected/oracle.jsonl` on `main` and gives two figures.

| figure | counts a case as agreeing when |
|---|---|
| verdict | both accept, or both reject |
| logical | both accept; or both reject with the same first position and the same class |

Cases where stock SANY crashes, cases with no recorded output, and the five generated cases whose files are written from a recipe (268 MB to 5.4 GB each) are not scored. The generated cases are not run at all. A case where the implementation crashes, runs out of memory or time, or gives no answer counts as a disagreement and is listed as such.

The scorer is deterministic: the same implementation commit, adapter and expected output give byte-identical results. No person or model is in the loop.

## How it works

`implementations/targets.tsv` lists each implementation: its name, its upstream repository and the branch I track. `implementations/<name>/` holds its adapter. `build.sh` builds the implementation from a checkout, and `adapter.py` says how to run it and how to read its answer. `scripts/impl` does the rest:

```sh
scripts/impl poll [--dry-run]                     # dispatch implementations.yml where a run is due
scripts/impl toolchain [--check]                   # fetch the pinned Rust; print shell exports
scripts/impl build <name> <checkout> <out>         # implementations/<name>/build.sh with a pinned toolchain
scripts/impl run <name> <build> <out>              # run every case in a private copy of the corpus
scripts/impl score <rows.jsonl> <out>              # score rows against expected/oracle.jsonl
scripts/impl publish <name> <artifact> [--push] [--commit C]  # validate, re-score, commit results and the page section
scripts/impl page <name> [--check]                 # regenerate the page section from results/implementations/<name>/
scripts/impl selftest                              # run, score and publish a fixture adapter, offline, in seconds
```

### Polling

`implementations-poll.yml` runs `scripts/impl poll` at minute 41 of every hour, on a push to `main` that touches its inputs, and by hand. For each implementation, `poll` reads the tip of the tracked branch and works out a key from the inputs of a run. It dispatches `implementations.yml` when that key is due, as set out below. The key is the first 16 hex digits of a SHA-256 over:

- the name and the tip commit;
- every file of `implementations/<name>/` and of the paths its `extra-files` lists (see [The adapter interface](#the-adapter-interface)). These files are the adapter, and their SHA-256 goes into `meta.json`, which publish checks against `main`;
- `scripts/impl` and `scripts/verify`;
- `implementations/limits.conf` and `implementations/toolchain.lock`;
- `.github/workflows/implementations.yml`;
- the corpus identity;
- the SHA-256 of `expected/oracle.jsonl`.

The corpus identity is a SHA-256 over the git tree ids at `HEAD` of `sets/`, `deep-cuts/` and `libs/`, the directories a run copies and reads its cases from. A change to any case file, manifest or support module changes it; a commit elsewhere does not, and a shallow checkout gives the same value. Uncommitted changes under those directories (tracked or untracked) change it too, so a run from such a tree warns and will not be published. The run records the identity as `corpus_sha256` in `meta.json`, and publish checks it against `main` as it does the oracle.

`expected/meta.json` and `upstream/latest` are not inputs. They only label the expected output on the page.

The workflow's push `paths` filter lists exactly these inputs. `scripts/impl selftest` checks that the filter covers every one of them, including each path an `extra-files` lists, and `implementations-selftest.yml` runs that selftest on every pull request that touches `implementations/`, `scripts/impl`, `scripts/verify` or an `implementations*.yml` workflow. So a new input without a matching filter fails its pull request.

The run's name is `impl <name> <commit> key <key>`, which is how `poll` finds it. `poll` dispatches `implementations.yml` when

- no run with that key is queued, running or successful;
- that key has not failed twice (cancelled runs do not count); and
- no run of that implementation, with any key and in any state, was created in the last 55 minutes (a little under an hour, because the scheduled poll starts a few minutes late by a varying amount).

A queued or running run whose key is no longer current is cancelled. A run dispatched by hand keeps the key `manual`, and `poll` never counts it, cancels it or takes it as up to date. `poll` reads the 1,000 most recent runs of `implementations.yml`, so a key whose runs are all older than that counts as never run, and is run once more. It prints one line per implementation saying what it did and why. Without `GITHUB_TOKEN`, `--dry-run` still prints each target's tip and key.

Until the oracle workflow has published `expected/oracle.jsonl` there is nothing to score against. `poll` says so and dispatches nothing, and `run`, `score`, `publish` and `page` stop with a one-line error.

### The run and publish jobs

`implementations.yml` has two jobs. The run job builds and runs the implementation on a self-hosted runner and uploads its rows. It has read-only permissions, no secrets and no persisted credentials, and it fetches the upstream commit with `--depth 1`, so `build.sh` sees no history. The publish job runs elsewhere and never executes upstream code. It checks every row against the schema below, recomputes the score itself from the rows and `expected/oracle.jsonl`, and commits `results/implementations/<name>/` and the generated section of the implementation's page to `main`. Runs of one implementation never overlap (there is a concurrency group per name).

## The adapter interface

An adapter is `build.sh` and `adapter.py` in `implementations/<name>/`, and optionally an `extra-files` list.

### build.sh

`implementations/<name>/build.sh <checkout> <out>` builds from a clean checkout at the upstream commit into `<out>`. Where it can, it builds offline once dependencies are fetched, with the toolchain `scripts/impl` puts on `PATH` (`implementations/toolchain.lock`). It prints one line `version <text>` (at most 200 characters) on standard output, naming what it built. Everything else it prints is passed through to the log. The build is limited to `build_timeout_s`.

It runs under `bash`, with the checkout as its working directory and a clean environment:

| variable | value |
|---|---|
| `HOME` | the caller's, or the system temporary directory if it is unset |
| `PATH` | the pinned Rust when installed, the directory of the `go` that `setup-go` installed, then `/usr/local/bin:/usr/bin:/bin` |
| `LC_ALL` | `C.UTF-8` |
| `TZ` | `UTC` |
| `CARGO_HOME` | default `~/.cargo`; nothing is cached between runs, so dependencies are fetched fresh each time |
| `CARGO_TERM_COLOR` | `never` |
| `GOTOOLCHAIN` | `local` |
| `GOFLAGS` | `-trimpath` |
| `SOURCE_DATE_EPOCH` | the commit's time |
| `IMPL_JOBS` | the CPU count |

Rust comes from the standalone tarball without rustup, so an upstream `rust-toolchain.toml` is ignored. After `build.sh` finishes, `scripts/impl` writes `<out>/version.txt` and `<out>/build.json` (the commit, its commit date, the version and the tool versions), so `build.sh` must not use those two names.

### extra-files

An adapter that also builds code from elsewhere in this repository lists it in `implementations/<name>/extra-files`: one repository-relative path per line, a file or a directory, with `#` starting a comment. prudence lists its driver `cmd/compare`, and tlx its wrapper `tools/tlxcheck`. Without `extra-files` the adapter is its directory alone.

Every regular file under those paths counts as part of the adapter, so a change to any of them changes the poll key, the `adapter_sha256` in `meta.json` and what publish compares with `main`. The walk is sorted and leaves out build output and bytecode: directories named `target`, `__pycache__`, `.git`, `.work` or `node_modules`, and `*.pyc` and `*.pyo` files.

The list is checked strictly. A bad one fails `build`, `run`, `publish` and that implementation's poll. Each path

- must be relative, with no `.`, `..` or empty part;
- must exist;
- must not be in or above `results/`, `expected/`, `.git`, `.work/` or another implementation's directory, either as written or once symbolic links are resolved;
- must not lead out of the repository.

Publish writes `results/`, so a dependency there would make every publish dispatch a new run. `.work/` holds the run job's untrusted checkout and publish's downloaded artifact.

A symbolic link inside a listed directory (or inside `implementations/<name>/`) counts as the regular file it points to, provided that file is inside the repository and outside those same areas. A link anywhere else, or to a directory, is refused.

### adapter.py

`implementations/<name>/adapter.py` defines either

- `argv(build, case)`, returning the command for one case, run with the case's private directory as the working directory, and `parse(rc, stdout, stderr, case)`, returning a row; or
- `batch(build, cases, jobs)`, yielding rows, for an implementation that is a library rather than a command.

`build` is the absolute path of `<out>`. `case` has `id`, `dir` (the private copy of the case directory), `root` (the root module's file name), `timeout` (seconds) and `memory_bytes`. The last two are the limits `scripts/impl` resolved from `implementations/limits.conf` for this implementation; an adapter does not read that file itself. Every case directory is in one private copy of `sets/`, `deep-cuts/` and `libs/`, made with `cp -a`, so the relative links into `libs/` resolve inside the copy, and the case's `setup.mtime` has been applied.

Before `adapter.py` runs, `scripts/impl` sets two globals in it: `verify`, which is `scripts/verify` loaded as a module (`verify.first_position(text, accepted)` reads a position from SANY-style text), and `ROOT`, the repository root.

For `argv`, `scripts/impl` runs each case with a wall-clock time limit and an address-space limit (`RLIMIT_AS`) from `implementations/limits.conf`, in a new process group that it kills whole on timeout. A timeout gives a row with status `timeout`, and a signal (a negative exit status) gives a row with status `crash`, both with every other field `null`. `parse` is called only otherwise, so its `rc` is never negative. The command gets a clean environment (`PATH=/usr/local/bin:/usr/bin:/bin`, a private `HOME` and `TMPDIR`, `LC_ALL=C.UTF-8`, `TZ=UTC`); an optional `env(build, case)` returns more variables. `stdout` and `stderr` are strings, decoded as UTF-8 with replacement and cut at 64 MiB, with the private paths replaced: the case's private `HOME` by `$HOME`, the corpus copy by `$CORPUS`, the build by `$BUILD`, the run's scratch directory by `$WORK`. The same replacement is applied to every row's `message`.

A `batch` adapter enforces the time and memory limits itself (`case["timeout"]`, `case["memory_bytes"]`). It may yield its rows in any order. A row may carry an extra `wall_s`, which goes to `times.tsv` and is then removed. A case it yields no row for gets a row with status `no-answer`.

If a run ends early (an invalid row, or `SIGINT` or `SIGTERM`, which `run` turns into an exit that runs cleanup), `scripts/impl` closes a `batch` generator, so the adapter's `finally` blocks run before the private corpus copy is removed. An adapter that starts processes should kill them there rather than wait for them. The `argv` path likewise kills the cases running and drops the ones not started.

### Rows

A row is one JSON object per case:

| field | value |
|---|---|
| `id` | the case id (a row from `parse` may leave it out; `scripts/impl` fills it in) |
| `status` | `ok` (the implementation gave an answer), `crash`, `timeout` or `no-answer` |
| `verdict` | `accept` or `reject` when `status` is `ok`, otherwise `null` |
| `exit_error_codes` | `0`, `4` or `255` as SANY's `-error-codes` would give, or `null`; `0` or `null` on accept, `4`, `255` or `null` on reject, `null` unless `status` is `ok` |
| `first_position` | `module:line:col` of the first error, in SANY's convention (1-based line, 1-based column in characters, a tab counts as one; `module:0:0` for a missing module; `null` on accept and unless `status` is `ok`). It must match `^[^:]*:\d+:\d+$` |
| `message` | the first error's message, at most 500 characters (the adapter cuts it), or `null`. A `crash` row may say what went wrong here |

The row must have exactly these keys. One invalid row fails the whole run, and no `rows.jsonl` is written. An adapter that cannot read an answer should return status `crash` with a message rather than guess.

Rows carry no time, path or host, so two runs of the same commit are byte-identical. Wall times go to a separate file that is published but never scored.

## Limits

`implementations/limits.conf` has one `key value` per line, and `<name>.key value` overrides a key for one implementation:

| key | default | what it limits |
|---|---|---|
| `timeout_s` | 300 | wall-clock seconds per case, as the oracle allows SANY |
| `memory_bytes` | 6 GiB | `RLIMIT_AS` of each case process (a `batch` adapter gets it as `case["memory_bytes"]` and applies it itself) |
| `jobs` | 0 | cases at once; 0 means one per CPU. `run --jobs N` caps it further |
| `build_timeout_s` | 5400 | wall-clock seconds for `build.sh` |

Two implementations have overrides. `warpspec.memory_bytes` is 4 GiB: WarpSpec's farsite case runs until the address-space limit aborts it, which takes about 209 s under 6 GiB, near the timeout. `manyan.timeout_s` is 600: manyan's 15 farsite cases take 135 to 150 s each on a fast host, too close to 300 s on a slower runner.

The limits have to fit in the run job's `timeout-minutes: 140` (the runner's VM lives 150 minutes), together with setup and the build. A manyan run is 9,544 cases at 3 jobs. Nearly all take well under a second; at a pessimistic half a second each they come to about 27 minutes. The 15 farsite cases at their measured 150 s add about 13 minutes, so with about 10 minutes of setup and manyan's C build the job ends near 50 minutes. If all 15 ran into the 600 s timeout instead, they would add 50 minutes and the job would still end near 90. A timed-out case holds one of the 3 slots for the whole timeout, so from there about 15 more cases timing out at 600 s would reach 140 minutes. `build_timeout_s` is a cap for slow Rust builds, not a budget: a build that used all 90 minutes would leave too little time for a full run of any implementation.

## What a run writes

`scripts/impl run` writes three files to `<out>`:

- `rows.jsonl`: one compact JSON row per case run (keys sorted), sorted by id;
- `times.tsv`: `id` and `wall_s`, sorted by id;
- `meta.json`: the implementation, its repository and branch, the commit and its commit date (`git log -1 --format=%cI`), the version line, the SHA-256 of the adapter's files, of `scripts/impl` and of `scripts/verify` (`verify_sha256`; it loads the manifests and sets up every case directory), the corpus commit, the corpus identity (`corpus_sha256`), the SHA-256 of `expected/oracle.jsonl`, the tool versions, the limits, the number of cases run and the ids not run (the generated cases).

`scripts/impl score` writes `summary.json` and `diff.tsv`. Each scored case is put in the first kind that fits:

| kind | when |
|---|---|
| `no-answer` | no row, or status `no-answer` |
| `crash`, `timeout` | that status |
| `sany-accepts-impl-rejects`, `sany-rejects-impl-accepts` | the verdicts differ |
| `position` | both reject at different first positions |
| `class` | both reject at the same position with a different `exit_error_codes` |

A case in none of them agrees on the logical tier; the verdict figure counts every case that reached the verdict comparison and matched. `summary.json` has `scored`, `verdict` and `logical` (each `agree` and `pct`, a string with two decimals, rounded half up as in `coverage.json`), `disagreements` by kind, `excluded` (generated, no oracle row, SANY crash) and `oracle_sha256`. `diff.tsv` has one line per disagreeing case, sorted by id: the SANY verdict, class and position, then the implementation's status, verdict, class, position and message (`-` for null; tabs and newlines escaped).

## Publishing

`scripts/impl publish <name> <artifact>` runs only from a clean checkout of `main`. The artifact may hold only `rows.jsonl`, `times.tsv` and `meta.json`, plus the run job's own `summary.json` and `diff.tsv`, which are ignored; each has a size cap. Every row must be valid and for a case of this corpus, and `meta.json` must have exactly the keys above, the repository and branch `targets.tsv` gives, a 40-hex commit (the one the workflow run was dispatched for, which the workflow passes as `--commit`) and a version line of printable characters. Publish refuses a run scored against another `expected/oracle.jsonl` than this checkout's, made over another corpus (`corpus_sha256`), with another `scripts/impl` or `scripts/verify`, with other limits, or with another adapter than `main`'s (its directory and the files its `extra-files` lists, as they are on `main`): the next poll runs it again. `limits` must have exactly the keys `timeout_s` and `memory_bytes`. A run made with `run --only` is refused too.

It then scores the rows itself and writes, in one commit by `sany-conformance implementations <implementations@users.noreply.github.com>` with the message `<name>: results at <commit12>`:

- `results/implementations/<name>/`: `rows.jsonl.gz`, `summary.json`, `diff.tsv.gz`, `times.tsv.gz` and `meta.json` (gzip with no name and mtime 0);
- the section of `docs/results-<name>.md` between the lines `<!-- BEGIN generated: scripts/impl page -->` and `<!-- END generated: scripts/impl page -->`, which must exist: the upstream commit, its commit date, the version (as a code span, since upstream wrote it), the expected output it was scored against, the agreement figures and the disagreements by kind;
- `IMPLEMENTATIONS.json` at the root: for each implementation the commit, its date, the version, the expected output (the `upstream/latest` label, tlaplus commit and SHA-256) and the figures.

The commit is made with a private index, so the working tree is not touched. If it would not change the tree, nothing is committed. Without `--push` it is a dry run that prints the commit it made. With `--push` it pushes atomically to `main`, and exits 75 when the push loses a race; the workflow then fetches `main` and tries again, up to 20 times. Every other refusal is final.

## Running locally

```sh
eval "$(scripts/impl toolchain)"                   # Rust 1.100.1 into .work/impl-toolchain/
git clone https://github.com/soasme/manyan .work/src/manyan
scripts/impl build manyan .work/src/manyan .work/build/manyan
scripts/impl run manyan .work/build/manyan .work/out/manyan    # --jobs N, --only RX, --timeout S to try things
scripts/impl score .work/out/manyan/rows.jsonl .work/out/manyan
```

Go comes from your `PATH` locally and from `setup-go` (the version in `implementations/toolchain.lock`) in the workflow.
