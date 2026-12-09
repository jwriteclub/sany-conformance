#!/bin/bash
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
#
# Builds the warpspec CLI, whose "warpspec sany" subcommand is WarpSpec's own Rust port of
# SANY's parser and semantic checks, and copies the binary to <out>/warpspec. The whole CLI is
# built (about 8 minutes and 2.6 GB of memory at 4 jobs) rather than a smaller driver over
# warpspec-syntax, so that what is scored is upstream's own entry point. Nothing of CUDA or
# Metal is linked: CUDA is loaded at run time only, and Metal is macOS only.
set -euo pipefail
# Both made absolute before the cd, so a relative <out> still names the same directory.
checkout="$(cd "$1" && pwd)"
out="$(mkdir -p "$2" && cd "$2" && pwd)"
cd "$checkout"

# IMPL_JOBS is the CPU count; nproc also respects a CPU affinity mask, so take the smaller.
jobs="${IMPL_JOBS:-1}"
cpus="$(nproc)"
if [ "$cpus" -lt "$jobs" ]; then
	jobs="$cpus"
fi

cargo fetch --locked
cargo build --release --locked --offline -j "$jobs" -p warpspec
install -m 0755 target/release/warpspec "$out/warpspec"
# "warpspec --version" prints "warpspec 0.2.1".
echo "version $("$out/warpspec" --version | head -n 1)"
