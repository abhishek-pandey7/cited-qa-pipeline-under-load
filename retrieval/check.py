"""Offline retrieval check: BM25 recall@k against the gold pages in
eval/questions.csv. No API calls, and nothing in eval/ is changed.

    python -I retrieval/check.py

Writes docs/retrieval-check.md (the report) and data/retrieval/check.json
(every ranking's top 20 and each question's smallest hitting k).

A hit at k: every page group from grading.required_pages(q) is covered by some
top-k chunk from the question's paper, where a chunk covers a page when
page <= p <= page_end. That is grading.citation_ok() applied to the top k, and
the script asserts the two agree. The smallest hitting k is the largest, over
the page groups, of the best rank of a covering chunk. Q13-Q15 have no gold
page, so the report lists what they retrieve instead.

A page hit can come from a chunk that shares the page but not the answer. As
a diagnostic only, the report also counts answer hits: page hits where a
covering top-k chunk contains the gold value (EVIDENCE below, run on
grading.normalize(text)). It lists the closest calls (the chunk with the
value ranks below CLOSE_K) and what ranks first for each trap question.
"""

from __future__ import annotations

import json
import re
import statistics
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "eval"))
sys.path.insert(0, str(ROOT / "retrieval"))

from bm25 import FIELDS, BM25Index, load_chunks  # noqa: E402
from grading import citation_ok, load_questions, normalize, required_pages  # noqa: E402

SETTINGS = ("s256-o32", "s512-o64", "s1024-o128")
KS = (1, 3, 5, 8, 10, 20)
MISS_K = 10
CLOSE_K = 5  # "closest calls": the chunk holding the gold value ranks below this
TRAPS = ("Q16", "Q17", "Q18")
# Where to centre the snippet of a rank-1 trap chunk that lacks the gold value.
TRAP_SNIPPET = {"Q16": r"\b41\.0\b", "Q17": r"\blayers\b", "Q18": r"\b\d+\s*ms\b"}
INDEX = ROOT / "data" / "index"
REPORT = ROOT / "docs" / "retrieval-check.md"
RAW = ROOT / "data" / "retrieval" / "check.json"

# The gold value as it appears in the chunk text, one pattern per page group
# from required_pages(). Diagnostic only: it decides answer hits and which
# chunk a missed question needed. It never changes a page hit.
EVIDENCE = {
    "Q01": [r"\b4000\b"],
    "Q02": [r"\b0\.03\b"],
    "Q03": [r"\b36b\b"],
    "Q04": [r"10 to 20\s*%"],
    "Q05": [r"\b0\.85\b"],
    "Q06": [r"\b5\.12\b"],
    "Q07": [r"\b2\.757\b"],
    "Q08": [r"\b9\.2\b"],
    "Q09": [r"\b1920\b"],
    "Q10": [r"\b213\b", r"\b3\.5 days\b"],
    "Q11": [r"\b5\s*x\s*10\s*-\s*3\b", r"\bn\^?0\s*=\s*3\b"],
    "Q12": [r"\b54\.3\b", r"\b49\.7\b"],
    "Q16": [r"\b41\.8\b"],
    "Q17": [r"\bfour layers\b"],
    "Q18": [r"\b200\s*ms\b"],
    "Q19": [r"\bn = 6 identical\b"],
    "Q20": [r"\bh = 8\b"],
}


def covers(chunk: dict, paper_id: str, group: set[int]) -> bool:
    return chunk["paper_id"] == paper_id and any(chunk["page"] <= p <= chunk["page_end"] for p in group)


def citation(chunk: dict) -> dict:
    return {"paper_id": chunk["paper_id"], "page": chunk["page"], "page_end": chunk["page_end"]}


def pages(chunk: dict) -> str:
    a, b = chunk["page"], chunk["page_end"]
    return f"p{a}" if a == b else f"p{a}-{b}"


