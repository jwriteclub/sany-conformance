<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# assert-disabled (rubric-conditional)

The bodies of Java `assert` statements. The JVM runs them only with `-ea`, and the rubric doesn't pass it, so under the rubric every branch inside an assertion is dead. The adapter finds javac's `$assertionsDisabled` test in each class and leaves out the arms inside the assertion body (`cmd/staticreach/assertoff.go`).

This depends on the rubric as well as the jar, so it is checked on every run and fails closed. The rubric's JVM flags and environment must not turn assertions on, directly or indirectly (no `-ea` in any spelling, no argfiles, no agents, no `JAVA_TOOL_OPTIONS`). No class may call any of the methods that set assertion status at run time. Each class's `<clinit>` must set the flag exactly as javac does, before any of the class's code can run.

On v1.8.0 it applies to five classes and calls 22 arms dead. Two are in the logical scope: `TheoremNode.<init>` ordinal 37, both arms. It shares its gate with the other intraprocedural and whole-program adapters (see the [index](README.md#the-intraprocedural-gate-group)).

<details>
<summary>The exact rule, its precondition and its assumptions</summary>

javac compiles `assert e` in class `C` to `getstatic C.$assertionsDisabled; ifne L` followed by the check. `C.<clinit>` sets the field, first thing, to `!X.class.desiredAssertionStatus()`, which is false unless the JVM runs with `-ea` or `-esa` or code calls a `set*AssertionStatus` method first. So under the rubric's JVM flags, once the field is set, the `ifne` always jumps and every arm inside the assertion is dead.

The adapter runs the shared intraprocedural engine (`cmd/staticreach/intra.go`) over every method of `packages=` with one fact: such a `getstatic` reads 1. It decides only that `ifne`, as always jumping. JaCoCo already filters the `ifne` itself, so the units are the branches inside the body, and the dead arms are the units left out. The rewrite changes one byte: the `ifne` becomes `ifge`, which jumps whether the boolean field holds 0 or 1. The `getstatic` stays, so whatever it does (on a class whose initialisation failed it throws `NoClassDefFoundError`) it still does.

A jar run with `-ea` would take these arms, and the rewritten jar would not. That is why the rubric is part of the precondition, and why the gate, which records with the rubric's flags, is identical only under it. A class that fails any of (a) to (c) keeps its assertions:

- (a) `C` declares `$assertionsDisabled:Z` static, final and synthetic, and the `getstatic` is in a method of `C` and names `C`'s own field.
- (b) `C.<clinit>` begins with exactly javac's `ldc X.class; invokevirtual Class.desiredAssertionStatus()Z; ifne; iconst_1; goto; iconst_0; putstatic`. Nothing else jumps into them or covers them with a handler, and nothing else in the build writes the field or holds a handle to write it.
- (c) No method of `C` can run before that `putstatic`. Rapid type analysis from the static initialisers of `C`'s supertypes in the build must reach no method declared in `C` and no reflection.

Rule (c) is there because the JVM runs those supertype initialisers before `C.<clinit>`, and one of them could construct a `C` while `C` is being initialised (JLS 12.4.2), when the field still reads false. The analysis is staticreach's, with its JDK callbacks.

The whole adapter applies only if both of these hold:

- (d) The jvm-flag lines of `rubric=` (`rubric/oracle.conf`, which both the oracle and the coverage run use) contain:
  - no `-ea`, `-enableassertions`, `-esa` or `-enablesystemassertions` in any form;
  - no `@argfile`, `-XX:VMOptionsFile` or `-XX:Flags`;
  - no agent (`-javaagent`, `-agentlib`, `-agentpath`, `-Xrun`);
  - no `--patch-module`, `--upgrade-module-path`, `--module-path` (`-p`) or `-Xbootclasspath`;
  - no `-Djava.system.class.loader` or `-Djava.security.manager`.

  The rubric's env lines set none of `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS` and `JDK_JAVA_OPTIONS`.
- (e) No constant pool of the build names `setDefaultAssertionStatus`, `setPackageAssertionStatus`, `setClassAssertionStatus`, `clearAssertionStatus`, or `Unsafe`'s `staticFieldOffset` or `staticFieldBase`.

A setter called by a name built at run time needs a reflective call. The count's check S3 refuses the reflective APIs it lists (`ReflectionAPI` in `cmd/staticreach/tally.go`) in reached code unless `scopes.conf` resolves them. This rests on the same closed-world assumption as the reach analysis. It is not a proof that no other route exists. The build's classes are loaded by the JDK's application class loader, which runs none of their code when `ldc X.class` resolves a class.

A test (`TestRunnersStripJVMOptions`) checks two more assumptions. `scripts/oracle` and `scripts/verify` remove the JVM's option variables from the environment, and the harness names no assertion-status setter. I checked the JaCoCo agent by hand: none of the 171 classes of 0.8.15 names any of these.

On v1.8.0 five classes of `tla2sany` qualify and none is refused; the adapter decides 9 `ifne` and calls 22 arms inside assertion bodies dead (plus the 9 filtered `ifne` arms, which are no units). Two are units of the logical scope, both missed: `TheoremNode.<init>` ordinal 37, arms 0 and 1. The others are in methods the scope does not reach. An earlier standalone prototype made exactly the same claims. Its gate is shared with [redundant-int-retest](redundant-int-retest.md) and [null-after-deref](null-after-deref.md) (`gate=intraproc-dead-arms`; see the [index](README.md#the-intraprocedural-gate-group)).

</details>
