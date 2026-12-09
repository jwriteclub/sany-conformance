#!/usr/bin/env python3
# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
"""Move the cases of one upstream repository to a new commit, keeping every id stable.

For a maintainer. Run cmd/extract twice, once with sources.lock as it is and once with
the repository at the new commit, then:

    refresh_upstream.py plan  --repo tlaplus --old OLD/manifest.jsonl --new NEW/manifest.jsonl
    refresh_upstream.py apply --repo tlaplus --old OLD/manifest.jsonl --new NEW/manifest.jsonl \\
                              --new-cases NEW/cases --commit C [--ids-out FILE]
    refresh_upstream.py expected --oracle DIR --ids FILE

Ids come from cmd/extract and depend only on a path, a file name or a position inside a
file that upstream did not change, so a case whose bytes are unchanged keeps its id, a
case whose bytes changed keeps its id and gets the new bytes, a new case gets the id
extract gives it, and a case upstream deleted is removed. `plan` prints that and changes
nothing. It refuses to go on when an id that remains moved to another upstream path,
which is what a positional id does when upstream inserts in the middle of a file.

`apply` rewrites the repository's rows in sets/: the new and changed cases' files and
rows, and every remaining row's source commit. Rows of mine (the ours-* sets) that derive
from a changed or deleted case are only listed: mutants and traces are not regenerated. New
and changed rows have no expected output until `expected` writes it from an oracle recorded
on them (scripts/oracle record --only), in the form scripts/publish writes.
"""
import argparse
import glob
import hashlib
import importlib.machinery
import importlib.util
import json
import os
import shutil
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.realpath(__file__))))
PURPOSE = "upstream's own: upstream sets are kept whole"

# Where cmd/extract's source names land, for the repositories that have more than one set.
SETS = {
    "tlaplus/syntax-corpus": "sets/tla-project/tlaplus-syntax-corpus",
    "tlaplus/semantic-corpus": "sets/tla-project/tlaplus-semantic-corpus",
    "tlaplus/semantic-error-corpus": "sets/tla-project/tlaplus-semantic-error-corpus",
    "tlaplus/inline-java": "sets/tla-project/tlaplus-inline-java",
    "tlaplus/test-model-fixture": "sets/tla-project/tlaplus-test-models",
    "tlaplus/tlatools-test-model": "sets/tla-project/tlaplus-test-models",
}
DEFAULT_SET = {
    "tlaplus": "sets/tla-project/tlaplus-other",
    "Examples": "sets/tla-project/tlaplus-examples",
    "CommunityModules": "sets/tla-project/tlaplus-communitymodules",
    "rfcs": "sets/tla-project/tlaplus-rfcs",
    "tlapm": "sets/other-projects/tlapm",
    "tlx": "sets/other-projects/tlx",
    "tree-sitter-tlaplus": "sets/other-projects/tree-sitter-tlaplus",
}
# The licence a new case of the repository carries. Only where one file covers the whole
# repository; anywhere else a new case needs a human look (LICENCES.md), so apply refuses.
NEW_CASE_LICENCE = {
    "tlaplus": {"file": "licences/tlaplus/LICENSE", "spdx": "MIT"},
}


def die(msg):
    sys.exit("refresh_upstream: " + msg)


def load_extract(path, repo):
    rows = {}
    with open(path, encoding="utf-8") as f:
        for line in f:
            r = json.loads(line)
            if r["tier"] in ("A", "B") and r["origin"].startswith(repo + "/"):
                rows[r["id"]] = r
    return rows


def set_of(r, repo):
    s = SETS.get(r["source"])
    if s is None:
        s = DEFAULT_SET.get(repo)
    if s is None:
        die("no set for source %s" % r["source"])
    return s


def lock_url(repo):
    with open(os.path.join(ROOT, "sources.lock"), encoding="utf-8") as f:
        for line in f:
            w = line.split()
            if not line.startswith("#") and len(w) >= 3 and w[0] == repo:
                return w[1][:-4] if w[1].endswith(".git") else w[1]
    die("%s is not in sources.lock" % repo)


