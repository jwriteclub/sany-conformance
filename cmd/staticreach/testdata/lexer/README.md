<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Lexer fixture

`src/mini/` is what JavaCC 4.0 (the version tlaplus uses, `lib/javacc-4.0.jar` in its tree)
generates from `Mini.jj`, unedited, plus `Main.java`, a driver written here. The generated
files are inputs whose bytes are under test: `lexdead_test.go` compiles them with the pinned
JDK and edits `MiniTokenManager.java` by text. `regenerate.sh` rebuilds them.
