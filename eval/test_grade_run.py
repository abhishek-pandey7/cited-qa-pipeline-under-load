"""Tests for eval/grade_run.py. Run: python -I eval/test_grade_run.py"""

from __future__ import annotations

import csv
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from grade_run import apply_hand, grade_run  # noqa: E402
from grading import load_questions  # noqa: E402

HEADER = ["request_id", "scenario", "source", "start_time", "first_token_ms", "total_ms", "status", "retries",
          "tokens_in", "tokens_out", "retrieval_setting", "answer_grade", "question_id", "draft_first_token_ms"]
P7 = [{"id": "1706.03762v7#0025", "paper_id": "1706.03762v7", "page": 7, "page_end": 7}]
P6 = [{"id": "2507.07955v2#0015", "paper_id": "2507.07955v2", "page": 5, "page_end": 6}]
P9 = [{"id": "2507.07955v2#0031", "paper_id": "2507.07955v2", "page": 9, "page_end": 9}]
REFUSAL = "The three papers do not say. I searched them and found no passage that states this, so I won't guess."

ROWS = [  # request_id, scenario, status, question, reply, citations, expected script label
    ("r1", "eval-s512-ts-k5", "ok", "Q01", "It uses warmup_steps = 4000 [1706.03762v7#0025].", P7, "correct"),
    ("r2", "eval-s512-ts-k5", "ok", "Q01", "It uses warmup_steps = 4000 [1706.03762v7#0001].", [dict(P7[0], page=1, page_end=1)], "wrong"),
    ("r3", "eval-s512-ts-k5", "ok", "Q01", REFUSAL, [], "refused_wrongly"),
    ("r4", "eval-s512-ts-k5", "timeout", "Q01", "This is taking too long.", [], "wrong"),
    ("r5", "steady", "ok", "Q01", "It uses warmup_steps = 4000 [1706.03762v7#0025].", P7, "not_graded"),
    ("r6", "eval-s512-ts-k5", "ok", "Q13", REFUSAL, [], ""),
    ("r7", "eval-s256-ts-k10", "ok", "Q14", "The XL model reaches 0.7032 [2507.07955v2#0115].", [], ""),
    ("r8", "eval-s512-ts-k5", "ok", "Q17", "Four layers, not the six of the Transformer encoder [2507.07955v2#0015].", P6, ""),
    ("r9", "eval-s512-ts-k5", "ok", "Q17", "Four layers, not six [2507.07955v2#0031].", P9, ""),
    # Retrieval off: graded on the answer alone, so no citation is needed.
    ("r10", "eval-noretrieval", "ok", "Q01", "The schedule uses 4000 warmup steps.", [], "correct"),
    ("r11", "eval-noretrieval", "ok", "Q19", "I don't remember the number of layers.", [], "wrong"),
]


