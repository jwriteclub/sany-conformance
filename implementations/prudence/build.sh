#!/bin/bash
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
#
# Builds the prudence driver: this repository's cmd/compare (its -rows mode) linked against
# the prudence checkout through a generated go.work, offline. prudence is a Go library with
# no command of its own, so the driver is the program adapter.py runs.
#
# cmd/compare lives outside implementations/prudence/; extra-files here lists it, so every file
# of it is part of the adapter digest and the poll key (docs/implementations.md).
set -euo pipefail

checkout="$(cd "$1" && pwd)"
out="$(mkdir -p "$2" && cd "$2" && pwd)"
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"

module="$(sed -n 's/^module[[:space:]]\+\([^[:space:]]\+\).*/\1/p' "$checkout/go.mod" | head -n 1)"
if [ "$module" != "github.com/jwriteclub/prudence" ]; then
	echo "build.sh: the checkout's go.mod declares module '$module', not github.com/jwriteclub/prudence" >&2
	exit 1
fi

# Public prudence needs no third-party module. If it ever does, fetch them first (into
# ~/go/pkg/mod) and build offline all the same.
if grep -q '^require' "$checkout/go.mod"; then
	(cd "$checkout" && GOPROXY=https://proxy.golang.org,direct GOFLAGS=-mod=mod go mod download)
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
goversion="$(go env GOVERSION)"
printf 'go %s\n\nuse %s\nuse %s\n' "${goversion#go}" "$root/cmd/compare" "$checkout" >"$work/go.work"

go version
(cd "$root/cmd/compare" &&
	GOWORK="$work/go.work" GOPROXY=off GOFLAGS="-trimpath -buildvcs=false" CGO_ENABLED=0 \
		go build -ldflags=-buildid= -o "$out/prudence-rows" .)

commit="$(git -C "$checkout" rev-parse HEAD)"
echo "version prudence ${commit:0:12} (library), driver cmd/compare -rows, $goversion"
