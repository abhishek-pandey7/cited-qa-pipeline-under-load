"""Tables from the runs' results.csv files, for the write-up. No API calls.

    python -I eval/make_tables.py --run data/runs
    python -I eval/make_tables.py --run data/runs --scenario eval-steady --noretrieval eval-noretrieval
    python -I eval/make_tables.py --all > docs/tables.md      # Tables 1, 2a, 2b and 3

--all reads only data/results.csv (eval/combine_results.py builds it from
the 9 runs): Tables 2a and 2b have one row per (scenario, source) in ROWS2,
and Table 3 is the real eval-steady rows. Every cell comes from that file
(rules under each table), except the prices in PRICES. Table 1 is in no
results.csv: it is read from the probe log.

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
import re
import sys
from collections import Counter
from datetime import datetime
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


# ---------------------------------------------------------------- Tables 2a and 2b

# Groq's on-demand prices, USD per million tokens (input, output), read from
# https://console.groq.com/docs/models on 2026-11-12 (docs/budget.md). The
# free tier these runs used costs $0; these price the same tokens at the
# paid rate. Cached input is billed at half, but results.csv doesn't say
# which tokens were cached, so every input token is priced in full.
PRICES = {"120b": (0.15, 0.60), "20b": (0.075, 0.30)}

# Table 2a and 2b rows: (scenario, source, name in the tables). The real
# eval run and its stand-in replay first (both rotate three settings), then
# the load scenarios (all at s512-ts-k5).
ROWS2 = [
    ("eval-steady", "real", "eval-steady (real)"),
    ("eval-steady", "stand-in", "eval-steady (stand-in replay)"),
    ("steady", "stand-in", "steady"),
    ("burst", "stand-in", "burst"),
    ("overload", "stand-in", "overload"),
    ("halved", "stand-in", "halved"),
    ("daily", "stand-in", "daily"),
    ("overload-faults-retries", "stand-in", "overload-faults-retries"),
    ("overload-faults-noretries", "stand-in", "overload-faults-noretries"),
]
RESULTS = Path("data/results.csv")


def load_results(path: Path) -> tuple[list[dict], dict[str, dict]]:
    """data/results.csv's rows, and the latency exclusions it marks, in the
    shape load() gives for a run directory."""
    rows = read_csv(path)
    excluded = {r["request_id"]: {"scope": "latency"} for r in rows if r.get("latency_excluded") == "true"}
    return rows, excluded


def settings_note(label: str, rows: list[dict]) -> str:
    c = Counter(r["retrieval_setting"] for r in rows)
    return f"{label}: " + ", ".join(f"{s} {n}" for s, n in sorted(c.items(), key=lambda kv: setting_order(kv[0])))


def when(r: dict) -> float:
    """start_time in seconds since the epoch."""
    return datetime.fromisoformat(r["start_time"].replace("Z", "+00:00")).timestamp()


def batch(request_id: str) -> str:
    """The run a request_id belongs to: everything before its -NNN index."""
    return request_id.rsplit("-", 1)[0]


def peak_queue(rows: list[dict]) -> int:
    """The most requests arrived and not yet replied to at once: overlaps of
    [start_time, start_time + total_ms). A reply and an arrival at the same
    instant don't overlap."""
    events = []
    for r in rows:
        t = when(r)
        events += [(t, 1), (t + float(r["total_ms"]) / 1000, -1)]
    events.sort(key=lambda e: (e[0], e[1]))
    peak = cur = 0
    for _, d in events:
        cur += d
        peak = max(peak, cur)
    return peak


