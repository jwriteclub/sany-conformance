#!/bin/sh
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
#
# Rebuild the lexer fixture: regenerate.sh JAVACC_JAR, with JavaCC 4.0's jar
# (tlatools/org.lamport.tlatools/lib/javacc-4.0.jar in a tlaplus tree). Needs
# eval "$(scripts/toolchain)" for java.
set -eu
jar=$(realpath "$1")
cd "$(dirname "$0")"
tmp=$(mktemp -d)
java -cp "$jar" javacc -OUTPUT_DIRECTORY="$tmp" Mini.jj
cp "$tmp"/*.java src/mini/
rm -rf "$tmp"
