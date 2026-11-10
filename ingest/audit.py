"""Rank chunks by how likely they are to be badly parsed.

Each detector looks for one kind of damage and records the evidence it
found. A chunk's score is the sum of its detectors' scores. The ranking only
picks candidates. Each one still has to be read against the PDF before it is
called bad, which is what --render is for.

    python -I ingest/audit.py data/index/s512-o64/chunks.jsonl            # top 40 candidates
    python -I ingest/audit.py CHUNKS --show "1706.03762v7#0012"           # full text of one chunk
    python -I ingest/audit.py CHUNKS --render "ID,ID" --to DIR            # PNG of each chunk's PDF region
"""

from __future__ import annotations

import argparse
import collections
import json
import re
import sys
from pathlib import Path

EXPONENT = re.compile(r"\b\d+(?:\.\d+)?\s*[·×]\s*10(\d{1,3})\b")
STRAY_ACCENT = re.compile(r"[´`¨˜ˆ˘ˇ˙˚]\s?[A-Za-z]")
BAD_GLYPH = re.compile(r"[�-]|\(cid:\d+\)|[\x00-\x08\x0b\x0c\x0e-\x1f]")
NUMTOK = re.compile(r"^[(\[]?[-−+]?\d[\d.,]*%?[)\],]?$")
YEAR = re.compile(r"\b(19|20)\d{2}[a-z]?\b")
SECNUM = re.compile(r"^(\d+(?:\.\d+)*|[A-H](?:\.\d+)*)\s")
HYPHEN_BREAK = re.compile(r"\b[a-z]{2,}- [a-z]{2,}\b")
MATH_OP = re.compile(r"[=≤≥∑∏∫√∈∀∃⊤→←≈∝×∥∼<>+−·/^]")
LONE = re.compile(r"(?<!\S)[A-Za-zα-ωΑ-Ω](?!\S)")


def longest_numeric_run(tokens: list[str]) -> tuple[int, int]:
    """Length and end index of the longest run of numeric tokens."""
    best = cur = end = 0
    for i, t in enumerate(tokens):
        cur = cur + 1 if NUMTOK.match(t) else 0
        if cur > best:
            best, end = cur, i
    return best, end


def secnum(section: str) -> tuple:
    m = SECNUM.match(section)
    if not m:
        return ()
    return tuple(int(p) if p.isdigit() else 100 + ord(p) for p in m.group(1).split("."))