def table2(rows: list[dict], excluded: dict[str, dict]) -> dict:
    """Every Table 2a and 2b figure for one run's rows of one scenario."""
    n = len(rows)
    # Duration and offered rate are over the run's scheduled arrivals: a row
    # rerun later with -resume (another batch) would stretch both.
    main_batch = Counter(batch(r["request_id"]) for r in rows).most_common(1)[0][0]
    sched = [r for r in rows if batch(r["request_id"]) == main_batch]
    starts = [when(r) for r in sched]
    ends = [when(r) + float(r["total_ms"]) / 1000 for r in sched]
    timed = [r for r in rows if excluded.get(r["request_id"], {}).get("scope") != "latency"]
    first = [float(r["first_token_ms"]) for r in timed if r["first_token_ms"] != ""]
    total = [float(r["total_ms"]) for r in timed]
    ok_total = [float(r["total_ms"]) for r in timed if r["status"] == "ok"]
    status = Counter(r["status"] for r in rows)
    ok = status["ok"]
    split = {}
    for m in PRICES:
        cols = ("tokens_in_" + m, "tokens_out_" + m)
        if all(r.get(c, "") != "" for r in rows for c in cols):
            split[m] = tuple(sum(int(r[c]) for r in rows) for c in cols)
    tokens = sum(int(r["tokens_in"]) + int(r["tokens_out"]) for r in rows)
    cost = None
    if len(split) == len(PRICES) and sum(a + b for a, b in split.values()) == tokens and ok:
        usd = sum(split[m][0] * PRICES[m][0] + split[m][1] * PRICES[m][1] for m in PRICES) / 1e6
        cost = 1000 * usd / ok
    return {
        "source": "/".join(sorted({r["source"] for r in rows})), "n": n, "sched_n": len(sched),
        "duration_s": max(ends) - min(starts),
        "offered_per_min": (len(sched) - 1) / ((max(starts) - min(starts)) / 60) if len(sched) > 1 else None,
        **{f"first_p{p}": nearest_rank(first, p) for p in (50, 95, 99)},
        **{f"total_p{p}": nearest_rank(total, p) for p in (50, 95, 99)},
        **{f"ok_total_p{p}": nearest_rank(ok_total, p) for p in (50, 95, 99)},
        "timed_n": len(timed), "ok_n": ok,
        **{k + "_pct": 100 * status[k] / n for k in ("ok", "rate_limited", "timeout", "error")},
        "retries_per_request": sum(int(r["retries"]) for r in rows) / n,
        "peak_queue": peak_queue(rows),
        "tokens_per_answer": tokens / ok if ok else None,
        **{f"tokens_per_answer_{m}": (sum(split[m]) / ok if ok and m in split else None) for m in PRICES},
        "cost_per_1000": cost,
        "degraded": sum(r.get("degraded") == "true" for r in rows),
        "other_batches": n - len(sched),
    }


def money(v: float | None) -> str:
    return "not computable" if v is None else f"${v:,.2f}"


def num(v: float | None) -> str:
    return "not computable" if v is None else f"{v:,.0f}"


def triple(t: dict, key: str) -> str:
    return " / ".join(ms(t[f"{key}_p{p}"]) for p in (50, 95, 99))


