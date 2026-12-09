<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# lexer-dead-arms

JavaCC's token manager is a large generated state machine, and many of its branch outcomes can't be taken by any input: a `case` for a state that is never active on that character, or a test that an earlier test already answered. The adapter finds them by running the bytecode of `getNextToken` abstractly, from every lexical state, on every character at once (`cmd/staticreach/lexsim.go`). It tracks the nine fields that make up the lexer's state and treats everything else as unknown. An outcome that no path takes is dead.

Anything the interpreter doesn't model counts as "could happen", so a gap in the model can only make fewer outcomes dead. It does rely on three facts: the lexical state is always a valid one, the `jjrounds` stamps are written in one known way, and the static tables are only written in `<clinit>`. Those are checked against the bytecode, and no other class may touch the token manager's fields. Two checks stand beside the proof. If any outcome it calls dead ran in the corpus, the adapter fails on that build. And the gate requires the jar with those branches removed to give byte-identical output.

On v1.8.0 it explores 1,940,870 states and finds 641 dead outcomes in 423 branch instructions, which takes 915 generated outcomes out of the figure. That reproduces every NFA and literal-DFA outcome the November review in `FINDINGS.md` called dead.

<details>
<summary>The exact rule, its precondition and its assumptions</summary>

The class is named by `lexer=` and the method run is named by `entry=`. The dead outcomes are of three kinds. An arm of the NFA `switch` may be for a state that is never active with that character, a `kind > N` test may already be decided by an earlier arm, and a bit test in the literal DFA may be for a literal that can't be alive there.

A value is a constant, a function of the character last read, or unknown. A branch on a constant takes one arm. A branch on a function of the character splits the 65,536 chars into those that take each arm. A branch on anything else takes both. Paths are followed until every state at a loop head has been seen before, and an outcome that no path took is dead.

The rewrite removes what is dead without moving a byte:

| branch | becomes |
|---|---|
| a conditional that never jumps or never runs | `pop` (or `pop2`) and two `nop` |
| a conditional that always jumps | `aconst_null; ifnull L`, with the pure instructions that pushed its operands turned into `nop` |
| a dead `case` of a switch | sent to a live target |

The units left out are both arms of each conditional so removed, and the dead arms of each switch (all its arms when at most one is live). A conditional that always jumps but whose operands are not pushed by pure instructions is left as it is and keeps both units.

### Why I believe it

Everything the interpreter does not model errs towards "reachable". It tracks nine fields: `curLexState`, `jjnewStateCnt`, `jjmatchedKind`, `jjmatchedPos`, `curChar`, `image`, `jjround`, `jjrounds` and `jjstateSet`. Every other field, every value from outside the class and every object is unknown. A method outside the class may throw into any handler around the call. One that returns a `char` returns any char, which is how the input is modeled, end of input included. An instruction, call or use of `this` it does not know stops the analysis, and the adapter is then `precondition-failed`.

Three facts are checked by shape rather than derived (`lexShape`):

1. `curLexState` is always a lexical state. `SwitchTo` is exactly JavaCC's range check, and no other write, in `SwitchTo` or elsewhere, stores anything else.
2. An entry of `jjrounds` equals `jjround` exactly when it was stored since `jjround` last changed. `if (++jjround == 0x7fffffff) ReInitRounds()` and `jjrounds[x] = jjround` are the only writes. In a token manager just constructed both are 0 with nothing stored, so each call of the entry starts with every entry unknown.
3. The static `int[]` and `long[]` tables are written only in `<clinit>`.

A shape is matched as a straight line of instructions, so one that a jump or a handler enters part-way is refused.

The class must also be closed to the rest of the build. No other class may extend it, write a field of it, read one of its arrays or hold a method handle into it, and every handler in it must catch `IOException`. A public method other than the entry, or one another class calls, can run between two tokens. Nothing is claimed in those methods or in what they call, and they must keep the three facts. So that no method runs unseen, the class may not override a method of `Object` (`finalize` would also run on another thread) and may only implement interfaces of the build that declare no methods.

Four rules buy precision by replacing a value with "unknown": dead locals, the `curPos` of `jjMoveNfa_*`, stale entries of `jjstateSet`, and the NFA's scratch state outside it. A wrong rule can only make more outcomes reachable.

The analysis assumes three things it does not prove:

- one thread per token manager
- the code it calls outside the class (the character stream, `Token`, `TokenMgrError`) does not call back into it
- the build is the world, so no class outside it and no reflection or native code touches its fields or its static tables, which JavaCC leaves public

The second is checked only as far as those classes themselves do not name the token manager. What they call in turn is not looked at.

### The count and the gate

The self-check is in the count. If any arm the adapter calls dead ran in the corpus, the analysis is wrong on that build, and the adapter is `precondition-failed` with those units under `refuted`, whatever the gate says. It is also `precondition-failed` if a dead arm is not a unit of the scope, since the run then checked nothing about it.

The gate is the same as for [ntk-recompute](ntk-recompute.md): the oracle recorded on the rewritten jar must be byte-identical to the stock one. For dead arms the gate is weak evidence, since the corpus does not take them in either jar. It shows that the rewrite is valid bytecode and changed nothing the corpus sees. The proof is the evidence that no other input takes them.

### On `dc6a944` and v1.8.0

`dc6a944` and v1.8.0 have the same token manager class. The 641 dead outcomes are out of the 3,248 the interpreter counts in the methods it claims (JaCoCo counts 3,245 units in the whole class), in 423 branch instructions:

| branch instructions | what the proof says |
|---|---|
| 331 conditionals | never jump or never run (136 never run) |
| 81 conditionals | always jump |
| 9 switches | lose 91 arms |
| 2 conditionals (`(active0 &= old0) == 0L`) | proved one-way and not rewritten |

That reproduces every lexer outcome the November review in `FINDINGS.md` called dead in the NFA and the literal DFA, line for line against `data/staticreach/generated-missed.tsv`, and four of its nine in the scaffolding and the lexical actions. It leaves alone the six `++jjround == 0x7fffffff` tests and `ReInitRounds` (reachable, after about 2^31 rounds of the NFA), `SwitchTo`'s range check (public), and three outcomes of the five `jjmatchedPos == 0 && jjmatchedKind > N` tests, which need to know `curPos` is positive.

</details>