def detect(c: dict, prev: dict | None, captions_with_table: set) -> list[tuple[str, float, str]]:
    t = c["text"]
    toks = t.split()
    out: list[tuple[str, float, str]] = []

    def hit(name, score, evidence):
        out.append((name, round(score, 1), evidence))

    if ex := EXPONENT.findall(t):
        hit("exponent_flattened", 3 * len(ex), f"{len(ex)} number(s) like '{EXPONENT.search(t).group(0)}' (10^{ex[0]}?)")
    if g := BAD_GLYPH.findall(t):
        hit("bad_glyph", 4 * min(len(g), 4), f"{len(g)} replacement/private-use/cid glyph(s)")
    if a := STRAY_ACCENT.findall(t):
        hit("stray_accent", min(len(a), 4), f"{len(a)} detached accent(s), e.g. '{a[0]}'")
    if (h := HYPHEN_BREAK.findall(t)) and c["type"] != "bibliography":
        hit("hyphen_break", min(0.5 * len(h), 2), f"e.g. '{h[0]}'")

    if c["type"] in ("body", "bibliography"):
        run, end = longest_numeric_run(toks)
        if run >= 6:
            ctx = " ".join(toks[max(0, end - run - 2): end + 1])
            hit("table_in_text", run / 2, f"{run} numbers in a row: '{ctx[:90]}'")
        lone = len(LONE.findall(t))
        if len(toks) >= 30 and lone / len(toks) > 0.12:
            hit("math_in_text", 10 * lone / len(toks), f"{lone} of {len(toks)} tokens are lone letters (flattened maths?)")
        if c["type"] == "body" and len(toks) >= 25 and not re.search(r"[.!?:;]", t):
            hit("no_sentences", 3, f"{len(toks)} words without any sentence punctuation (figure labels?)")
        if c["n_tokens"] < 15 and c["type"] == "body" and c.get("subtype") != "footnote":
            hit("fragment", 2, f"only {c['n_tokens']} tokens")
        if c["type"] == "bibliography" and len(YEAR.findall(t)) < max(1, len(toks) // 60):
            hit("not_bibliography", 4, "few or no years for a bibliography chunk")
        if c["type"] == "body" and len(YEAR.findall(t)) >= 8 and re.search(r"\b(In Proceedings|arXiv preprint|Conference|Journal)\b", t):
            hit("bibliography_in_body", 3, f"{len(YEAR.findall(t))} years and citation phrasing in a body chunk")

    if c["type"] == "table":
        rows = t.split("\n")[1:]
        cells = [len(r.split(" | ")) for r in rows]
        if len(rows) < 3:
            hit("table_too_small", 4, f"only {len(rows)} row(s)")
        if cells:
            mode = collections.Counter(cells).most_common(1)[0][0]
            ragged = sum(1 for n in cells if n != mode) / len(cells)
            single = sum(1 for n in cells if n == 1) / len(cells)
            if ragged > 0.4:
                hit("table_ragged", 4 * ragged, f"{ragged:.0%} of rows differ from the usual {mode} cells")
            if single > 0.4:
                hit("table_no_columns", 4 * single, f"{single:.0%} of rows are a single cell")
            merged = sum(1 for r in rows for cell in r.split(" | ") if len(re.findall(r"\d+\.\d+", cell)) >= 3)
            if merged:
                hit("table_merged_cells", min(merged, 6), f"{merged} cell(s) hold 3+ decimals (columns merged)")

    if c["type"] == "caption" and c.get("extra", {}).get("label", "").startswith("Table"):
        hit("table_caption_alone", 6, "a Table caption with no table chunk: the table's cells went elsewhere or were dropped")

    if c["type"] == "equation":
        core = re.sub(r"\(\d+[a-z]?\)\s*$", "", t).strip()
        if len(core.replace(" ", "")) < 6:
            hit("equation_fragment", 4, f"equation text is only '{core}'")
        elif not MATH_OP.search(core):
            hit("equation_no_operator", 2, "no operator survived")
        lone = len(LONE.findall(core))
        if len(core.split()) >= 4 and lone / len(core.split()) > 0.4:
            hit("equation_scrambled", 3, f"{lone} of {len(core.split())} tokens are lone symbols")

    if c["section"] == "(front matter)" and c["page"] > 2:
        hit("no_section", 5, f"page {c['page']} chunk has no section")
    if c["section"] in ("References", "Bibliography") and c["type"] != "bibliography":
        hit("not_a_reference", 4, f"a {c['type']} chunk filed under {c['section']}")
    label = c.get("extra", {}).get("table") or c.get("extra", {}).get("label", "")
    if c["type"] in ("table", "caption") and label:
        kind = "Table" if c["type"] == "table" or label.startswith("Table") else "Figure"
        num = label.split()[-1]
        first = first_mentions.get((c["paper_id"], kind, num))
        if first and first != c["section"]:
            hit("float_in_other_section", 2, f"{kind} {num} is filed under '{c['section']}' but first discussed in '{first}'")
    for eid in c["element_ids"]:
        if eid in missed_headings:
            hit("heading_missed", 4, f"'{missed_headings[eid]}' looks like a section heading but was parsed as body text")
    if prev and prev["paper_id"] == c["paper_id"] and c["type"] == "body":
        a, b = secnum(prev["section"]), secnum(c["section"])
        if a and b and b < a and prev["type"] == "body":
            hit("section_goes_backwards", 3, f"'{c['section']}' comes after '{prev['section']}'")
    if c["type"] == "body" and c.get("first_in_section") and re.match(r"^[a-z]", t):
        hit("starts_mid_sentence", 2, f"first chunk of '{c['section']}' starts '{t[:30]}...'")
    return out


def load(path: Path) -> list[dict]:
    with path.open(encoding="utf-8") as f:
        chunks = [json.loads(l) for l in f if l.strip()]
    seen = set()
    for c in chunks:
        key = (c["paper_id"], c["section"], c["type"])
        c["first_in_section"] = key not in seen
        seen.add(key)
    return chunks


first_mentions: dict[tuple, str] = {}
missed_headings: dict[str, str] = {}
MENTION = re.compile(r"\b(Table|Figure|Fig\.)\s+([A-Z]?\d+)")
HEADING_LIKE = re.compile(r"^(\d{1,2}(?:\.\d{1,2}){0,3}|[A-H](?:\.\d{1,2}){0,3})\s+[A-Z][\w-]+(?:\s+[\w-]+){0,8}$")


def index_context(chunks: list[dict], elements_path: Path) -> None:
    """Where each table/figure is first mentioned in body text, and which body
    elements look like headings the parser missed."""
    for c in chunks:
        if c["type"] != "body":
            continue
        for kind, num in MENTION.findall(c["text"]):
            first_mentions.setdefault((c["paper_id"], "Table" if kind == "Table" else "Figure", num), c["section"])
    if elements_path.exists():
        with elements_path.open(encoding="utf-8") as f:
            for line in f:
                e = json.loads(line)
                if e["type"] == "body" and len(e["text"]) < 90 and HEADING_LIKE.match(e["text"]):
                    missed_headings[e["id"]] = e["text"]


def score_all(chunks: list[dict]) -> list[dict]:
    tables = {(c["paper_id"], c.get("extra", {}).get("table")) for c in chunks if c["type"] == "table"}
    results, prev_body = [], None
    for c in chunks:
        hits = detect(c, prev_body, tables)
        if c["type"] == "body":
            prev_body = c
        if hits:
            results.append({"id": c["id"], "score": round(sum(h[1] for h in hits), 1), "type": c["type"],
                            "page": c["page"], "section": c["section"],
                            "hits": [{"detector": n, "score": s, "evidence": e} for n, s, e in hits]})
    results.sort(key=lambda r: -r["score"])
    return results


def render(chunks: dict[str, dict], ids: list[str], to: Path, papers: Path) -> None:
    import fitz

    manifest = {p["id"]: p for p in json.loads((papers / "manifest.json").read_text(encoding="utf-8"))["papers"]}
    to.mkdir(parents=True, exist_ok=True)
    for cid in ids:
        c = chunks[cid]
        doc = fitz.open(manifest[c["paper_id"]]["file"])
        for i, r in enumerate(c["regions"][:4]):
            page = doc[r["page"] - 1]
            x0, y0, x1, y1 = r["bbox"]
            clip = fitz.Rect(x0 - 8, y0 - 8, x1 + 8, y1 + 8) & page.rect
            out = to / f"{cid.replace('#', '_')}_{i}.png"
            page.get_pixmap(clip=clip, dpi=130).save(out)
            print(out)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("chunks", type=Path)
    ap.add_argument("--top", type=int, default=40)
    ap.add_argument("--show", help="print the full text of these chunk ids (comma-separated)")
    ap.add_argument("--render", help="render the PDF regions of these chunk ids (comma-separated)")
    ap.add_argument("--to", type=Path, default=Path("data/index/audit_clips"))
    ap.add_argument("--papers", type=Path, default=Path("data/papers"))
    ap.add_argument("--sample-unflagged", type=int, help="write a seeded random sample of N chunks no detector flagged")
    ap.add_argument("--seed", type=int, default=20261110)
    ap.add_argument("--out", type=Path, help="markdown file for --sample-unflagged")
    args = ap.parse_args()

    chunks = load(args.chunks)
    by_id = {c["id"]: c for c in chunks}
    if args.show:
        for cid in args.show.split(","):
            c = by_id[cid]
            print(f"===== {cid}  {c['type']}  p{c['page']}-{c['page_end']}  section: {' > '.join(c['section_path'])}  ({c['n_tokens']} tokens)")
            print(c["text"])
            print()
        return 0
    if args.render:
        render(by_id, args.render.split(","), args.to, args.papers)
        return 0

    index_context(chunks, args.chunks.parent.parent / "elements.jsonl")
    results = score_all(chunks)
    if args.sample_unflagged:
        import random

        flagged = {r["id"] for r in results}
        pool = sorted(c["id"] for c in chunks if c["id"] not in flagged)
        pick = sorted(random.Random(args.seed).sample(pool, min(args.sample_unflagged, len(pool))))
        md = [f"# {len(pick)} chunks the audit did not flag", "",
              f"Seeded random sample (seed {args.seed}) from the {len(pool)} of {len(chunks)} chunks in `{args.chunks}` "
              "with no detector hit. Verbatim.", ""]
        for cid in pick:
            c = by_id[cid]
            sus = c.get("extra", {}).get("suspect_numbers", [])
            md += [f"## {cid}", "", f"{c['type']}, page {c['page']}-{c['page_end']}, section `{' > '.join(c['section_path'])}`, "
                   f"{c['n_tokens']} tokens; suspect_numbers: {len(sus)}" + (f" ({', '.join(sorted({s['reason'] for s in sus}))})" if sus else ""),
                   "", "```text", c["text"].replace("```", "'''"), "```", ""]
        text = "\n".join(md)
        if args.out:
            args.out.write_text(text, encoding="utf-8")
            print(f"{len(pick)} of {len(pool)} unflagged chunks -> {args.out}: {', '.join(pick)}")
        else:
            print(text)
        return 0
    out = args.chunks.parent / "audit.jsonl"
    with out.open("w", encoding="utf-8") as f:
        for r in results:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")
    counts = collections.Counter(h["detector"] for r in results for h in r["hits"])
    print(f"{len(results)} of {len(chunks)} chunks flagged; detector hits: {dict(counts.most_common())}")
    print(f"full ranking -> {out}\n")
    for r in results[: args.top]:
        c = by_id[r["id"]]
        reasons = "; ".join(f"{h['detector']} {h['score']}: {h['evidence']}" for h in r["hits"])
        print(f"{r['score']:5.1f}  {r['id']:<20} {r['type']:<12} p{r['page']:<3} {c['section'][:38]:<38} {reasons}")
        print(f"       {c['text'][:170]!r}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
