# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
"""The WarpSpec adapter: runs "warpspec sany --json" on the case's root module and reads the
one JSON object it prints on stdout.

warpspec sany is WarpSpec's own Rust port of SANY's parser and semantic checks; it runs no Java.
Its exit code is the one SANY's -error-codes gives: 0 when the spec is accepted, 4 for a
semantic or level error, 255 for a missing module, a parse error or a module cycle. Exit 1 is a
bad command line. Modules resolve from the root's directory first, where every case already
has its support and library modules, then from the modules built into the binary; TLA_PATH is
not set, so nothing of the host's leaks in.

A crash (an abort on running out of memory or stack) reaches scripts/impl as a signal and
becomes a crash row there. Stderr is never read: on a crash it carries a thread id, which would
make two runs differ.
"""
import json
import os
import re

CODES = (0, 4, 255)
POSITION = re.compile(r"^[^\s:\x00-\x1f\x7f]*:[0-9]+:[0-9]+\Z")


def argv(build, case):
    return [os.path.join(build, "warpspec"), "sany", "--json", "--", case["root"]]


def crash(why):
    return {"status": "crash", "verdict": None, "exit_error_codes": None, "first_position": None,
            "message": why[:500]}


def first_error(report):
    """The first error of the first spec that has one, or None."""
    specs = report.get("specs")
    if not isinstance(specs, list):
        return None
    for spec in specs:
        errors = spec.get("errors") if isinstance(spec, dict) else None
        if isinstance(errors, list):
            for error in errors:
                if isinstance(error, dict):
                    return error
    return None


def position(error):
    """module:line:col of an error; module:0:0 when it has no range, as SANY gives for a missing
    module."""
    module = error.get("module")
    if not isinstance(module, str):
        return None
    where = error.get("range")
    if where is None:
        return "%s:0:0" % module
    if not isinstance(where, dict):
        return None
    line, col = where.get("begin_line"), where.get("begin_col")
    if (not isinstance(line, int) or not isinstance(col, int) or isinstance(line, bool) or isinstance(col, bool)
            or line < 0 or col < 0):
        return None
    return "%s:%d:%d" % (module, line, col)


def parse(rc, stdout, stderr, case):
    if rc not in CODES:
        return crash("warpspec exited %d" % rc)
    try:
        report = json.loads(stdout)
    except ValueError:
        return crash("warpspec exited %d without a JSON report on stdout" % rc)
    if not isinstance(report, dict):
        return crash("warpspec exited %d; its report is not a JSON object" % rc)
    accepted = report.get("accepted")
    if accepted is not (rc == 0) or report.get("exit_code") != rc:
        return crash("warpspec exited %d but its report says accepted %s, exit_code %s" % (
            rc, json.dumps(accepted), json.dumps(report.get("exit_code"))))
    if accepted:
        return {"status": "ok", "verdict": "accept", "exit_error_codes": 0, "first_position": None,
                "message": None}
    error = first_error(report)
    if error is None:
        return crash("warpspec exited %d and reported no error" % rc)
    where = position(error)
    if where is None or not POSITION.match(where):
        return crash("warpspec exited %d; cannot read the first error's position" % rc)
    message = error.get("message")
    message = message[:500] if isinstance(message, str) else None
    return {"status": "ok", "verdict": "reject", "exit_error_codes": rc, "first_position": where,
            "message": message}
