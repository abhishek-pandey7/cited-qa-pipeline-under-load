"""BM25 retrieval over one setting's chunks.jsonl.

This is the pipeline's retrieval tool. One index covers all three papers,
because a question need not name its paper. Every result carries paper_id,
page and page_end, so a citation resolves to the {paper_id, page, page_end}
that eval/grading.py checks.

Index fields:
  text           the chunk text only
  title_section  the paper title, then the section path ("3 Model Architecture
                 > 3.1 Encoder and Decoder Stacks"), then the chunk text

Tokens: NFKC, lower-cased, runs of letters and digits with decimals kept whole
("41.8", "0.03"), a short English stopword list removed, no stemming.
Scoring: Okapi BM25, k1 = 1.2, b = 0.75 (the Lucene defaults), with the Lucene
idf log(1 + (N - n + 0.5) / (n + 0.5)). Each query term counts once. Ties
keep the chunks.jsonl order, so a ranking is deterministic.

CLI, for the Go pipeline (which runs it with a timeout):

    python -I retrieval/bm25.py --index data/index/s512-o64 --fields title_section --k 5 "question"

Pass "-" as the query to read it from stdin. Prints one JSON object on stdout,
ASCII-escaped so the Windows console code page can't break it:

    {"index": "...", "fields": "title_section", "k": 5, "query": "...",
     "results": [{"rank": 1, "score": 12.3456, "id": "1706.03762v7#0033",
                  "paper_id": "1706.03762v7", "paper_title": "...", "page": 9,
                  "page_end": 9, "section": "...", "type": "table",
                  "n_tokens": 210, "text": "..."}]}

A chunk that shares no term with the query is never returned, so results can
be shorter than k. Exit status 0 on success, 2 on a usage error or a missing
index.
"""

from __future__ import annotations

import argparse
import json
import math
import re
import sys
import unicodedata
from collections import Counter, defaultdict
from pathlib import Path

FIELDS = ("text", "title_section")
K1, B = 1.2, 0.75

TOKEN = re.compile(r"[a-z0-9]+(?:\.[0-9]+)*")
STOPWORDS = frozenset("""
a an and are as at be been by can could did do does for from had has have how
i if in into is it its of on or s so t than that the their them then there
these they this those to was we were what when where which who why will with
would you
""".split())


def tokenize(text: str) -> list[str]:
    text = unicodedata.normalize("NFKC", text).lower()
    return [t for t in TOKEN.findall(text) if t not in STOPWORDS]


def document_text(chunk: dict, fields: str) -> str:
    if fields == "text":
        return chunk["text"]
    if fields == "title_section":
        section = " > ".join(chunk.get("section_path") or []) or chunk.get("section", "")
        return f"{chunk['paper_title']}\n{section}\n{chunk['text']}"
    raise ValueError(f"fields must be one of {FIELDS}, not {fields!r}")


def load_chunks(index_dir: str | Path) -> list[dict]:
    path = Path(index_dir) / "chunks.jsonl"
    with path.open(encoding="utf-8") as f:
        return [json.loads(line) for line in f if line.strip()]


class BM25Index:
    def __init__(self, chunks: list[dict], fields: str = "text", k1: float = K1, b: float = B):
        if fields not in FIELDS:
            raise ValueError(f"fields must be one of {FIELDS}, not {fields!r}")
        self.chunks, self.fields, self.k1, self.b = chunks, fields, k1, b
        self.postings: dict[str, list[tuple[int, int]]] = defaultdict(list)
        self.lengths: list[int] = []
        for i, chunk in enumerate(chunks):
            tokens = tokenize(document_text(chunk, fields))
            self.lengths.append(len(tokens))
            for term, tf in Counter(tokens).items():
                self.postings[term].append((i, tf))
        n_docs = len(chunks)
        self.avgdl = (sum(self.lengths) / n_docs) if n_docs else 0.0
        self.idf = {t: math.log(1 + (n_docs - len(p) + 0.5) / (len(p) + 0.5))
                    for t, p in self.postings.items()}

    def _weight(self, tf: int, i: int) -> float:
        norm = self.k1 * (1 - self.b + self.b * self.lengths[i] / self.avgdl)
        return tf * (self.k1 + 1) / (tf + norm)

    def scores(self, query: str) -> list[float]:
        out = [0.0] * len(self.chunks)
        for term in set(tokenize(query)):
            idf = self.idf.get(term)
            if idf is None:
                continue
            for i, tf in self.postings[term]:
                out[i] += idf * self._weight(tf, i)
        return out

    def ranking(self, query: str) -> list[tuple[int, float]]:
        """Every chunk as (chunk index, score), best first."""
        s = self.scores(query)
        return [(i, s[i]) for i in sorted(range(len(s)), key=lambda i: (-s[i], i))]

    def explain(self, query: str, i: int) -> list[tuple[str, float]]:
        """Each query term's contribution to chunk i's score, largest first."""
        tf = Counter(tokenize(document_text(self.chunks[i], self.fields)))
        parts = [(t, self.idf[t] * self._weight(tf[t], i)) for t in set(tokenize(query)) if tf[t]]
        return sorted(parts, key=lambda p: -p[1])

    def search(self, query: str, k: int) -> list[dict]:
        results = []
        for i, score in self.ranking(query)[:k]:
            if score <= 0:
                break
            c = self.chunks[i]
            results.append({
                "rank": len(results) + 1, "score": round(score, 4), "id": c["id"],
                "paper_id": c["paper_id"], "paper_title": c["paper_title"],
                "page": c["page"], "page_end": c["page_end"], "section": c["section"],
                "type": c["type"], "n_tokens": c["n_tokens"], "text": c["text"],
            })
        return results


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="BM25 search over one setting's chunks.jsonl; prints JSON.")
    ap.add_argument("--index", required=True, help="directory holding chunks.jsonl, e.g. data/index/s512-o64")
    ap.add_argument("--fields", choices=FIELDS, default="title_section")
    ap.add_argument("--k", type=int, default=5)
    ap.add_argument("query", help='question text, or "-" to read it from stdin')
    args = ap.parse_args(argv)
    if args.k < 1:
        ap.error("--k must be at least 1")
    query = sys.stdin.read() if args.query == "-" else args.query
    if not query.strip():
        ap.error("empty query")
    try:
        chunks = load_chunks(args.index)
    except OSError as e:
        print(f"bm25: cannot read {Path(args.index) / 'chunks.jsonl'}: {e.strerror}", file=sys.stderr)
        return 2
    results = BM25Index(chunks, args.fields).search(query, args.k)
    out = {"index": str(args.index), "fields": args.fields, "k": args.k, "query": query, "results": results}
    sys.stdout.write(json.dumps(out) + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
