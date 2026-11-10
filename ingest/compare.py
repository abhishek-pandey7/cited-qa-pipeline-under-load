"""Compare two ingestion runs: flag counts, lost or moved text, and chosen chunks.

    python -I ingest/compare.py --before data/index/v1 --after data/index \
        --ids "2507.07955v2#0052,1706.03762v7#0034" --out docs/ingest-fixes/fix1.md

Chunk ids are sequential per paper, so a fix that adds or removes a chunk
renumbers everything after it. A before-chunk is matched to after-chunks by
the page regions they cover (and by table number for tables), and both ids
are shown.

What "broke" means here:
- lost text: 6-word sequences from before-chunks that appear in no
  after-chunk at all (dropped, or garbled beyond recognition);
- prose into tables: sequences that were in body text before and are now
  only inside a table chunk (a possible false-positive table);
- new flags: detectors that fire on an after-chunk but not on any
  before-chunk covering the same region.
"""

from __future__ import annotations

import argparse
import collections
import json
import re
from pathlib import Path

SETTING = "s512-o64"


def load_jsonl(path: Path) -> list[dict]:
    if not path.exists():
        return []
    with path.open(encoding="utf-8") as f:
        return [json.loads(l) for l in f if l.strip()]


def grams(text: str, n: int = 6) -> set[str]:
    words = re.findall(r"[A-Za-z]{2,}", text.lower())
    return {" ".join(words[i:i + n]) for i in range(len(words) - n + 1)}


def overlap(a: dict, b: dict) -> float:
    """Shared area of two page regions as a share of the smaller one."""
    if a["page"] != b["page"]:
        return 0.0
    ax0, ay0, ax1, ay1 = a["bbox"]
    bx0, by0, bx1, by1 = b["bbox"]
    w, h = min(ax1, bx1) - max(ax0, bx0), min(ay1, by1) - max(ay0, by0)
    if w <= 0 or h <= 0:
        return 0.0
    smaller = min((ax1 - ax0) * (ay1 - ay0), (bx1 - bx0) * (by1 - by0)) or 1
    return w * h / smaller


def table_no(c: dict) -> str | None:
    e = c.get("extra", {})
    if c["type"] == "table":
        return str(e["table"]) if e.get("table") else None
    if c["type"] == "caption" and e.get("label", "").startswith("Table"):
        return e["label"].split()[-1]
    return None


def match(before: dict, after: list[dict]) -> list[dict]:
    tn = table_no(before)
    out = []
    for c in after:
        if c["paper_id"] != before["paper_id"]:
            continue
        if tn and table_no(c) == tn:
            out.append(c)
            continue
        if any(overlap(r, s) > 0.3 for r in before["regions"] for s in c["regions"]):
            out.append(c)
    return out


def flag_counts(audit: list[dict]) -> collections.Counter:
    return collections.Counter(h["detector"] for r in audit for h in r["hits"])


