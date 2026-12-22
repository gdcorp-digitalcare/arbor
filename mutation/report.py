#!/usr/bin/env python3
"""Merges the shards' results into report.md and totals.json.

  mutation/report.py INDIR OUTDIR [SHARDS [FILE...]]

INDIR holds results-*.jsonl, baseline.tsv and done-*.tsv files (anywhere below it).
The report has the totals per file (killed, timed out, out of memory, survived, not
covered, and the mutants that did not build) and then every surviving mutant: file,
line, the change, and the test command that ran.

A partial sweep still reports. SHARDS (the shards the sweep planned; else read from the
done files) and the FILEs (else read from the done files, else mutation/targets.tsv)
say what was expected. A shard with no done file produced nothing (it died, or its
artifact is missing); a shard that lacks a file died part way; a file some shard did not
finish is incomplete and its counts are a lower bound. Both lists open the report.
Exits 1 when a file every shard finished has no results (the tool broke), or a shard
reported a failed baseline; a partial sweep alone does not fail the report.
"""
import collections
import glob
import json
import os
import sys

indir, outdir = sys.argv[1], sys.argv[2]
want_shards = int(sys.argv[3]) if len(sys.argv) > 3 and sys.argv[3] else 0
want_files = sys.argv[4:]
os.makedirs(outdir, exist_ok=True)

# which shards and files the sweep finished: done-S.tsv has a header (shards, files, bound,
# bound_note) and one "file<TAB>done|baseline_failed|tool_broke" line per file the shard
# finished; a file is a path, so any other header key without a "/" is skipped, not read as one
finished = {}  # shard -> {file: state}
seen_shards = 0
header_files = []
bounds = {}  # shard -> (bound, note)
for p in sorted(glob.glob(os.path.join(indir, "**", "done-*.tsv"), recursive=True)):
    shard = int(os.path.basename(p)[len("done-"):-len(".tsv")])
    finished[shard] = {}
    for l in open(p):
        k, _, v = l.rstrip("\n").partition("\t")
        if k == "shards":
            seen_shards = max(seen_shards, int(v))
        elif k == "files":
            header_files = v.split()
        elif k == "bound":
            bounds[shard] = (v, bounds.get(shard, ("", ""))[1])
        elif k == "bound_note":
            bounds[shard] = (bounds.get(shard, ("", ""))[0], v)
        elif k and "/" in k:
            finished[shard][k] = v
shards_n = want_shards or seen_shards or (max(finished) + 1 if finished else 1)
expected_files = want_files or header_files
if not expected_files:
    here = os.path.dirname(os.path.abspath(__file__))
    expected_files = [l.split("\t")[0] for l in open(os.path.join(here, "targets.tsv"))
                      if l.strip() and not l.startswith("#")]
files_all = set(expected_files)
no_shard = [i for i in range(shards_n) if i not in finished]
part_way = {i: sorted(files_all - set(finished[i])) for i in finished if files_all - set(finished[i])}
incomplete_files = sorted(f for f in files_all
                          if any(f not in finished.get(i, {}) for i in range(shards_n)))

rows = []
for p in sorted(glob.glob(os.path.join(indir, "**", "results-*.jsonl"), recursive=True)):
    for l in open(p):
        if not l.strip():
            continue
        try:
            rows.append(json.loads(l))
        except ValueError:  # a record cut off by a killed shard
            pass

base = {}
for p in sorted(glob.glob(os.path.join(indir, "**", "baseline.tsv"), recursive=True)):
    for l in open(p):
        f, c, s = l.rstrip("\n").split("\t")
        base[f] = (c, max(int(s), base.get(f, ("", 0))[1]))

per = collections.defaultdict(collections.Counter)
mean = collections.defaultdict(list)
for r in rows:
    per[r["file"]][r["status"]] += 1
    if r["status"] in ("killed", "timeout", "oom", "survived"):
        mean[r["file"]].append(r["seconds"])

files = sorted(set(per) | set(base) | files_all)
tot = collections.Counter()
lines = ["# Mutation sweep", ""]
# the memory bound each shard ran under, and why a better one was refused
kinds = sorted(set(bounds.values()))
if len(kinds) == 1:
    b, note = kinds[0]
    lines += [f"Memory bound: {b or 'unknown'}" + (f" ({note})" if note else "") + ".", ""]
