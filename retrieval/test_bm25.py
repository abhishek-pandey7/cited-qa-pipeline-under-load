"""Tests for retrieval/bm25.py. Run: python -I retrieval/test_bm25.py"""

from __future__ import annotations

import io
import json
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from bm25 import BM25Index, document_text, main, tokenize  # noqa: E402


def chunk(i, text, paper="P1", title="Paper One", section="1 Intro", page=1, page_end=None):
    return {"id": f"{paper}#{i:04d}", "paper_id": paper, "paper_title": title, "section": section,
            "section_path": [section], "page": page, "page_end": page_end or page,
            "type": "body", "n_tokens": len(text.split()), "text": text}


CHUNKS = [
    chunk(0, "We used warmup_steps = 4000 in the learning rate schedule.", page=7),
    chunk(1, "The encoder is composed of a stack of N = 6 identical layers.", page=3),
    chunk(2, "Moshi reaches a theoretical latency of 160ms, 200ms in practice.", paper="P2",
          title="Moshi: a speech-text foundation model", section="Abstract"),
    chunk(3, "We fixed alpha = 0.03 in all experiments.", paper="P3",
          title="Dynamic Chunking for End-to-End Hierarchical Sequence Modeling", section="2.2.3 Ratio Loss",
          page=8, page_end=9),
]


class Tokenizer(unittest.TestCase):
    def test_keeps_decimals_whole_and_drops_stopwords(self):
        self.assertEqual(tokenize("What is the BLEU of 41.8 and 0.03?"), ["bleu", "41.8", "0.03"])

    def test_nfkc_folds_ligatures_and_superscripts(self):
        self.assertEqual(tokenize("eﬀective N⁰"), ["effective", "n0"])


class Ranking(unittest.TestCase):
    def test_best_match_first(self):
        top = BM25Index(CHUNKS).search("how many warmup steps", 2)
        self.assertEqual(top[0]["id"], "P1#0000")

    def test_title_section_field_adds_title_terms(self):
        query = "dynamic chunking ratio loss weight"
        self.assertIn("Dynamic Chunking", document_text(CHUNKS[3], "title_section"))
        text_only = BM25Index(CHUNKS, "text").scores(query)[3]
        with_title = BM25Index(CHUNKS, "title_section").scores(query)[3]
        self.assertGreater(with_title, text_only)

    def test_no_shared_term_means_no_result(self):
        self.assertEqual(BM25Index(CHUNKS).search("zebra", 5), [])

    def test_results_carry_citation_fields(self):
        r = BM25Index(CHUNKS).search("alpha ratio", 1)[0]
        self.assertEqual((r["paper_id"], r["page"], r["page_end"], r["rank"]), ("P3", 8, 9, 1))

    def test_ties_keep_file_order(self):
        same = [chunk(i, "identical text") for i in range(3)]
        self.assertEqual([i for i, _ in BM25Index(same).ranking("identical")], [0, 1, 2])

    def test_bad_fields_rejected(self):
        with self.assertRaises(ValueError):
            BM25Index(CHUNKS, "body")


class Cli(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        with open(Path(self.tmp.name) / "chunks.jsonl", "w", encoding="utf-8") as f:
            for c in CHUNKS:
                f.write(json.dumps(c, ensure_ascii=False) + "\n")

    def tearDown(self):
        self.tmp.cleanup()

    def run_cli(self, *args):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            try:
                code = main(list(args))
            except SystemExit as e:  # argparse errors
                code = e.code
        return code, out.getvalue(), err.getvalue()

    def test_prints_one_ascii_json_object(self):
        code, out, _ = self.run_cli("--index", self.tmp.name, "--k", "2", "Moshi latency in practice")
        self.assertEqual(code, 0)
        self.assertTrue(out.isascii())
        data = json.loads(out)
        self.assertEqual(data["results"][0]["id"], "P2#0002")
        self.assertLessEqual(len(data["results"]), 2)

    def test_missing_index_exits_2(self):
        code, out, err = self.run_cli("--index", str(Path(self.tmp.name) / "nope"), "query")
        self.assertEqual((code, out), (2, ""))
        self.assertIn("cannot read", err)

    def test_empty_query_exits_2(self):
        code, _, _ = self.run_cli("--index", self.tmp.name, "   ")
        self.assertEqual(code, 2)


if __name__ == "__main__":
    unittest.main()
