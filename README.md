<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# sany-conformance

This repo contains a test corpus for SANY, the parser and semantic checker in the TLA+ tools. It holds 9,549 TLA+ modules. Each one comes with the exact output stock SANY gave on it, so another implementation or a later build can be compared with it case by case. The repository also has the scripts that run those comparisons.

**This is not a correctness suite.** The cases aren't chosen because they're right or wrong TLA+. Each case is here because it exercises branches in the Java implementation. The core suite is assembled from publicly available TLA+ files. In addition, a number of cases were generated through fuzzing and agent-guided mutation. Together they provide the inputs you need to write a compatible implementation of SANY. An implementation that matches all of these should be substantially accurate.

## What's in the tin

The cases come from three places:

- **4,198 modules from the TLA+ project and other open-source projects** (tlapm, tlx, tree-sitter-tlaplus). All of them are in `sets/`, unchanged, duplicates included.
- **1,581 modules I generated**: mutants of upstream specs, fuzzer output, short inputs generated from SANY's grammar, and specs that language models wrote, aimed at specific parts of SANY's code. These all cause the Java code to execute branches that it does not with the other examples. Five of them are hundreds of megabytes to gigabytes of tabs and line feeds (enough to overflow SANY's line and column counters), so the repo holds a recipe and the scripts write the file when they need it.
- **3,770 deep cuts**, kept in `deep-cuts/` as extra test data. They were all generated in the same way as the other generated cases. Some of them are useful for finely exercising very specific code paths, but one of the other sources also executes those paths, so they are not strictly necessary for comparison.

## Which SANY

I run the suite against recent versions of TLA+. The `main` branch tracks the most recent release tag, currently v1.8.0, while other releases and upstream commits get their own branch:

| branch | expected output from |
|---|---|
| `main` | the latest release |
| `release/v1.7.0` to `release/v1.7.4` | those releases |
| `release/<date>`, like `release/2026.11.26.020825` | development builds between v1.7.4 and v1.8.0 |

Every recording is also tagged, as `oracle/<label>-<commit>/r<N>`, and tags never move. `VERSIONS.json` lists them all. See [docs/versions.md](docs/versions.md) to pick one.

One of my CI servers runs these when the upstream changes, with a pinned JDK, JVM flags and environment, running `java -cp tla2tools.jar tla2sany.SANY <file>` with and without `-error-codes`. Recording the same build twice gives the same bytes. The versions really do differ: the corpus was first recorded on tlaplus `dc6a944` in November, and today v1.7.4 gives a different verdict from that build on 442 cases, and v1.8.0 on 64 (see [docs/versions.md](docs/versions.md#what-is-recorded)).

## What's not in the tin

Despite my best efforts (and tens of billions of tokens spent on guided fuzzing) some paths in SANY simply can not (yet!) be triggered by any input I found. The pipeline measures what's left on every build new enough to support it: branch outcomes in `tla2sany` that can be reached from `SANY.parse`, which is how an editor calls SANY ([docs/coverage.md](docs/coverage.md)). On v1.8.0:

| | handwritten | generated parser and lexer |
|---|---|---|
| covered | 3,098 of 3,455 (89.67%) | 5,293 of 6,531 (81.04%) |
| simplified | 3,098 of 3,442 (90.01%) | 4,840 of 5,355 (90.38%) |

"Simplified" leaves out branches that provably never run, like JavaCC's lookahead cache or lexer states no character can reach. Each rule comes with a proof, _and_ CI checks it on every build by deleting those branches and confirming SANY's output doesn't change on any case. The rules are in [docs/adapters/](docs/adapters/README.md). I am confident that the simplified codebase represents the actual surface of SANY to match when creating ports (but of course the un-simplified results are also included here for completeness).

Every miss is listed in `expected/misses.tsv`. Most of what's left is defensive code: `toString` methods nothing calls while parsing, and checks for states the grammar can't produce. As a practical matter, none of these branches are triggered on any public TLA+ file that I could find, so for editors and similar tools, the cases here represent a very good starting point for behavior.

## Documentation

- [docs/compare.md](docs/compare.md): comparing an implementation with SANY, checking a SANY build, reading the report, and verifying.
- [docs/versions.md](docs/versions.md): which tag to use for which SANY, and what a tag holds.
- [docs/coverage.md](docs/coverage.md): what the coverage numbers count, and why each case is here.
- [docs/adapters/](docs/adapters/README.md): the rules behind the simplified numbers.
- [docs/pipeline.md](docs/pipeline.md): how the recording works, and how to run it yourself.
- [docs/reference.md](docs/reference.md): the sets, the manifest format, the stock check, and the full repository layout.
- [docs/implementations.md](docs/implementations.md): how other TLA+ front ends are built, run and scored against SANY every hour.
- [docs/results-prudence.md](docs/results-prudence.md): the published results for prudence.
- [docs/results-manyan.md](docs/results-manyan.md): results for [manyan](https://github.com/soasme/manyan), front end against SANY and checking against TLC.
- [docs/results-tlx.md](docs/results-tlx.md): results for [tlx](https://github.com/tlaplus-x/tlx), front end against SANY.
- [docs/results-warpspec.md](docs/results-warpspec.md): results for [WarpSpec](https://github.com/praveenperera/warpspec), front end against SANY.
- [FINDINGS.md](FINDINGS.md): oddities in SANY that this work turned up, with reproducers.
- [LICENCES.md](LICENCES.md): how each kind of case is licensed, and what needs a human look.

## Quick start

Want to compare a SANY port to the stock version? There's lots out there, but I develop [Prudence](https://github.com/jwriteclub/prudence), so I'll provide examples for that. Comparing the corpus against any other TLA+ parser should be substantially similar.

The same tool that scores prudence every hour runs locally. It needs Python 3, Go and a prudence checkout:

```sh
git clone https://github.com/jwriteclub/prudence .work/src/prudence
scripts/impl build prudence .work/src/prudence .work/build/prudence
scripts/impl run prudence .work/build/prudence .work/out/prudence      # every case; --only RX for a few
scripts/impl score .work/out/prudence/rows.jsonl .work/out/prudence    # summary.json and diff.tsv
```

[docs/implementations.md](docs/implementations.md) says how runs are scored and how to add an adapter for another parser. The older `scripts/compare.sh`, which compares every error against prudence v0.2.1, and checking a SANY build are in [docs/compare.md](docs/compare.md).

## Licence and provenance

My code and my cases are Apache-2.0 (`LICENSE`). Each upstream has its own licence. `LICENCES.md` explains how each kind of case is licensed.

Upstream repositories and commits are pinned in `sources.lock`. Each manifest row's `source` field says where its case came from: repository, commit and path for upstream cases; generator, parent, model and target for mine.
