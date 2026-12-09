<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Oddities in SANY, for the TLA+ team

Things I found while running this corpus against SANY at tlaplus `dc6a944`, each with a way to reproduce it. I am not claiming that any of them is a bug.

To reproduce, run the commands from a case's directory; `scripts/setup reference` builds the jar. Line numbers are at that commit. `TP` is `src/tla2sany/parser/TLAplusParser.java` and `TM` is `TLAplusParserTokenManager.java`, both under `tlatools/org.lamport.tlatools`.

## Java crashes, by signature

SANY at `dc6a944` crashed on 28 of the 9,453 cases of the November corpus. The table gives the smallest case for each signature; run `java -cp tla2tools.jar tla2sany.SANY <root>` on it.

| exception | thrown in | how it surfaces | cases | smallest, from the repository root | bytes |
|---|---|---|---:|---|---:|
| `util.WrongInvocationException`: Defined more recursive operators than were declared | `Generator.endOpDefNode` | `FrontEndException`, logged, with a stack trace | 6 | `deep-cuts/ours-model/model-one-shot/cases/E-f68eb4c7f7e2` | 81 |
| `NullPointerException`: `this.facts[i]` is null | `UseOrHideNode.factCheck` | same | 3 | `sets/ours-mechanical/fuzz-jazzer/cases/D-275fbcebbf60` | 38 |
| `ArrayIndexOutOfBoundsException` | `Generator.processLetIn` | same | 3 | `sets/ours-model/model-one-shot/cases/E-b1f53d508dac` | 1821 |
| `ArrayIndexOutOfBoundsException` | `Generator.processAction` | same | 2 | `sets/ours-mechanical/grammar-sentences/cases/S-582b422bd805` | 57 |
| `ArrayIndexOutOfBoundsException` | `Generator.genIdToSelector` | same | 1 | `sets/ours-mechanical/fuzz-jazzer/cases/D-2fecd0489510` | 49 |
| `ArrayIndexOutOfBoundsException`, negative index | not printed | logged as the only message, no trace, while parsing | 3 | `sets/ours-mechanical/fuzz-jazzer/cases/D-29d6d46361df` | 153 |
| `ArrayIndexOutOfBoundsException`, positive index | not printed | same | 3 | `sets/ours-mechanical/fuzz-jazzer/cases/D-0b19d850de35` | 61 |
| `IllegalArgumentException`: fromIndex(N) > toIndex(-1) | not printed | same | 3 | `deep-cuts/ours-mechanical/fuzz-jazzer/cases/D-484d3d727dce` | 359 |
| `NumberFormatException` on a long number | not printed | same | 3 | `sets/ours-mechanical/fuzz-jazzer/cases/D-5ba7194164bc` | 55 |
| `StackOverflowError` | no stable frame | escapes, exit 1. Overflows at `-Xss512k`, the default 1 MiB, and `-Xss16m` | 1 | `sets/ours-model/model-one-shot/cases/E-550917c970f7` | 63202 |

`XMLExporter` also fails on some specs that SANY accepts:

- `sets/ours-model/model-one-shot/cases/E-e0456e574085` (a `DEFINE` step named in `BY DEF`) throws `IllegalArgumentException: unsupported kind: 37 in xml export` and exits 1. So does `deep-cuts/ours-model/model-one-shot/cases/E-72e9c889699d`.
- `sets/tla-project/tlaplus-test-models/cases/A-fix-sany-stringformfeedescape` and 8 others have U+000C in a string. They exit 7, and the exporter says why: XML 1.0 cannot hold that character.
- 11 upstream Farsite modules and mutants of them, such as `sets/tla-project/tlaplus-other/cases/B-org-lamport-tla-toolbox-uitest-farsite-d-b17fc2`, run out of memory at a 15.7 GiB heap.

## SANY against tlx

tlx (tlaplus-x/tlx, `bec5985`) is a Rust implementation with its own parser. It is not a reference, so a disagreement says only that the two differ. They disagree on accept or reject on 302 cases: SANY accepts and tlx rejects on 155, and the other way round on 147.

`data/elements-extra.tsv` lists all of them, in the rows starting `tlx`, under 55 signatures. A signature is SANY's verdict, tlx's verdict, SANY's first code, and tlx's message with names and numbers blanked. To reproduce, use `tools/tlxcheck`, a wrapper over tlx's `Program::load`; build it with `cargo build --release --locked` after `scripts/regenerate`.

