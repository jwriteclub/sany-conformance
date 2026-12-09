#!/bin/sh
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
#
# The selftest's "build": copies the fake front end into the build directory.
set -eu
out="$2"
cp "$(dirname "$0")/fake.py" "$out/fake.py"
echo "version selftest 1.0"