def render_table2(rows2: list[tuple[str, str, dict]], settings: list[str] | None = None) -> str:
    """rows2: (source file, name, table2 figures); settings: one line per row,
    the retrieval settings its rows report."""
    a = ["## Table 2a: Latency, one row per load scenario", "",
         "| Scenario | Real or stand-in | Requests sent | Duration (s) | Offered rate (per min) | First token p50 / p95 / p99 (ms) "
         "| Total time p50 / p95 / p99 (ms) | Answered only: total p50 / p95 / p99 (ms) |",
         "|---|---|---|---|---|---|---|---|"]
    b = ["## Table 2b: Outcomes, same rows", "",
         "| Scenario | Succeeded % | Rate-limited % | Timed out or given up % | Retries per request | Peak queue length "
         "| Tokens per answer | Cost per 1,000 answers | Error % | Degraded (requests) | 120b tokens per answer | 20b tokens per answer |",
         "|---|---|---|---|---|---|---|---|---|---|---|---|"]
    for run, scenario, t in rows2:
        rate = "not computable" if t["offered_per_min"] is None else f"{t['offered_per_min']:.2f}"
        a.append(f"| {scenario} | {t['source']} | {t['n']} | {t['duration_s']:,.0f} | {rate} "
                 f"| {triple(t, 'first')} | {triple(t, 'total')} | {triple(t, 'ok_total')} |")
        b.append(f"| {scenario} | {pct(t['ok_pct'])} | {pct(t['rate_limited_pct'])} | {pct(t['timeout_pct'])} "
                 f"| {t['retries_per_request']:.2f} | {t['peak_queue']} | {num(t['tokens_per_answer'])} | {money(t['cost_per_1000'])} "
                 f"| {pct(t['error_pct'])} | {t['degraded']} | {num(t['tokens_per_answer_120b'])} | {num(t['tokens_per_answer_20b'])} |")
    a += ["",
          "How each cell is computed from results.csv, over the rows of that scenario and source:",
          "- Requests sent: rows. Duration: first `start_time` to the last `start_time + total_ms`. Offered rate: "
          "(rows - 1) / (last `start_time` - first `start_time`), per minute. `start_time` is the scheduled arrival "
          "(open loop), not the send time.",
          "- Percentiles: nearest-rank over every row whatever its status, so a request dropped at once counts with its "
          "short wait, and a person who gave up counts with the time they waited. `first_token_ms` is when the checked "
          "reply was released, so it equals `total_ms` in every row: nothing reaches the person before the check. The "
          "last column is the same over `ok` rows only.",
          "- Rows with `latency_excluded` true are left out of the percentiles.",
          "- Source: " + ", ".join(sorted({run for run, _, _ in rows2})) + ", the rows of each scenario and source."]
    if settings:
        a.append("- **Retrieval settings.** eval-steady mixes the three retrieval settings, 20 requests each. Every load "
                 "scenario runs at s512-ts-k5 only. The rows the limit policy degraded report its fallback, s256-ts-k5 "
                 "(the Degraded column in 2b). Rows by `retrieval_setting`: " + "; ".join(settings) + ".")
    for run, sc, t in rows2:
        if t["timed_n"] < t["n"]:
            a.append(f"- {sc}: percentiles over {t['timed_n']} of {t['n']} rows.")
        if t["other_batches"]:
            a.append(f"- {sc}: duration and offered rate are over the {t['sched_n']} scheduled rows; "
                     f"{t['other_batches']} row rerun later with -resume counts everywhere else.")
    b += ["",
          "- Percentages are over every row, one decimal. Succeeded is status `ok` (an answer, or a refusal to guess). "
          "Rate-limited is `rate_limited` (dropped at once, or the budget reply). Timed out or given up is `timeout`. "
          "Error % is `error`. The four sum to 100.",
          "- Retries per request: the `retries` column (model-call retries, all steps) summed, divided by rows.",
          "- **Peak queue length** is the most requests arrived and not yet replied to at once, computed from "
          "`start_time` and `total_ms` (overlapping `[start_time, start_time + total_ms)`). It counts requests being "
          "served as well as waiting: results.csv can't tell the two apart.",
          "- Tokens per answer: all `tokens_in + tokens_out` of the run, failed requests included, divided by the "
          "`ok` rows. The per-model columns are the same over `tokens_in_120b + tokens_out_120b` and "
          "`tokens_in_20b + tokens_out_20b`, which sum to the totals in every row.",
          "- **Cost per 1,000 answers** prices those tokens at Groq's on-demand rates (USD per million tokens, "
          "https://console.groq.com/docs/models, read 2026-11-12): gpt-oss-120b $0.15 in / $0.60 out, gpt-oss-20b "
          "$0.075 in / $0.30 out. Cached input is billed at half, but results.csv doesn't say which tokens were "
          "cached, so every input token is priced in full. **The free tier these runs used cost $0.**",
          "- Degraded: rows with `degraded` true (answered from the s256-ts-k5 fallback, or ended after falling back)."]
    return "\n".join(a) + "\n\n" + "\n".join(b)