The largest signatures, with an example case where there is one:

- SANY rejects at parsing with code 4003, tlx accepts: 32 cases (`A-syn-jlist-006`).
- tlx `syntax error: missing _ (in in)`: 27 (`B-org-lamport-tla-toolbox-uitest-farsite-a-6ba330`).
- SANY code 4310 (a prime in an invariant), tlx accepts: 21, all mutants.
- tlx `missing _ (in label_as)`: 17.
- tlx `unexpected _ (in bound_infix_op)`: 15 (`A-sem-implicitproofstest`).
- tlx `unexpected _ (in operator_definition)`: 15 (`A-syn-let-in-010`).
- SANY code 4005, tlx accepts: 14.
- SANY code 4202, tlx accepts: 13.

tlx's `corpus/external.json` records `Disalg-ICS-NJU/PaxosStore-TLA` as having no licence. That record is out of date: at the commit tlx pins, `0188955e70`, the repository's root `LICENSE` is MIT. tlx's 4 wrappers for it, in `sets/other-projects/tlx`, extend modules that tlx does not vendor, so SANY reports `Cannot find source file`, and that is what is recorded. With upstream's 8 modules from `experiment/TPaxos` and tlapm's `TLAPS` and `NaturalsInduction` beside them, SANY accepts all 4.

## `ℕ` is not `Nat`

RFC 5's table in tlaplus/rfcs (`accepted_rfcs/rfc5_unicode/tla-unicode.csv:81`) lists `nat_number_set,Nat,ℕ,U+2115`. tree-sitter-tlaplus's `grammar.js:600` has `choice('Nat', 'ℕ')  // From Naturals standard module`. But SANY's `Naturals.tla` defines only `Nat`, and `tla+.jj:975` and `:1325` treat `ℕ` as an ordinary identifier.

So with `EXTENDS Naturals`, `A == ℕ` gives `Unknown operator: 'ℕ'`, code 4200 (`deep-cuts/ours-inspection/inspection/cases/U-381e0d0d96f2`). `ℕ == Nat` followed by `A == ℕ` is accepted, and tlx rejects that as a duplicate definition (`deep-cuts/ours-inspection/inspection/cases/U-ee44cabf8907`). Upstream's syntax corpus treats it as a plain name (`test/tla2sany/corpus/unicode/numbers-unicode.txt:6-7`, `ℕ ≜ {}`); only the test translator maps it to `NAT_NUMBER_SET` (`TlaPlusParserOutputTranslator.java:412-413`).

## The memoized `jj_ntk` never went stale

`TP` has 130 sites that read `switch ((jj_ntk==-1)?jj_ntk():jj_ntk)`. In principle the memo could disagree with the next token, because actions in `tla+.jj` change tokens after they are read: 7 set `kind = IDENTIFIER` and 9 call `belchDEF()`.

A jar with all 130 sites replaced by `jj_ntk()` gives the same stock output as the reference on all 9,453 cases of the November corpus, apart from the varying stack trace of `E-550917c970f7` (`results/diff-ntk.tsv.gz`). To reproduce, make that replacement in `TP`, compile it against the jar, add the three classes with `jar uf`, and run `scripts/verify --jar`.

An earlier run with counters patched in, over 8,721 cases, found 0 stale reads in 15.6 million compute reads and 15.4 million memo reads. Both arms ran at 48 sites, only the compute arm at 54, only the memo arm at 27, and neither at 1. In 509 further runs, models wrote specs meant to make the memo go stale, and it was dead at all 16 mutation points; that is why `model-ternary-hunt` is empty. This is evidence, not proof. A reading of the 16 points agrees, but it was not exhaustive.

## Dead lexer arms

An exact simulation shows that 542 missed outcomes of `jjMoveNfa_*` in `TM` cannot be taken, and neither can 93 in the literal DFA.

For the NFA, I parsed the methods into an interpreter and explored every ordered active-state list. All 65,536 chars reduce to between 5 and 79 classes per method. Entry points were logged from every literal prefix (509), each followed by 209 chars, in all 6 lexical states: 638,286 inputs. On the 538 lines with data, what the simulator can reach is exactly what the corpus covers, with nothing extra on either side.

The dead arms by shape:

