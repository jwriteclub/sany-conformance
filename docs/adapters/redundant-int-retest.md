<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# redundant-int-retest

An int test the method has already answered. `Generator.selectorToNode` returns when `temp > 1`, then tests `temp > 1` again with no store to `temp` in between, so the second test always goes the same way. `LabelNode.levelCheck` sets a boolean local to `true` once, never changes it, and ends with `body.levelCheck(...) && retVal`. The adapter tracks a range for each int local through each method, narrowing it on each side of a test, and finds the tests whose answer is fixed (`cmd/staticreach/intra.go` and `retest.go`).

It trusts only local variables, because nothing outside the method can change them. Every parameter, field, array element and return value is "any int". Methods with a `finally` block or `jsr`/`ret` are skipped. Any arm it calls dead that runs in the corpus fails the adapter.

On v1.8.0 it calls 5 arms dead: 4 in handwritten code and 1 in the generated parser. It shares its gate with the other intraprocedural and whole-program adapters (see the [index](README.md#the-intraprocedural-gate-group)).

<details>
<summary>The exact rule, its precondition and its assumptions</summary>

Take the two examples above. In `Generator.selectorToNode` the second test of `temp > 1` always jumps, so its fall-through arm and the arms only that arm reaches are dead. In `LabelNode.levelCheck` the test of `retVal` never jumps. The adapter runs the shared intraprocedural engine (`cmd/staticreach/intra.go`) over every method of `packages=` with its int facts only: an int is an interval; constants come from `iconst`, `bipush`, `sipush` and `ldc` of an Integer; the only other ranges are the ones the JVM itself guarantees (`i2b`, `i2c`, `i2s`; `lcmp` and the float and double compares in [-1,1]; `instanceof` in [0,1]). Every parameter, return value, field and array load is any int, whatever its declared type, because the JVM does not narrow what a caller or a reflective write puts there. On each edge of an int conditional the local the operand was loaded from is narrowed (against zero, or against a constant), and any store or `iinc` to the slot, or a long or double store over it, forgets that. Joins take the hull. Only `ifeq`..`ifle` and `if_icmpeq`..`if_icmple` are decided, never a switch.

Why I believe it: a local slot cannot be changed by another method, another thread, reflection or a field write, and every value the analysis does not compute is any int, so each interval holds on every run. A handler is entered with the locals before every instruction its range covers, a method with a catch-any handler (a `finally` block, whose copies JaCoCo merges) or with `jsr`/`ret` is left alone, and a conditional is decided on its in-frame at the fixed point. An arm is dead if its conditional is decided against it, or if its branch instruction is reachable by plain control flow but not by the analysis, so every dead arm traces back to a decided conditional.

The rewrite changes only the decided conditionals, in place, keeping every offset, `max_stack`, `max_locals`, the stack map and the debug tables: one that never jumps becomes `pop` (or `pop2`) and two `nop`; one that always jumps becomes `aconst_null; ifnull L` with its operand pushers turned into `nop`, which is decided only where the operands are pushed by the instructions just before it (a local load or a constant) and no jump or handler enters, and no stack map frame sits, between them.

The units left out are the dead arms only; the live arm of a decided conditional stays in the figure. The count checks every dead arm against the run, as for [lexer-dead-arms](lexer-dead-arms.md): one that ran fails the adapter. A dead arm whose branch has no unit in the scope (its method is not reached) is neither checked nor excluded.

On v1.8.0 it decides 3 conditionals in `tla2sany` and calls 5 arms dead, all units of the logical scope and none hit: `selectorToNode` ordinal 1309 arm 0 and both arms of ordinal 1317 (reached only through that arm), `LabelNode.levelCheck` ordinal 40 arm 1, and the generated `TLAplusParser.SBracketCases` ordinal 521 arm 1. An earlier standalone prototype made exactly the same claims from the same facts. Its gate, `gate=intraproc-dead-arms`, is shared with the other five members of the group: [assert-disabled](assert-disabled.md), [null-after-deref](null-after-deref.md), [param-facts](param-facts.md), [return-facts](return-facts.md) and [field-facts](field-facts.md) (see the [index](README.md#the-intraprocedural-gate-group)).

</details>
