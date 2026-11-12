"""Build data/results.csv: the one results file for the submission. It holds
the 9 runs in the results tables, plus the 7 real retrieval-off requests
(eval-noretrieval: real raw results, one hand-graded, in no table), and
nothing else (no smokes, no stopped attempts, no superseded daily runs).
No API calls.

    python -I eval/combine_results.py

Every row is copied from its run's results.csv, the brief's columns first.
One column is added at the end: latency_excluded, true for the rows a run's
excluded.csv keeps out of the percentiles (scope latency); rows with scope
row were never in any results.csv. Stand-in rows nobody graded (the eval
replay's) get answer_grade not_graded, like the load runs. The checks: one
header for every run, unique request_ids, and the per-model token columns
summing to tokens_in and tokens_out in every row.
"""

from __future__ import annotations

import csv
import sys
from pathlib import Path

OUT = Path("data/results.csv")

# (run directory, scenario, source): the rows of Tables 2a, 2b and 3, in order,
# and the retrieval-off requests.
RUNS = [
    ("data/runs", "eval-steady", "real"),
    ("data/runs", "eval-noretrieval", "real"),  # in no table
    ("data/runs/standin-calibration", "eval-steady", "stand-in"),
    ("data/runs/load/steady", "steady", "stand-in"),
    ("data/runs/load/burst", "burst", "stand-in"),
    ("data/runs/load/overload", "overload", "stand-in"),
    ("data/runs/load/halved", "halved", "stand-in"),
    ("data/runs/load/daily", "daily", "stand-in"),
    ("data/runs/load/overload-faults-retries", "overload-faults-retries", "stand-in"),
    ("data/runs/load/overload-faults-noretries", "overload-faults-noretries", "stand-in"),
]
BRIEF = ["request_id", "scenario", "source", "start_time", "first_token_ms", "total_ms", "status", "retries",
         "tokens_in", "tokens_out", "retrieval_setting", "answer_grade"]
SPLIT = [("tokens_in", ("tokens_in_120b", "tokens_in_20b")), ("tokens_out", ("tokens_out_120b", "tokens_out_20b"))]


def read(path: Path) -> tuple[list[str], list[dict]]:
    if not path.exists():
        return [], []
    with path.open(encoding="utf-8", newline="") as f:
        r = csv.DictReader(f)
        return list(r.fieldnames or []), list(r)


def combine(runs=RUNS) -> tuple[list[str], list[dict], list[str]]:
    header: list[str] | None = None
    out: list[dict] = []
    notes: list[str] = []
    seen: set[str] = set()
    for run, scenario, source in runs:
        h, rows = read(Path(run) / "results.csv")
        if header is None:
            header = h
        if h != header or h[:len(BRIEF)] != BRIEF:
            raise SystemExit(f"{run}/results.csv: header {h} differs from {header}")
        _, ex = read(Path(run) / "excluded.csv")
        late = {e["request_id"] for e in ex if e["scope"] == "latency"}
        rows = [r for r in rows if r["scenario"] == scenario and r["source"] == source]
        if not rows:
            raise SystemExit(f"{run}/results.csv: no {scenario} rows from {source}")
        graded = 0
        for r in rows:
            if r["request_id"] in seen:
                raise SystemExit(f"{r['request_id']} appears twice")
            seen.add(r["request_id"])
            for total, parts in SPLIT:
                if sum(int(r[p]) for p in parts) != int(r[total]):
                    raise SystemExit(f"{r['request_id']}: {parts} don't sum to {total}")
            if r["source"] == "stand-in" and r["answer_grade"] == "":
                r["answer_grade"] = "not_graded"
                graded += 1
            r["latency_excluded"] = "true" if r["request_id"] in late else "false"
            out.append(r)
        notes.append(f"{run}: {len(rows)} {scenario} rows ({source}); {len(late)} latency-excluded"
                     + (f"; {graded} blank grades set to not_graded" if graded else ""))
    return (header or []) + ["latency_excluded"], out, notes


def main() -> int:
    header, rows, notes = combine()
    OUT.parent.mkdir(parents=True, exist_ok=True)
    with OUT.open("w", encoding="utf-8", newline="") as f:
        w = csv.DictWriter(f, fieldnames=header, lineterminator="\n")
        w.writeheader()
        w.writerows(rows)
    print("\n".join(notes))
    print(f"{OUT.as_posix()}: {len(rows)} rows")
    return 0


if __name__ == "__main__":
    sys.exit(main())
