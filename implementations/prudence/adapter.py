# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
"""The prudence adapter. prudence is a Go library, so build.sh builds a driver,
cmd/compare in its -rows mode, and batch() runs it over the cases in one process with
`jobs` workers. The driver reads one case per line on stdin and writes, per case, a
{"start": id} line and then the case's row (docs/implementations.md) with its wall time.
It maps prudence's answer itself: ok is accept with class 0; a semantic error is a reject
with class 4, or 255 when SANY throws at it (prudence's Result.Aborted) or it is a
module-loading error; a parse error, a missing module or a cycle is a reject with class
255; a crash or a timeout is that status; "incomplete" (prudence has not decided) is
no-answer. The position is the first error in prudence's own order. The driver finds the
root file as SANY's command line does (name + ".tla" unless the name ends in .tla); when
that file is missing it answers as SANY does, without calling prudence: a reject with
class 255 at ":0:0" and "Cannot find the specified file <name>."

The driver enforces each case's deadline. A Check that ignores it is abandoned after 30 s
more; the driver then stops taking cases and exits with status 3, and batch() starts a
new process for the cases left. If the driver dies (a Go fatal error such as a stack
overflow, which no recover catches), the case it was on gets a crash row; when several
were in flight, each is run again alone so that the crash lands on the right case. If it
prints nothing for longer than any deadline allows, it is killed and treated the same way,
with status timeout.

The driver's address space is limited to the cases' memory_bytes (implementations/limits.conf,
which scripts/impl reads and passes in each case). When the run stops early (scripts/impl
stops taking rows, or is interrupted), the driver is killed rather than waited for."""
import json
import os
import queue
import resource
import shutil
import subprocess
import tempfile
import threading

DRIVER = "prudence-rows"
RESTART = 3  # the driver's exit status when it asks for a fresh process
GRACE_S = 30  # the driver's grace past a deadline before it abandons a Check (cmd/compare checkGrace)
SILENCE_S = 120  # further seconds of silence before batch() gives up on the process
MESSAGE_MAX = 500


def memory_limit(cases):
    """RLIMIT_AS of the driver process, which holds every case in flight: the memory_bytes
    scripts/impl resolved from implementations/limits.conf (the same for every case)."""
    return max(c["memory_bytes"] for c in cases)


def cut(text):
    text = text.strip()
    return text[:MESSAGE_MAX] if text else None


def crash_row(case_id, status, why):
    return {"id": case_id, "status": status, "verdict": None, "exit_error_codes": None, "first_position": None,
            "message": cut(why)}


def fatal_line(stderr):
    """The line of the driver's stderr that says why it died: Go's "fatal error:" or
    "panic:" line when there is one, else the last line."""
    lines = [l.strip() for l in stderr.splitlines() if l.strip()]
    for l in lines:
        if l.startswith(("fatal error:", "panic:", "runtime:")):
            return l
    return lines[-1] if lines else "no output on stderr"


