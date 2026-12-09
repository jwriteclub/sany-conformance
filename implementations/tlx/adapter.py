# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
"""The tlx adapter: runs tlxcheck (tools/tlxcheck, built by build.sh) on the case's root
module and reduces its JSON answer to a row.

tlxcheck prints {"ok", "crash", "errors": [{"file", "line", "col", "message", "parse"}]}.
tlx has no SANY error codes, so the class is inferred: 255 when the first error is a syntax
error (its file fails tlx's parser on its own), a missing or unreadable module, a file whose
module has another name, or a cycle of modules; else 4. A few checks tlx makes while parsing
are semantic checks in SANY, and those give 4 (SEMANTIC_IN_PARSER, chosen by comparing with
SANY's recorded classes). The first position is the first error's, with the module taken from
the file's stem and tlx's byte column turned into SANY's character column. Some errors are
reported the way SANY reports them: a missing or unreadable module as the importing module at
0:0, a misnamed file or a cycle as ":0:0".
"""
import json
import os
import re

MAX_MESSAGE = 500
MISSING = ("cannot find module ", "cannot read ")
# SANY reports these with no module and no position, as a fatal (255) error.
NO_POSITION = ("File name '", "Circular dependency among .tla files")
# Raised by tlx's parser (so the file fails parse_modules), but semantic errors (4) in SANY.
SEMANTIC_IN_PARSER = ("<*> and <+> cannot be used for a named step", "invalid subexpression selector",
                      "unsupported instance-qualified operator")
POSITION = re.compile(r"^[^\s:\x00-\x1f\x7f]*:[0-9]+:[0-9]+\Z")


def argv(build, case):
    return [os.path.join(build, "tlxcheck"), case["root"]]


def stem(path):
    base = path.replace("\\", "/").rsplit("/", 1)[-1]
    return base[:-4] if base.endswith(".tla") else base


def char_column(case, path, line, col):
    """tlx's column counts bytes from 1; SANY's counts characters (a tab is one). Read the
    line from the file and count the characters before the byte offset. Keep the byte column
    when the file cannot be read (a bundled module) or the line is not there."""
    if col <= 1 or line < 1 or not path or path.startswith(("<", "$")):
        return col
    try:
        with open(os.path.join(case["dir"], path), "rb") as f:
            lines = f.read().split(b"\n")
    except OSError:
        return col
    if line > len(lines):
        return col
    return len(lines[line - 1][:col - 1].decode("utf-8", "replace")) + 1


def crash(rc, what):
    return {"status": "crash", "verdict": None, "exit_error_codes": None, "first_position": None,
            "message": ("exit %d: %s" % (rc, what))[:MAX_MESSAGE]}


def parse(rc, stdout, stderr, case):
    try:
        answer = json.loads(stdout)
    except ValueError:
        return crash(rc, (stdout.strip() or stderr.strip() or "no output").splitlines()[0])
    if not isinstance(answer, dict):
        return crash(rc, "unexpected output")
    if answer.get("crash") is not None or rc == 101:
        return crash(rc, "panic: %s" % answer.get("crash"))
    if rc != 0:
        return crash(rc, (stderr.strip() or "no message").splitlines()[0])
    if answer.get("ok") is True:
        return {"status": "ok", "verdict": "accept", "exit_error_codes": 0, "first_position": None, "message": None}
    errors = answer.get("errors")
    if answer.get("ok") is not False or not isinstance(errors, list) or not errors:
        return crash(rc, "rejected with no error")
    e = errors[0]
    try:
        path, line, col, message = str(e["file"]), int(e["line"]), int(e["col"]), str(e["message"])
    except (KeyError, TypeError, ValueError):
        return crash(rc, "unreadable error %r" % (e,))
    if not path:  # an error before any source file: the root could not be read
        position, code = "%s:0:0" % stem(case["root"]), 255
    elif message.startswith(MISSING):
        position, code = "%s:0:0" % stem(path), 255
    elif message.startswith(NO_POSITION):
        position, code = ":0:0", 255
    else:
        position = "%s:%d:%d" % (stem(path), line, char_column(case, path, line, col))
        code = 255 if e.get("parse") is True and not message.startswith(SEMANTIC_IN_PARSER) else 4
    if not POSITION.match(position):
        return crash(rc, "cannot form a position from %r" % (e,))
    return {"status": "ok", "verdict": "reject", "exit_error_codes": code, "first_position": position,
            "message": message[:MAX_MESSAGE]}