- 224 arms in a state that is never active for that char range (for example `TM:4093`, `if (curChar == 69)` in state 105);
- 136 false sides of `if (kind > N)`;
- 88 `switch` labels;
- 48 conditions only ever seen one way;
- 43 false sides of `&& kind > N`;
- 3 `while (i != startsAt)`.

For the DFA, the sweep was exhaustive: all 508 prefixes `jjstrLiteralImages` needs, each followed by every ASCII char, in all 6 states. `TM:5120`, `++jjround == 0x7fffffff`, needs about 2 GiB of input and was not tried.

To see a miss: `go run ./cmd/casemap who TLAplusParserTokenManager.java:4093` reports 0 cases. `data/staticreach/generated-missed.tsv` lists them all. The simulator was a one-off and is not in this repository. Since December the adapter `lexer-dead-arms` ([docs/adapters/lexer-dead-arms.md](docs/adapters/lexer-dead-arms.md)) proves the same from the bytecode on every build: 641 dead outcomes, among them every NFA and DFA outcome that `data/staticreach/generated-missed.tsv` lists as missed except the six `++jjround == 0x7fffffff` tests. By its lines the file lists 548 missed NFA outcomes (the 542 above plus those six) and 93 in the DFA.

## Unreachable syntax-error arms

`TP` has 78 `jj_consume_token(-1)` lines in productions. `tools/grammar-trace/run` patches a copy of the parser so that every decision and arm reports itself, then parses every `.tla` file in this tree: 14,673 files, 43 arms run.

Of the 35 that do not run, 27 cannot. Each is the `default` of a choice behind a guard that already tested the same token, so a syntax error lands on the guard's arm instead. `data/grammar-guards.tsv.gz` lists what can reach each one and which of those tokens have no case label. They are in `PrefixOpToken`, `NEPrefixOpToken`, `InfixOpToken`, `PostfixOpToken`, `Prelude`, `SomeFixDecl`, `Assumption`, `NewSymb` (twice), `Theorem`, `Proof`, `ParenthesesExpression`, `OpenExpression`, `OpOrExpr`, `SomeQuant`, `SomeTQuant`, `BraceCases` (three times), `FairnessExpr`, `JuncItem`, `Expression`, `ExtendableExpr`, `PrimitiveExp` (twice), `BangExt` and `OpenStart`.

The other 8 are `else` sides of `if (jj_2_k ...)`. 6 follow the one-way decisions below, and 2 (`TP:3421`, `:7209`) were not classified.

Of the 74 `LOOKAHEAD` decisions, 68 see their scan go both ways. 6 go only one way (`TP:3649`, `4979`, `5709`, `6152`, `6392`, `6822`), each because an earlier test already answered it.

`OpenStart()` at `TP:7226` has no caller in `src` or `test`. Only its lookahead routine `jj_3R_94` runs, at `TP:6067` and `:6383`. `sets/ours-model/model-openstart` and the `Below*` specs in `sets/ours-inspection/inspection` reach all eight alternatives of that scan, with its predicate both ways, at both sites.

Separately, `beginsProof` checks whether the second character of a token's image is `+` or `*`, whatever the token's kind. So `THEOREM TRUE "+x"` enters `Proof` on a string: `LaProofPlusString`, in `sets/ours-inspection/inspection/cases/U-4dabf3cce6b7`. The spec is rejected either way.

## The plain command

Without `-error-codes`, `tla2sany.SANY` exits 0 when it rejects a spec at the semantic stage: 3,250 of the 9,453 cases of the November corpus at `dc6a944`. With it, those exit 4. A parse failure exits 255 either way: 2,096 cases there. Example: `sets/tla-project/tlaplus-semantic-error-corpus/cases/A-err-e4200`.

Neither mode prints an error code. Codes are available only from `Errors.getMessages()`.

Each JVM leaves an empty directory behind. `SimpleFilenameToStream` creates `tlc-<random>` in `java.io.tmpdir` (`FilenameToStream.java:185`) and registers its files for deletion, but not the directory itself (`SimpleFilenameToStream.java:228`). Run any case and count them.

## What depends on where it runs

No verdict moved with platform, JVM flags, stack depth or charset in these runs. `results/depends-on.tsv` lists every case whose output moved at all.

