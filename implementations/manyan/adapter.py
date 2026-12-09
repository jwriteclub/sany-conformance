# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
"""The manyan adapter: runs "manyan -lint <root>" on each case and reads its answer.

manyan -lint (0.22 and later) parses, loads dependencies, resolves names and checks levels as
SANY does, then stops before type inference and model checking. It reads no configuration.
It exits 0 when the module is accepted and 150 (MANYAN_ERROR_PARSE) when it is rejected, for
parse and semantic errors alike; any other exit is a system error and gives no answer.

After a "manyan version X" line it prints SANY's own text, so verify.first_position reads the
position, with two corrections:

- a parse error names the file ("at line L, column C in Foo.tla"), not the module, so the
  module comes from that file name;
- a missing module ("Cannot find source file for module X imported in module Y.") is Y:0:0,
  as SANY's "In module Y" gives.

The exit code does not say which class of error it was, so I read it from the text: a
"Semantic errors:" block is class 4 (SANY's semantic and level errors); every other reject is
255 (parse errors, missing modules, cycles)."""
import re

EXIT_ACCEPT = 0
EXIT_REJECT = 150
MESSAGE_MAX = 500
# scripts/impl's RE_POSITION (as the tlx and warpspec adapters use): \Z, not $, and no
# whitespace or control characters in the module.
POSITION = re.compile(r"^[^\s:\x00-\x1f\x7f]*:[0-9]+:[0-9]+\Z")

RE_VERSION = re.compile(r"\Amanyan version [^\n]*\n?")
RE_FAILED = re.compile(r"(?m)^Error: Parsing or semantic analysis failed\.\s*$")
RE_PARSE_FILE = re.compile(r"at line \d+, column \d+ in (\S+?)\.tla\b")
RE_IMPORTED = re.compile(r"(?m)imported in module (\S+?)\.\s*$")
RE_SEMANTIC = re.compile(r"(?m)^Semantic errors:")
RE_SEMLOC = re.compile(r"(?m)^line \d+, col \d+ to line \d+, col \d+ of module \S+\s*$")
RE_PARSE_HEADER = re.compile(r"(?m)^\*\*\*Parse Error\*\*\*\s*$")
RE_NOISE = re.compile(r"(?m)^(\*\*\* (Errors|Warnings): \d+|In module \S+|Unknown location|"
                      r"Fatal errors while parsing .*|Semantic errors:|Parsing or semantic analysis failed\.?)\s*$")


def argv(build, case):
    return [build + "/manyan", "-lint", case["root"]]


def row(status, verdict=None, exit_error_codes=None, first_position=None, message=None):
    return {"status": status, "verdict": verdict, "exit_error_codes": exit_error_codes,
            "first_position": first_position, "message": message}


def cut(text):
    """Whitespace collapsed to single spaces and cut to MESSAGE_MAX characters, or None."""
    text = " ".join(text.split())
    if not text:
        return None
    return text[:MESSAGE_MAX]


def body(stdout):
    """stdout without the version line and the closing failure line."""
    return RE_FAILED.sub("", RE_VERSION.sub("", stdout, count=1))


def position(text):
    """The first error's position, module:line:col, from manyan's SANY-style text."""
    fp = verify.first_position(text, False)  # noqa: F821 (set by scripts/impl)
    if fp.startswith(":"):
        if fp == ":0:0":
            m = RE_IMPORTED.search(text)
            if m:
                return m.group(1) + ":0:0"
        m = RE_PARSE_FILE.search(text)
        if m:
            return m.group(1) + fp
    return fp


def paragraphs(text):
    """The non-empty paragraphs of text, in order, without SANY's header and count lines."""
    out = []
    for para in re.split(r"\n\s*\n", text):
        para = RE_NOISE.sub("", para).strip()
        if para:
            out.append(para)
    return out


def message(text):
    """The first error's message: after the first location line in a semantic block, after
    the header of a parse error, otherwise the first paragraph that says something."""
    s = RE_SEMANTIC.search(text)
    if s:
        m = RE_SEMLOC.search(text, s.end())
        paras = paragraphs(text[m.end() if m else s.end():])
        if paras:
            return cut(paras[0])
    m = RE_PARSE_HEADER.search(text)
    if m:
        paras = paragraphs(text[m.end():])
        if paras:
            return cut(paras[0])
    paras = paragraphs(text)
    return cut(paras[0]) if paras else None


def parse(rc, stdout, stderr, case):
    if rc == EXIT_ACCEPT:
        return row("ok", "accept", 0)
    if rc != EXIT_REJECT:
        said = cut(stderr) or cut(body(stdout)) or ""
        return row("no-answer", message=cut("exit %d: %s" % (rc, said)))
    text = body(stdout)
    fp = position(text)
    if not POSITION.match(fp):
        return row("crash", message=cut("unreadable position %r: %s" % (fp, text)))
    cls = 4 if RE_SEMANTIC.search(text) else 255
    return row("ok", "reject", cls, fp, message(text) or cut(stderr))
