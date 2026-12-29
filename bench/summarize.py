"""Summarize a GitServer run as a Markdown table, pooled over all trials."""

import collections
import json
import math
import statistics
import sys

with open(sys.argv[1], encoding="utf-8") as f:
    result = json.load(f)
if result.get("fsck") != "passed":
    raise SystemExit("Run incomplete or integrity checks missing")

groups = collections.defaultdict(list)
for row in result["runs"]:
    groups[row["clients"], row["operation"], row["server"]].append(row)

print("| Clients | Operation | Host | Attempts | Failed | Ops/s | p50 ms | p95 ms |")
print("| ---: | --- | --- | ---: | ---: | ---: | ---: | ---: |")
for (clients, op, name), rows in groups.items():
    attempts = sum(r["attempts"] for r in rows)
    failed = sum(r["failed"] for r in rows)
    elapsed = sum(r["seconds"] for r in rows)
    times = sorted(v for r in rows for v in r["latencies_ms"])
    if len(times) != attempts - failed:
        raise SystemExit("Inconsistent latency samples")
    p50 = statistics.median(times) if times else float("nan")
    p95 = times[math.ceil(len(times) * 0.95) - 1] if times else float("nan")
    print(
        f"| {clients} | {op} | {name} | {attempts} | {failed} | "
        f"{len(times) / elapsed:.2f} | {p50:.1f} | {p95:.1f} |"
    )
