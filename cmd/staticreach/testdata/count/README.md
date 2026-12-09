<!-- Copyright 2026 Christopher O'Connell -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Count fixture

`classes/` and `harness/` are `src/` compiled with the pinned JDK (`javac --release 17`), and
`branches.tsv`, `methods.tsv` and `arms.tsv` are BranchProbes `report` on the exec file of
one run of `FxProbe` under the pinned JaCoCo agent. They are inputs whose bytes are under
test; `regenerate.sh` rebuilds them.