def same(a, b):
    keys = ("hash", "aux", "expect", "origin", "root_file", "external_deps", "unresolved", "flags", "name", "source")
    return all(a.get(k) == b.get(k) for k in keys)


def plan(a):
    old, new = load_extract(a.old, a.repo), load_extract(a.new, a.repo)
    moved = [i for i in sorted(set(old) & set(new)) if old[i]["origin"] != new[i]["origin"]]
    if moved:
        die("ids that name another upstream path at the new commit, so ids would not be stable: %s" % ", ".join(moved[:20]))
    added = sorted(set(new) - set(old))
    removed = sorted(set(old) - set(new))
    changed = [i for i in sorted(set(old) & set(new)) if not same(old[i], new[i])]
    return old, new, added, changed, removed


def assertion(e):
    """upstream_assertion, in the words the other rows use."""
    what = "%s at the %s stage" % (e["result"], e["stage"])
    if e.get("code"):
        what += ", code %d (%s)" % (e["code"], e["severity"])
    if e.get("messages"):
        what += ", %d message substrings" % len(e["messages"])
    up = e.get("upstream", "ok")
    if up == "ok":
        text = "upstream asserts " + what
    elif up == "known_failure":
        text = "upstream lists SANY as deviating from: " + what
    elif up in ("skipped", "ignored"):
        text = "upstream's test is switched off (%s), and would assert: %s" % (up, what)
    else:
        die("no wording for upstream status %r" % up)
    return text + ". Basis: " + e["basis"]


def library_files(r):
    """Library links for a new case: each module outside std that extract resolved in libs/."""
    out = []
    for d in r.get("external_deps") or []:
        if d["lib"] == "std":
            continue
        p = os.path.join(ROOT, "libs", d["lib"], d["name"] + ".tla")
        if not os.path.isfile(p):
            die("%s needs %s, which libs/ does not have" % (r["id"], p))
        with open(p, "rb") as f:
            out.append({"library": d["lib"], "path": d["name"] + ".tla", "role": "library", "sha256": hashlib.sha256(f.read()).hexdigest()})
    return out


def build_row(r, url, commit, licence, libraries):
    """A manifest row (without expected) for one cmd/extract row."""
    path, _, section = r["origin"].partition("/")[2].partition(" :: ")
    files = [{"path": f["path"], "role": "root" if f["path"] == r["root_file"] else "support", "sha256": f["sha256"]} for f in r["files"]]
    files += [{"path": f["path"], "role": "upstream-expected-tree", "sha256": f["sha256"]} for f in r.get("aux") or []]
    files += sorted(libraries, key=lambda f: (f["library"], f["path"]))
    src = {"repository": url, "commit": commit, "path": path}
    if section:
        src["section"] = section
    src["url"] = "%s/blob/%s/%s" % (url, commit, path)
    row = {"id": r["id"], "root_file": r["root_file"], "files": files, "source": src}
    if r.get("unresolved"):
        row["unresolved_imports"] = r["unresolved"]
    if r.get("flags"):
        row["flags"] = r["flags"]
    row["purpose"] = PURPOSE
    if r.get("expect"):
        row["upstream_assertion"] = assertion(r["expect"])
    row["licence"] = licence
    return row


def read_manifest(path):
    with open(path, encoding="utf-8") as f:
        lines = f.read().splitlines()
    return lines[0], [json.loads(l) for l in lines[1:]]


def write_manifest(path, head, rows):
    with open(path, "w", encoding="utf-8", newline="\n") as f:
        f.write(head + "\n")
        for r in sorted(rows, key=lambda r: r["id"]):
            f.write(json.dumps(r, sort_keys=True, ensure_ascii=False) + "\n")


def upstream_row(r, url):
    """An extracted case of this repository: tier A or B. Mutants name the repository too."""
    return r["id"].startswith(("A-", "B-")) and r.get("source", {}).get("repository") == url