def render_table2_brief(rows2: list[tuple[str, str, dict]]) -> str:
    """Tables 2a and 2b with the brief's columns only, plus Error % in 2b so
    the outcome columns sum to 100: the write-up's version."""
    a = ["## Table 2a: Latency, one row per load scenario", "",
         "| Scenario | Real or stand-in | Requests sent | Duration (s) | Offered rate (per min) "
         "| First token p50 / p95 / p99 (ms) | Total time p50 / p95 / p99 (ms) |",
         "|---|---|---|---|---|---|---|"]
    b = ["## Table 2b: Outcomes, same rows", "",
         "| Scenario | Succeeded % | Rate-limited % | Timed out or given up % | Retries per request | Peak queue length "
         "| Tokens per answer | Cost per 1,000 answers | Error % |",
         "|---|---|---|---|---|---|---|---|---|"]
    for _, scenario, t in rows2:
        rate = "not computable" if t["offered_per_min"] is None else f"{t['offered_per_min']:.2f}"
        a.append(f"| {scenario} | {t['source']} | {t['n']} | {t['duration_s']:,.0f} | {rate} "
                 f"| {triple(t, 'first')} | {triple(t, 'total')} |")
        b.append(f"| {scenario} | {pct(t['ok_pct'])} | {pct(t['rate_limited_pct'])} | {pct(t['timeout_pct'])} "
                 f"| {t['retries_per_request']:.2f} | {t['peak_queue']} | {num(t['tokens_per_answer'])} "
                 f"| {money(t['cost_per_1000'])} | {pct(t['error_pct'])} |")
    return "\n".join(a) + "\n\n" + "\n".join(b)


# ---------------------------------------------------------------- Table 1