class GradeRun(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.run_dir = Path(self.tmp.name)
        self.q = load_questions()
        with (self.run_dir / "answers.jsonl").open("w", encoding="utf-8") as f:
            for rid, scen, status, qid, reply, cits, _ in ROWS:
                setting = "none" if scen == "eval-noretrieval" else scen.split("-", 1)[1] if scen.startswith("eval-") else "s512-ts-k5"
                f.write(json.dumps({"request_id": rid, "question_id": qid, "scenario": scen, "status": status,
                                    "setting": setting, "reply": reply, "citations": cits}) + "\n")
        with (self.run_dir / "results.csv").open("w", encoding="utf-8", newline="") as f:
            w = csv.writer(f, lineterminator="\n")
            w.writerow(HEADER)
            for rid, scen, status, qid, *_ in ROWS:
                w.writerow([rid, scen, "real", "2026-11-11T08:00:00.000Z", "4000.0", "4000.1", status, "0", "900", "100",
                            "s512-ts-k5", "not_graded" if not scen.startswith("eval") else "", qid, "1500.0"])

    def tearDown(self):
        self.tmp.cleanup()

    def results(self) -> dict[str, dict]:
        with (self.run_dir / "results.csv").open(encoding="utf-8", newline="") as f:
            rows = list(csv.DictReader(f))
        self.assertEqual(list(rows[0].keys()), HEADER, "columns changed")
        return {r["request_id"]: r for r in rows}

    def read(self, path: Path) -> list[dict]:
        with path.open(encoding="utf-8", newline="") as f:
            return list(csv.DictReader(f))

    def test_script_labels_and_blind_file(self):
        blind = grade_run(self.run_dir, self.q, seed=7, out=io.StringIO())
        res = self.results()
        for rid, *_, want in ROWS:
            self.assertEqual(res[rid]["answer_grade"], want, rid)
        self.assertEqual(res["r1"]["first_token_ms"], "4000.0", "other columns must be untouched")

        rows = self.read(blind)
        self.assertEqual(sorted(r["question_id"] for r in rows), ["Q13", "Q14", "Q17", "Q17"])
        text = blind.read_text(encoding="utf-8")
        for leak in ("s512", "s256", "ts-k", "eval-", "r6", "r7", "#0"):
            self.assertNotIn(leak, text, f"the blind file gives away {leak!r}")
        self.assertIn("[2507.07955v2]", text, "the cited paper should stay visible")
        self.assertTrue(all(r["label"] == "" for r in rows))
        key = self.read(blind.with_name(blind.name.replace("blind-", "key-")))
        self.assertEqual(sorted(k["request_id"] for k in key), ["r6", "r7", "r8", "r9"])

    def test_order_is_shuffled_by_seed(self):
        orders = set()
        for seed in range(8):
            blind = grade_run(self.run_dir, self.q, seed=seed, out=io.StringIO())
            key = self.read(blind.with_name(blind.name.replace("blind-", "key-")))
            orders.add(tuple(k["request_id"] for k in key))
            blind.unlink()
            blind.with_name(blind.name.replace("blind-", "key-")).unlink()
        self.assertGreater(len(orders), 1, "the blind order never changes")

    def fill(self, blind: Path, labels: dict[str, str]) -> None:
        key = {k["blind_id"]: k["request_id"] for k in self.read(blind.with_name(blind.name.replace("blind-", "key-")))}
        rows = self.read(blind)
        for r in rows:
            r["label"] = labels.get(key[r["blind_id"]], "")
        with blind.open("w", encoding="utf-8", newline="") as f:
            w = csv.DictWriter(f, fieldnames=list(rows[0].keys()), lineterminator="\n")
            w.writeheader()
            w.writerows(rows)

    def test_apply_writes_hand_labels_back(self):
        blind = grade_run(self.run_dir, self.q, seed=1, out=io.StringIO())
        self.fill(blind, {"r6": "refused_correctly", "r7": "wrong", "r8": "correct", "r9": "correct"})
        log = io.StringIO()
        self.assertEqual(apply_hand(self.run_dir, blind, self.q, out=log), 4)
        res = self.results()
        self.assertEqual(res["r6"]["answer_grade"], "refused_correctly")
        self.assertEqual(res["r7"]["answer_grade"], "wrong")
        self.assertEqual(res["r8"]["answer_grade"], "correct")
        # Q17 needs p6; r9 cites p9, so a hand "correct" still becomes wrong.
        self.assertEqual(res["r9"]["answer_grade"], "wrong")
        self.assertIn("no valid citation", log.getvalue())

        # A later script pass keeps the hand labels and blinds nothing again.
        self.assertIsNone(grade_run(self.run_dir, self.q, seed=1, out=io.StringIO()))
        self.assertEqual(self.results()["r6"]["answer_grade"], "refused_correctly")

    def test_a_second_pass_does_not_blind_pending_rows_again(self):
        first = grade_run(self.run_dir, self.q, seed=1, out=io.StringIO())
        log = io.StringIO()
        self.assertIsNone(grade_run(self.run_dir, self.q, seed=2, out=log), "the same rows were blinded twice")
        self.assertIn("await labels in an existing blind file", log.getvalue())
        self.assertEqual(len(list((self.run_dir / "hand").glob("blind-*.csv"))), 1)
        self.assertTrue(first.exists())

    def test_excluded_rows_are_skipped(self):
        # r4 moved out of results.csv into excluded.csv (scope row): no error, not graded.
        header, rows = HEADER, self.results()
        moved = rows.pop("r4")
        with (self.run_dir / "results.csv").open("w", encoding="utf-8", newline="") as f:
            w = csv.DictWriter(f, fieldnames=header, lineterminator="\n")
            w.writeheader()
            w.writerows(rows.values())
        with (self.run_dir / "excluded.csv").open("w", encoding="utf-8", newline="") as f:
            w = csv.DictWriter(f, fieldnames=["scope", "reason"] + header, lineterminator="\n")
            w.writeheader()
            w.writerow({"scope": "row", "reason": "test", **moved})
        grade_run(self.run_dir, self.q, seed=1, out=io.StringIO())
        res = self.results()
        self.assertNotIn("r4", res)
        self.assertEqual(res["r1"]["answer_grade"], "correct")

    def test_apply_rejects_a_label_that_cannot_apply(self):
        blind = grade_run(self.run_dir, self.q, seed=1, out=io.StringIO())
        self.fill(blind, {"r6": "correct"})  # Q13 is unanswerable: correct is not a label for it
        with self.assertRaises(SystemExit) as cm:
            apply_hand(self.run_dir, blind, self.q, out=io.StringIO())
        self.assertIn("refused_correctly or wrong", str(cm.exception))
        self.assertEqual(self.results()["r6"]["answer_grade"], "", "nothing may be applied on an error")


if __name__ == "__main__":
    unittest.main()