def manifests_of(url):
    """Every upstream set manifest holding a case from this repository."""
    out = []
    for m in sorted(glob.glob(os.path.join(ROOT, "sets", "*", "*", "manifest.jsonl"))):
        if os.path.basename(os.path.dirname(os.path.dirname(m))).startswith("ours-"):
            continue
        if any(upstream_row(r, url) for r in read_manifest(m)[1]):
            out.append(m)
    return out


def link_libraries(dst_dir, libraries):
    for f in libraries:
        link = os.path.join(dst_dir, f["path"])
        if not os.path.islink(link):
            os.symlink("../../../../../libs/%s/%s" % (f["library"], f["path"]), link)


def copy_case(src_dir, dst_dir, r):
    """Replace a case directory's own files with extract's, leaving library links alone."""
    if os.path.isdir(dst_dir):
        for name in os.listdir(dst_dir):
            p = os.path.join(dst_dir, name)
            if os.path.islink(p):
                continue
            if os.path.isdir(p):
                shutil.rmtree(p)
            else:
                os.remove(p)
    for f in list(r["files"]) + list(r.get("aux") or []):
        dst = os.path.join(dst_dir, f["path"])
        os.makedirs(os.path.dirname(dst), exist_ok=True)
        shutil.copyfile(os.path.join(src_dir, f["path"]), dst)


def derived(ids):
    """Rows of mine (the ours-* sets) whose parent or recorded trace is one of ids."""
    out = []
    for m in sorted(glob.glob(os.path.join(ROOT, "sets", "ours-*", "*", "manifest.jsonl")) + glob.glob(os.path.join(ROOT, "deep-cuts", "*", "*", "manifest.jsonl"))):
        for r in read_manifest(m)[1]:
            src = r.get("source", {})
            if src.get("parent") in ids:
                out.append((os.path.relpath(os.path.dirname(m), ROOT), r["id"], "parent", src["parent"]))
            elif (src.get("trace") or {}).get("closest_corpus_case") in ids:
                out.append((os.path.relpath(os.path.dirname(m), ROOT), r["id"], "trace", src["trace"]["closest_corpus_case"]))
    return out


def cmd_plan(a):
    old, new, added, changed, removed = plan(a)
    for tag, ids, rows in (("added", added, new), ("changed", changed, new), ("removed", removed, old)):
        print("%s\t%d" % (tag, len(ids)))
        for i in ids:
            print("\t%s\t%s\t%s" % (i, os.path.relpath(os.path.join(ROOT, set_of(rows[i], a.repo)), ROOT), rows[i]["origin"]))
    for d in derived(set(changed) | set(removed)):
        print("derived\t%s\t%s\t%s of %s" % d)