class Session:
    """One driver process over some cases. Rows are handed out as they arrive; after the
    process ends, started and done say which cases began and which have a row."""

    def __init__(self, build, cases, jobs, memory):
        self.started, self.done = set(), set()
        self.home = tempfile.mkdtemp(prefix="impl-prudence-")
        tmp = os.path.join(self.home, "tmp")
        os.makedirs(tmp)
        env = {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": self.home, "TMPDIR": tmp, "LC_ALL": "C.UTF-8",
               "TZ": "UTC", "GOMAXPROCS": str(jobs)}

        def limit():
            resource.setrlimit(resource.RLIMIT_AS, (memory, memory))
            resource.setrlimit(resource.RLIMIT_CORE, (0, 0))

        self.err = open(os.path.join(self.home, "stderr"), "w+b")
        self.proc = subprocess.Popen([os.path.join(build, DRIVER), "-rows", "-jobs", str(jobs)],
                                     stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.err, env=env,
                                     cwd=self.home, start_new_session=True, preexec_fn=limit)
        self.lines = queue.Queue()
        self.timeout = max(c["timeout"] for c in cases) + GRACE_S + SILENCE_S
        self.silent = False
        self.garbled = None  # why a line from the driver could not be read, if one could not
        self.eof = False  # rows() read the driver's stdout to its end
        self.finished = None
        threading.Thread(target=self._feed, args=(cases,), daemon=True).start()
        threading.Thread(target=self._read, daemon=True).start()

    def _feed(self, cases):
        try:
            for c in cases:
                line = json.dumps({"id": c["id"], "dir": c["dir"], "root": c["root"], "timeout": c["timeout"]})
                self.proc.stdin.write(line.encode("utf-8") + b"\n")
            self.proc.stdin.close()
        except (OSError, ValueError):  # ValueError: finish() closed stdin first
            self.close_stdin()  # the driver stopped reading: it exited (rc says why) or was killed

    def close_stdin(self):
        """Close the driver's stdin, dropping whatever is still buffered for a driver that is
        gone, so that nothing is flushed into a broken pipe at garbage collection."""
        try:
            self.proc.stdin.close()
        except OSError:
            pass

    def _read(self):
        for raw in self.proc.stdout:
            self.lines.put(raw)
        self.lines.put(None)

    def rows(self):
        while True:
            try:
                raw = self.lines.get(timeout=self.timeout)
            except queue.Empty:
                self.silent = True
                self.kill()
                return
            if raw is None:
                self.eof = True
                return
            try:
                obj = json.loads(raw.decode("utf-8"))
            except ValueError as e:  # includes UnicodeDecodeError
                obj, why = None, str(e)
            else:
                why = "not a JSON object with a string start or id"
            if isinstance(obj, dict) and set(obj) == {"start"} and isinstance(obj["start"], str):
                self.started.add(obj["start"])
                continue
            if not isinstance(obj, dict) or not isinstance(obj.get("id"), str):
                self.garbled = "driver wrote a line that is not a row (%s): %r" % (why, raw[:120])
                self.kill()
                return
            self.done.add(obj["id"])
            yield obj

    def kill(self):
        try:
            os.killpg(self.proc.pid, 9)
        except (ProcessLookupError, PermissionError):
            pass

    def finish(self):
        """Wait for the driver; return its exit status and its stderr. Safe to call twice.
        Unless rows() read the driver's output to its end, the driver is killed first: the
        consumer stopped early (it stopped iterating, or an exception or signal ended the
        run), and waiting would let it run every case left."""
        if self.finished is not None:
            return self.finished
        if not self.eof:
            self.kill()
        rc = self.proc.wait()
        self.close_stdin()
        self.kill()  # nothing of its group outlives it
        self.err.seek(0)
        stderr = self.err.read().decode("utf-8", "replace")
        self.err.close()
        shutil.rmtree(self.home, ignore_errors=True)
        self.finished = (rc, stderr)
        return self.finished


def batch(build, cases, jobs):
    if not cases:
        return
    memory = memory_limit(cases)
    pending = list(cases)
    while pending:
        s = Session(build, pending, jobs, memory)
        try:
            for row in s.rows():
                yield row
        finally:
            rc, stderr = s.finish()
        left = [c for c in pending if c["id"] not in s.done]
        in_flight = [c for c in left if c["id"] in s.started]
        healthy = not s.silent and s.garbled is None
        if rc == 0 and healthy:
            if left:
                raise RuntimeError("prudence driver exited 0 with %d cases unanswered" % len(left))
            return
        if rc == RESTART and healthy:
            if s.done:
                pending = left
                continue
            # A restart with no row at all: the case it started is the one that would not stop.
            if not in_flight:
                raise RuntimeError("prudence driver asked for a restart without starting a case: %s" % fatal_line(stderr))
            for c in in_flight:
                yield crash_row(c["id"], "timeout", "Check abandoned and no row written; driver restarted")
            gone = {c["id"] for c in in_flight}
            pending = [c for c in left if c["id"] not in gone]
            continue
        status = "timeout" if s.silent else "crash"
        if s.silent:
            why = "no output for %d s; driver killed" % s.timeout
        elif s.garbled is not None:
            why = s.garbled
        else:
            why = "driver exited %d: %s" % (rc, fatal_line(stderr))
        if not in_flight:
            raise RuntimeError("prudence driver failed before starting a case (exit %d): %s" % (rc, fatal_line(stderr)))
        if len(in_flight) == 1:
            yield crash_row(in_flight[0]["id"], status, why)
        else:
            # Several cases were running when it died: run each alone to find the one.
            for c in in_flight:
                for row in batch_one(build, c, memory):
                    yield row
        gone = {c["id"] for c in in_flight}
        pending = [c for c in left if c["id"] not in gone]


def batch_one(build, case, memory):
    """One case in a driver of its own: its row, or a crash or timeout row if the driver dies."""
    s = Session(build, [case], 1, memory)
    try:
        got = list(s.rows())
    finally:
        rc, stderr = s.finish()
    if got and not s.silent and s.garbled is None:
        return got
    if s.garbled is not None:
        return [crash_row(case["id"], "crash", s.garbled)]
    if s.silent:
        return [crash_row(case["id"], "timeout", "no output for %d s; driver killed" % s.timeout)]
    return [crash_row(case["id"], "crash", "driver exited %d: %s" % (rc, fatal_line(stderr)))]
