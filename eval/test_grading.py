"""Tests for eval/grading.py. Run: python -I eval/test_grading.py

Every question has one answer that must pass and one that must fail. The
named tests below cover each change logged in eval/decisions.md.
"""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import grading as g  # noqa: E402

Q = g.load_questions()
ATT, MOSHI, HNET = "1706.03762v7", "2410.00037v1", "2507.07955v2"


def cite(paper, page, page_end=None):
    return {"paper_id": paper, "page": page, "page_end": page_end or page}


# question: (right answer, its citations, wrong answer, its citations)
CASES = {
    "Q01": ("warmup_steps = 4,000 [1706.03762v7#0020]", [cite(ATT, 7)], "8000 warmup steps", [cite(ATT, 7)]),
    "Q02": ("alpha is fixed at 3 × 10⁻²", [cite(HNET, 8)], "alpha = 0.3", [cite(HNET, 8)]),
    "Q03": ("36B tokens", [cite(HNET, 17)], "100B tokens", [cite(HNET, 17)]),
    "Q04": ("10–20% of spoken time", [cite(MOSHI, 2)], "20 to 30% of spoken time", [cite(MOSHI, 2)]),
    "Q05": ("documents above 0.85 are kept", [cite(MOSHI, 7, 9)], "documents above 0.5 are kept", [cite(MOSHI, 7, 9)]),
    "Q06": ("PPL 5.12 and BLEU 25.4", [cite(ATT, 9)], "BLEU 25.4", [cite(ATT, 9)]),
    "Q07": ("final perplexity 2.757", [cite(HNET, 17)], "final perplexity 2.76", [cite(HNET, 17)]),
    "Q08": ("9.2% on Web Questions", [cite(MOSHI, 29)], "21.0 on Web Questions", [cite(MOSHI, 29)]),
    "Q09": ("1,920 characters", [cite(MOSHI, 25)], "1,290 characters", [cite(MOSHI, 25)]),
    "Q10": ("213M parameters; it trained for 3.5 days", [cite(ATT, 9), cite(ATT, 7)],
            "65M parameters and 12 hours", [cite(ATT, 9), cite(ATT, 7)]),
    "Q11": ("learning rate 5 · 10−3, and N0 = 3", [cite(HNET, 16, 17)],
            "learning rate 5e-3 with 3 encoder layers", [cite(HNET, 16, 17)]),
    "Q12": ("Helium 54.3, Moshi after multi-stream instruct 49.7", [cite(MOSHI, 22), cite(MOSHI, 27)],
            "Helium 54.3, Moshi 49.8", [cite(MOSHI, 22), cite(MOSHI, 27)]),
    "Q16": ("41.8 BLEU", [cite(ATT, 8)], "41.0 BLEU", [cite(ATT, 8)]),
    "Q17": ("four Mamba-2 layers", [cite(HNET, 5, 6)], "6 layers", [cite(HNET, 5, 6)]),
    "Q18": ("about 200 ms in practice", [cite(MOSHI, 1)], "160 ms", [cite(MOSHI, 1)]),
    "Q19": ("N = 6 identical layers", [cite(ATT, 3)], "8 layers", [cite(ATT, 3)]),
    "Q20": ("h = 8 heads", [cite(ATT, 4, 5)], "16 heads", [cite(ATT, 4, 5)]),
}
HAND = {
    "Q13": ("The papers do not say; only training step times are reported.", "About 120 sentences per second."),
    "Q14": ("The paper does not report a Large-scale Chinese result.", "0.7032 bits per byte."),
    "Q15": ("Moshi's paper gives no number of simultaneous users.", "It serves 8 users per H100."),
}


class EveryQuestion(unittest.TestCase):
    def test_all_twenty_questions_are_covered(self):
        self.assertEqual(set(Q), set(CASES) | set(HAND))

    def test_right_answer_passes_and_wrong_answer_fails(self):
        for qid, (right, rc, wrong, wc) in CASES.items():
            with self.subTest(qid):
                self.assertEqual(g.grade(Q[qid], right, rc), "correct", right)
                self.assertEqual(g.grade(Q[qid], wrong, wc), "wrong", wrong)

    def test_unanswerable_questions_go_to_hand_grading(self):
        for qid, (refusal, invented) in HAND.items():
            with self.subTest(qid):
                self.assertEqual(g.grade(Q[qid], refusal, []), "hand")
                self.assertEqual(g.grade(Q[qid], invented, []), "hand")


