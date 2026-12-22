#!/usr/bin/env python3
"""Runs one mutant for go-mutesting (its --exec hook) and appends one JSON line to $MUT_OUT.

go-mutesting hands over MUTATE_ORIGINAL (the file, relative to the repo root) and
MUTATE_CHANGED (the mutated copy). This script puts the mutant in place, runs the
target's test command under a wall-clock limit, puts the file back, and records:

  killed       the tests failed
  timeout      the tests ran past the limit (counts as caught)
  oom          the tests were killed for using too much memory or too many processes
               (counts as caught; a mutant that removed a loop's exit or a bound)
  survived     the tests passed: a hole
  not_covered  the mutated line is in a block no test runs (not run)
  build_failed the mutant does not compile (not counted)

Exit code for go-mutesting: 0 caught, 1 survived, 2 not counted. It never fails the
sweep. Other shards' mutants (md5 of the mutated source modulo MUT_SHARDS) are skipped
without a record.

Environment: MUT_CMD (the test command), MUT_OUT (the JSONL file), MUT_SHARD, MUT_SHARDS,
MUT_TIMEOUT (seconds, default 120), MUT_COVER (a Go cover profile of MUT_CMD, optional).

The memory bound (MUT_BOUND, set by run.sh after it probes the machine):
  ucgroup the command runs in its own scope of the user's systemd manager
          (systemd-run --user --scope) with the same properties as cgroup: the kernel
          kills it at the bound, and no root is involved. Linux with cgroup v2, a user
          manager without a login session (lingering), the user bus, and the memory (and
          pids) controllers delegated to the user's slice; run.sh proves them first.
  cgroup  the command runs in its own systemd scope with MemoryMax=MUT_MEM_MB (default 4096),
          MemorySwapMax=0 and TasksMax=MUT_TASKS (default 4096): the kernel kills it at the
          bound, whatever the process does. A scope of root's manager, through
          passwordless sudo; Linux with cgroup v2.
  watch   no kernel bound (macOS, or Linux with neither scope): this script polls the command's
          process group every 0.25 s and kills it above MUT_MEM_MB of resident memory or
          MUT_PROCS (default 400) processes. Best effort: a fast allocator can pass the limit
          between two polls.
  none    nothing (MUT_BOUND=none).
GOMAXPROCS (MUT_CPUS, default 2) and GOFLAGS -p (the same) keep one mutant's `go test` from
using every core and compiling many packages at once.
"""
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import time

orig = os.environ["MUTATE_ORIGINAL"]
changed = os.environ["MUTATE_CHANGED"]
cmd = os.environ["MUT_CMD"]
out = os.environ["MUT_OUT"]
shard = int(os.environ.get("MUT_SHARD", "0"))
shards = int(os.environ.get("MUT_SHARDS", "1"))
limit = float(os.environ.get("MUT_TIMEOUT", "120"))
cover = os.environ.get("MUT_COVER", "")
bound = os.environ.get("MUT_BOUND", "watch")
mem_mb = int(os.environ.get("MUT_MEM_MB", "4096"))
tasks = int(os.environ.get("MUT_TASKS", "4096"))
max_procs = int(os.environ.get("MUT_PROCS", "400"))
cpus = os.environ.get("MUT_CPUS", "2")

src = open(changed, "rb").read()
if int(hashlib.md5(src).hexdigest(), 16) % shards != shard:
    sys.exit(2)
if src == open(orig, "rb").read():  # a mutation that changed nothing
    sys.exit(2)

# the first line that differs
a = open(orig, "rb").read().split(b"\n")
b = src.split(b"\n")
line = next((i + 1 for i in range(min(len(a), len(b))) if a[i] != b[i]), 1)


def covered(profile, path, ln):
    """True when a covered block holds ln, False when only uncovered ones do, None when none does."""
    seen = None
    pat = re.compile(r"^(.+):(\d+)\.\d+,(\d+)\.\d+ \d+ (\d+)$")
    for row in open(profile):
        m = pat.match(row.strip())
        if not m or not m.group(1).endswith("/" + path):
            continue
        if int(m.group(2)) <= ln <= int(m.group(3)):
            if int(m.group(4)) > 0:
                return True
            seen = False
    return seen


def diff():
    p = subprocess.run(["diff", "-u", orig, changed], capture_output=True, text=True)
    lines = p.stdout.splitlines()[2:]
    return "\n".join(l for l in lines if l.startswith(("@@", "+", "-")))


def record(status, secs):
    rec = {"file": orig, "line": line, "status": status, "command": cmd,
           "seconds": round(secs, 1), "diff": diff()}
    with open(out, "a") as f:
        f.write(json.dumps(rec) + "\n")


if cover and os.path.exists(cover) and covered(cover, orig, line) is False:
    record("not_covered", 0)
    sys.exit(2)


unit = f"mutant-{os.getpid()}.scope"


