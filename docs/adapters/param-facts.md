<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# param-facts

A test decided by what every caller passes. `ThmOrAssumpDefNode.construct` tests `parms != null`, and both of its callers pass a literal `null`. The only caller of `StandardModules.isDefinedInStandardModule(SemanticNode)` passes `this`. The adapter runs the intraprocedural analysis over the whole program, starting every parameter as unknown and narrowing it to the join of the arguments at every live call site, round after round until nothing changes (`cmd/staticreach/wholeprog.go` and `paramfacts.go`).

This is only sound if every call that can happen is one the analysis sees, so the closed world is enforced and fails closed. A method keeps unknown parameters if it is an entry point, overrides a JDK method, could be called from outside the jar or through a method handle, or has a caller the analysis couldn't follow. The whole analysis turns off if reached code uses reflection (beyond one constant `Class.forName` the scope names), unknown `invokedynamic`, native methods, or any JDK API on a list of those that can call or write by name.

On v1.8.0 it calls 5 arms dead, 4 of them in the logical scope: `ParseUnit.<init>`, `ParseUnit.handleExtensions`, `StandardModules.isDefinedInStandardModule` and `ThmOrAssumpDefNode.construct`. It shares its gate with the other intraprocedural and whole-program adapters (see the [index](README.md#the-intraprocedural-gate-group)).

<details>
<summary>The exact rule, its precondition and its assumptions</summary>

A conditional decided by what every caller passes. `ThmOrAssumpDefNode.construct` tests `parms != null`, and both of its callers pass a literal `null`; the only caller of `StandardModules.isDefinedInStandardModule(SemanticNode)` passes `this`. The adapter runs the whole-program engine (`cmd/staticreach/wholeprog.go`) on the intraprocedural engine of [null-after-deref](null-after-deref.md) and [redundant-int-retest](redundant-int-retest.md) (`intra.go`: int intervals and nullness, refined on branch edges, null after a dereference). It covers every method of one reach of every entry set of `scopes.conf` (no cut, RTA, the escape-gated callbacks).

Each method's parameters start at TOP: no fact at all, so any value the type allows. Each round analyses every reached method with the facts of the round before. For each method it joins the arguments of every invoke whose target set contains that method, skipping only invokes that round proves unreachable. The target set is the reach's own: method resolution for `invokestatic` and `invokespecial`, and the reach's virtual call record for `invokevirtual` and `invokeinterface`. The rounds stop when nothing changes. A value outside the range of a `boolean`, `byte`, `char` or `short` parameter becomes any int. In `packages=` the adapter claims only the arms this adds to the intraprocedural facts alone. In a method with a catch-any handler it claims only branches before every catch-any range and handler, because JaCoCo merges the copies of a finally block.

Why I believe it: round 0 is sound, and if round k-1's facts hold in every run then so do round k's, because every call that can run is one of the invokes joined. That rests on the closed world, which is enforced and fails closed. A method's parameters stay TOP when:

- it is an entry or overrides one;
- it is declared in a type an outside object may have: an entry's class, the application types its descriptor names, and their ancestors (the count's S5 refuses a harness with any other application supertype);
- a JDK supertype declares its signature, or the JDK can call it back;
- any method handle constant in any class names its name and descriptor;
- it is the caller of a `reflect` line, or in the line's class;
- an invoke whose targets are not known (a JDK receiver, an unresolved method) has its name and descriptor;
- the analysis of a caller failed;
- the reach has an edge into it that no enumerated invoke explains (a callback, a lambda, a string concatenation);
- no live invoke reaches it.

The whole engine is off if the escape gate did not apply, or if reached code:

- has a reflective call other than the single `Class.forName` of a constant naming the class of the method's `reflect` line;
- calls a JDK API on the engine's list of those that can invoke, instantiate or write by reflection or by name (`wpJDKReflective`: `java/lang/reflect`, `java/lang/invoke`, `Unsafe`, `java/beans`, `javax/management`, `ResourceBundle`, `ServiceLoader`, serialization and the like);
- uses a dynamic constant or an `invokedynamic` bootstrap other than `LambdaMetafactory` and `StringConcatFactory`;
- has a native application method, or one that does not decode;
- may run application code the reach does not reach, whose calls and writes would be in no round. That covers a virtual call where JVM selection can pick a method `World.Select` does not (one resolving to a package-private method that a subclass in another package redeclares, or one where `World.Select` picks a private method, which overrides nothing); an `invokespecial` of a class other than the caller's or its direct superclass; and a method that a harness subclass of a non-final outside type would inherit and run, or that the JDK would call back on one, which the reach does not reach.

The list is not exhaustive. A JDK factory lookup off it, such as JAXP's `newInstance` (reached through the XML export), is assumed to instantiate only JDK classes, as the escape gate assumes for service lookups. That holds while no system property and no `META-INF/services` file names an application class, and v1.8.0 has neither for a JDK service. Types the escape gate calls escaped (references JDK code holds) are not TOP on their own: without reflection, JDK code calls their methods only virtually, through JDK-declared signatures, which are TOP already. `escaped=top` makes them TOP all the same.

The rewrite turns each newly decided conditional into `pop` and two `nop`, or `aconst_null; ifnull` over nops where its operands are pure pushes, in place, as the intraprocedural adapters do.

On v1.8.0 it decides 5 conditionals in `tla2sany` and calls 5 arms dead; 4 are units of the logical scope, all missed: `ParseUnit.<init>` ordinal 27 arm 1, `ParseUnit.handleExtensions` 1/0, `StandardModules.isDefinedInStandardModule` 1/1 and `ThmOrAssumpDefNode.construct` 18/0. An earlier standalone prototype claimed the same four once its scanner stopped dropping call sites. `ModuleNode.getExtendedModuleSet(boolean)` 30/1 is not claimed: the XML export passes `false`, and an entry set reaches it, so the arm is live in the jar. With `escaped=top` only `isDefinedInStandardModule` is left. Its gate is the group's (`gate=intraproc-dead-arms`; see the [index](README.md#the-intraprocedural-gate-group)).

</details>