The file system matters when a name differs only in case. `sets/ours-mechanical/fuzz-jazzer/cases/D-5ac9249fe910` imports `FiniteSetS`, and a `FiniteSets.tla` sits beside it. On ext4 SANY says `Cannot find source file`. On APFS it says `File name 'FiniteSetS' does not match the name 'FiniteSets'`. `sets/ours-mechanical/fuzz-jazzer/cases/D-f82fa4953e79` imports `InTegers`. With a jar, both file systems say the file cannot be found, since lookup inside a jar is case-sensitive. On APFS with a class directory on the class path, SANY also finds `Integers.tla`.

The charset matters for nested modules. SANY rewrites a nested module to a temporary file in the default charset. With `LC_ALL=C`, `sets/ours-mechanical/fuzz-jazzer/cases/D-027940a247ed` gets `Lexical error at line 9, column 5. Encountered: " " (32), after : "?"`, where UTF-8 gives `Could not find declaration or definition of symbol '≃'`. 31 cases change their first position this way, and all are still rejected. 113 more only print `?` for a non-ASCII character. With `-Dfile.encoding=ISO-8859-1`, 143 messages change and no verdict does.

And the version matters: v1.7.4 prints an older banner, and predates modules nested in a file and Unicode syntax: `results/diff-rel174.tsv.gz`.

## December 2026

Six more things I found in December. Most came out of the coverage hunt: a few rounds of writing small specs aimed at SANY branches that no other case reached (the kept specs are in `sets/ours-model/model-hunt`). As above, I am not claiming that any of them is a bug.

These are at the reference jar labeled v1.8.0: tlaplus `5073dc5`, built, class digest `330d17a0…`, the jar the oracle is recorded from. I also ran each on the official v1.7.4 release jar (sha256 `936a2620…`, the one `scripts/setup` pins). Line numbers are at `5073dc5`; `G` is `src/tla2sany/semantic/Generator.java` under `tlatools/org.lamport.tlatools`.

The small repros are under `findings/2026-12/`. Each one starts with the two-line copyright comment, `(* ... *)`. The behavior is the same with it, except that line numbers in messages are 2 higher, and the output below is with it. Run, from the repro's directory, with the pinned JDK 17.0.21:

    java -cp tla2tools.jar tla2sany.SANY Root.tla

### A nested module is extracted as a separate file

If a module names a module it cannot find as a file, SANY falls back to the root file as a "monolith" of several modules (`util/FileUtil.java:401`). `MonolithSpecExtractor.module` (`util/MonolithSpecExtractor.java:93`) takes the first line that matches `-----*\s*MODULE\s+<name>\s*----*` and copies up to the next `====` line. It does not know about nesting, so it also matches the header of a module nested inside the root module. So `EXTENDS I` at the top of a module that defines `I` as an inner module further down does not fail with `Cannot find source file`: SANY parses the inner module a second time as an external module, from a temporary file, and then reports the inner one as a duplicate. The same happens with a forward `INSTANCE I`, and when an `INSTANCE` of an inner module sits in a `LET` before it. With the `INSTANCE` after the inner module, SANY accepts the module.

`findings/2026-12/multiply-defined-module/Root.tla` (5 lines) on v1.8.0 exits 0:

    Parsing file .../multiply-defined-module/Root.tla
    Parsing file /tmp/7273162998702069309/I.tla (.../multiply-defined-module/Root.tla)
    Semantic processing of module I
    Semantic processing of module Root
    line 5, col 1 to line 6, col 4 of module Root
    Multiply-defined module 'I': this definition or declaration conflicts
    with the one at line 1, col 1 to line 2, col 4 of module I.

v1.7.4 has no monolith fallback and exits 255 with `Cannot find source file for module I imported in module Root.`

### A theorem selected through conflicting instances crashes level checking

`ThmOrAssumpDefNode.match` (`ThmOrAssumpDefNode.java:287`) checks only that the operator applied has arity 0. `E1` defines `I(Op(_)) == INSTANCE Naturals`, `E2` defines `I(x) == INSTANCE M` where `M` has `THEOREM T == TRUE`, and `Root` extends both. The two `I` have the same kind and arity, so the conflict is only a warning, and the first one, with the operator parameter, is kept. `Y == I(LAMBDA a : a)!T` then finds `T` through `E2`'s instance and gets through semantic analysis; level checking indexes an empty array. The hunt also crashed it as a fact (`BY I(G)!T`), for an `ASSUME`, and with arity 2 against 1 (`Index 1 out of bounds for length 1`). The other way round, `I(1)!T` where `I` takes `Op(_)`, is accepted.

