#!/bin/sh
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
#
# Rebuild the count fixture. Needs eval "$(scripts/toolchain)" (JAVA_HOME, JACOCO_AGENT, JACOCO_ANT).
set -eu
cd "$(dirname "$0")"
root=../../../..
rm -rf classes harness
javac --release 17 -encoding UTF-8 -d classes src/fx/Lib.java
javac --release 17 -encoding UTF-8 -cp classes -d harness src/FxProbe.java
tmp=$(mktemp -d)
javac --release 17 -encoding UTF-8 -nowarn -cp "$JACOCO_ANT" -d "$tmp/bp" "$root/cmd/staticreach/java/org/jacoco/core/internal/analysis/BranchProbes.java"
java "-javaagent:$JACOCO_AGENT=destfile=$tmp/fx.exec,includes=fx.*,sessionid=fx,jmx=false" -cp classes:harness FxProbe >/dev/null
java -cp "$tmp/bp:$JACOCO_ANT" org.jacoco.core.internal.analysis.BranchProbes report classes branches.tsv methods.tsv arms.tsv "$tmp/fx.exec"
rm -rf "$tmp"