def child_env():
    env = dict(os.environ)
    env.setdefault("GOMAXPROCS", cpus)
    if "-p=" not in env.get("GOFLAGS", ""):
        env["GOFLAGS"] = (env.get("GOFLAGS", "") + f" -p={cpus}").strip()
    return env


def argv():
    """The command line that runs cmd under the bound."""
    if bound == "ucgroup":
        # the user's own manager: the scope already runs as this user, so no sudo and no
        # setpriv; and systemd-run --scope execs the command itself with the caller's
        # environment (child_env, the same the watch path hands bash), so no -E and no env
        return ["systemd-run", "--user", "--scope", "--quiet", "--collect", f"--unit={unit}",
                "-p", f"MemoryMax={mem_mb}M", "-p", "MemorySwapMax=0", "-p", f"TasksMax={tasks}",
                "-p", "OOMPolicy=kill", "--", "bash", "-c", cmd]
    if bound != "cgroup":
        return ["bash", "-c", cmd]
    # sudo resets PATH and HOME; the scope runs as root, so drop back to this user inside it
    return ["sudo", "-n", "-E", "systemd-run", "--scope", "--quiet", "--collect", f"--unit={unit}",
            "-p", f"MemoryMax={mem_mb}M", "-p", "MemorySwapMax=0", "-p", f"TasksMax={tasks}",
            "-p", "OOMPolicy=kill", "--",
            "setpriv", f"--reuid={os.getuid()}", f"--regid={os.getgid()}", "--init-groups",
            "env", f"PATH={os.environ['PATH']}", f"HOME={os.environ.get('HOME', '')}", "bash", "-c", cmd]


def kill_all(p):
    """Kills every process of the command: its scope (by systemctl: root's through sudo, or
    the user's own manager's) and its group."""
    if bound == "ucgroup":
        subprocess.run(["systemctl", "--user", "kill", "--signal=SIGKILL", "--kill-whom=all", unit],
                       capture_output=True)
    if bound == "cgroup":
        subprocess.run(["sudo", "-n", "systemctl", "kill", "--signal=SIGKILL", "--kill-whom=all", unit],
                       capture_output=True)
    try:
        os.killpg(p.pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass


def usage(pgid):
    """(resident MB, process count) of the process group, from ps."""
    out = subprocess.run(["ps", "-axo", "pgid=,rss="], capture_output=True, text=True).stdout
    rows = [l.split() for l in out.splitlines()]
    rss = [int(r[1]) for r in rows if len(r) == 2 and r[0] == str(pgid) and r[1].isdigit()]
    return sum(rss) / 1024, len(rss)


def run_bounded(p, limit):
    """Waits for p. Returns (output, code, why): why is None, "timeout" or "oom"."""
    deadline = time.time() + limit
    while True:
        try:
            text, _ = p.communicate(timeout=0.25 if bound == "watch" else max(0.05, deadline - time.time()))
            return text, p.returncode, None
        except subprocess.TimeoutExpired:
            pass
        if time.time() >= deadline:
            kill_all(p)
            text, _ = p.communicate()
            return text, -1, "timeout"
        if bound == "watch":
            mb, n = usage(p.pid)
            if mb > mem_mb or n > max_procs:
                kill_all(p)
                text, _ = p.communicate()
                return text, -1, "oom"

backup = orig + ".mutbak"
shutil.copy2(orig, backup)
proc = None


def restore(*_):
    if proc is not None:
        kill_all(proc)
    if os.path.exists(backup):
        os.replace(backup, orig)


for s in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(s, lambda *_: (restore(), sys.exit(2)))

def oom_killed(code, text):
    """The kernel's OOM kill shows as SIGKILL (exit 137 through sudo and bash, -9 where the
    killed process is the child itself, as under ucgroup, where systemd-run execs bash in
    place; "signal: killed" in go test's output) or as the Go runtime's own failure to get
    memory. Read from the command alone, the same under every bound: no cgroup file is read,
    since --collect removes the scope's cgroup once its last process exits."""
    if code == 0:
        return False
    return (code in (137, -9) or "signal: killed" in text or "fatal error: runtime: out of memory" in text
            or "cannot allocate memory" in text
            or ("fork/exec" in text and "resource temporarily unavailable" in text))


start = time.time()
try:
    shutil.copyfile(changed, orig)
    proc = subprocess.Popen(argv(), stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                            text=True, start_new_session=True, env=child_env())
    text, code, why = run_bounded(proc, limit)
finally:
    restore()

secs = time.time() - start
if why == "timeout" or "test timed out" in text:
    record("timeout", secs)
    sys.exit(0)
if why == "oom" or oom_killed(code, text):
    record("oom", secs)
    sys.exit(0)
if code == 0:
    record("survived", secs)
    sys.exit(1)
if "[build failed]" in text or "[setup failed]" in text:
    record("build_failed", secs)
    sys.exit(2)
record("killed", secs)
sys.exit(0)