`findings/2026-12/thm-conflict-aioobe/` (`Root.tla`, `E1.tla` and `E2.tla`, 15 lines without the copyright lines; `M` is an inner module of `E2`) on v1.8.0 exits 255:

    java.lang.ArrayIndexOutOfBoundsException: Index 0 out of bounds for length 0
    tla2sany.drivers.FrontEndException: java.lang.ArrayIndexOutOfBoundsException: Index 0 out of bounds for length 0
    Caused by: java.lang.ArrayIndexOutOfBoundsException: Index 0 out of bounds for length 0
            at tla2sany.semantic.ThmOrAssumpDefNode.getMinMaxLevel(ThmOrAssumpDefNode.java:555)
            at tla2sany.semantic.OpApplNode.levelCheck(OpApplNode.java:551)
            at tla2sany.semantic.OpDefNode.levelCheck(OpDefNode.java:1071)

v1.7.4 crashes the same way, at `ThmOrAssumpDefNode.java:554`.

### A subexpression selector on a TAKE step

`<1>1. TAKE x` followed by `BY <1>1!@` makes `selectorToNode` take `curOpApplNode.getArgs()[0]` (`G:1377`) of the step's `$Take` node, whose argument array is empty. `!(1)` and `!@!1` do the same, and so does a bounded `TAKE`. The theorem does not need to quantify `x`.

`findings/2026-12/take-selector/Root.tla` (5 lines) on v1.8.0 exits 255:

    java.lang.ArrayIndexOutOfBoundsException: Index 0 out of bounds for length 0
    Caused by: java.lang.ArrayIndexOutOfBoundsException: Index 0 out of bounds for length 0
            at tla2sany.semantic.Generator.selectorToNode(Generator.java:1377)
            at tla2sany.semantic.Generator.generateUseOrHide(Generator.java:6604)
            at tla2sany.semantic.Generator.generateLeafProof(Generator.java:6491)

v1.7.4 crashes the same way, at `Generator.java:1282`.

### The nested-comment counter is static

`javacc/tla+.jj:998` declares `TOKEN_MGR_DECLS : { static int bracketCount = 0; }`, the depth of `(*` nesting, and nothing resets it. A file that ends inside a nested comment stops with a lexical error and leaves it above 0. The next parse in the same JVM then needs one more `*)` to close its first nested comment.

In one JVM, through `SANY.parse` (`findings/2026-12/bracketcount/TwoParses.java`; `TwoParses174.java` calls `SANY.frontEndMain` for v1.7.4), `Good.tla` alone is accepted, and `Bad.tla Good.tla Good.tla` gives:

    Bad.tla -> ERROR errorLevel=2
    Good.tla -> ERROR errorLevel=2
    Good.tla -> OK errorLevel=0

v1.7.4 gives the same, and prints why for the first `Good.tla`: `Lexical {error: EOF reached, possibly open comment starting around line 4`.

I found no effect through the command line. `SANYmain0` stops at the first file that fails, so `java -cp tla2tools.jar tla2sany.SANY Bad.tla Good.tla` exits 255 after `Bad.tla` and never parses `Good.tla`. Within one spec, a module with the lexical error fails the whole spec: `Root.tla` there extends `Bad` and `Good`, and SANY stops at `Bad` (`Lexical error at line 5, column 0.  Encountered: <EOF>`, exit 255). A parse that succeeds leaves the counter at 0, because the lexer leaves its nested-comment state only when the counter reaches 0. It matters to anything that parses more than once per JVM: the Toolbox, language servers, and this repository's coverage harness, which runs seven settings in one JVM.

### Two leaks after an error

Both leave state behind after SANY has already reported an error, so the verdict does not change, but later definitions are checked differently.

#### Labels

A numbered proof step pushes a label frame (`pushLS`, `G:5916`). If the step is `@ op e` after an infix step and `op` is undefined, `generateProof` reports `Couldn't resolve infix operator symbol` and returns null (`G:6142`) without popping it. From then on SANY behaves as though it were inside a definition, so a label in a later unnamed `THEOREM` no longer gets `Label not in definition or proof step`. The hunt saw the same with `ASSUME lab3 :: TRUE`, and saw a later proof's step `<1>n` resolve to the earlier proof's step.

