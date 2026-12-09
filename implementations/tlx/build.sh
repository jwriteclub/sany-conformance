#!/bin/bash
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
#
# Builds tools/tlxcheck against a tlx checkout: tlx has no command that only parses and
# checks a module, so the corpus is run through my wrapper over tlx_sema::Program::load.
#
# usage: build.sh <checkout> <out>   (scripts/impl build runs it with the checkout as cwd)
#
# tools/tlxcheck is outside implementations/tlx/; extra-files here lists it, so every file of
# it is part of the adapter digest and the poll key (docs/implementations.md).
#
# The wrapper is copied to a scratch directory with its path dependencies pointed at the
# checkout and the checkout's own Cargo.lock, so every crate tlx-sema uses is at the version
# tlx pins; cargo adds only the entry for tlxcheck itself. Rust is the pinned toolchain on
# PATH; tlx's rust-toolchain.toml is not read, because there is no rustup.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
src="$(cd "$here/../../tools/tlxcheck" && pwd)"

# The files of tools/tlxcheck that go into the build, sorted: those scripts/impl's
# adapter_files() covers (it skips the same directories and bytecode), less its own Cargo.lock,
# which is not used. adapter_files() counts a symbolic link as the regular file it points to
# (and refuses any other link), so links are listed here too and copied with cp -L.
wrapper_files() {
	(cd "$src" && find . -type d \( -name target -o -name __pycache__ -o -name .git -o -name .work -o -name node_modules \) \
		-prune -o \( -type f -o -type l \) ! -name '*.pyc' ! -name '*.pyo' ! -path ./Cargo.lock -print | sed 's|^\./||' | LC_ALL=C sort)
}

checkout="$(cd "$1" && pwd)"
out="$(mkdir -p "$2" && cd "$2" && pwd)"

for crate in tlx-sema tlx-front; do
	if [ ! -f "$checkout/crates/$crate/Cargo.toml" ]; then
		echo "$checkout has no crates/$crate: tlx's layout changed" >&2
		exit 1
	fi
done
if [ ! -f "$checkout/Cargo.lock" ]; then
	echo "$checkout has no Cargo.lock" >&2
	exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
crate="$work/tlxcheck"
mkdir -p "$crate"
(cd "$src" && wrapper_files | while read -r f; do
	mkdir -p "$crate/$(dirname "$f")"
	cp -L "$f" "$crate/$f"
done)
sed -i -e "s|path = \"[^\"]*/crates/tlx-sema\"|path = \"$checkout/crates/tlx-sema\"|" \
	-e "s|path = \"[^\"]*/crates/tlx-front\"|path = \"$checkout/crates/tlx-front\"|" "$crate/Cargo.toml"
if [ "$(grep -c "path = \"$checkout/crates/" "$crate/Cargo.toml")" != 2 ]; then
	echo "could not point tlxcheck's Cargo.toml at $checkout" >&2
	exit 1
fi
cp "$checkout/Cargo.lock" "$crate/Cargo.lock"

echo "rustc: $(rustc -V)" >&2
echo "cargo: $(cargo -V)" >&2
# --remap-path-prefix keeps the scratch and checkout paths out of panic messages.
export RUSTFLAGS="--remap-path-prefix=$checkout=/tlx --remap-path-prefix=$work=/build --remap-path-prefix=${CARGO_HOME:-$HOME/.cargo}=/cargo"
cargo build --manifest-path "$crate/Cargo.toml" --release --jobs "${IMPL_JOBS:-1}" --target-dir "$work/target" >&2

# Every package the build resolved that the checkout's lock also lists must be at the same
# version: the lock was a seed, and cargo may not have moved anything in it.
python3 -I - "$checkout/Cargo.lock" "$crate/Cargo.lock" <<'EOF'
import re, sys
def packages(path):
    text = open(path, encoding="utf-8").read()
    return {(m.group(1), m.group(2)) for m in re.finditer(r'\[\[package\]\]\nname = "([^"]+)"\nversion = "([^"]+)"', text)}
upstream, used = packages(sys.argv[1]), packages(sys.argv[2])
names = {n for n, _ in upstream}
moved = sorted("%s %s" % p for p in used - upstream if p[0] in names)
extra = sorted("%s %s" % p for p in used - upstream if p[0] not in names and p[0] != "tlxcheck")
if moved or extra:
    sys.exit("tlxcheck resolved crates tlx's Cargo.lock does not pin: %s" % ", ".join(moved + extra))
EOF

install -m 0755 "$work/target/release/tlxcheck" "$out/tlxcheck"
version="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$checkout/Cargo.toml" | head -n 1)"
echo "version tlx ${version:-unknown} $(git -C "$checkout" rev-parse --short=12 HEAD) via tlxcheck ($(rustc -V | awk '{print $1, $2}'))"
