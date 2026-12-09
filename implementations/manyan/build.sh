#!/bin/bash
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
#
# Builds manyan (https://github.com/soasme/manyan) from a checkout: build.sh <checkout> <out>.
#
# manyan is C (manyan.c and manyan-std.c) and needs only libc and libm. I call the Makefile's
# manyan target with PGO_TOOLS empty: a plain "make" switches to a profile-guided build when
# python3 is on PATH, which runs the upstream test suite as its training run. If the Makefile
# ever loses that target, I fall back to the compile line it uses today.
set -euo pipefail
# Both made absolute before the cd, so a relative <out> still names the same directory.
src="$(cd "$1" && pwd)"
out="$(mkdir -p "$2" && cd "$2" && pwd)"
cd "$src"
if [ -f Makefile ] && grep -q '^manyan:' Makefile; then
	make manyan PGO_TOOLS= >&2
else
	cc -O2 -std=c11 -Wall -Wextra -Wpedantic manyan.c manyan-std.c -lm -o manyan >&2
fi
install -m 0755 manyan "$out/manyan"
version="$("$out/manyan" -version | head -n 1)"
if [ -z "$version" ]; then
	echo "manyan -version printed nothing" >&2
	exit 1
fi
echo "version ${version:0:190}"
