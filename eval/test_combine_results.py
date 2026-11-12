"""Tests for eval/combine_results.py. Run: python -I eval/test_combine_results.py"""

from __future__ import annotations

import csv
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from combine_results import combine  # noqa: E402
from make_tables import load_results  # noqa: E402

HEADER = ["request_id", "scenario", "source", "start_time", "first_token_ms", "total_ms", "status", "retries",
          "tokens_in", "tokens_out", "retrieval_setting", "answer_grade", "question_id", "draft_first_token_ms",
          "degraded", "tokens_in_120b", "tokens_out_120b", "tokens_in_20b", "tokens_out_20b"]


def row(rid, scenario, source, grade="", tin=(100, 50), tout=(10, 5)):
    return {"request_id": rid, "scenario": scenario, "source": source, "start_time": "2026-11-12T10:00:00.000Z",
            "first_token_ms": "1", "total_ms": "1", "status": "ok", "retries": "0", "tokens_in": str(sum(tin)),
            "tokens_out": str(sum(tout)), "retrieval_setting": "s512-ts-k5", "answer_grade": grade, "question_id": "Q01",
            "draft_first_token_ms": "", "degraded": "false", "tokens_in_120b": str(tin[0]), "tokens_out_120b": str(tout[0]),
            "tokens_in_20b": str(tin[1]), "tokens_out_20b": str(tout[1])}


class Combine(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def write(self, run, name, header, rows):
        (self.root / run).mkdir(parents=True, exist_ok=True)
        with (self.root / run / name).open("w", encoding="utf-8", newline="") as f:
            w = csv.DictWriter(f, fieldnames=header, lineterminator="\n")
            w.writeheader()
            w.writerows(rows)

    def runs(self):
        return [(str(self.root / "real"), "eval-steady", "real"), (str(self.root / "replay"), "eval-steady", "stand-in"),
                (str(self.root / "load"), "steady", "stand-in")]

    def test_only_the_named_rows_with_marks(self):
        self.write("real", "results.csv", HEADER, [row("e-1", "eval-steady", "real", "correct"),
                                                   row("e-2", "eval-steady", "real", "wrong"),
                                                   row("n-1", "eval-noretrieval", "real", "correct")])
        self.write("real", "excluded.csv", ["scope", "reason"] + HEADER,
                   [{"scope": "latency", "reason": "late", **row("e-2", "eval-steady", "real")}])
        self.write("replay", "results.csv", HEADER, [row("r-1", "eval-steady", "stand-in")])
        self.write("load", "results.csv", HEADER, [row("s-1", "steady", "stand-in", "not_graded")])
        header, rows, _ = combine(self.runs())
        self.assertEqual(header, HEADER + ["latency_excluded"])
        self.assertEqual([r["request_id"] for r in rows], ["e-1", "e-2", "r-1", "s-1"], "no eval-noretrieval row")
        self.assertEqual([r["latency_excluded"] for r in rows], ["false", "true", "false", "false"])
        self.assertEqual([r["answer_grade"] for r in rows], ["correct", "wrong", "not_graded", "not_graded"])
        # make_tables reads the marks back as latency exclusions.
        out = self.root / "results.csv"
        with out.open("w", encoding="utf-8", newline="") as f:
            w = csv.DictWriter(f, fieldnames=header, lineterminator="\n")
            w.writeheader()
            w.writerows(rows)
        got, excluded = load_results(out)
        self.assertEqual((len(got), excluded), (4, {"e-2": {"scope": "latency"}}))

    def test_refuses_a_bad_split_and_a_duplicate(self):
        self.write("real", "results.csv", HEADER, [row("e-1", "eval-steady", "real", "correct")])
        self.write("replay", "results.csv", HEADER, [row("e-1", "eval-steady", "stand-in")])
        self.write("load", "results.csv", HEADER, [row("s-1", "steady", "stand-in")])
        with self.assertRaises(SystemExit):
            combine(self.runs())
        bad = row("r-1", "eval-steady", "stand-in")
        bad["tokens_in_20b"] = "49"
        self.write("replay", "results.csv", HEADER, [bad])
        with self.assertRaises(SystemExit):
            combine(self.runs())


if __name__ == "__main__":
    unittest.main()