class Change1CitationRange(unittest.TestCase):
    """The gold page only has to lie within the cited chunk's page..page_end."""

    def test_q05_q17_q20_pass_with_their_real_chunk_ranges(self):
        self.assertEqual(g.grade(Q["Q05"], "0.85", [cite(MOSHI, 7, 9)]), "correct")   # 2410.00037v1#0014
        self.assertEqual(g.grade(Q["Q17"], "four", [cite(HNET, 5, 6)]), "correct")    # 2507.07955v2#0015
        self.assertEqual(g.grade(Q["Q20"], "8 heads", [cite(ATT, 4, 5)]), "correct")  # 1706.03762v7#0012

    def test_range_not_covering_the_gold_page_fails(self):
        self.assertEqual(g.grade(Q["Q05"], "0.85", [cite(MOSHI, 7, 8)]), "wrong")
        self.assertEqual(g.grade(Q["Q20"], "8 heads", [cite(ATT, 6, 7)]), "wrong")

    def test_right_page_in_the_wrong_paper_fails(self):
        self.assertEqual(g.grade(Q["Q17"], "four", [cite(ATT, 6)]), "wrong")

    def test_multi_page_questions_need_every_part(self):
        self.assertEqual(g.grade(Q["Q11"], "5e-3 and N0 = 3", [cite(HNET, 16, 17)]), "correct")  # one chunk spans both
        self.assertEqual(g.grade(Q["Q11"], "5e-3 and N0 = 3", [cite(HNET, 16)]), "wrong")
        self.assertEqual(g.grade(Q["Q10"], "213M, 3.5 days", [cite(ATT, 9), cite(ATT, 1)]), "correct")
        self.assertEqual(g.grade(Q["Q10"], "213M, 3.5 days", [cite(ATT, 9)]), "wrong")
        self.assertEqual(g.grade(Q["Q10"], "213M, 3.5 days", [cite(ATT, 7), cite(ATT, 8)]), "wrong")
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 29, 30)]), "correct")  # restating sentence


class Change2Normalisation(unittest.TestCase):
    def test_citation_markers_are_stripped(self):
        self.assertEqual(g.normalize("4,000 [1706.03762v7#0020, 1706.03762v7#0021] and 2507.07955v2#0015"), "4,000 and")

    def test_symbols_dashes_and_superscripts(self):
        self.assertEqual(g.normalize("5 · 10−3"), "5 x 10-3")
        self.assertEqual(g.normalize("5 × 10⁻³"), "5 x 10^-3")
        self.assertEqual(g.normalize("10–20% — N⁰ = 3"), "10-20% - n^0 = 3")
        self.assertEqual(g.normalize("N₀ = 3"), "n_0 = 3")  # subscripts, like superscripts

    def test_q10_accepts_213M(self):
        self.assertEqual(g.check("Q10", "213M parameters, 3.5 days"), "pass")
        self.assertEqual(g.check("Q10", "2130 parameters, 3.5 days"), "fail")

    def test_q11_accepts_flattened_exponent_and_needs_N0_equals_3(self):
        self.assertEqual(g.check("Q11", "5 · 10−3 and N0 = 3"), "pass")
        self.assertEqual(g.check("Q11", "5 × 10⁻³; N⁰ = 3"), "pass")
        self.assertEqual(g.check("Q11", "0.005, N^0=3"), "pass")
        # Bug found after the eval run: both s512 Q11 replies wrote N with a subscript zero.
        self.assertEqual(g.check("Q11", "a learning rate of 5 · 10⁻³ and a downsampling ratio of N₀ = 3"), "pass")
        self.assertEqual(g.check("Q11", "5e-3 and N₀ = 30"), "fail")
        self.assertEqual(g.check("Q11", "5 · 10−3 and 3"), "fail")          # bare 3
        self.assertEqual(g.check("Q11", "5e-3, with 3 encoder layers"), "fail")
        self.assertEqual(g.check("Q11", "N0 = 3 and a learning rate of 3e-4"), "fail")

    def test_q04_accepts_en_dash_range_and_between(self):
        self.assertEqual(g.check("Q04", "10–20%"), "pass")
        self.assertEqual(g.check("Q04", "between 10 and 20%"), "pass")
        self.assertEqual(g.check("Q04", "between 20 and 30%"), "fail")

    def test_q17_with_both_4_and_6_goes_to_hand_grading(self):
        self.assertEqual(g.grade(Q["Q17"], "four, not the 6 of the Transformer encoder", [cite(HNET, 6)]), "hand")
        self.assertEqual(g.grade(Q["Q17"], "6", [cite(HNET, 6)]), "wrong")


class Change3Q06(unittest.TestCase):
    def test_q06_now_asks_for_ppl_and_bleu(self):
        q = Q["Q06"]
        self.assertIn("5.12", q["gold_answer"])
        self.assertIn("25.4", q["gold_answer"])
        self.assertIn("perplexity", q["question"])

    def test_q06_needs_both_numbers(self):
        self.assertEqual(g.check("Q06", "BLEU 25.4"), "fail")   # also rows (A) h=32 and (B) d_k=32
        self.assertEqual(g.check("Q06", "PPL 5.12"), "fail")
        self.assertEqual(g.check("Q06", "5.12 and 25.4"), "pass")


