"""Tables from a run's results.csv, for the write-up. No API calls.

    python -I eval/make_tables.py --run data/runs
    python -I eval/make_tables.py --run data/runs --scenario eval-steady --noretrieval eval-noretrieval

Table 3 is one row per retrieval setting of the eval scenario. Rules, so a
reviewer can recompute every cell from results.csv:
- Rows listed in <run>/excluded.csv with scope "row" are not in results.csv
  and are not counted; any that remain there are dropped. Rows with scope
  "latency" keep their grade and tokens but are left out of the percentiles.
- Percentages are over every graded row of the setting (grading.table3_counts:
  timeouts and errors stay in the denominator), one decimal.
- Percentiles are nearest-rank over the setting's rows, whatever their status.
  first_token_ms is the release of the checked reply, so it equals total_ms.
- Tokens per answer is the mean of tokens_in + tokens_out per row.
"""

from __future__ import annotations

import argparse
import csv
import json
import math
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from grading import table3_counts  # noqa: E402

LABELS = ("correct", "wrong", "refused_correctly", "refused_wrongly")


def read_csv(path: Path) -> list[dict]:
    if not path.exists():
        return []
    with path.open(encoding="utf-8", newline="") as f:
        return list(csv.DictReader(f))


def load(run: Path) -> tuple[list[dict], dict[str, dict]]:
    """results.csv rows (minus scope-row exclusions) and excluded.csv by request_id."""
    excluded = {e["request_id"]: e for e in read_csv(run / "excluded.csv")}
    rows = [r for r in read_csv(run / "results.csv") if excluded.get(r["request_id"], {}).get("scope") != "row"]
    return rows, excluded


def nearest_rank(values: list[float], p: float) -> float | None:
    if not values:
        return None
    v = sorted(values)
    return v[max(1, math.ceil(p / 100 * len(v))) - 1]


def describe(setting: str) -> str:
    size, fields, k = setting.split("-")
    return f"{size[1:]}, {k[1:]}, no ({'title+section' if fields == 'ts' else 'text'} index)"


def setting_order(s: str) -> tuple[int, int, str]:
    size, _, k = s.split("-")
    return int(size[1:]), int(k[1:]), s


def table3(rows: list[dict], excluded: dict[str, dict], scenario: str) -> list[dict]:
    out = []
    settings = sorted({r["retrieval_setting"] for r in rows if r["scenario"] == scenario}, key=setting_order)
    for s in settings:
        rs = [r for r in rows if r["scenario"] == scenario and r["retrieval_setting"] == s]
        labels = [r["answer_grade"] for r in rs]
        pending = labels.count("")
        if pending:
            n = len([x for x in labels if x != "not_graded"])
            counts = {"n": n, **{k: labels.count(k) for k in LABELS}}
            for k in LABELS:
                counts[k + "_pct"] = round(100 * counts[k] / n, 1) if n else None
        else:
            counts = table3_counts(labels)
        timed = [r for r in rs if excluded.get(r["request_id"], {}).get("scope") != "latency"]
        first = [float(r["first_token_ms"]) for r in timed]
        total = [float(r["total_ms"]) for r in timed]
        drafted = [float(r["first_token_ms"]) - float(r["draft_first_token_ms"]) for r in timed if r.get("draft_first_token_ms")]
        out.append({
            "setting": s, "describe": describe(s), "n": counts["n"], "pending": pending,
            **{k + "_pct": counts[k + "_pct"] for k in LABELS},
            "tokens_per_answer": sum(int(r["tokens_in"]) + int(r["tokens_out"]) for r in rs) / len(rs),
            "first_p50": nearest_rank(first, 50), "first_p95": nearest_rank(first, 95),
            "total_p50": nearest_rank(total, 50), "total_p95": nearest_rank(total, 95),
            "timed_n": len(timed), "check_cost_p50": nearest_rank(drafted, 50), "drafted_n": len(drafted),
            "statuses": {st: sum(r["status"] == st for r in rs) for st in sorted({r["status"] for r in rs})},
        })
    return out


def ms(v: float | None) -> str:
    return "not measured" if v is None else f"{v:,.0f}"


def pct(v: float | None) -> str:
    return "not measured" if v is None else f"{v:.1f}"


def render_table3(t: list[dict], scenario: str) -> str:
    lines = [f"Table 3: retrieval settings ({scenario})", "",
             "| Setting (piece size, pieces fetched, re-rank yes or no) | Questions asked | Correct and cited % | Wrong % "
             "| Correctly refused % | Tokens per answer | First token p50 / p95 (ms) | Total time p50 / p95 (ms) |",
             "|---|---|---|---|---|---|---|---|"]
    for r in t:
        lines.append(f"| {r['describe']} | {r['n']} | {pct(r['correct_pct'])} | {pct(r['wrong_pct'])} | {pct(r['refused_correctly_pct'])} "
                     f"| {r['tokens_per_answer']:,.0f} | {ms(r['first_p50'])} / {ms(r['first_p95'])} | {ms(r['total_p50'])} / {ms(r['total_p95'])} |")
    lines.append("")
    for r in t:
        note = (f"{r['setting']}: refused_wrongly {pct(r['refused_wrongly_pct'])}% (no column for it in Table 3); "
                f"statuses {r['statuses']}; percentiles over {r['timed_n']} of {r['n']} rows")
        if r["timed_n"] < r["n"]:
            note += " (latency exclusions in excluded.csv)"
        if r["check_cost_p50"] is not None:
            note += f"; release minus the draft's first token p50 {ms(r['check_cost_p50'])} ms over {r['drafted_n']} drafted rows"
        if r["pending"]:
            note += f"; PROVISIONAL: {r['pending']} row(s) await hand grading"
        lines.append(note)
    return "\n".join(lines)


def render_noretrieval(rows: list[dict], run: Path, scenario: str) -> str:
    rs = sorted((r for r in rows if r["scenario"] == scenario), key=lambda r: r["question_id"])
    if not rs:
        return ""
    replies = {}
    for line in (run / "answers.jsonl").open(encoding="utf-8") if (run / "answers.jsonl").exists() else []:
        a = json.loads(line)
        replies[a["request_id"]] = a.get("reply", "")
    right = sum(r["answer_grade"] in ("correct", "refused_correctly") for r in rs)
    lines = [f"Right without retrieval ({scenario}, graded on the answer alone): {right} of {len(rs)}"]
    for r in rs:
        reply = " ".join(replies.get(r["request_id"], "").split())
        lines.append(f"  {r['question_id']}: {r['answer_grade'] or 'awaiting hand grading'} | {reply[:110]}")
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--run", type=Path, default=Path("data/runs"))
    ap.add_argument("--scenario", default="eval-steady")
    ap.add_argument("--noretrieval", default="eval-noretrieval")
    args = ap.parse_args(argv)
    rows, excluded = load(args.run)
    sys.stdout.reconfigure(encoding="utf-8")
    print(render_table3(table3(rows, excluded, args.scenario), args.scenario))
    nr = render_noretrieval(rows, args.run, args.noretrieval)
    if nr:
        print("\n" + nr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
