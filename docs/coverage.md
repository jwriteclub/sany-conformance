<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Coverage

These numbers are coverage of SANY's own Java code, measured with JaCoCo while the cases run. They say how much of SANY the corpus exercises. They are not coverage of prudence or of any other implementation.

Coverage shows that code ran. It does not show that any output was checked. Output is checked only by comparing with a manifest, and a manifest records what SANY does. Mutation testing asks the second question (see [the original measurement](#what-coverage-means)).

## Logical coverage (v1)

Logical coverage is the number the pipeline measures again for every TLA+ build that has the `SanySettings` API (`dc6a944` and later; among releases, v1.8.0 on). There is no judgment in it. The same jar, toolchain, corpus and rubric give byte-identical `coverage.json`, `units.tsv.gz` and `misses.tsv`, however the cases are split into shards.

`scripts/coverage` is the whole measurement, and `.github/workflows/coverage.yml` runs it. The oracle workflow calls it for every target, and `scripts/publish` puts `coverage.json` and `misses.tsv` in the tagged tree's `expected/` and the headline in `VERSIONS.json` (see [pipeline.md](pipeline.md)).

### Current figures (v1.8.0, 9,549 cases)

Each unit is a branch outcome in `tla2sany` that can be reached from `SANY.parse`, which is how an editor calls SANY. The scope reaches 1,889 methods, 1,278 of them in `tla2sany`. These are the published figures in `expected/coverage.json`:

| | handwritten | generated | `tla2sany` all |
|---|---:|---:|---:|
| headline | 3,098 of 3,455 (89.67%) | 5,293 of 6,531 (81.04%) | 8,391 of 9,986 (84.03%) |
| `simplified` (all eight adapters applied) | 3,098 of 3,442 (90.01%) | 4,840 of 5,355 (90.38%) | 7,938 of 8,797 (90.24%) |

"Generated" is the seven JavaCC classes; "handwritten" is the rest of `tla2sany`. `simplified` leaves out the units the [adapters](#adapters) show never run.

The headline counts `tla2sany` only. The same entries also reach `pcal` (through PlusCal validation), `util`, `tlc2` and `tla2tex`. Those are reported apart, in `other_reached`, and never in the headline: `pcal` 2,755 of 3,687, `util` 85 of 116, `tla2tex` 34 of 38, `tlc2` 0 of 358.

None of these numbers can be compared with the `port` figures of [the original measurement](#what-coverage-means). The entry is `SANY.parse`, not the command line; there are seven settings; the `jj_ntk` ternary is counted; and nothing but `SANY.parse` runs.

### Adapters

The headline counts every stock unit. `coverage.json` also holds `simplified`, which leaves out the units named by the adapters that applied, and an `adapters` block that says what each adapter matched, whether it applied, and why not. An adapter removes units that provably never run. It is a bytecode rewrite, matched again on every jar and proved equivalent under the assumptions its page states. It applies only if the oracle of the rewritten jar is byte-identical to the stock one. [adapters/README.md](adapters/README.md) describes the blocks and has one page per adapter. The local runs made when each adapter was added are under [History](#history).

I have written eight.

[ntk-recompute](adapters/ntk-recompute.md) handles JavaCC's `(jj_ntk==-1)?jj_ntk():jj_ntk`. The expression always recomputes, so both arms of the memo test leave the figure. On `dc6a944` and on v1.8.0 it matches 130 sites, 129 of them in the scope: 258 units, of which 177 were hit.

[lexer-dead-arms](adapters/lexer-dead-arms.md) finds branch outcomes of JavaCC's token manager that no input can take, by running its bytecode abstractly on every input from every lexical state. `dc6a944` and v1.8.0 have the same token manager class. On both it proves dead 641 of the 3,248 outcomes it counts in the methods it claims (JaCoCo has 3,245 units in the whole class), and it rewrites 421 branch instructions: 915 units, of which 276 were hit (the live arm of a branch that is removed). The count checks the claim against every run: none of the 641 ran.

The other six share one gate, `intraproc-dead-arms`: one jar with the rewrites of every member that applies. If its oracle is identical, every member whose own precondition holds applies; if anything differs, none does. [adapters/README.md](adapters/README.md#the-intraprocedural-gate-group) explains the group.

Three of them use an abstract interpretation of each method (`cmd/staticreach/intra.go`):

- [redundant-int-retest](adapters/redundant-int-retest.md): int tests that constants or an earlier test of the same local decide.
- [assert-disabled](adapters/assert-disabled.md): assertion bodies, while the rubric runs without `-ea`. Its precondition re-reads the rubric on every run.
- [null-after-deref](adapters/null-after-deref.md): a null test of a local already dereferenced.

They leave out only the dead arms, never the live arm of a decided test. On v1.8.0 they exclude 7 handwritten units (`Generator.selectorToNode` 1309/0, 1317/0 and 1317/1, `LabelNode.levelCheck` 40/1, `TheoremNode.<init>` 37/0 and 37/1, `SANY.frontEndSemanticAnalysis` 70/1) and 1 generated unit (`TLAplusParser.SBracketCases` 521/1), none hit.

The three whole-program adapters, [param-facts](adapters/param-facts.md), [return-facts](adapters/return-facts.md) and [field-facts](adapters/field-facts.md) (`cmd/staticreach/wholeprog.go`), run the same engine over every method that one reach of every entry set reaches. Parameter values, invoke results and field values start as unknown and are joined across methods until nothing changes. The analysis assumes a closed world and enforces it. Each claims only what its kind of fact adds. On v1.8.0 they exclude 6 handwritten units (`ParseUnit.<init>` 27/1, `ParseUnit.handleExtensions` 1/0, `StandardModules.isDefinedInStandardModule` 1/1, `ThmOrAssumpDefNode.construct` 18/0, `NewSymbNode.levelCheck` 58/1, `ParseUnit.parseFile` 40/1) and 2 generated units (`TLAplusParserTokenManager.SwitchTo` 2/1 and 4/0), none hit.

## Limits

Expected output is from one JVM on one platform: Temurin 17.0.21+9 on Linux x86_64, with `rubric/oracle.conf`'s flags and `LC_ALL=C.UTF-8`. The November reference at `dc6a944` was recorded on ext4 with `en_US.UTF-8`; the pipeline's first recording of the same commit, on the same 9,453 cases, gave the same canonical oracle. `results/` shows what moves on macOS, with other JVM flags and charsets, and with other releases. Other JVM vendors and major versions were not run.

Other inputs can reach what these do not. A branch no case reaches is not shown to be unreachable.

There are smaller limits too.

- Anything SANY's plain output does not show is out of reach, except through the harness column (codes, tree and graph hashes; see [What a manifest row holds](reference.md#what-a-manifest-row-holds)). It was recorded at `dc6a944`, so only `release/2026.11.02.164701` keeps it; `main`'s manifests drop it.
- Library modules are linked into each case that parses them, so the plain command needs no `TLA-Library`. The earlier harness passed them with that property, and the results agree (`results/diff-harness.tsv`). A case that imports an unavailable module records that failure, as `B-test-model-bug156-te-9a905e` and tlx's PaxosStore wrappers do, since those are upstream files without their siblings. 173 rows list such imports in `unresolved_imports`.
- Messages include stack traces and the banner, so a JVM change can move a frame in `stderr`. `verify --soft` ignores progress lines and runs of blank lines when comparing.
- The stack trace of `E-550917c970f7`, the one `StackOverflowError`, varies from run to run, so `verify` does not compare that case's `stderr`.
- The coverage index comes from a different setup than the expected output: the wrapper with `-XX:TieredStopAtLevel=1`, not the plain command. `results/diff-harness.tsv` shows that their verdicts agree. The index also has no data for the plain command's argument handling.
- JaCoCo has a blind spot. A probe does not fire when a call throws. Lookahead routines end that way, and so do syntax-error arms, so an arm that ran can show as not reached.
- Fuzz traces and licence readings are evidence and judgment, not proof. See `LICENCES.md`.
- The maintainer's scripts in `scripts/maintainer/` built this tree from the measurement outputs, which are not here. They are kept to show how it was done; they will not run without those outputs. The exception is `refresh_upstream.py`, which moves an upstream repository's cases to a new commit in `sources.lock` from two runs of `cmd/extract`, and needs only public inputs.

### Not in logical coverage

Compared with the original measurement, logical coverage leaves out:

- `XMLExporter`, syntax-tree dumps, and the old harness's second parse and test-code translator
- the command line (`SANY.main`) and its pass
- upstream's unit tests
- guard-shape columns and the reviewed "believed dead" verdicts (the `jj_ntk` ternary is counted in the headline and left out of `simplified` by an adapter, see [Adapters](#adapters))
- precision beyond rapid type analysis with escape-gated callbacks
- a second channel for arms JaCoCo cannot see (the blind spot under [Limits](#limits)): about 20 outcomes that run show as misses, and catch handlers are not units
- the `doStrictErrorCodes=false` arm of `SANY.parse`, which the public API cannot reach and which stays one named miss
- per-case attribution
- pre-1.8 jars (see [Unsupported jars](#unsupported-jars))

## Why each case is here

An upstream set is here because it is upstream's, so upstream sets are kept whole, duplicates included. Each case I made has to state why it exists, and that reason must not depend on the order in which cases were added.

`casemap select` computes the reasons. An element is anything a case can be the reason for:

| element | what it is |
|---|---|
| branch outcome, line, method or grammar element | an entry in the coverage index |
| token kind | |
| error-code combination | verdict, error codes and warning codes |
| tlx disagreement | a way SANY and tlx disagree |
| mutant kill | a PIT mutant the case kills |
| Java crash signature | |

Each case's `why` says how many elements only it reaches and how many no upstream set reaches, and names the rarest. For a selected case, `keeps` names what no other selected or upstream case reaches. These are facts about the final set, in no particular order.

### Selection

Plain greedy set cover picks the case with the most new coverage first, which tends to keep large kitchen-sink cases. This selection works the other way. For each element no upstream set reaches, rarest first, it keeps the smallest case that reaches it, by bytes in its own files. Ties go to the case that reaches least beyond upstream, then to the id. Then it drops cases that turned out redundant, largest first. Everything else goes to `deep-cuts/`; nothing is discarded. The rule's tests are in `cmd/casemap/select_test.go`.

Mutant kills are the one kind of element where order matters. PIT stops at the first case that kills a mutant, so most mutants name one killer, and which case that is depends on the order of the run. Selection keeps each recorded killer, but that does not show a deep cut would not also kill the mutant. 20 kills credited to specs that are not kept are left out.

### Evidence cases

Coverage cannot credit some cases, so they keep a stated purpose instead. There are 86:

- the 23 OpenStart modules
- 13 specs that hit a lookahead outcome and 16 that hit a scan with its predicate false, which JaCoCo cannot record (see [Limits](#limits))
- 1 that reaches comment joining only under `XMLExporter -u`
- the 2 case-mismatch imports
- 31 more whose result moves with the environment

### Coverage kept

`casemap prove` reruns the accounting from the index and exits non-zero if anything is lost. It also recomputes the selection with the cases in reversed and in shuffled order and requires the same answer, and it requires `data/why.jsonl` to match. The index is the original measurement's, at `dc6a944` on the 9,453 cases of the November corpus:

| reached | whole suite | upstream + selected |
|---|---:|---:|
| port handwritten | 3063 | 3063 |
| port generated | 5093 | 5093 |
| port rules | 685 | 685 |
| overall handwritten | 3306 | 3306 |
| overall generated | 5270 | 5270 |
| overall rules | 685 | 685 |
| lines | 14401 | 14401 |
| methods | 1315 | 1315 |
| lookahead outcomes | 170 | 170 |
| token kinds | 270 | 270 |
| error-code combinations | 1117 | 1117 |
| tlx disagreements | 55 | 55 |
| mutant kills, primary | 7418 | 7418 |
| mutant kills, wide | 25 | 25 |
| Java crash signatures | 12 | 12 |

Upstream plus selected cases reach everything the whole suite reaches, and all of it is in this tree.

<a id="what-coverage-means"></a>

## The original measurement

The corpus was first measured at `dc6a944`, on the 9,453 cases of the November corpus. The coverage index, and the selection of every case but `model-hunt`, come from that measurement.

Coverage was measured with JaCoCo 0.8.15, per case, in fresh JVMs, under a wrapper over SANY's public API (plus `XMLExporter` on accepted specs), with `-XX:TieredStopAtLevel=1`. Those runs, and the code that built the index from them, are not in this repository; `data/` holds the result. `casemap` turns JaCoCo's probes into branch outcomes by replaying JaCoCo's own per-probe flow. It maps a production's alternatives onto class-file arms only where tokens and calls match exactly: 943 elements map, and 0 fail to.

The `port` scope is the part of SANY the command line can reach, and it is an upper bound. It is static reachability from `tla2sany.SANY.main` by rapid type analysis, with the `-d` Explorer, `XMLExporter` and `SymbolTable.toString` cut, and the `jj_ntk` ternary (the memo check) left out. A branch in `port` has not been ruled out, but that does not mean some input can take it. `data/staticreach/candidate-map.md` is the full report, and `cmd/staticreach` rebuilds it. Rebuilt from the jar, its branch table is byte-identical to the original. Its method table has one extra row, because the jar holds test classes that the measured class directory did not.

From `casemap grammar` and `casemap sources`, by JaCoCo:

| | reached |
|---|---:|
| handwritten branch outcomes in `port` | 3,063 of 3,573 (85.7%). The static map's own count, with a plain-command pass added, is 3,082 (86.3%), and 3,163 (88.5%) with upstream's unit tests |
| generated parser and lexer branch outcomes in `port` | 5,093 of 6,251 (81.5%) |
| grammar rules in `port` | 685 of 737 |
| productions entered | 87 of 88; the other is `OpenStart`, which only ever runs as lookahead |
| alternatives taken | 391 of 399; the other 8 are `OpenStart`'s |
| optionals and loops, both ways | 91 of 91 |
| syntax-error arms | 25 of 78. A patched parser sees 42 run, since a probe after a throw never fires; 27 are shown unreachable. See `FINDINGS.md` |
| `LOOKAHEAD` decisions and checks both ways | 72 of 98. A patched parser sees 68 of the 74 scans go both ways; the other 6 cannot |
| token kinds | 270 of 295; the rest cannot be returned as tokens |

Mutation testing asks whether a wrong answer would be noticed. PIT 1.30.1 changed one instruction at a time in the `port` scope's handwritten code (7,160 mutants) and ran the cases that cover each one against a recorded baseline of outcome, verdict, codes, positions, messages, syntax tree, semantic graph and level data. On macOS arm64, Temurin 17, with a time budget per mutant:

| | mutants | detected of all | detected of those some case covers |
|---|---:|---:|---:|
| handwritten, main run | 7,160 | 80.5% | 87.4% |
| handwritten, with 72 specs written for what survived (`inspection-pit-survivors`) | 7,160 | 83.3% | 90.5% |
| parser action code from `tla+.jj`, main run | 1,570 | 90.0% | 91.3% |
| parser action code, with those specs | 1,570 | 93.2% | 94.5% |

Of the 963 mutants that survived the main run, 677 still survived a wider second look on Linux. Each was then read and marked: 324 as dead or guarded, 264 as equivalent-looking, and 79 as visible only through something not compared. 10 were read as real gaps that nothing kills yet. Those marks are judgments, and 14 marked dead or guarded were later killed by a spec.

The PIT run compared more than the plain command prints, so a kill there is not necessarily a kill by this repository's manifests alone. The manifests record the plain command's output, with no level data; only those on `release/2026.11.02.164701` also keep the harness column.

## How it's measured

### The unit

A unit is a JaCoCo branch outcome on a stock class: (class, method, descriptor, instruction ordinal, arm). The ordinal counts real opcodes. The arm is JaCoCo's own arm number: for a two-way branch, 0 falls through and 1 jumps. JaCoCo 0.8.15's filters apply, so a synthetic method or a compiler-generated branch is not a unit. The classes measured are the jar's, byte for byte; instrumentation is in memory only.

### What runs

Each case runs in its own JVM under the JaCoCo agent, in a private copy of the case, with `rubric/oracle.conf`'s JVM flags and environment and its own `java.io.tmpdir`. The JVM runs `tools/harness/LogicalProbe.java`. It calls `SANY.parse` once for each of the seven settings in `rubric/coverage.conf`, in this order:

1. the default settings
2. syntax only
3. no level checking
4. `validAstSettings()` (no lint, no PlusCal check)
5. no PlusCal check
6. every code elevated to an error
7. every code suppressed

Its output is the harness itself: a `SilentSanyOutput` whose `log` formats each message as `SimpleSanyOutput` does (`String.format` with the arguments, which runs their `toString`) and then discards the text. So message formatting counts as it would for any real caller. The harness calls nothing else in tla2tools.

A timeout, a nonzero exit, a missing exec file or a malformed result fails the run after one retry; there is no partial credit. Cases in `rubric/quarantine.tsv` are skipped, as for the oracle.

A case pinned by `discard-case` in `rubric/coverage.conf` keeps its result row but contributes no probes. Today that is only `E-550917c970f7`. A `StackOverflowError` strikes at a different depth in each run, so the handlers and `finally` blocks it unwinds through differ (it gave three different exec files in six runs). The pin decides, never the run. A pinned case must throw a `discard-on-throw` class under every setting, and any other case that throws one under any setting fails the run.

### What counts

`staticreach count` keeps the outcomes of methods that the `logical` scope in `cmd/staticreach/scopes.conf` reaches. That scope is rapid type analysis from exactly the stock methods `LogicalProbe` invokes, with JDK callbacks gated on escape (below). It cuts `SymbolTable.toString`, as `port` does, and three arms: the two `-DTLA-Print` dumps in `ParseUnit.parseFile` and `showPlainFormulae` in `SemanticNode.toString()`. Arm cuts are anchored by bytecode, not by line. Each names the call its arm leads to and how many arms must match, and any other number fails the run.

### Escape-gated callbacks

Plain rapid type analysis gives every instantiated class all its JDK callbacks (`toString`, `equals`, `compareTo`: every method whose exact signature a JDK supertype declares), in case the JDK calls them. Since coverage-version 4, the `logical` scope keeps them only for a class with an ancestor in the escaped set, meaning some reference to such an object may reach code outside the application. `finalize` is always kept, and lambda objects are never gated.

`cmd/staticreach/escape.go` computes the set with a dataflow over every reached method, iterated with reachability to a joint fixed point. A value escapes when it is:

- passed to JDK, native or harness-overridable code, or to a call that a lambda object or a JDK proxy may answer
- stored into an array, or into a field, parameter or return slot of non-application type
- captured by `invokedynamic`, or thrown

Through a method handle, what the handle returns escapes: its return type, constructed class or field type. Classes with a JDK superclass, the entries' parameter and return types, and the classes of instance and constructor entries start escaped. A class or method type constant in reached code escapes the types it names. `staticreach graph` writes the first site per type and the withheld callbacks to `escapes.tsv`.

### Why it is sound

The gate adds no claim about what any particular JDK method does. It keeps the assumptions plain rapid type analysis already makes: native and JDK code call application methods only as callbacks or through method handles the application made, and they create application objects only through the reflective calls S3 checks in reached code. (A JDK service lookup that instantiates an application class named in `META-INF/services` would break both; v1.8.0 has none for a JDK service.)

Under those assumptions, JDK code can call an overridden method only on an object it holds, and it can get one only through the channels above. An application object gets a non-application static type only at a counted site, and anything the JDK hands back was already escaped.

Unmodeled bytecode (constant dynamic, `jsr`, an unknown opcode, inconsistent frames) fails closed: the scope falls back to plain callbacks, shown in the count's log and in `coverage.json` (`scope.callbacks.gate` is `aborted`). S5 also fails if the harness class has an application supertype the gate does not treat as external.

### What the gate changes

On v1.8.0 the gate drops 16 methods: 1,905 reached become 1,889, and 1,284 in `tla2sany` become 1,278. The `tla2sany` ones are the `toString` of `ModuleRelationships`, `ExternalModuleTable`, `Generator$Selector` and `ParseUnitRelatives`, plus `Strings.indent` and `Strings.<clinit>`. That removes 16 handwritten units, all misses, and no generated ones: v1.8.0 has 3,455 handwritten units and 9,986 in all, as in [the current figures](#current-figures-v180-9549-cases). None of the dropped methods ran anywhere in the full corpus (S1).

### Checks

Any failure stops the count with no output.

- S1: every method that ran is reached by the scope. A reachability gap fails loudly; it is fixed in `reach.go`, never by a whitelist.
- S2: nothing a cut removes ran.
- S3: no unresolved reflection in reached code; method cuts have no direct callers.
- S4: every per-arm row lines up with a branch instruction of the same opcode, and the per-arm rows sum to JaCoCo's per-method counters.
- S5: the harness invokes exactly the scope's entries (also a unit test), and the harness is exactly `LogicalProbe.class`, with no inner or anonymous classes. It reads or writes no field of a stock class, and its application supertypes are all types the escape gate treats as external.
- Inputs: merge recomputes the provenance (rubric files, harness, scopes, scripts, the `staticreach` and `BranchProbes` sources, JVM) for the current checkout and requires the shards' to equal it. `staticreach srchash` must show the binary was built from the checkout's sources. `BranchProbes report` fails on exec data that matches no class of the jar, and an arm cut must sit on a two-way conditional with arms 0 and 1.

### Determinism

`scripts/coverage selftest` records the 300 cases of `rubric/coverage-sample.txt` three ways (one shard with one job, three shards with three jobs, seven shards with two jobs) and requires identical bytes. Pull requests that touch the measurement run it. Outputs are sorted, gzip headers carry no name or time, and percentages are integer arithmetic. Exec files and JaCoCo XML are diagnostics only: they carry session times.

### Unsupported jars

A jar without `SanySettings`, `SilentSanyOutput` and the four-argument `SANY.parse` (every release before v1.8.0) gets `coverage.json` with status `unsupported` and the reason, and the workflow still succeeds. Only a missing class or a missing four-argument `parse` means unsupported. If `javap` fails, or the harness does not compile against a jar that has the API, `prepare` exits 2 and the workflow fails.

## History

I measured logical coverage locally while the corpus and the measurement were still changing. Each row is on the corpus as it stood that day; the 2026-12-05 and 2026-12-06 runs discard `E-550917c970f7`. The 2026-12-05 runs came before coverage-version 4 and used plain callbacks. The later v1.8.0 rows with 3,471 handwritten units probably did too, since 3,471 is 3,455 plus the 16 units the escape gate drops. `simplified` here applies only the adapters named.

| date | tlaplus | cases | figure | handwritten | generated | `tla2sany` all |
|---|---|---:|---|---:|---:|---:|
| 2026-12-05 | `dc6a944` | 9,453 | headline | 3,055 of 3,475 (87.91%) | 5,270 of 6,507 (80.99%) | 8,325 of 9,982 (83.40%) |
| 2026-12-05 | `dc6a944` | 9,453 | `simplified`, ntk-recompute | 3,055 of 3,475 (87.91%) | 5,093 of 6,249 (81.50%) | 8,148 of 9,724 (83.79%) |
| 2026-12-05 | v1.8.0 (`5073dc5`) | 9,453 | headline | 3,052 of 3,471 (87.93%) | 5,291 of 6,531 (81.01%) | 8,343 of 10,002 (83.41%) |
| 2026-12-05 | v1.8.0 (`5073dc5`) | 9,453 | `simplified`, ntk-recompute | 3,052 of 3,471 (87.93%) | 5,114 of 6,273 (81.52%) | 8,166 of 9,744 (83.81%) |
| 2026-12-06 | v1.8.0 (`5073dc5`) | 9,474 | headline | 3,082 of 3,471 (88.79%) | 5,291 of 6,531 (81.01%) | 8,373 of 10,002 (83.71%) |
| 2026-12-06 | v1.8.0 (`5073dc5`) | 9,474 | `simplified`, ntk-recompute | 3,082 of 3,471 (88.79%) | 5,114 of 6,273 (81.52%) | 8,196 of 9,744 (84.11%) |
| 2026-12-06 | v1.8.0 (`5073dc5`) | 9,474 | `simplified`, ntk-recompute and lexer-dead-arms | 3,082 of 3,471 (88.79%) | 4,838 of 5,358 (90.29%) | 7,920 of 8,829 (89.70%) |
| 2026-12-06 | v1.8.0 (`5073dc5`) | 9,542 | headline | 3,082 of 3,471 (88.79%) | 5,293 of 6,531 (81.04%) | 8,375 of 10,002 (83.73%) |
| 2026-12-06 | v1.8.0 (`5073dc5`) | 9,542 | `simplified`, ntk-recompute | 3,082 of 3,471 (88.79%) | 5,116 of 6,273 (81.56%) | 8,198 of 9,744 (84.13%) |
| 2026-12-07 | v1.8.0 (`5073dc5`) | earlier run | `simplified`, the three intraprocedural adapters, before and after | 3,091 of 3,471 (89.05%), then 3,091 of 3,464 (89.23%) | 5,293 of 6,531, then 5,293 of 6,530 | |
| 2026-12-07 | v1.8.0 (`5073dc5`) | earlier run | `simplified`, the group's six adapters, before and after the whole-program three | 3,091 of 3,448 (89.65%), then 3,091 of 3,442 (89.80%) | | |
| published | v1.8.0 | 9,549 | see [the current figures](#current-figures-v180-9549-cases) | | | |

Notes on the rows:

- 9,453 is the November corpus. 9,474 is `main` with `model-hunt`, before the tlaplus sets moved to v1.8.0; 9,542 is after the move (68 cases added, 18 changed; `sources.lock`).
- Methods reached (`tla2sany` ones in parentheses): on 2026-12-05, 1,900 (1,280) at `dc6a944` and 1,905 (1,284) on v1.8.0; on 2026-12-06, 1,905 on v1.8.0 over 9,542 cases.
- The two generated outcomes the move adds are in `matchFcnConst`'s new checks for `@` in a binder: `A-sem-atlegitimateusestest` reaches both, and `A-syn-at-043` one of them. The v1.8.0 checks `rejectAtLabel`, `rejectAtField` and the `@` check in `Identifier` are reached by the new cases too, but the corpus already reached each of their outcomes, and `rejectAtLabel` #34 arm 0 stays a miss.
- On 9,542 cases the ntk-recompute gate was identical (oracle `087484c005aa`). The handwritten cell of that row follows from the other two (8,198 - 5,116 and 9,744 - 6,273).
- The 9,474 recount used the ntk-recompute gate record from the day before (9,473 cases).
- The two 2026-12-07 rows are recounts of an earlier coverage run of the same jar, the first without the gate records of ntk-recompute and lexer-dead-arms, the second with only the group's gate record. In both the headline, `units.tsv.gz` and `misses.tsv` are unchanged.
- Also reached, outside the headline, at `dc6a944` on 2026-12-05: `pcal` 2,747 of 3,717, `util` 83 of 134, `tla2tex` 34 of 38, `tlc2` 0 of 358.

Each adapter's gate was first run locally, and each time the oracle of the rewritten jar was the stock oracle byte for byte:

| gate | date | tlaplus | cases | oracle (sha256) |
|---|---|---|---:|---|
| ntk-recompute | 2026-12-05 | `dc6a944` and v1.8.0 | 9,453 | `2133cb878c6a` and `64fb9a10989b`, the r1 oracles on that corpus |
| lexer-dead-arms | 2026-12-06 | v1.8.0 | 9,474 | `6405cd33b2dd` |
| `intraproc-dead-arms`, the three intraprocedural rewrites | 2026-12-07 | v1.8.0 | 9,548 | `f352776f35c4` |
| `intraproc-dead-arms`, all six rewrites | 2026-12-07 | v1.8.0 | 9,549 | `53eadb75f778` |
