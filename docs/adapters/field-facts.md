<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# field-facts

This adapter handles tests decided by the values a field can hold. `ParseUnit.parseFile` tests `ToolIO.getMode() == ToolIO.SYSTEM`. `ToolIO.mode` is a private static field that starts as `SYSTEM`, and only `ToolIO.setMode` changes it. Nothing in the scope calls `setMode`, so the branch for any other mode can't run. The adapter adds fields to the whole-program analysis of [param-facts](param-facts.md) and [return-facts](return-facts.md): a field's value is its default joined with everything reachable code stores into it (`cmd/staticreach/fieldfacts.go`).

A field stays unknown if it is a constant, belongs to the JDK or to a type an outside object might have, is named by a method handle, or could be written by a store the analysis can't resolve. If reached code can write fields any other way (field updaters, `Unsafe`, `VarHandle`, reflection), every field is unknown.

On v1.8.0 it calls 3 arms dead, all in the logical scope: `ParseUnit.parseFile` ordinal 40 arm 1 (handwritten), and two arms of the range check in `TLAplusParserTokenManager.SwitchTo` (generated), whose callers only pass constants or a field nothing writes. It shares its gate with the other intraprocedural and whole-program adapters (see the [index](README.md#the-intraprocedural-gate-group)).

<details>
<summary>The exact rule, its precondition and its assumptions</summary>

In the `parseFile` example, `<clinit>` sets `ToolIO.mode` to `SYSTEM` (0), and no entry set reaches `ToolIO.setMode`, so the arm for any other mode is dead. The adapter runs the whole-program engine of [param-facts](param-facts.md) with the parameter and return facts plus a value for each application field. That value starts as the field's default (0 or null, which a read before the first write sees). Each round joins in every value a reachable `putfield` or `putstatic` stores into the field. A value out of range of a small int type becomes any int. Fields resolve as the JVM resolves them (the named class, its superinterfaces, its superclass). Only the arms this adds to the parameter and return facts are claimed.

A field is TOP (no fact at all, so any value its type allows) in any of these cases:

- it has a `ConstantValue` attribute;
- it is not an application field;
- it is declared in a type an outside object may have (or an escaped type, when those are TOP);
- a field method handle in any class names it;
- a put the engine cannot resolve shares its name and descriptor;
- a method whose analysis failed writes it.

If reached code makes a field updater, every field is TOP and nothing is excluded. Other ways of writing fields outside the bytecode turn the whole engine off, as [param-facts](param-facts.md) says: `Unsafe`, a setter or `VarHandle` lookup, a JDK API on the engine's list of those that reflect, a dynamic constant, a native method, and reflection beyond one constant `Class.forName` per `reflect` line. Serialization (`ObjectInputStream`) is reflection, so it turns the engine off too. `Object.clone` is safe: it only copies values that some reached put already stored.

On v1.8.0 every field fact holds, since reached code calls none of those APIs. The adapter calls 3 arms dead. All are units of the logical scope, and all of them were missed. The first is `ParseUnit.parseFile` ordinal 40 arm 1 (handwritten); `parseFile` has a finally block, but ordinal 40 lies before it. The other two are `TLAplusParserTokenManager.SwitchTo` 2/1 and 4/0 (generated), in `SwitchTo`'s range check. Its callers pass either a constant or `defaultLexState`, and nothing writes `defaultLexState`. The gate is the group's shared one, `gate=intraproc-dead-arms`.

</details>
