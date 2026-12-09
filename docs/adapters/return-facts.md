<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# return-facts

This adapter finds tests decided by what every possible target of a call returns. `NewSymbNode.levelCheck` tests the result of `opDeclNode.levelCheck(...)`, and `OpDeclNode.levelCheck` is `public final` and always returns `true`, so the false arm is dead. The adapter adds return values to the whole-program analysis of [param-facts](param-facts.md): each call's value is the join of what its targets return (`cmd/staticreach/returnfacts.go`).

A call's value stays unknown unless the analysis knows every target and each one returns a known value. That rules out JDK methods and receivers, interfaces (a lambda or a proxy might implement them), types an outside object might have, and abstract or native targets. The closed-world checks are the same as for param-facts.

On v1.8.0 it calls 4 arms dead, 1 in the logical scope: `NewSymbNode.levelCheck` ordinal 58 arm 1. It shares its gate with the other intraprocedural and whole-program adapters (see the [index](README.md#the-intraprocedural-gate-group)).

<details>
<summary>The exact rule, its precondition and its assumptions</summary>

The adapter runs the whole-program engine of [param-facts](param-facts.md) with one addition. In each round, every invoke also gets a value: the join of what its targets' reachable `ireturn` and `areturn` instructions return, using the facts of the round before (a value out of range of a small int type becomes any int). It claims only the arms this adds to the parameter facts.

An invoke's value is TOP (unknown, so any value) unless the reach knows all its targets and each has a value. The guards follow from that:

- a JDK method or receiver, an array receiver, or an interface receiver (a lambda or a proxy may implement it);
- a receiver type an outside object may have;
- a class for which some instantiated class selects a JDK method or is a lambda class, since the target set lists only application methods;
- an invoke with no target;
- a target that is abstract or native, never returns normally, or whose analysis failed.

Invokes with unknown targets also make their callees' parameters TOP in [param-facts](param-facts.md). The closed world and the rewrite are the same as for param-facts.

The test has to be on a local. `NewSymbNode.levelCheck` stores `opDeclNode.levelCheck(...)` in a local and tests that. A test straight on an invoke's result that always jumps has no in-place rewrite, so the adapter never decides it.

All 4 dead arms are in `tla2sany`. An earlier standalone prototype claimed the same `NewSymbNode.levelCheck` arm. The others are `toString(int, Errors)` arms of three node classes, which the logical scope does not reach. With `escaped=top` the adapter claims nothing. The gate is the group's (`gate=intraproc-dead-arms`).

</details>