`findings/2026-12/label-stack-leak/Root.tla` (7 lines) gives the two `\oslash` errors and nothing for `THEOREM lab :: TRUE`. `Control.tla`, the same with `@ = 1`, gives `line 8, col 9 to line 8, col 19 of module Control` / `Label not in definition or proof step.` Both exit 0. v1.7.4 gives the same.

#### Parameters

`processModuleDefinition` pushes a context for the parameters of `Z(x) == INSTANCE C` (`G:4761`). If `C` is an inner module defined further down, it reports `Module C does not have a context.` and returns (`G:4812`) without the pop at `G:4839`. The pops that follow are then one short, and `F`'s parameter context stays on the stack. In `F(p) == LET Z(x) == INSTANCE C IN TRUE` followed by `H == p`, `p` resolves, and `H` is defined in the leaked context, not in the module. `W == INSTANCE C` after `C` is needed: without it the extractor of the first finding steps in.

`findings/2026-12/instance-context-leak/Root.tla` (7 lines) gives only `line 4, col 30 to line 4, col 30 of module Root` / `Module C does not have a context.` `Control.tla`, with `F(p) == TRUE`, gives ``Unknown operator: `p'.`` And `Use.tla`, `J == INSTANCE Root` then `K == J!H`, gives ``Unknown operator: `J!H'.`` All three exit 0. v1.7.4 gives the same, except that the last message is ``Unknown operator: `H'.``

### The line and column counters overflow

`SimpleCharStream` keeps lines and columns in `int`, and a tab moves the column to the next multiple of 8. The generated cases in `sets/ours-model/model-hunt` push them past 2^31. They are too large to commit; each manifest row has a `setup.generate` recipe, and `sets/ours-model/model-hunt/README.md` says how each one is built.

I generated all five from their recipes and ran them with the command above. On v1.8.0 each printed the messages recorded in `expected/oracle.jsonl`:

- `E-552036d75b98` (`ColumnWrap.tla`, 268 MB): `VARIABLE a VARIABLE`, 268,435,454 tabs, `b`. `b`'s column wraps to a negative number. SANY accepts it, exit 0, in 5 s.
- `E-8894c498dab9` (`LineWrap.tla`, 2 GiB): 2,147,483,646 line feeds before `b`. The line wraps, and the PlusCal check sizes a list by `loc.endLine() - loc.beginLine()` (`pcal/Validator.java:81`). `-Xlog:exceptions=info` shows it thrown in `ArrayList.<init>`, called from `pcal.Validator.validate` and `SpecObj.validateParseUnit`. SANY prints no stack trace. Exit 255, 18 s:

      Fatal errors while parsing TLA+ spec in file LineWrap.tla
      java.lang.IllegalArgumentException: Illegal Capacity: -2147483646

- `E-453716aa2a18` (`ColumnZeroSpan.tla`) and `E-0e497e0f365c` (`ColumnZeroPoint.tla`), 512 MiB each: 536,870,911 tabs and 7 spaces bring the column round to -1, so the next operator starts at column 0. Exit 255:

      Precedence conflict between ops /= in block line 2, col 0 to line 2, col 1 of module ColumnZeroSpan and /=.
      Precedence conflict between ops = in block line 2, col 0 to line 2, col 0 of module ColumnZeroPoint and =.

- `E-26c9913bb135` (`LineColumnZero.tla`, 5.4 GB): 4,294,967,293 line feeds bring the line round to 0, and two column-0 lines follow. Exit 0, 54 s:

      line 0, col 2 to line 0, col 7 of module LineColumnZero
      Could not find declaration or definition of symbol '\oplus'.
      line 0, col 0 to line 1, col 0 of module LineColumnZero
      Couldn't resolve infix operator symbol `\oplus'.

A negative line in a message needs one more file, which is not in the corpus: the 6 GiB `Z.tla` from a hunt on 2026-12-06, never committed, with 2^32 - 4 line feeds after line 2, so that a line comes out as -1. It gives `line -1, col 0 to line -1, col 0 of module Z` / ``Unknown operator: `x'.``, then `line 0, col 0 to line 2, col 0 of module Z` for the infix node, exit 0, in 69 s.

v1.7.4 gives the same output for all six files, apart from its banner and abort lines.
