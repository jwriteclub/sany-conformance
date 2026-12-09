# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
"""The selftest adapter: runs the fake front end (fake.py, copied into the build by build.sh)
with python3 and reads its one-line answer. With SELFTEST_MALFORMED=1 in scripts/impl's
environment it returns a row with an extra key, which validation must refuse."""
import os


def argv(build, case):
    return ["python3", os.path.join(build, "fake.py"), case["root"]]


def parse(rc, stdout, stderr, case):
    row = {"id": case["id"], "status": "ok", "verdict": None, "exit_error_codes": None, "first_position": None,
           "message": None}
    if os.environ.get("SELFTEST_MALFORMED") == "1":
        row.update(verdict="accept", exit_error_codes=0, bogus=True)
        return row
    words = stdout.split(None, 3)
    if rc == 0 and words[:1] == ["ACCEPT"]:
        row.update(verdict="accept", exit_error_codes=0)
    elif rc in (0, 1) and words[:1] == ["REJECT"] and len(words) == 4:
        row.update(verdict="reject", first_position=words[1], exit_error_codes=int(words[2]), message=words[3].strip())
    else:
        row.update(status="crash", message=("exit %d: %s" % (rc, stdout.strip()))[:500])
    return row