def cmd_apply(a):
    old, new, added, changed, removed = plan(a)
    url = lock_url(a.repo)
    licence_default = NEW_CASE_LICENCE.get(a.repo)
    if added and licence_default is None:
        die("no licence known for new cases of %s" % a.repo)
    if licence_default and not os.path.exists(os.path.join(ROOT, licence_default["file"])):
        die("no %s" % licence_default["file"])
    mans = {}
    for m in manifests_of(url):
        mans[os.path.relpath(os.path.dirname(m), ROOT)] = read_manifest(m)
    seen = set()
    for rel, (head, rows) in mans.items():
        keep = []
        for r in rows:
            if not upstream_row(r, url):
                keep.append(r)
                continue
            i = r["id"]
            seen.add(i)
            if i not in old:
                die("%s in %s is not in the old extraction" % (i, rel))
            if set_of(old[i], a.repo) != rel:
                die("%s is in %s, extract puts it in %s" % (i, rel, set_of(old[i], a.repo)))
            if i in removed:
                shutil.rmtree(os.path.join(ROOT, rel, "cases", i))
                continue
            if i in changed:
                if old[i].get("external_deps") != new[i].get("external_deps"):
                    die("%s resolves other library modules at the new commit; not handled" % i)
                libs = [f for f in r["files"] if f["role"] == "library"]
                copy_case(os.path.join(a.new_cases, i), os.path.join(ROOT, rel, "cases", i), new[i])
                nr = build_row(new[i], url, a.commit, r["licence"], libs)
                for k in ("why", "depends_on"):
                    if k in r:
                        nr[k] = r[k]
                keep.append(nr)
                continue
            r["source"]["commit"] = a.commit
            r["source"]["url"] = "%s/blob/%s/%s" % (url, a.commit, r["source"]["path"])
            keep.append(r)
        mans[rel] = (head, keep)
    missing = sorted(set(old) - seen)
    if missing:
        die("old extraction has cases the sets do not: %s" % ", ".join(missing[:20]))
    for i in added:
        rel = set_of(new[i], a.repo)
        if rel not in mans:
            die("no manifest %s" % rel)
        for other in glob.glob(os.path.join(ROOT, "sets", "*", "*", "cases", i)) + glob.glob(os.path.join(ROOT, "deep-cuts", "*", "*", "cases", i)):
            die("new id %s already exists at %s" % (i, other))
        libs = library_files(new[i])
        copy_case(os.path.join(a.new_cases, i), os.path.join(ROOT, rel, "cases", i), new[i])
        link_libraries(os.path.join(ROOT, rel, "cases", i), libs)
        mans[rel][1].append(build_row(new[i], url, a.commit, licence_default, libs))
    for rel, (head, rows) in mans.items():
        write_manifest(os.path.join(ROOT, rel, "manifest.jsonl"), head, rows)
    if a.ids_out:
        with open(a.ids_out, "w") as f:
            for i in added + changed:
                f.write(i + "\n")
    print("added %d, changed %d, removed %d" % (len(added), len(changed), len(removed)))


def load_publish():
    path = os.path.join(ROOT, "scripts", "publish")
    loader = importlib.machinery.SourceFileLoader("sany_publish", path)
    spec = importlib.util.spec_from_loader("sany_publish", loader)
    mod = importlib.util.module_from_spec(spec)
    loader.exec_module(mod)
    return mod


def cmd_expected(a):
    import gzip
    pub = load_publish()
    with open(a.ids) as f:
        ids = {l.strip() for l in f if l.strip()}
    oracle = {}
    with open(os.path.join(a.oracle, "oracle.jsonl"), encoding="utf-8") as f:
        for line in f:
            r = json.loads(line)
            oracle[r["id"]] = r
    diags = {}
    with gzip.open(os.path.join(a.oracle, "diagnostics.jsonl.gz"), "rt", encoding="utf-8") as f:
        for line in f:
            r = json.loads(line)
            if r.get("id") in ids:
                diags[r["id"]] = r
    done = set()
    for m in sorted(glob.glob(os.path.join(ROOT, "sets", "*", "*", "manifest.jsonl"))):
        head, rows = read_manifest(m)
        hit = False
        for r in rows:
            if r["id"] not in ids:
                continue
            o = oracle.get(r["id"])
            if o is None:
                die("%s is not in the oracle" % r["id"])
            if o.get("status") == "quarantined":
                die("%s is quarantined" % r["id"])
            r["expected"] = pub.expected_from(o, diags.get(r["id"], {}))
            done.add(r["id"])
            hit = True
        if hit:
            write_manifest(m, head, rows)
    if done != ids:
        die("not found in the sets: %s" % ", ".join(sorted(ids - done)[:20]))
    print("expected written for %d cases" % len(done))


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    for name in ("plan", "apply"):
        p = sub.add_parser(name)
        p.add_argument("--repo", required=True)
        p.add_argument("--old", required=True)
        p.add_argument("--new", required=True)
        if name == "apply":
            p.add_argument("--new-cases", required=True)
            p.add_argument("--commit", required=True)
            p.add_argument("--ids-out")
    p = sub.add_parser("expected")
    p.add_argument("--oracle", required=True)
    p.add_argument("--ids", required=True)
    a = ap.parse_args()
    {"plan": cmd_plan, "apply": cmd_apply, "expected": cmd_expected}[a.cmd](a)


if __name__ == "__main__":
    main()