elif kinds:
    lines += ["Memory bound, by shard:", ""] + [
        f"- shard {i}: {b or 'unknown'}" + (f" ({note})" if note else "") for i, (b, note) in sorted(bounds.items())] + [""]
if no_shard or part_way:
    lines += ["## PARTIAL SWEEP: some shards did not finish", ""]
    if no_shard:
        lines += [f"- shards with no records at all (died before writing any, or the artifact is missing): "
                  f"{', '.join(map(str, no_shard))} of {shards_n}"]
    for i, fs in sorted(part_way.items()):
        lines += [f"- shard {i} died part way; it did not finish: {', '.join(fs)}"]
    lines += ["- incomplete files (the counts are a lower bound: the mutants of the shards above were not "
              "all run): " + ", ".join(incomplete_files), ""]
elif finished:
    lines += [f"All {shards_n} shards finished.", ""]
lines += ["A mutant is one small injected bug. killed: a test failed. timed out: the tests ran past the limit "
          "(counts as caught). out of memory: the tests were killed for using more than the memory or "
          "process limit (counts as caught; the mutant removed a loop's exit or a bound). survived: every "
          "test passed, a hole in the tests or an equivalent mutant. not covered: no test runs the line. "
          "Mutants that do not compile are not counted.", "",
          "| file | killed | timed out | out of memory | survived | not covered | did not build | score | s per mutant | command |",
          "|---|---:|---:|---:|---:|---:|---:|---:|---:|---|"]
broken = []
for f in files:
    c = per[f]
    tot.update(c)
    caught = c["killed"] + c["timeout"] + c["oom"]
    ran = caught + c["survived"]
    score = f"{100 * caught / ran:.0f}%" if ran else "-"
    secs = f"{sum(mean[f]) / len(mean[f]):.1f}" if mean[f] else "-"
    states = {finished[i].get(f) for i in finished}
    if "baseline_failed" in states or "tool_broke" in states or (f not in incomplete_files and not sum(c.values())):
        broken.append(f)
    mark = " (incomplete)" if f in incomplete_files else ""
    lines.append(f"| {f}{mark} | {c['killed']} | {c['timeout']} | {c['oom']} | {c['survived']} | "
                 f"{c['not_covered']} | {c['build_failed']} | {score} | {secs} | `{base.get(f, ('?',))[0]}` |")
ran = tot["killed"] + tot["timeout"] + tot["oom"] + tot["survived"]
lines.append(f"| **all** | {tot['killed']} | {tot['timeout']} | {tot['oom']} | {tot['survived']} | "
             f"{tot['not_covered']} | {tot['build_failed']} | "
             f"{100 * (tot['killed'] + tot['timeout'] + tot['oom']) / ran:.0f}% | | |"
             if ran else "| **all** | 0 | 0 | 0 | 0 | 0 | 0 | - | | |")
head = len(lines)

surv = sorted((r for r in rows if r["status"] == "survived"), key=lambda r: (r["file"], r["line"]))
lines += ["", f"## Surviving mutants ({len(surv)})", ""]
for r in surv:
    lines += [f"### {r['file']}:{r['line']}", "", f"Test command: `{r['command']}`", "", "```diff", r["diff"], "```", ""]
if broken:
    lines += ["", "## Targets with no results or a failed baseline (the tool broke)", ""] + [f"- {f}" for f in broken]

open(os.path.join(outdir, "report.md"), "w").write("\n".join(lines) + "\n")
json.dump({"totals": dict(tot), "files": {f: dict(per[f]) for f in files}, "survivors": surv,
           "shards": shards_n, "missing_shards": no_shard, "died_part_way": sorted(part_way),
           "incomplete_files": incomplete_files,
           "bounds": {str(i): {"bound": b, "note": n} for i, (b, n) in sorted(bounds.items())}},
          open(os.path.join(outdir, "totals.json"), "w"), indent=1)
print("\n".join(lines[:head]))
sys.exit(1 if broken else 0)