def table1(probe: Path, short: bool = False) -> str:
    """Table 1, from the probe log (data/probe/probe.jsonl): none of it is in
    any results.csv. Organisation ids in error bodies are never printed."""
    recs = [json.loads(line) for line in probe.open(encoding="utf-8")]

    def hv(r: dict, k: str) -> str | None:
        return (r.get("headers") or {}).get(k, [None])[0]

    def body(r: dict) -> str:
        """The error message without the organisation and the upgrade ad."""
        msg = json.loads(r["error_body"])["error"]["message"]
        msg = re.sub(r" in organization `[^`]*` service tier `[^`]*`", "", msg)
        return re.sub(r"org_\w+", "org_[redacted]", msg.split(" Need more tokens?")[0])

    def calls(rs: list[dict]) -> str:
        return ", ".join(f"#{r['call_no']}" for r in rs)

    rpm = [r for r in recs if r["status"] == 429 and "(RPM)" in (r.get("error_body") or "")]
    rpm_limit = sorted({re.search(r"\(RPM\): Limit (\d+)", r["error_body"]).group(1) for r in rpm})
    tpm = sorted({hv(r, "X-Ratelimit-Limit-Tokens") for r in recs if hv(r, "X-Ratelimit-Limit-Tokens")})
    rpd = sorted({hv(r, "X-Ratelimit-Limit-Requests") for r in recs if hv(r, "X-Ratelimit-Limit-Requests")})
    too_big = [r for r in recs if r["status"] == 413]
    inflight: dict[int, list[dict]] = {}
    for r in recs:
        m = re.fullmatch(r"inflight(\d+)", r.get("label") or "")
        if m:
            inflight.setdefault(int(m.group(1)), []).append(r)
    ok_batches = sorted(k for k, rs in inflight.items() if len(rs) == k and all(r["status"] == 200 for r in rs))
    half = [r for r in recs if r.get("label") == "retry-half"]
    at = [r for r in recs if r.get("label") == "retry-at"]
    refill = []  # per-minute tokens: (limit - remaining) / reset-tokens
    for r in recs:
        lim, rem, reset = hv(r, "X-Ratelimit-Limit-Tokens"), hv(r, "X-Ratelimit-Remaining-Tokens"), hv(r, "X-Ratelimit-Reset-Tokens")
        if lim and rem and reset and re.fullmatch(r"\d+(\.\d+)?s", reset) and int(lim) - int(rem) > 1000:
            refill.append((r["call_no"], (int(lim) - int(rem)) / float(reset[:-1])))
    reset_req = [r for r in recs if hv(r, "X-Ratelimit-Remaining-Requests") == "999" and hv(r, "X-Ratelimit-Reset-Requests")]
    models = sorted({r["model"] for r in recs})
    if short:  # the write-up's version: one line a cell, the quotes stay in the long one
        return "\n".join([
            "## Table 1: Limits you found in the real service", "",
            "| Limit | Value you found | How you found it | Confidence (high, medium, low) |",
            "|---|---|---|---|",
            f"| Requests per minute | {rpm_limit[0]} | 429 bodies in a 20-request burst ({calls(rpm)}) | high |",
            f"| Tokens per minute | {int(tpm[0]):,} | `x-ratelimit-limit-tokens`; the 413 body ({calls(too_big)}) | high |",
            f"| Requests per day | {int(rpd[0]):,} | `x-ratelimit-limit-requests` | high |",
            "| Tokens per day | 200,000 | Account limits page; never reached | medium |",
            f"| Requests in flight at once | None found up to {ok_batches[-1]} | Batches of "
            f"{' and '.join(str(k) for k in ok_batches)} sent at once, all answered | low |",
            f"| What it returns when a limit is hit | 429 with `retry-after`; 413 for one oversized request "
            f"| Probe {calls(rpm[:1])} (429), {calls(too_big)} (413) | high |",
            f"| Time until it recovers | Per minute: the retry-after (2 s), tokens at {refill[0][1]:.1f}/s; requests "
            f"per day: one per 86.4 s; tokens per day: not measured | Retries at half and at the retry-after "
            f"({calls(half)}, {calls(at)}); reset headers | high (per minute); medium (per day) |",
        ])
    return "\n".join([
        "## Table 1: Limits you found in the real service", "",
        f"From the probe: {len(recs)} real calls in data/probe/probe.jsonl (`#n` is a call_no there). Both models "
        f"({', '.join(models)}) reported the same limits.", "",
        "| Limit | Value you found | How you found it | Confidence (high, medium, low) |",
        "|---|---|---|---|",
        f"| Requests per minute | {', '.join(rpm_limit)} | The 429 bodies in a 20-request burst on gpt-oss-20b say "
        f"\"(RPM): Limit {rpm_limit[0]}\" ({calls(rpm)}). No header carries it. | high |",
        f"| Tokens per minute | {', '.join(f'{int(x):,}' for x in tpm)} | `x-ratelimit-limit-tokens` on every response, "
        f"and a single oversized request's 413 \"(TPM): Limit 8000\" ({calls(too_big)}). | high |",
        f"| Requests per day | {', '.join(f'{int(x):,}' for x in rpd)} | `x-ratelimit-limit-requests` on every response "
        f"(the `-requests` headers count the day). | high |",
        "| Tokens per day | 200,000 | The account's limits page (docs/budget.md). No header reports it and no call "
        "reached it, so its 429 and its refill were never seen. | medium |",
        f"| Requests in flight at once | No limit found up to {ok_batches[-1]} | Batches of "
        f"{' and '.join(str(k) for k in ok_batches)} requests sent in the same instant were all answered (200). "
        f"Groq documents no in-flight limit, and the 30-a-minute limit cuts in first. | low |",
        f"| What it returns when a limit is hit | HTTP 429 with `retry-after` and a JSON error naming the limit; "
        f"HTTP 413 for one request over the per-minute token limit | {calls(rpm[:1])}: \"{body(rpm[0])}\" "
        f"with `retry-after: {hv(rpm[0], 'Retry-After')}`. {calls(too_big)}: \"{body(too_big[0])}\" with "
        f"`retry-after: {hv(too_big[0], 'Retry-After')}`, though it can never succeed. Daily 429s were never drawn. "
        f"| high (per minute, 413); not measured (daily) |",
        f"| Time until it recovers | Requests per minute: the `retry-after`, 2 s. Tokens per minute: continuous, "
        f"{refill[0][1]:.1f} tokens/s (8,000 / 60). Requests per day: continuous, one per 86.4 s. Tokens per day: "
        f"not measured | A retry at half the retry-after was refused again ({calls(half)}, 429); one at the "
        f"retry-after went through ({calls(at)}, 200). `x-ratelimit-reset-tokens` is the tokens used / 133.3 a second "
        f"({', '.join(f'#{c}: {v:.1f}/s' for c, v in refill[:2])}). `x-ratelimit-reset-requests` was "
        f"{hv(reset_req[0], 'X-Ratelimit-Reset-Requests')} with one request used ({calls(reset_req[:1])}). "
        f"| high (per minute); medium (per day, from headers); not measured (tokens per day) |",
    ])


