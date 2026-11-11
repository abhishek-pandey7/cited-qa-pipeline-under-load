"""Tests for eval/make_tables.py. Run: python -I eval/test_make_tables.py"""

from __future__ import annotations

import csv
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from make_tables import load, nearest_rank, render_table3, table3  # noqa: E402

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


if __name__ == "__main__":
    unittest.main()
