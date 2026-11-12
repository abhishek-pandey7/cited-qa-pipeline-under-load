"""Tests for eval/make_tables.py. Run: python -I eval/test_make_tables.py"""

from __future__ import annotations

import csv
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from datetime import datetime, timedelta, timezone  # noqa: E402

from make_tables import load, nearest_rank, peak_queue, render_table2_brief, render_table3, table2, table3  # noqa: E402

HEADER = ["request_id", "scenario", "source", "start_time", "first_token_ms", "total_ms", "status", "retries",
          "tokens_in", "tokens_out", "retrieval_setting", "answer_grade", "question_id", "draft_first_token_ms"]


def row(rid, setting, grade, ms, status="ok", tin=1000, tout=100, draft="", scenario="eval-steady", q="Q01"):
    return {"request_id": rid, "scenario": scenario, "source": "real", "start_time": "2026-11-11T10:00:00.000Z",
            "first_token_ms": str(ms), "total_ms": str(ms), "status": status, "retries": "0", "tokens_in": str(tin),
            "tokens_out": str(tout), "retrieval_setting": setting, "answer_grade": grade, "question_id": q,
            "draft_first_token_ms": draft}


class MakeTables(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.run = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def write(self, name, header, rows):
        with (self.run / name).open("w", encoding="utf-8", newline="") as f:
            w = csv.DictWriter(f, fieldnames=header, lineterminator="\n")
            w.writeheader()
            w.writerows(rows)

    def test_nearest_rank(self):
        v = list(range(1, 21))  # 20 values: p50 is the 10th, p95 the 19th
        self.assertEqual((nearest_rank(v, 50), nearest_rank(v, 95), nearest_rank(v, 100)), (10, 19, 20))
        self.assertIsNone(nearest_rank([], 50))

    def test_table3_counts_percentiles_and_exclusions(self):
        rows = [row("a1", "s512-ts-k5", "correct", 1000, draft="400"),
                row("a2", "s512-ts-k5", "wrong", 2000, status="timeout", tin=0, tout=0),
                row("a3", "s512-ts-k5", "refused_correctly", 3000),
                row("a4", "s512-ts-k5", "refused_wrongly", 9000),  # sent late: latency excluded
                row("b1", "s256-ts-k5", "correct", 500),
                row("x9", "s256-ts-k5", "wrong", 99999),           # scope row, still in results.csv: dropped
                row("n1", "s512-ts-k5", "correct", 10, scenario="eval-noretrieval")]
        self.write("results.csv", HEADER, rows)
        self.write("excluded.csv", ["scope", "reason"] + HEADER,
                   [{"scope": "latency", "reason": "late", **rows[3]}, {"scope": "row", "reason": "standby", **rows[5]}])
        got = {r["setting"]: r for r in table3(*load(self.run), "eval-steady")}
        self.assertEqual(list(got), ["s256-ts-k5", "s512-ts-k5"], "settings in size, then k order")
        k5 = got["s512-ts-k5"]
        self.assertEqual((k5["n"], k5["correct_pct"], k5["wrong_pct"], k5["refused_correctly_pct"], k5["refused_wrongly_pct"]),
                         (4, 25.0, 25.0, 25.0, 25.0))
        # The latency-excluded row keeps its grade and tokens but not its time.
        self.assertEqual((k5["timed_n"], k5["first_p50"], k5["first_p95"], k5["total_p95"]), (3, 2000, 3000, 3000))
        self.assertEqual(k5["tokens_per_answer"], (1100 + 0 + 1100 + 1100) / 4)
        self.assertEqual((k5["check_cost_p50"], k5["drafted_n"]), (600, 1))
        self.assertEqual(got["s256-ts-k5"]["n"], 1, "the scope-row exclusion must not be counted")
        text = render_table3(list(got.values()), "eval-steady")
        self.assertIn("| 512, 5, no (title+section index) | 4 | 25.0 | 25.0 | 25.0 | 825 | 2,000 / 3,000 | 2,000 / 3,000 |", text)
        self.assertIn("percentiles over 3 of 4 rows (latency exclusions", text)
        self.assertNotIn("PROVISIONAL", text)

    def test_pending_hand_rows_mark_the_table_provisional(self):
        self.write("results.csv", HEADER, [row("a1", "s512-ts-k5", "correct", 1000), row("a2", "s512-ts-k5", "", 1000, q="Q13")])
        t = table3(*load(self.run), "eval-steady")
        self.assertEqual((t[0]["pending"], t[0]["correct_pct"]), (1, 50.0))
        self.assertIn("PROVISIONAL: 1 row(s) await hand grading", render_table3(t, "eval-steady"))

    def test_table2(self):
        def load_row(rid, start_s, total_ms, status="ok", retries=0, split=(1000, 100, 500, 50), degraded="false"):
            t = datetime(2026, 11, 12, 10, 0, 0, tzinfo=timezone.utc) + timedelta(seconds=start_s)
            return {"request_id": rid, "scenario": "steady", "source": "stand-in",
                    "start_time": t.strftime("%Y-%m-%dT%H:%M:%S.") + f"{t.microsecond // 1000:03d}Z", "first_token_ms": str(total_ms),
                    "total_ms": str(total_ms), "status": status, "retries": str(retries),
                    "tokens_in": str(split[0] + split[2]), "tokens_out": str(split[1] + split[3]),
                    "degraded": degraded, "tokens_in_120b": str(split[0]), "tokens_out_120b": str(split[1]),
                    "tokens_in_20b": str(split[2]), "tokens_out_20b": str(split[3])}
        rows = [load_row("steady-run-001", 0, 2000),
                load_row("steady-run-002", 60, 30000, status="timeout", retries=2),   # overlaps the next two
                load_row("steady-run-003", 70, 15000, status="rate_limited", split=(0, 0, 300, 20)),
                load_row("steady-run-004", 80, 3000, degraded="true"),
                load_row("steady-run-005", 90.5, 1000),
                load_row("steady-later-001", 4000, 1000)]      # a -resume rerun: not in duration or rate
        t = table2(rows, {"steady-run-004": {"scope": "latency"}})
        self.assertEqual(t["n"], 6)
        self.assertAlmostEqual(t["duration_s"], 91.5)              # 0 to 90.5 s + 1 s
        self.assertAlmostEqual(t["offered_per_min"], 4 / (90.5 / 60))  # (5 scheduled - 1) over 90.5 s
        self.assertEqual(t["peak_queue"], 3)                      # 002, 003 and 004 at 80 s
        self.assertEqual(t["timed_n"], 5)
        self.assertEqual((t["total_p50"], t["total_p99"]), (2000, 30000))
        self.assertEqual(t["ok_total_p99"], 2000)                  # 001, 005 and the rerun; 004 is latency-excluded
        self.assertAlmostEqual(t["ok_pct"], 400 / 6)
        self.assertEqual((t["degraded"], t["retries_per_request"], t["other_batches"]), (1, 2 / 6, 1))
        # Tokens per answer: every row's tokens over the 4 ok rows; cost at PRICES.
        tokens = 5 * 1650 + 320
        self.assertAlmostEqual(t["tokens_per_answer"], tokens / 4)
        self.assertAlmostEqual(t["tokens_per_answer_120b"], 5 * 1100 / 4)
        usd = (5 * 1000 * 0.15 + 5 * 100 * 0.60 + (5 * 500 + 300) * 0.075 + (5 * 50 + 20) * 0.30) / 1e6
        self.assertAlmostEqual(t["cost_per_1000"], 1000 * usd / 4)
        # Without the split, cost is not computable rather than guessed.
        for r in rows:
            r["tokens_in_20b"] = ""
        self.assertIsNone(table2(rows, {})["cost_per_1000"])

    def test_brief_tables_have_the_brief_columns(self):
        t = table2([{"request_id": "s-1", "scenario": "steady", "source": "stand-in", "start_time": "2026-11-12T10:00:00.000Z",
                     "first_token_ms": "100", "total_ms": "100", "status": "ok", "retries": "0", "tokens_in": "10",
                     "tokens_out": "5"}], {})
        a, b = render_table2_brief([("data/results.csv", "steady", t)]).split("\n\n## ")
        self.assertIn("| Scenario | Real or stand-in | Requests sent | Duration (s) | Offered rate (per min) "
                      "| First token p50 / p95 / p99 (ms) | Total time p50 / p95 / p99 (ms) |", a)
        self.assertIn("| Tokens per answer | Cost per 1,000 answers | Error % |", b)
        self.assertNotIn("Answered only", a + b)
        self.assertNotIn("Degraded", a + b)

    def test_peak_queue_touching_intervals(self):
        a = {"start_time": "2026-11-12T10:00:00.000Z", "total_ms": "1000"}
        b = {"start_time": "2026-11-12T10:00:01.000Z", "total_ms": "1000"}
        self.assertEqual(peak_queue([a, b]), 1)


if __name__ == "__main__":
    unittest.main()
