# Copyright 2026 Christopher O'Connell
# SPDX-License-Identifier: Apache-2.0
"""A fake front end for scripts/impl selftest. The root module's first line says what to do:

    \\* selftest: accept | reject <position> <class> <message> | segv | sleep | garbage
    \\* selftest: mtime <seconds>     accept if the root file has this mtime, else reject
    \\* selftest: lib                 accept if Lib.tla (a link into libs/) can be read
    \\* selftest: path                reject with a message naming the absolute file path
"""
import os
import signal
import sys
import time

root = sys.argv[1]
with open(root, encoding="utf-8") as f:
    words = f.readline().split()[2:]
what = words[0]
if what == "accept":
    print("ACCEPT")
elif what == "reject":
    print("REJECT %s %s %s" % (words[1], words[2], " ".join(words[3:])))
    sys.exit(1)
elif what == "segv":
    os.kill(os.getpid(), signal.SIGSEGV)
elif what == "sleep":
    time.sleep(60)
elif what == "garbage":
    print("something unexpected")
    sys.exit(3)
elif what == "mtime":
    print("ACCEPT" if int(os.stat(root).st_mtime) == int(words[1]) else "REJECT Root:1:1 255 wrong mtime")
elif what == "lib":
    with open("Lib.tla", encoding="utf-8") as f:
        print("ACCEPT" if "selftest-lib" in f.read() else "REJECT Root:1:1 255 bad library")
elif what == "path":
    print("REJECT Root:1:1 255 %s: bad" % os.path.join(os.getcwd(), root))
    sys.exit(1)