NOT_FROM_RESULTS = """## Figures that don't come from results.csv

- Table 1, every row: limits come from response headers, 429 and 413 bodies and the account's limits page, none
  of them a per-request row. Source: data/probe/probe.jsonl.
- Table 2b, Cost per 1,000 answers: the prices are constants from Groq's pricing page (above). The tokens come
  from results.csv.
- Given up apart from timed out: results.csv has one `timeout` status for both, so Table 2b's column is their sum.
  The split is in traces.jsonl (`given_up` on each request span) and in each load run's summary.json.
- Peak queue length can't separate requests waiting from requests being served: results.csv has no column for it.
- Rows set aside: data/runs/excluded.csv holds one eval-steady row (#035, sent after its deadline because of
  Modern Standby) that is in no results.csv, with the reason; its rerun is. The reasons for the two rows marked
  `latency_excluded` (#036, sent 6.6 s late, and its replay twin) are in data/runs/excluded.csv and
  data/runs/standin-calibration/excluded.csv."""


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--run", type=Path, default=Path("data/runs"))
    ap.add_argument("--scenario", default="eval-steady")
    ap.add_argument("--noretrieval", default="eval-noretrieval")
    ap.add_argument("--all", action="store_true", help="Tables 1, 2a, 2b and 3; run from the repository root")
    ap.add_argument("--probe", type=Path, default=Path("data/probe/probe.jsonl"))
    ap.add_argument("--results", type=Path, default=RESULTS, help="the combined results.csv --all reads")
    ap.add_argument("--brief", action="store_true",
                    help="with --all: the tables only, the brief's columns only (plus Error %% in 2b), Table 1 in one-line cells: the write-up's version")
    args = ap.parse_args(argv)
    sys.stdout.reconfigure(encoding="utf-8")
    if args.all:
        rows, excluded = load_results(args.results)
        if not rows:
            print(f"{args.results} is missing or empty: run python -I eval/combine_results.py", file=sys.stderr)
            return 1
        rows2, settings = [], []
        for scenario, source, label in ROWS2:
            rs = [r for r in rows if r["scenario"] == scenario and r["source"] == source]
            if not rs:
                print(f"(no {scenario} rows from {source} in {args.results})\n")
                continue
            rows2.append((args.results.as_posix(), label, table2(rs, excluded)))
            settings.append(settings_note(label, rs))
        real = [r for r in rows if r["source"] == "real"]
        t3 = table3(real, excluded, args.scenario)
        if args.brief:
            print(table1(args.probe, short=True) + "\n")
            print(render_table2_brief(rows2) + "\n")
            # Table 3 without the per-setting notes under it (they start with the setting's name).
            print("## " + "\n".join(l for l in render_table3(t3, args.scenario + ", real").splitlines() if not l.startswith("s")))
            return 0
        print("# Results tables\n\nGenerated by `python -I eval/make_tables.py --all`. Tables 2a, 2b and 3 come from "
              f"{args.results.as_posix()} alone; Table 1 from the probe log.\n")
        print(table1(args.probe) + "\n")
        print(render_table2(rows2, settings) + "\n")
        print("## " + render_table3(t3, args.scenario + ", real") + "\n")
        print(NOT_FROM_RESULTS)
        return 0
    rows, excluded = load(args.run)
    print(render_table3(table3(rows, excluded, args.scenario), args.scenario))
    nr = render_noretrieval(rows, args.run, args.noretrieval)
    if nr:
        print("\n" + nr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