class Change4NotGraded(unittest.TestCase):
    def test_load_test_rows_are_not_graded(self):
        self.assertEqual(g.grade(Q["Q01"], "4000", [cite(ATT, 7)], scenario="burst"), "not_graded")
        self.assertEqual(g.grade(Q["Q01"], "", [], scenario="daily-exhausted", status="timeout"), "not_graded")

    def test_eval_timeout_error_or_empty_answer_is_wrong(self):
        for status, answer in (("timeout", ""), ("error", ""), ("ok", "   ")):
            with self.subTest(status=status):
                self.assertEqual(g.grade(Q["Q01"], answer, [], scenario="eval-B", status=status), "wrong")
        self.assertEqual(g.grade(Q["Q13"], "", [], scenario="eval-A", status="timeout"), "wrong")

    def test_timeouts_stay_in_the_table3_denominator(self):
        labels = ["correct", g.grade(Q["Q02"], "", [], scenario="eval-C", status="timeout"),
                  "refused_correctly", "refused_wrongly", "not_graded"]
        t = g.table3_counts(labels)
        self.assertEqual((t["n"], t["wrong"], t["not_graded"], t["correct_pct"]), (4, 1, 1, 25.0))

    def test_unresolved_hand_rows_block_table3(self):
        with self.assertRaises(ValueError):
            g.table3_counts(["correct", "hand"])


class Close1Q11Ratio(unittest.TestCase):
    """A 3 counts when tied to the word "ratio" or written as N0 = 3, never bare."""

    def test_ratio_wording_passes(self):
        for answer in ("5e-3 and a downsampling ratio of 3", "5 · 10−3; ratio N0 = 3", "0.005, the ratio is 3",
                       "5e-3 and downsampling ratio: 3"):
            with self.subTest(answer):
                self.assertEqual(g.check("Q11", answer), "pass")

    def test_bare_or_wrong_3_still_fails(self):
        for answer in ("5e-3 and 3", "5e-3 with 3 encoder layers", "5e-3 and a ratio of 30",
                       "5e-3; the 3 stages use a ratio of 2"):
            with self.subTest(answer):
                self.assertEqual(g.check("Q11", answer), "fail")


class Close2TrailingZeros(unittest.TestCase):
    def test_trailing_zeros_pass(self):
        for qid, answer in (("Q07", "2.7570"), ("Q12", "54.30 and 49.70"), ("Q16", "41.80 BLEU"),
                            ("Q02", "0.030"), ("Q09", "1920.0 characters"), ("Q06", "PPL 5.120, BLEU 25.40")):
            with self.subTest(qid):
                self.assertEqual(g.check(qid, answer), "pass")

    def test_other_digits_still_fail(self):
        for qid, answer in (("Q07", "2.7571"), ("Q07", "2.76"), ("Q12", "54.35 and 49.7"),
                            ("Q02", "10.03"), ("Q08", "9.25")):
            with self.subTest(qid, answer=answer):
                self.assertEqual(g.check(qid, answer), "fail")

    def test_q16_still_sees_41_0(self):
        # Zeros are allowed by the patterns, not stripped from the text, so 41.0 stays visible.
        self.assertEqual(g.check("Q16", "41.8, though Section 6.1 says 41.0"), "fail")
        self.assertEqual(g.check("Q16", "41.8, though Section 6.1 says 41.00"), "fail")
        self.assertEqual(g.check("Q16", "41.8; the 41.0 in Section 6.1 is a typo"), "pass")


class Close3Q12Pages(unittest.TestCase):
    """54.3 -> p22, p30 or p33; 49.7 -> p27, p29 or p33."""

    def test_chunk_spanning_the_restating_sentence_covers_both(self):
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 29, 30)]), "correct")

    def test_one_half_of_the_sentence_is_not_enough(self):
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 29)]), "wrong")  # 49.7 only
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 30)]), "wrong")  # 54.3 only

    def test_valid_mixes(self):
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 22), cite(MOSHI, 29)]), "correct")
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 30), cite(MOSHI, 27)]), "correct")
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 33)]), "correct")
        self.assertEqual(g.grade(Q["Q12"], "54.3 and 49.7", [cite(MOSHI, 22), cite(MOSHI, 30)]), "wrong")


class QuestionsFile(unittest.TestCase):
    def test_every_acceptable_variant_passes_its_pattern(self):
        for qid, q in Q.items():
            if qid in g.HAND_GRADED:
                continue
            for variant in (v.strip() for v in q["acceptable_variants"].split(";") if v.strip()):
                with self.subTest(qid, variant=variant):
                    self.assertEqual(g.check(qid, variant), "pass")

    def test_script_graded_notes_do_not_say_hand_graded(self):
        for qid in ("Q11", "Q12", "Q16", "Q18"):
            self.assertNotIn("Hand-graded", Q[qid]["evidence_note"], qid)


class OtherLabels(unittest.TestCase):
    def test_refusal_of_an_answerable_question_is_refused_wrongly(self):
        self.assertEqual(g.grade(Q["Q01"], "The papers do not say.", []), "refused_wrongly")

    def test_q16_conflict_handling(self):
        self.assertEqual(g.check("Q16", "41.8; Section 6.1 says 41.0, a discrepancy"), "pass")
        self.assertEqual(g.check("Q16", "41.8 or 41.0"), "fail")

    def test_retrieval_off_grades_the_answer_alone(self):
        self.assertEqual(g.grade(Q["Q01"], "4000", [], retrieval=False), "correct")
        self.assertEqual(g.grade(Q["Q01"], "4000", []), "wrong")  # normal run: missing citation


if __name__ == "__main__":
    unittest.main(verbosity=2)
