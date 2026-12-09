<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Adapters

The simplified coverage figure leaves out branch outcomes that can be shown never to run. Each adapter is one kind of transformation, a pattern over SANY's Java bytecode that is matched again on every jar. So it is a generic rule about the shape of bytecode, never a list of offsets or functions.

Coverage is always measured on the stock jar. An adapter only says which branches to leave out of the simplified figure, so the headline figure, `units.tsv.gz` and `misses.tsv` are the same with or without adapters.

Each adapter comes with an argument for why it is sound, and a precondition that is checked on every jar and fails closed. Then there is a gate: the oracle is recorded again on a jar with the dead branches removed, and it has to be byte-identical to the stock oracle on the whole corpus. The rewritten jar is only used for that comparison. Every reported figure comes from the stock jar. An adapter counts in `simplified` only when its precondition holds and its gate is identical.

| adapter | what it leaves out |
|---|---|
| [lexer-dead-arms](lexer-dead-arms.md) | branch outcomes of JavaCC's token manager that no input can take: branches left with one arm or none, and dead cases of switches |
| [ntk-recompute](ntk-recompute.md) | both arms of JavaCC's `jj_ntk` memo test |
| [redundant-int-retest](redundant-int-retest.md) | arms of int tests decided by constants or by an earlier test of the same local, and the arms only they reach |
| [assert-disabled](assert-disabled.md) | rubric-conditional: arms inside `assert` bodies, dead while the rubric runs without `-ea` |
| [null-after-deref](null-after-deref.md) | the null arm of a test of a local already dereferenced (or freshly allocated) on every path |
| [param-facts](param-facts.md) | arms decided by the join of the arguments at every live call site of the closed world |
| [return-facts](return-facts.md) | arms decided by the join of the values every target of an invoke returns |
| [field-facts](field-facts.md) | arms decided by a field's initial value joined with every value reached code writes into it |

**What I tried and dropped.** I also tried rules of a second kind, for arms that do nothing but throw: a `WrongInvocationException`, an `INTERNAL_ERROR` report whose message starts "Internal error", or a new unchecked JDK exception (`IllegalStateException`, `AssertionError` and the like). They came with no proof. The idea was that such arms guard states SANY's own code treats as impossible, so I could leave them out on that belief. The corpus disproved all three: it runs 6 of the 30 "Internal error" arms (among them "Unexpected selector" in `Generator$Selector.finish`), 1 of the 28 `WrongInvocationException` arms (`Generator.endOpDefNode`, on a spec that defines more recursive operators than its `RECURSIVE` declares) and 1 of the 11 unchecked throws (the bounds check in `tla2sany.utilities.Vector.checkBounds`). A defensive throw turns out not to be a reliable sign of dead code.

## The intraprocedural gate group

The six adapters from `redundant-int-retest` to `field-facts` share one analysis engine and one gate. If the gate's output is identical to the stock jar's, every member whose own precondition holds is applied. If anything differs, none of the six is.

### One engine

[redundant-int-retest](redundant-int-retest.md), [assert-disabled](assert-disabled.md) and [null-after-deref](null-after-deref.md) use one engine (`cmd/staticreach/intra.go`), a forward abstract interpretation of each method. An adapter turns on only the facts of its own shape, so it is matched, reported and excluded without the other two.

[param-facts](param-facts.md), [return-facts](return-facts.md) and [field-facts](field-facts.md) run the same engine over the whole program (`cmd/staticreach/wholeprog.go`) and join facts across methods. That is only sound if the analysis sees every call that can happen (a closed world), so the closed world is enforced and fails closed. [param-facts](param-facts.md) has the details. The three build on each other: parameters first, then return values, then fields. A member claims and rewrites only what its own kind of fact adds. If another member, or the intraprocedural facts alone, already decide an arm, it neither claims that arm nor patches its conditional.

### One gate

Each member is declared with `gate=intraproc-dead-arms`. The gate records one jar that carries the rewrites of every member that applies on the build (`staticreach rewrite -adapter intraproc-dead-arms`), and that one recording decides all of them. The record and `coverage.json` name the group in `gate.group`. Every member reports the group's gate result and the group's rewritten-class hash as its own.

### Why combining them is safe

Members may not change the same byte of a class (the rewrite checks this), so each patch lands on the stock bytes it was proved for. Each patch only removes edges its member proved are never taken, so it changes nothing another member's proof depends on.

The gate is the second line of evidence beside those proofs, as it is for [lexer-dead-arms](lexer-dead-arms.md). The corpus takes none of the dead arms in either jar, so what the gate shows is that the rewritten classes are valid bytecode and that nothing the corpus sees has changed. One identical recording shows that for every member's patch at once.

### What it costs

When the combined gate differs, it doesn't say which member is wrong. If the group suddenly stops applying, I bisect by hand: `scripts/coverage rewrite --adapter <id>` still writes one member's jar, but only the group's record counts.

I accept that because each gate is a full-corpus recording on every build, and one gate for six small rules keeps the oracle workflow at three gate recordings instead of eight.

## What `coverage.json` records

<details>
<summary>The figures and the per-adapter fields</summary>

`coverage.json` holds two figures with the same structure (handwritten, generated, all):

| block | units |
|---|---|
| `headline` | every stock unit of the scope; adapters do not touch it |
| `simplified` | the headline without the units of applied adapters |

The `adapters` block has one row per adapter: `id`, `status` (`applied`, `precondition-failed`, `no-match`, or `gate-failed` for an adapter whose gate was not run or differs), `reason` when it is not applied, `sites` matched in the jar and `sites_in_scope`, `units_matched` and `units_matched_hit` (what the shape matched among the scope's units), `units_excluded` and `units_excluded_hit` (what the adapter took out of the figure: nothing, or every matched unit that an adapter earlier by id had not already taken), the counters of the `precondition`, and the `gate` (`identical`, `differs` or `not-run`, with the two oracle hashes and the hash of the rewritten class). A hit unit only means that arm ran. An adapter that calls arms dead (every adapter but `ntk-recompute`) has `refuted`: the arms it calls dead that ran (class, name, descriptor, ordinal, arm). If there are any, its analysis is wrong on that build and it is `precondition-failed`, whatever its gate says. The intraprocedural and whole-program adapters claim arms in every method of their packages, so a dead arm whose branch has no unit in the scope (its method is not reached, or a JaCoCo filter took the branch) is neither checked nor excluded; one whose branch has units, but not that arm, still fails the check. `exclusions.tsv` lists every excluded unit with its `adapter`. No adapter can fail the count: a matcher that fails, or a gate file that cannot be read, is reported on the adapter, which then excludes nothing.

Adapters are declared in `cmd/staticreach/scopes.conf` (`adapter <id> ...`, and `adapters=` on the scope) and implemented in `cmd/staticreach`. `staticreach adapters -v` prints what each one matched and proved on a build; `staticreach rewrite` writes an adapter's jar. `scripts/coverage rewrite` and `scripts/coverage gate` wrap the gate; [pipeline.md](../pipeline.md) says where the workflows run it.

</details>