def fmt_chunk(c: dict, audit_by_id: dict) -> list[str]:
    flags = ", ".join(h["detector"] for h in audit_by_id.get(c["id"], {}).get("hits", [])) or "none"
    extra = c.get("extra", {})
    suspect = f"; suspect_numbers: {extra['suspect_numbers']}" if extra.get("suspect_numbers") else ""
    return [f"`{c['id']}`: {c['type']}, p{c['page']}-{c['page_end']}, `{' > '.join(c['section_path'])}`, "
            f"{c['n_tokens']} tokens; flags: {flags}{suspect}", "", "```text", c["text"].replace("```", "'''"), "```", ""]


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--before", type=Path, required=True)
    ap.add_argument("--after", type=Path, required=True)
    ap.add_argument("--ids", default="", help="before-run chunk ids to show side by side")
    ap.add_argument("--title", default="Comparison")
    ap.add_argument("--notes", type=Path, help="markdown placed under the title (what changed, what broke)")
    ap.add_argument("--out", type=Path)
    args = ap.parse_args()

    b_chunks = load_jsonl(args.before / SETTING / "chunks.jsonl")
    a_chunks = load_jsonl(args.after / SETTING / "chunks.jsonl")
    b_audit = load_jsonl(args.before / SETTING / "audit.jsonl")
    a_audit = load_jsonl(args.after / SETTING / "audit.jsonl")
    b_els = load_jsonl(args.before / "elements.jsonl")
    a_els = load_jsonl(args.after / "elements.jsonl")
    b_aud = {r["id"]: r for r in b_audit}
    a_aud = {r["id"]: r for r in a_audit}

    md = [f"# {args.title}", ""]
    if args.notes:
        md += [args.notes.read_text(encoding="utf-8").strip(), ""]
    con = []

    # Flag counts
    bc, ac = flag_counts(b_audit), flag_counts(a_audit)
    md += ["## Audit flags", "", f"Flagged chunks: {len(b_audit)} of {len(b_chunks)} before, {len(a_audit)} of {len(a_chunks)} after.", "",
           "| detector | before | after |", "|---|---|---|"]
    for d in sorted(set(bc) | set(ac), key=lambda d: -(bc[d] + ac[d])):
        md.append(f"| {d} | {bc[d]} | {ac[d]} |")
    md.append("")
    con.append(f"flagged chunks {len(b_audit)}/{len(b_chunks)} -> {len(a_audit)}/{len(a_chunks)}")
    con.append("detector changes: " + ", ".join(f"{d} {bc[d]}->{ac[d]}" for d in sorted(set(bc) | set(ac)) if bc[d] != ac[d]))

    # Chunk types and drops
    def types(chunks):
        return collections.Counter(c["type"] for c in chunks)

    def drops(els):
        return collections.Counter(e["subtype"] for e in els if e["type"] == "dropped")

    bt, at, bd, ad = types(b_chunks), types(a_chunks), drops(b_els), drops(a_els)
    md += ["## Chunk types and dropped elements", "", "| | before | after |", "|---|---|---|"]
    md += [f"| chunks: {t} | {bt[t]} | {at[t]} |" for t in sorted(set(bt) | set(at))]
    md += [f"| dropped: {t} | {bd[t]} | {ad[t]} |" for t in sorted(set(bd) | set(ad))]
    md.append("")

    # Lost text and prose that moved into tables, measured per before-element so
    # that separating a table from the prose around it doesn't count as loss.
    kept = ("body", "bibliography", "table", "caption", "equation")
    after_kept = set().union(*(grams(c["text"]) for c in a_chunks),
                             *(grams(e["text"]) for e in a_els if e["type"] in kept))
    after_nontable = set().union(*(grams(c["text"]) for c in a_chunks if c["type"] != "table"),
                                 *(grams(e["text"]) for e in a_els if e["type"] in kept and e["type"] != "table"))
    dropped_where = {}
    for e in a_els:
        if e["type"] == "dropped":
            for g in grams(e["text"]):
                dropped_where.setdefault(g, e["subtype"])
    chunk_of = {eid: c["id"] for c in b_chunks for eid in c["element_ids"]}
    lost, into_tables = [], []
    for e in b_els:
        if e["type"] not in kept:
            continue
        g = grams(e["text"])
        if not g:
            continue
        missing = g - after_kept
        if len(missing) >= 3:
            where = collections.Counter(dropped_where.get(m, "not found") for m in missing)
            lost.append((e, len(missing), len(g), sorted(missing)[:2], where))
        sentences = len(re.findall(r"[a-z]{3,}[.!?](\s|$)", e["text"]))
        if e["type"] == "body" and sentences >= 2:
            moved = (g & after_kept) - after_nontable
            if len(moved) >= 0.5 * len(g):
                into_tables.append((e, len(moved), len(g), sorted(moved)[:2], None))

    def lines(items):
        out = []
        for e, m, n, ex, where in sorted(items, key=lambda x: -x[1]):
            dest = f"; now: {dict(where)}" if where else ""
            out.append(f"- `{e['id']}` in `{chunk_of.get(e['id'], '-')}` ({e['type']}, p{e['page']}): {m} of {n} sequences{dest}; "
                       f"e.g. " + "; ".join(f"'{x}'" for x in ex))
        return out or ["- none"]

    md += ["## Text lost (6-word sequences of a before-element found in no after-chunk or kept element)", ""]
    md += lines(lost)
    md += ["", "## Real sentences now only inside table chunks (possible false-positive tables)", ""]
    md += lines(into_tables)
    md.append("")
    con.append(f"before-elements losing text: {len(lost)}; sentence-bearing body elements now only in tables: {len(into_tables)}")

    # New flags on regions that were clean before
    newly = []
    for a in a_chunks:
        hits = {h["detector"] for h in a_aud.get(a["id"], {}).get("hits", [])}
        if not hits:
            continue
        prior = set()
        olds = [b for b in b_chunks if b["paper_id"] == a["paper_id"] and
                any(overlap(r, s) > 0.3 for r in a["regions"] for s in b["regions"])]
        for b in olds:
            prior |= {h["detector"] for h in b_aud.get(b["id"], {}).get("hits", [])}
        new = hits - prior
        if new and olds:
            newly.append((a, sorted(new)))
    md += ["## Flags that are new for their region", ""]
    md += [f"- `{a['id']}` ({a['type']}, p{a['page']}, {a['section']}): " + ", ".join(n) for a, n in newly] or ["- none"]
    md.append("")
    con.append(f"after-chunks with flags new for their region: {len(newly)}")

    # Side by side
    by_id = {c["id"]: c for c in b_chunks}
    ids = [i for i in args.ids.split(",") if i]
    if ids:
        md += ["## Chosen chunks, before and after (verbatim)", ""]
    for cid in ids:
        b = by_id[cid]
        md += [f"### {cid}", "", "**Before**", ""] + fmt_chunk(b, b_aud)
        ms = match(b, a_chunks)
        md += [f"**After** ({len(ms)} matching chunk{'s' if len(ms) != 1 else ''})", ""]
        for m in ms:
            md += fmt_chunk(m, a_aud)
        if not ms:
            md += ["(no after-chunk covers this region)", ""]

    text = "\n".join(md)
    if args.out:
        args.out.parent.mkdir(parents=True, exist_ok=True)
        args.out.write_text(text, encoding="utf-8")
        con.append(f"report -> {args.out}")
    print("\n".join(con))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