def snippet(text: str, pattern: str | None = None, width: int = 220) -> str:
    """The start of the text, or a window around the first match of pattern."""
    flat = " ".join(text.split())
    start = 0
    if pattern:
        m = re.search(pattern, normalize(flat))
        # normalize() can shift offsets slightly (superscripts gain a "^"), so
        # start a little before the match.
        if m:
            start = max(0, m.start() - width // 2)
    s = flat[start:start + width]
    return ("..." if start else "") + s + ("..." if start + width < len(flat) else "")


def run_setting(questions: dict, setting: str, fields: str) -> dict:
    chunks = load_chunks(INDEX / setting)
    index = BM25Index(chunks, fields)
    out = {"setting": setting, "fields": fields, "n_chunks": len(chunks), "questions": {}}
    for qid, q in questions.items():
        ranking = index.ranking(q["question"])
        ranked = [chunks[i] for i, _ in ranking]
        rec = {
            "top20": [{"rank": r, "id": chunks[i]["id"], "score": round(s, 4), **citation(chunks[i])}
                      for r, (i, s) in enumerate(ranking[:20], 1)],
            "context_tokens": {k: sum(c["n_tokens"] for c in ranked[:k]) for k in KS},
        }
        if q["answerable"] == "y":
            groups = required_pages(q)
            evidence = EVIDENCE[qid]
            assert len(evidence) == len(groups), qid
            page_ranks, answer_ranks, needed = [], [], []
            for group, pattern in zip(groups, evidence):
                covering = [r for r, c in enumerate(ranked, 1) if covers(c, q["paper_id"], group)]
                holding = [r for r in covering if re.search(pattern, normalize(ranked[r - 1]["text"]))]
                page_ranks.append(covering[0] if covering else None)
                answer_ranks.append(holding[0] if holding else None)
                # The chunk it needed: the best-ranked covering chunk that holds
                # the gold value, else the best-ranked covering chunk.
                best = holding[0] if holding else (covering[0] if covering else None)
                needed.append({"group": sorted(group), "rank": best, "holds_value": bool(holding),
                               "id": ranked[best - 1]["id"] if best else None})
            rec["group_ranks"] = page_ranks
            rec["smallest_k"] = None if None in page_ranks else max(page_ranks)
            rec["smallest_k_answer"] = None if None in answer_ranks else max(answer_ranks)
            rec["needed"] = needed
            for k in KS:  # the hit rule must be grading's citation rule
                assert citation_ok(q, [citation(c) for c in ranked[:k]]) == (
                    rec["smallest_k"] is not None and rec["smallest_k"] <= k), (setting, fields, qid, k)
        out["questions"][qid] = rec
    out["_index"] = index
    out["_chunks"] = {c["id"]: c for c in chunks}
    return out


def label(run: dict) -> str:
    size = run["setting"].split("-")[0][1:]
    return f"{size} / {'text' if run['fields'] == 'text' else 'title+section'}"


def hit(rec: dict, k: int, key: str = "smallest_k") -> bool:
    return rec[key] is not None and rec[key] <= k


def chunk_line(index: BM25Index, chunk: dict, query: str, rank: int, score: float,
               pattern: str | None = None) -> str:
    terms = ", ".join(f"{t} {w:.1f}" for t, w in index.explain(query, index.chunks.index(chunk))[:5])
    return (f"- **#{rank}** `{chunk['id']}` {pages(chunk)}, {chunk['type']}, {chunk['section']}; "
            f"score {score:.2f} ({terms})\n  > {snippet(chunk['text'], pattern)}")


def report(questions: dict, runs: list[dict]) -> str:
    answerable = [qid for qid, q in questions.items() if q["answerable"] == "y"]
    unanswerable = [qid for qid, q in questions.items() if q["answerable"] == "n"]
    n = len(answerable)
    L = ["# Offline retrieval check (BM25)", "",
         "Generated by `python -I retrieval/check.py`. No API calls.", "",
         f"- Retriever: `retrieval/bm25.py`, one BM25 index over all three papers per setting "
         f"(k1 = 1.2, b = 0.75, stopwords removed, no stemming). The query is the question text as written.",
         "- Fields: **text** indexes the chunk text only; **title+section** prepends the paper title and the "
         "section path (`3 Model Architecture > 3.1 Encoder and Decoder Stacks`).",
         "- Hit at k: every page group from `required_pages()` is covered by some top-k chunk from the "
         "question's paper (`page <= p <= page_end`). This is `citation_ok()` on the top k; the script "
         "asserts they agree for every question, setting and k.",
         f"- {n} answerable questions. Q13-Q15 have no gold page; see the last section.", ""]

    L += ["## Recall@k", "", "| Setting (size / fields) | chunks | " + " | ".join(f"k={k}" for k in KS) + " |",
          "|---|---|" + "---|" * len(KS)]
    for run in runs:
        qs = run["questions"]
        cells = [f"{sum(hit(qs[q], k) for q in answerable)}/{n}" for k in KS]
        L.append(f"| {label(run)} | {run['n_chunks']} | " + " | ".join(cells) + " |")

    L += ["", "### Answer hits (diagnostic)", "",
          "Page hits where a covering top-k chunk also contains the gold value. "
          "Where this is lower than recall@k, a chunk on the right page was retrieved but the one with the answer was not.", "",
          "| Setting | " + " | ".join(f"k={k}" for k in KS) + " |", "|---|" + "---|" * len(KS)]
    for run in runs:
        qs = run["questions"]
        cells = [f"{sum(hit(qs[q], k, 'smallest_k_answer') for q in answerable)}/{n}" for k in KS]
        L.append(f"| {label(run)} | " + " | ".join(cells) + " |")

    L += ["", "## Smallest k that hits", "",
          f"The rank at which every required page is first covered. Bold: above {MISS_K}. "
          "In brackets: the smallest k for an answer hit, where it differs.", "",
          "| Q | type | " + " | ".join(label(r) for r in runs) + " |", "|---|---|" + "---|" * len(runs)]
    for qid in answerable:
        cells = []
        for run in runs:
            rec = run["questions"][qid]
            k, ka = rec["smallest_k"], rec["smallest_k_answer"]
            cell = f"**{k}**" if k > MISS_K else str(k)
            if ka != k:
                cell += f" ({ka if ka is not None else 'none'})"
            cells.append(cell)
        L.append(f"| {qid} | {questions[qid]['type']} | " + " | ".join(cells) + " |")

    L += ["", "## Context size of the top k", "",
          "Tokens (tiktoken o200k_base, the `n_tokens` field) in the top-k chunks, median and max over all 20 "
          "questions. This is X in docs/budget.md, which assumed 1,000 (A), 3,000 (B) and 4,000 (C).", "",
          "| Setting | " + " | ".join(f"k={k}" for k in KS) + " |", "|---|" + "---|" * len(KS)]
    for run in runs:
        cells = []
        for k in KS:
            v = [rec["context_tokens"][k] for rec in run["questions"].values()]
            cells.append(f"{statistics.median(v):,.0f} / {max(v):,}")
        L.append(f"| {label(run)} | " + " | ".join(cells) + " |")

    def top3_vs_needed(qid: str, run: dict, cutoff: int) -> list[str]:
        q = questions[qid]
        rec, index, by_id = run["questions"][qid], run["_index"], run["_chunks"]
        out = [f"**{label(run)}**: page hit at k={rec['smallest_k']}, answer hit at k={rec['smallest_k_answer']}", "",
               "Top 3:"]
        for t in rec["top20"][:3]:
            out.append(chunk_line(index, by_id[t["id"]], q["question"], t["rank"], t["score"]))
        for need, pattern in zip(rec["needed"], EVIDENCE[qid]):
            if need["holds_value"] and need["rank"] <= cutoff:
                out.append(f"Page group {need['group']}: the chunk holding the value is at rank {need['rank']}.")
                continue
            c = by_id[need["id"]]
            score = index.scores(q["question"])[index.chunks.index(c)]
            note = "" if need["holds_value"] else " (no covering chunk holds the gold value; best-ranked covering chunk shown)"
            out.append(f"Needed for page group {need['group']}{note}:")
            out.append(chunk_line(index, c, q["question"], need["rank"], score, pattern if need["holds_value"] else None))
        return out + [""]

    def heading(qid: str) -> list[str]:
        q = questions[qid]
        return [f"### {qid} ({q['type']}): {q['question']}", "",
                f"Gold: {q['gold_answer']}. Paper {q['paper_id']}, required page groups "
                f"{[sorted(g) for g in required_pages(q)]}.", ""]

    missed = [qid for qid in answerable if all(not hit(r["questions"][qid], MISS_K) for r in runs)]
    L += ["", f"## Missed in every setting at k={MISS_K}", ""]
    if not missed:
        L += ["None.", ""]
    for qid in missed:
        L += heading(qid)
        for run in runs:
            L += top3_vs_needed(qid, run, MISS_K)

    close = [(qid, run) for qid in answerable for run in runs
             if (run["questions"][qid]["smallest_k_answer"] or 10**9) > CLOSE_K]
    L += [f"## Closest calls: the chunk holding the gold value ranks below {CLOSE_K}", "",
          "Page hits can come early while the chunk with the answer ranks much lower. "
          "Each case shows the top 3 next to the chunk that holds the value.", ""]
    if not close:
        L += ["None.", ""]
    for qid in dict.fromkeys(qid for qid, _ in close):
        L += heading(qid)
        for q2, run in close:
            if q2 == qid:
                L += top3_vs_needed(qid, run, CLOSE_K)

    L += ["## Traps (Q16-Q18)", "",
          "decisions.md claims a trap only if the offline retrieval test shows it failing. "
          "Rank 1 per setting, and the rank of the first chunk holding the gold value.", "",
          "| Q | setting | rank 1 | holds gold value | gold value first at |", "|---|---|---|---|---|"]
    lures = {}
    for qid in TRAPS:
        for run in runs:
            rec, by_id = run["questions"][qid], run["_chunks"]
            top = by_id[rec["top20"][0]["id"]]
            holds = bool(re.search(EVIDENCE[qid][0], normalize(top["text"])))
            L.append(f"| {qid} | {label(run)} | `{top['id']}` {pages(top)}, {top['section']} | "
                     f"{'yes' if holds else 'no'} | {rec['smallest_k_answer']} |")
            if not holds:
                lures.setdefault((qid, " ".join(top["text"].split())[:200]), []).append((run, top))
    for (qid, _), seen in lures.items():
        run, top = seen[0]
        L += ["", f"{qid}: the same text ranks 1 without the gold value in {', '.join(label(r) for r, _ in seen)} "
                  f"(chunk id from {label(run)}):",
              chunk_line(run["_index"], top, questions[qid]["question"], 1,
                         run["questions"][qid]["top20"][0]["score"], TRAP_SNIPPET[qid])]
    L.append("")

    L += ["## Q13-Q15: what the unanswerable questions retrieve", "",
          "Top 3 per setting. These need no citation; this shows what the model will be tempted with.", ""]
    for qid in unanswerable:
        q = questions[qid]
        L += [f"### {qid}: {q['question']}", "", f"Paper {q['paper_id']}. Note: {q['evidence_note']}", ""]
        for run in runs:
            rec, index, by_id = run["questions"][qid], run["_index"], run["_chunks"]
            L.append(f"**{label(run)}**")
            L.append("")
            for t in rec["top20"][:3]:
                L.append(chunk_line(index, by_id[t["id"]], q["question"], t["rank"], t["score"]))
            L.append("")
    return "\n".join(L).rstrip() + "\n"


def main() -> int:
    questions = load_questions()
    runs = [run_setting(questions, s, f) for s in SETTINGS for f in FIELDS]
    REPORT.write_text(report(questions, runs), encoding="utf-8")
    RAW.parent.mkdir(parents=True, exist_ok=True)
    raw = [{k: v for k, v in r.items() if not k.startswith("_")} for r in runs]
    RAW.write_text(json.dumps(raw, indent=1), encoding="utf-8")
    print(f"wrote {REPORT.relative_to(ROOT)} and {RAW.relative_to(ROOT)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
