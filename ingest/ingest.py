"""Parse the library PDFs into typed elements, then cut them into chunks.

Stage 1, parse (independent of chunk settings). Each page becomes elements
of type heading, body, caption, table, equation or bibliography. Text that
is removed is kept as type "dropped" with a reason, so nothing disappears
silently: figure-internal text, running heads, page numbers and margin
stamps. Output: <out>/elements.jsonl.

Stage 2, chunk (once per setting). Body and bibliography text is packed into
pieces of at most --size tokens, with up to --overlap tokens carried over.
Breaks fall only between sentences. Inside an over-long sentence, a break
falls only at a space with no number on either side. A table and its caption
form one chunk, unless the table is too big, in which case it is split
by rows and every part repeats the caption and header. Figure captions and
equations are their own chunks. A chunk never crosses a section boundary.
Output: <out>/s<size>-o<overlap>/chunks.jsonl.

    python -I ingest/ingest.py                       # 512-token pieces, 64 overlap
    python -I ingest/ingest.py --size 256 --overlap 32
"""

from __future__ import annotations

import argparse
import collections
import json
import re
import statistics
import sys
import unicodedata
from dataclasses import asdict, dataclass, field
from pathlib import Path

import fitz  # PyMuPDF

try:
    import tiktoken

    _ENC = tiktoken.get_encoding("o200k_base")
    TOKENIZER = "tiktoken o200k_base"

    def count_tokens(s: str) -> int:
        return len(_ENC.encode(s, disallowed_special=()))
except Exception:  # not installed, or the encoding can't be fetched
    TOKENIZER = "chars/4 estimate"

    def count_tokens(s: str) -> int:
        return max(1, len(s) // 4)


LIGATURES = {"ﬀ": "ff", "ﬁ": "fi", "ﬂ": "fl", "ﬃ": "ffi", "ﬄ": "ffl", "ﬅ": "st", "ﬆ": "st"}
MATH_FONT = re.compile(r"^(CMMI|CMSY|CMEX|MSBM|MSAM|EUFM|EUSM|RSFS|txsys|txmia|txex|LibertineMath)|Math", re.I)
BOLD_FONT = re.compile(r"Bold|-Medi|Semi[Bb]old|SemiBol|^CMBX|TB$|TBI$|Black|Heavy")
SMALLCAPS_FONT = re.compile(r"^CMCSC|SmallCaps|SmCp|-SC$|Caps$", re.I)  # e.g. Moshi's third-level headings
CAPTION = re.compile(r"^(Figure|Fig\.|Table)\s+([A-Z]?\d+)\s*[:.]")
NUM_HEAD = re.compile(r"^(\d{1,2}(?:\.\d{1,2}){0,3}|[A-H](?:\.\d{1,2}){0,3})\.?\s+([A-Z][\w(\-].{0,110})$")
UNNUM_HEAD = re.compile(r"^(Abstract|References|Bibliography|Acknowledg(?:e)?ments?|Appendix(?:\s+[A-Z])?(?:[:.]?\s+\S.*)?)$")
EQNUM = re.compile(r"\(\d{1,3}[a-z]?\)")
MATH_SYM = re.compile(r"[=≤≥∑∏∫√∈∀∃⊤→←↦≈∝×∥∼]")


def normalize(s: str) -> str:
    out = []
    for ch in s:
        if ch in LIGATURES:
            out.append(LIGATURES[ch])
        elif 0x1D400 <= ord(ch) <= 0x1D7FF:  # mathematical italic etc. -> plain letters
            out.append(unicodedata.normalize("NFKC", ch))
        elif ch in "   ":
            out.append(" ")
        elif ch in "​­":
            continue
        else:
            out.append(ch)
    return "".join(out)


# ---------------------------------------------------------------- page model


@dataclass
class Row:
    x0: float
    y0: float
    x1: float
    y1: float
    text: str
    size: float
    bold_start: bool  # first span is bold or small caps: a heading style
    bold_chars: int
    math_chars: int
    chars: int
    cells: int = 1  # runs of words separated by gaps wider than the font size
    numeric: float = 0.0  # share of the row's words that are numbers or check marks
    suspects: list = field(default_factory=list)  # flattened super/subscripts with digits


@dataclass
class Block:
    page: int
    rows: list[Row]
    x0: float = 0
    y0: float = 0
    x1: float = 0
    y1: float = 0
    kind: str = ""  # assigned during classification
    subtype: str = ""
    extra: dict = field(default_factory=dict)

    def __post_init__(self):
        self.refresh()

    def refresh(self):
        if self.rows:
            self.x0 = min(r.x0 for r in self.rows)
            self.y0 = min(r.y0 for r in self.rows)
            self.x1 = max(r.x1 for r in self.rows)
            self.y1 = max(r.y1 for r in self.rows)

    @property
    def raw_text(self) -> str:
        return " ".join(r.text for r in self.rows)

    @property
    def n_words(self) -> int:
        return len(self.raw_text.split())

    @property
    def size(self) -> float:
        return max(r.size for r in self.rows)

    @property
    def math_ratio(self) -> float:
        chars = sum(r.chars for r in self.rows)
        return sum(r.math_chars for r in self.rows) / chars if chars else 0.0

    @property
    def bbox(self) -> list[float]:
        return [round(self.x0, 1), round(self.y0, 1), round(self.x1, 1), round(self.y1, 1)]

    @property
    def yc(self) -> float:
        return (self.y0 + self.y1) / 2


def span_is_math(span: dict, body_font: str) -> bool:
    f = span["font"]
    if MATH_FONT.search(f):
        return True
    # Computer Modern roman is math in a Times paper, but body text in a CM paper.
    return f.startswith("CMR") and not body_font.startswith("CMR")


def rows_from_lines(lines: list[dict], body_font: str) -> list[Row]:
    """Group a block's lines into visual rows and join each row left to right."""
    items = []
    for l in lines:
        spans = [s for s in l["spans"] if s["text"]]
        if not spans:
            continue
        x0, y0, x1, y1 = l["bbox"]
        items.append((x0, y0, x1, y1, spans))
    items.sort(key=lambda it: ((it[1] + it[3]) / 2, it[0]))
    groups: list[list] = []
    for it in items:
        h = it[3] - it[1]
        if groups:
            g = groups[-1]
            gy0, gy1 = min(i[1] for i in g), max(i[3] for i in g)
            overlap = min(gy1, it[3]) - max(gy0, it[1])
            if overlap >= 0.5 * min(h, gy1 - gy0):
                g.append(it)
                continue
        groups.append([it])
    rows = []
    for g in groups:
        g.sort(key=lambda it: it[0])
        parts, prev_x1 = [], None
        size = 0.0
        bold_chars = math_chars = chars = 0
        # The row's baseline is that of its biggest run of text. A smaller span
        # with digits sitting above it is a superscript that will be flattened
        # into the text (10^18 -> "1018", footnote markers, squares).
        main = max((s for it in g for s in it[4]), key=lambda s: len(s["text"].strip()) * s["size"])
        base_y, base_size = main["origin"][1], main["size"]
        suspects = []
        for x0, y0, x1, y1, spans in g:
            if prev_x1 is not None and x0 - prev_x1 > 1.0 and parts and not parts[-1].endswith(" "):
                parts.append(" ")
            for s in spans:
                st_text = normalize(s["text"])
                shift = base_y - s["origin"][1]
                if (re.search(r"\d", st_text) and s["size"] <= 0.85 * base_size and abs(shift) > 0.15 * base_size):
                    before = "".join(parts)
                    prev_tok = re.search(r"\S*$", before).group(0)
                    if shift > 0 or (prev_tok and prev_tok[-1].isdigit()):
                        suspects.append({"reason": "superscript with digits flattened into the text" if shift > 0
                                         else "subscript digits flattened onto a number",
                                         "token": (prev_tok + st_text.strip()) or st_text.strip(),
                                         "digits": st_text.strip(), "after": prev_tok[-1:]})
                parts.append(st_text)
            prev_x1 = x1
            for s in spans:
                n = len(s["text"].strip())
                chars += n
                size = max(size, s["size"])
                if s["flags"] & 16 or BOLD_FONT.search(s["font"]):
                    bold_chars += n
                if span_is_math(s, body_font):
                    math_chars += n
        first = g[0][4][0]
        rows.append(Row(
            x0=min(i[0] for i in g), y0=min(i[1] for i in g), x1=max(i[2] for i in g), y1=max(i[3] for i in g),
            text=re.sub(r"\s+", " ", "".join(parts)).strip(), size=size,
            bold_start=bool(first["flags"] & 16 or BOLD_FONT.search(first["font"]) or SMALLCAPS_FONT.search(first["font"])),
            bold_chars=bold_chars, math_chars=math_chars, chars=chars, suspects=suspects,
        ))
    return [r for r in rows if r.text]


@dataclass
class DocStats:
    body_size: float
    body_font: str
    left: float
    right: float
    height: float

    @property
    def col_width(self) -> float:
        return self.right - self.left


def doc_stats(doc: fitz.Document) -> DocStats:
    sizes, fonts = collections.Counter(), collections.Counter()
    for page in doc:
        for b in page.get_text("dict")["blocks"]:
            for l in b.get("lines", []):
                for s in l["spans"]:
                    n = len(s["text"].strip())
                    sizes[round(s["size"], 1)] += n
                    fonts[s["font"]] += n
    body_size = sizes.most_common(1)[0][0]
    body_font = fonts.most_common(1)[0][0]
    xs0, xs1 = [], []
    for page in doc:
        for b in page.get_text("dict")["blocks"]:
            for l in b.get("lines", []):
                if l["spans"] and abs(l["spans"][0]["size"] - body_size) < 0.6 and l["bbox"][2] - l["bbox"][0] > 200:
                    xs0.append(l["bbox"][0])
                    xs1.append(l["bbox"][2])
    xs0.sort()
    xs1.sort()
    left = xs0[len(xs0) // 20] if xs0 else 72
    right = xs1[len(xs1) * 19 // 20] if xs1 else doc[0].rect.width - 72
    return DocStats(body_size, body_font, left, right, doc[0].rect.height)


def margin_key(text: str) -> str:
    return re.sub(r"\d+", "#", text.strip().lower())


def page_number_offset(doc: fitz.Document) -> int | None:
    """The printed page number minus the page index, if one value holds on at
    least half the pages. Candidates are digit-only lines in the bottom 15% or
    top 10% of the page."""
    diffs = collections.Counter()
    for pno, page in enumerate(doc, start=1):
        seen = set()
        h = page.rect.height
        for b in page.get_text("dict")["blocks"]:
            for l in b.get("lines", []):
                t = "".join(s["text"] for s in l["spans"]).strip()
                if re.fullmatch(r"\d{1,3}", t) and (l["bbox"][1] > 0.85 * h or l["bbox"][3] < 0.10 * h):
                    seen.add(int(t) - pno)
        diffs.update(seen)
    if not diffs:
        return None
    offset, n = diffs.most_common(1)[0]
    return offset if n >= 0.5 * len(doc) else None


def is_page_number(line: dict, pno: int, offset: int | None, page_rect: fitz.Rect) -> bool:
    """A digit-only line whose value is this page's number, centred near the
    foot of the page or anywhere in the top margin."""
    t = "".join(s["text"] for s in line["spans"]).strip()
    if offset is None or not re.fullmatch(r"\d{1,3}", t) or int(t) != pno + offset:
        return False
    x0, y0, x1, y1 = line["bbox"]
    centred = abs((x0 + x1) / 2 - page_rect.width / 2) < 40
    return (y0 > 0.85 * page_rect.height and centred) or y1 < 0.10 * page_rect.height


def running_heads(doc: fitz.Document, st: DocStats) -> set[str]:
    """Texts that sit in the top or bottom margin on at least 3 pages."""
    seen = collections.defaultdict(set)
    for pno, page in enumerate(doc):
        for b in page.get_text("dict")["blocks"]:
            for l in b.get("lines", []):
                y0, y1 = l["bbox"][1], l["bbox"][3]
                if y1 < 0.08 * st.height or y0 > 0.92 * st.height:
                    t = "".join(s["text"] for s in l["spans"])
                    if t.strip():
                        seen[margin_key(t)].add(pno)
    return {k for k, pages in seen.items() if len(pages) >= 3}


# ------------------------------------------------------------ classification


NUMERIC_WORD = re.compile(r"^[(\[]?[-−+±]?\d[\d.,/%×·±]*[)\]%,∗*]?$|^[✓✗✔✘—–-]$|^[-–]/")


def annotate_cells(blocks: list[Block], words: list[tuple]) -> None:
    """Count gap-separated cells in each row from word positions. Table rows
    have gaps wider than the font size between cells; prose rows don't. This
    is structural, so it works whether or not a caption was found."""
    for b in blocks:
        for r in b.rows:
            ws = sorted((w for w in words
                         if r.x0 - 1 <= (w[0] + w[2]) / 2 <= r.x1 + 1 and r.y0 - 1 <= (w[1] + w[3]) / 2 <= r.y1 + 1),
                        key=lambda w: w[0])
            if ws:
                r.cells = 1 + sum(1 for a, c in zip(ws, ws[1:]) if c[0] - a[2] > r.size)
                r.numeric = sum(1 for w in ws if NUMERIC_WORD.match(w[4])) / len(ws)


def is_table_row(r: Row) -> bool:
    return r.cells >= 3 or (r.cells >= 2 and r.numeric > 0)


def is_fragment(b: Block) -> bool:
    """Every row is at most 6 words: headers, group labels, a column of names."""
    return all(len(r.text.split()) <= 6 for r in b.rows)


def is_tableish(b: Block) -> bool:
    t = sum(is_table_row(r) for r in b.rows)
    return t >= max(1, 0.5 * len(b.rows)) or (t >= 1 and is_fragment(b))


def is_prose(b: Block, st: DocStats) -> bool:
    wide = sum(1 for r in b.rows if r.x1 - r.x0 >= 0.55 * st.col_width)
    return b.n_words >= 12 and wide >= 2 and b.math_ratio < 0.3 and not is_tableish(b)


def heading_of(b: Block, st: DocStats) -> tuple[str, str] | None:
    """(number, title) if the block is a section heading."""
    if len(b.rows) > 2 or not b.rows[0].bold_start or b.size < 0.85 * st.body_size:
        return None
    text = " ".join(r.text for r in b.rows).strip()
    if len(text) > 120:
        return None
    if m := NUM_HEAD.match(text):
        return m.group(1), m.group(2).strip()
    if UNNUM_HEAD.match(text):
        return "", text
    return None


FOOTNOTE_MARK = re.compile(r"^(\d{1,2}|[∗*†‡§¶])\S")


def is_footnote(b: Block, st: DocStats, prose_bottom: float) -> bool:
    """Small text below the last paragraph that starts with a footnote marker.
    A small-font table at the foot of a page is not a footnote."""
    return (b.size <= st.body_size - 0.6 and b.y0 > 0.55 * st.height
            and b.y0 >= prose_bottom - 2 and len(b.rows[0].text) > 3
            and bool(FOOTNOTE_MARK.match(b.rows[0].text)) and not is_tableish(b))


def is_mathish(b: Block, st: DocStats) -> bool:
    text = b.raw_text.strip()
    if EQNUM.fullmatch(text):
        return True
    if b.kind or is_prose(b, st):
        return False
    if b.math_ratio >= 0.35 and b.n_words < 40:
        return True
    centered = b.x0 > st.left + 25
    return centered and b.n_words <= 25 and bool(MATH_SYM.search(text))


def x_overlaps(b: Block, lo: float, hi: float) -> bool:
    return min(b.x1, hi) - max(b.x0, lo) > 0


def caption_region(cap: Block, blocks: list[Block], kind: str, st: DocStats) -> tuple[list[Block], str]:
    """Blocks that belong to a table or figure, found by walking away from the caption.

    A narrow caption (a float beside another float) only claims blocks within
    its own width. The walk stops at a heading, another caption, a footnote or
    a block another float already claimed. A table walk takes table-shaped
    blocks and short-row blocks (headers, group labels, columns of names),
    stops at prose or a gap over 25pt, then trims trailing short-row blocks.
    It goes in whichever direction yields more table rows. A figure walk takes
    anything that isn't prose. Tables are claimed before figures and a walk
    stops at a claimed block, so a captioned table next to a figure is never
    dropped as figure text."""
    narrow = (cap.x1 - cap.x0) < 0.7 * st.col_width
    lo, hi = (cap.x0 - 15, cap.x1 + 15) if narrow else (st.left - 5, st.right + 5)
    near = [b for b in blocks if b is not cap and b.kind != "dropped" and x_overlaps(b, lo, hi)]
    below = sorted((b for b in near if b.y0 >= cap.y1 - 2), key=lambda b: b.y0)
    above = sorted((b for b in near if b.y1 <= cap.y0 + 2), key=lambda b: -b.y1)

    def walk(seq: list[Block], down: bool) -> list[Block]:
        got, edge = [], cap.y1 if down else cap.y0
        for i, b in enumerate(seq):
            if b.kind or b.extra.get("heading") or b.extra.get("caption") or b.subtype == "footnote":
                break
            gap = b.y0 - edge if down else edge - b.y1
            if kind == "Table":
                tab = is_tableish(b)
                limit = 40 if not got else (25 if tab else 12)  # loose labels must sit tight against the table
                if gap > limit or is_prose(b, st) or not (tab or is_fragment(b)):
                    break
            elif is_prose(b, st):
                break
            got.append(b)
            edge = max(edge, b.y1) if down else min(edge, b.y0)
        if kind == "Table":
            while got and not is_tableish(got[-1]):
                got.pop()
        return got

    down, up = walk(below, True), walk(above, False)
    if kind == "Table":
        score = lambda bs: sum(is_table_row(r) for b in bs for r in b.rows)
        best = max((down, "below"), (up, "above"), key=lambda x: (score(x[0]), x[1] == "below"))
        return best if score(best[0]) else ([], "")
    return (up, "above") if up else (down, "below")


def table_clusters(blocks: list[Block]) -> list[list[Block]]:
    """Runs of unclaimed table-shaped blocks, found without any caption: at
    least 3 table rows, mostly numbers, little maths."""
    free = sorted((b for b in blocks if not b.kind and not b.extra.get("heading")
                   and not b.extra.get("caption") and b.subtype != "footnote"), key=lambda b: b.y0)
    runs, cur = [], []
    for b in free:
        ok = is_tableish(b) or is_fragment(b)
        if ok and (not cur or b.y0 - max(x.y1 for x in cur) <= 25):
            cur.append(b)
            continue
        if cur:
            runs.append(cur)
        cur = [b] if ok else []
    if cur:
        runs.append(cur)
    out = []
    for run in runs:
        while run and not is_tableish(run[-1]):
            run = run[:-1]
        if not run:
            continue
        rows = [r for b in run for r in b.rows]
        words = " ".join(r.text for r in rows).split()
        letters = sum(1 for w in words if len(w) == 1 and w.isalpha()) / max(1, len(words))
        wide_rows = sum(1 for r in rows if r.cells >= 5)
        enough = sum(is_table_row(r) for r in rows) >= 3 or wide_rows >= 2  # e.g. a header plus a totals row
        if (enough and sum(r.numeric for r in rows) / len(rows) >= 0.25
                and statistics.mean(b.math_ratio for b in run) < 0.3 and letters < 0.25):
            out.append(run)  # spaced-out single letters are figure text, not a table
    return out


NUMERIC_CELL_WORD = re.compile(NUMERIC_WORD.pattern + r"|^[·×±]$")


def column_model(frag_rows: list[list[tuple]]) -> list[list[float]]:
    """Column x-ranges taken from the header.

    The header is every row above the first row with a numeric cell (or just
    the first row). Its leaf cells are those that don't overlap two or more
    cells of a later header row ("BLEU" over "EN-DE"/"EN-FR" is not a column;
    it is narrower than the pair, so overlap is the test, not containment).
    Overlapping leaves (labels stacked on two lines) merge into one column.
    Data cells lying wholly left or right of every header column (an
    unlabelled name column) add columns of their own."""
    def numeric(text: str) -> bool:
        return all(NUMERIC_CELL_WORD.match(w) for w in text.split())

    n_hdr = next((i for i, frs in enumerate(frag_rows) if any(numeric(t) for _, _, t in frs)), len(frag_rows))
    hdr = frag_rows[:max(1, n_hdr)]
    leaves = []
    for i, frs in enumerate(hdr):
        others = [o for j, o in enumerate(hdr) if j != i]
        for x0, x1, text in frs:
            # A cell overlapping two cells of any other header row spans columns:
            # a group header above them, or a group label below the header row.
            if all(sum(1 for g in o if min(x1, g[1]) - max(x0, g[0]) > 0) < 2 for o in others):
                leaves.append((x0, x1, i, text))
    cols: list[list] = []  # [x0, x1, label]; stacked labels are joined top to bottom
    parts: list[list] = []
    for x0, x1, i, text in sorted(leaves):
        if cols and x0 <= cols[-1][1]:
            cols[-1][1] = max(cols[-1][1], x1)
            parts[-1].append((i, text))
        else:
            cols.append([x0, x1, ""])
            parts.append([(i, text)])
    for col, p in zip(cols, parts):
        col[2] = " ".join(t for _, t in sorted(p))
    if not cols:
        return cols
    outside = sorted([x0, x1] for frs in frag_rows[len(hdr):] for x0, x1, _ in frs
                     if x1 < cols[0][0] - 2 or x0 > cols[-1][1] + 2)
    extra: list[list] = []
    for x0, x1 in outside:
        if extra and x0 <= extra[-1][1]:
            extra[-1][1] = max(extra[-1][1], x1)
        else:
            extra.append([x0, x1, ""])
    cols = sorted(cols + extra, key=lambda c: c[0])

    # The header can under-count: two sub-tables under one title, or numbers as
    # column headers. Split a column when its data cells form two or more
    # separate x-clusters, each seen in at least two rows. A cell bridging
    # clusters merges them, so a name+architecture column stays one column.
    bounds = [(a[1] + b[0]) / 2 for a, b in zip(cols, cols[1:])]
    split: list[list[float]] = []
    for i, col in enumerate(cols):
        frags = sorted((x0, x1, r) for r, frs in enumerate(frag_rows[len(hdr):]) for x0, x1, _ in frs
                       if sum(1 for b in bounds if (x0 + x1) / 2 > b) == i)
        clusters: list[list] = []
        for x0, x1, r in frags:
            if clusters and x0 <= clusters[-1][1]:
                clusters[-1][1] = max(clusters[-1][1], x1)
                clusters[-1][2].add(r)
            else:
                clusters.append([x0, x1, {r}])
        if len(clusters) >= 2 and all(len(c[2]) >= 2 for c in clusters):
            split += [[c[0], c[1], col[2]] for c in clusters]
        else:
            split.append(col)
    return split


def table_rows(page: fitz.Page, region: fitz.Rect, exclude: list[fitz.Rect], info: dict | None = None) -> list[list[str]]:
    """Rebuild rows from words: cluster words into rows by vertical centre,
    split each row into cells at wide gaps, then put each cell in the column
    (from the header's x-positions) whose slot holds its centre. A missing
    value leaves an empty cell instead of shifting the rest of the row left.
    A cell overlapping two or more columns (a merged cell or a group header)
    goes into the first of them as "value [spans: A, B]", using the columns'
    header labels. With fewer than two columns, rows are returned unaligned
    as before. `info` receives: aligned, cols, collisions (two cells in one
    slot) and spanning (cells marked as spanning)."""
    words = []
    for x0, y0, x1, y1, t, *_ in page.get_text("words"):
        c = fitz.Point((x0 + x1) / 2, (y0 + y1) / 2)
        if c in region and not any(c in r for r in exclude):
            words.append((x0, y0, x1, y1, normalize(t)))
    words.sort(key=lambda w: ((w[1] + w[3]) / 2, w[0]))
    rows: list[dict] = []
    for w in words:
        yc, h = (w[1] + w[3]) / 2, w[3] - w[1]
        if rows and abs(yc - rows[-1]["yc"]) <= 0.45 * max(h, rows[-1]["h"]):
            r = rows[-1]
            r["words"].append(w)
            r["yc"] = sum((x[1] + x[3]) / 2 for x in r["words"]) / len(r["words"])
        else:
            rows.append({"yc": yc, "h": h, "words": [w]})
    frag_rows = []
    for r in rows:
        ws = sorted(r["words"], key=lambda w: w[0])
        cells = [[ws[0]]]
        for prev, w in zip(ws, ws[1:]):
            if w[0] - prev[2] > max(6.0, 0.8 * (w[3] - w[1])):
                cells.append([w])
            else:
                cells[-1].append(w)
        frag_rows.append([(c[0][0], c[-1][2], " ".join(x[4] for x in c)) for c in cells])

    cols = column_model(frag_rows)
    stats = {"aligned": len(cols) >= 2, "cols": len(cols), "collisions": 0, "spanning": 0}
    if info is not None:
        info.update(stats)
    if len(cols) < 2:
        return [[t for _, _, t in frs] for frs in frag_rows]
    bounds = [(a[1] + b[0]) / 2 for a, b in zip(cols, cols[1:])]
    out = []
    for frs in frag_rows:
        row = [""] * len(cols)
        for x0, x1, t in frs:
            over = [j for j, c in enumerate(cols) if min(x1, c[1]) - max(x0, c[0]) >= 3]
            if len(over) >= 2:
                # A merged cell: write it into the first column it overlaps and
                # name every column it covers, e.g. "3.3 · 1018 [spans: EN-DE, EN-FR]".
                i = over[0]
                t = f"{t} [spans: {', '.join(cols[j][2] or f'column {j + 1}' for j in over)}]"
                stats["spanning"] += 1
            else:
                i = sum(1 for b in bounds if (x0 + x1) / 2 > b)
            if row[i]:
                stats["collisions"] += 1
            row[i] = (row[i] + " " + t).strip()
        out.append(row)
    if info is not None:
        info.update(stats)
    return out


# ------------------------------------------------------------------- parsing


@dataclass
class Element:
    id: str
    paper_id: str
    page: int
    bbox: list[float]
    type: str  # heading, body, caption, table, equation, bibliography, dropped
    text: str
    subtype: str = ""
    section: str = ""
    section_path: list[str] = field(default_factory=list)
    extra: dict = field(default_factory=dict)


GLYPH_LOSS = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f-�]")
POWER_OF_TEN = re.compile(r"\b\d+(?:\.\d+)?\s*[·×]\s*10\d{1,3}\b")


def suspects_for(rows: list[Row], text: str, more: list[dict] | None = None) -> list[dict]:
    """Why numbers in this text may be wrong. Nothing is repaired: each entry
    has a reason and, where there is one, the exact token as it appears in the
    text, so a number check can treat it as low confidence."""
    out, seen = [], set()

    def add(reason: str, token: str):
        if (reason, token) not in seen:
            seen.add((reason, token))
            out.append({"reason": reason, "token": token})

    for s in [x for r in rows for x in r.suspects] + (more or []):
        add(s["reason"], s["token"])
    for m in POWER_OF_TEN.finditer(text):
        add("looks like a power of ten with its exponent flattened", m.group(0))
    if GLYPH_LOSS.search(text):
        add("control or private-use glyphs where brackets or braces were lost", "")
    return out


def join_rows(texts: list[str], vocab: set[str]) -> str:
    """Join visual rows. A trailing hyphen is dropped only when the joined word
    appears unhyphenated elsewhere in the paper; otherwise it is kept."""
    out = ""
    for t in texts:
        if not out:
            out = t
            continue
        m = re.search(r"([A-Za-z]+)-$", out)
        n = re.match(r"([a-z]+)", t)
        if m and n:
            joined = (m.group(1) + n.group(1)).lower()
            out = out[:-1] + t if joined in vocab else out + t
        else:
            out = out + " " + t
    return out


def parse_paper(path: Path, paper_id: str) -> tuple[list[Element], dict]:
    doc = fitz.open(path)
    st = doc_stats(doc)
    heads = running_heads(doc, st)
    pn_offset = page_number_offset(doc)
    stats = collections.Counter()

    pages: list[tuple[fitz.Page, list[Block], list[fitz.Rect], list[Block]]] = []
    for pno, page in enumerate(doc, start=1):
        d = page.get_text("dict", sort=True)
        blocks, images, dropped = [], [], []
        for b in d["blocks"]:
            if b["type"] == 1:
                images.append(fitz.Rect(b["bbox"]))
                continue
            lines = [l for l in b["lines"] if "".join(s["text"] for s in l["spans"]).strip()]
            keep = []
            for l in lines:
                t = "".join(s["text"] for s in l["spans"])
                y0, y1 = l["bbox"][1], l["bbox"][3]
                in_margin = y1 < 0.08 * st.height or y0 > 0.92 * st.height
                if abs(l["dir"][0] - 1) > 1e-3:
                    dropped.append(Block(pno, rows_from_lines([l], st.body_font), subtype="rotated_text"))
                elif is_page_number(l, pno, pn_offset, page.rect):
                    dropped.append(Block(pno, rows_from_lines([l], st.body_font), subtype="page_number"))
                elif in_margin and (margin_key(t) in heads or (y0 > 0.92 * st.height and t.strip().isdigit())):
                    dropped.append(Block(pno, rows_from_lines([l], st.body_font),
                                         subtype="page_number" if t.strip().isdigit() else "running_head"))
                else:
                    keep.append(l)
            rows = rows_from_lines(keep, st.body_font)
            if rows:
                blocks.append(Block(pno, rows))
        pages.append((page, blocks, images, dropped))

    vocab = set()
    for _, blocks, _, _ in pages:
        for b in blocks:
            vocab.update(w.lower() for w in re.findall(r"[A-Za-z]{3,}", b.raw_text))

    elements: list[Element] = []

    def emit(b: Block, etype: str, text: str, subtype: str = "", extra: dict | None = None, bbox=None):
        elements.append(Element(
            id="", paper_id=paper_id, page=b.page, bbox=bbox or b.bbox, type=etype,
            text=text, subtype=subtype, extra=extra or {}))
        stats[etype if etype != "dropped" else f"dropped:{subtype}"] += 1

    for page, blocks, images, dropped in pages:
        page_start = len(elements)
        for b in dropped:
            emit(b, "dropped", b.raw_text, b.subtype)

        # Text inside raster images is figure text.
        for b in blocks:
            c = fitz.Point((b.x0 + b.x1) / 2, b.yc)
            if any(c in r for r in images):
                b.kind, b.subtype = "dropped", "image_text"

        annotate_cells(blocks, [(x0, y0, x1, y1, normalize(t)) for x0, y0, x1, y1, t, *_ in page.get_text("words")])
        prose_bottom = max((b.y1 for b in blocks if not b.kind and is_prose(b, st)), default=0)
        for b in blocks:
            if b.kind:
                continue
            if h := heading_of(b, st):
                b.extra["heading"] = h
            elif CAPTION.match(b.raw_text):
                b.extra["caption"] = CAPTION.match(b.raw_text).groups()
            elif is_footnote(b, st, prose_bottom):
                b.subtype = "footnote"

        # A raised number that matches a footnote on this page is a footnote
        # marker glued to its word ("checkpoints6"), not a flattened exponent.
        # Footnote numbers come straight from small rows in the lower half of the
        # page, because multi-line footnotes don't pass is_footnote.
        notes = {m.group(1) for b in blocks for r in b.rows
                 if r.size <= st.body_size - 0.6 and r.y0 > 0.5 * st.height
                 for m in [FOOTNOTE_MARK.match(r.text)] if m and m.group(1).isdigit()}
        for b in blocks:
            for r in b.rows:
                for s in r.suspects:
                    if (s["reason"].startswith("superscript") and s.get("digits") in notes
                            and not (s.get("after") and (s["after"].isdigit() or s["after"] in "−-+^·×"))):
                        s["reason"] = "footnote marker glued to the preceding word"

        def region_rect(bs: list[Block]) -> fitz.Rect:
            return fitz.Rect(min(b.x0 for b in bs) - 1, min(b.y0 for b in bs) - 1,
                             max(b.x1 for b in bs) + 1, max(b.y1 for b in bs) + 1)

        # Tables first, so a figure's region can never swallow a table beside it;
        # among tables, narrow (side-by-side) captions first, so a full-width
        # neighbour can't walk into their rows.
        tables, lone = [], []
        caps = sorted((b for b in blocks if b.extra.get("caption")),
                      key=lambda b: (b.extra["caption"][0] != "Table", (b.x1 - b.x0) >= 0.7 * st.col_width, b.y0))
        for cap in caps:
            kind, num = cap.extra["caption"]
            kind = "Table" if kind == "Table" else "Figure"
            region_blocks, side = caption_region(cap, blocks, kind, st)
            cap.kind = "caption"
            if kind == "Table":
                if region_blocks:
                    rect = region_rect(region_blocks)
                    info: dict = {}
                    rows = table_rows(page, rect, [fitz.Rect(cap.x0, cap.y0, cap.x1, cap.y1)], info)
                    for rb in region_blocks:
                        rb.kind = "table_part"
                    cap.kind = "table_caption"
                    tables.append((cap, cap, rect, rows, num, side, "caption", region_blocks, info))
                else:
                    lone.append(cap)
            else:
                for rb in region_blocks:
                    rb.kind, rb.subtype = "dropped", "figure_text"

        # Table-shaped runs nobody claimed, found without a caption. Attach each
        # to a caption-less "Table N" within 80pt if there is one.
        for run in table_clusters(blocks):
            rect = region_rect(run)
            near = [c for c in lone if x_overlaps(c, rect.x0, rect.x1)
                    and (0 <= rect.y0 - c.y1 <= 80 or 0 <= c.y0 - rect.y1 <= 80)]
            cap = min(near, key=lambda c: min(abs(rect.y0 - c.y1), abs(c.y0 - rect.y1)), default=None)
            exclude = [fitz.Rect(cap.x0, cap.y0, cap.x1, cap.y1)] if cap else []
            info = {}
            rows = table_rows(page, rect, exclude, info)
            for rb in run:
                rb.kind = "table_part"
            if cap:
                lone.remove(cap)
                cap.kind = "table_caption"
                tables.append((cap, cap, rect, rows, cap.extra["caption"][1],
                               "below" if rect.y0 >= cap.y1 else "above", "cluster", run, info))
            else:
                tables.append((run[0], None, rect, rows, None, "", "cluster", run, info))

        cap_text = {id(c): join_rows([r.text for r in c.rows], vocab) for c in blocks if c.extra.get("caption")}
        # Tables are emitted at their place in reading order (not ahead of the
        # page), so a table below a heading gets that heading's section.
        pending = sorted(tables, key=lambda t: min(t[2].y0, t[1].y0 if t[1] else t[2].y0))

        def emit_tables_before(y: float):
            while pending and min(pending[0][2].y0, pending[0][1].y0 if pending[0][1] else pending[0][2].y0) <= y:
                anchor, cap, rect, rows, num, side, found_by, parts, col_info = pending.pop(0)
                head = cap_text[id(cap)] if cap else f"Uncaptioned table (page {anchor.page})"
                text = head + "\n" + "\n".join(" | ".join(r) for r in rows)
                box = rect | fitz.Rect(cap.x0, cap.y0, cap.x1, cap.y1) if cap else rect
                extra = {"table": num, "caption_side": side, "found_by": found_by,
                         "rows": len(rows), "cols": max((len(r) for r in rows), default=0),
                         "header": " | ".join(rows[0]) if rows else "", "columns": col_info}
                if sus := suspects_for([r for b in parts + ([cap] if cap else []) for r in b.rows], text):
                    extra["suspect_numbers"] = sus
                emit(anchor, "table", text, extra=extra, bbox=[round(v, 1) for v in (box.x0, box.y0, box.x1, box.y1)])

        # Remaining blocks in reading order, merging adjacent maths into one equation.
        order = sorted((b for b in blocks if b.kind not in ("table_part", "table_caption")), key=lambda b: (b.y0, b.x0))
        eq_group: list[Block] = []

        def flush_eq():
            if not eq_group:
                return
            rows = sorted((r for b in eq_group for r in b.rows), key=lambda r: (round((r.y0 + r.y1) / 8), r.x0))
            number = ""
            parts = []
            for r in rows:
                if EQNUM.fullmatch(r.text.strip()):
                    number = r.text.strip()
                else:
                    parts.append(r.text)
            text = " ".join(parts) + (f" {number}" if number else "")
            box = [min(b.x0 for b in eq_group), min(b.y0 for b in eq_group), max(b.x1 for b in eq_group), max(b.y1 for b in eq_group)]
            more = []
            if len(eq_group) > 1:
                more.append({"reason": f"equation assembled from {len(eq_group)} text blocks; fractions, "
                                       "sub/superscripts and layout may be lost", "token": ""})
            if not " ".join(parts).strip():
                more.append({"reason": "equation text missing; its content is probably in nearby body text", "token": ""})
            extra = {"number": number}
            if sus := suspects_for([r for b in eq_group for r in b.rows], text, more):
                extra["suspect_numbers"] = sus
            emit(eq_group[0], "equation", text, extra=extra, bbox=[round(v, 1) for v in box])
            eq_group.clear()

        for b in order:
            if pending and b.kind != "dropped" and min(pending[0][2].y0, pending[0][1].y0 if pending[0][1] else 1e9) <= b.y0:
                flush_eq()
                emit_tables_before(b.y0)
            if b.kind == "dropped":
                flush_eq()
                emit(b, "dropped", b.raw_text, b.subtype)
                continue
            if b.kind == "caption":
                flush_eq()
                extra = {"label": " ".join(b.extra["caption"])}
                if sus := suspects_for(b.rows, cap_text[id(b)]):
                    extra["suspect_numbers"] = sus
                emit(b, "caption", cap_text[id(b)], extra=extra)
                continue
            if h := b.extra.get("heading"):
                flush_eq()
                emit(b, "heading", " ".join(x for x in h if x), extra={"number": h[0], "title": h[1]})
                continue
            if b.subtype != "footnote" and is_mathish(b, st):
                if eq_group and b.y0 - max(x.y1 for x in eq_group) > 18:
                    flush_eq()
                eq_group.append(b)
                continue
            flush_eq()
            text = join_rows([r.text for r in b.rows], vocab)
            sus = suspects_for(b.rows, text)
            emit(b, "body", text, subtype=b.subtype, extra={"suspect_numbers": sus} if sus else None)
        flush_eq()
        emit_tables_before(float("inf"))
        mark_equation_neighbours([e for e in elements[page_start:] if e.type in ("equation", "body")])

    assign_sections(elements)
    for i, e in enumerate(elements):
        e.id = f"{paper_id}:e{i:05d}"
    stats["pages"] = len(doc)
    stats["table_captions"] = sum(1 for e in elements if e.type in ("table", "caption") and
                                  (e.type == "table" or e.extra.get("label", "").startswith("Table")))
    return elements, {"paper_id": paper_id, "body_size": st.body_size, "body_font": st.body_font, **stats}


def mark_equation_neighbours(page_elements: list[Element]) -> None:
    """Pieces of an equation that ended up outside it. A tiny numeric body
    element within an equation's band (½'s "2") or another equation element
    overlapping it is a stray piece. Body text overlapping an equation that
    came out empty probably holds its content, flattened."""
    eqs = [e for e in page_elements if e.type == "equation"]

    def mark(e: Element, reason: str):
        sus = e.extra.setdefault("suspect_numbers", [])
        if not any(s["reason"] == reason for s in sus):
            sus.append({"reason": reason, "token": ""})

    for eq in eqs:
        lo, hi = eq.bbox[1] - 15, eq.bbox[3] + 15
        empty = not re.sub(r"\(\d+[a-z]?\)", "", eq.text).strip()
        for e in page_elements:
            if e is eq or e.bbox[3] < lo or e.bbox[1] > hi:
                continue
            label = f"equation {eq.extra.get('number') or ''}".strip()
            if e.type == "equation":
                mark(e, f"part of an equation split into several pieces (near {label})")
                mark(eq, "part of an equation split into several pieces")
            elif empty:
                mark(e, f"probably holds the flattened content of {label}, which came out empty")
            elif len(e.text.split()) <= 3 and re.search(r"\d", e.text):
                mark(e, f"stray piece of {label}")
                mark(eq, "a piece of this equation was parsed as separate text")


def assign_sections(elements: list[Element]) -> None:
    """Give every element the heading path it falls under, and mark body text
    after References (until the next heading) as bibliography."""
    stack: list[tuple[int, str]] = []
    in_bib = False
    for e in elements:
        if e.type == "heading":
            num = e.extra["number"]
            depth = num.count(".") + 1 if num else 1
            if not num:
                stack = []
            while stack and stack[-1][0] >= depth:
                stack.pop()
            stack.append((depth, e.text))
            in_bib = bool(re.match(r"^(References|Bibliography)$", e.extra["title"]))
        e.section_path = [s for _, s in stack] or ["(front matter)"]
        e.section = e.section_path[-1]
        if in_bib and e.type == "body":
            e.type = "bibliography"


# ------------------------------------------------------------------ chunking


ABBREV = re.compile(r"(?:\b(?:et al|e\.g|i\.e|cf|vs|Fig|Figs|Eq|Eqs|Sec|Secs|Tab|App|resp|approx|No|Ref|Refs|Dr|Mr|Ms|St)|\b[A-Z])\.$")
SENT_END = re.compile(r"(?<=[.!?])\s+(?=[\"'(\[]?[A-Z0-9])")
NUMERICISH = re.compile(r"[\d·×^±%=<>≤≥+−]")


def sentences(text: str) -> list[str]:
    """Split at sentence ends, but not after common abbreviations or initials.
    A decimal point is never followed by a space, so numbers can't be split."""
    out, start = [], 0
    for m in SENT_END.finditer(text):
        head = text[start:m.start()]
        if ABBREV.search(head):
            continue
        out.append(head.strip())
        start = m.end()
    tail = text[start:].strip()
    if tail:
        out.append(tail)
    return [s for s in out if s]


def split_long(sentence: str, size: int) -> list[str]:
    """Cut a sentence longer than `size` tokens at spaces with no number,
    operator or unit next to them."""
    words = sentence.split(" ")
    pieces, cur = [], []
    for i, w in enumerate(words):
        cur.append(w)
        nxt = words[i + 1] if i + 1 < len(words) else ""
        safe = nxt and not NUMERICISH.search(w) and not NUMERICISH.search(nxt)
        if safe and count_tokens(" ".join(cur)) >= size * 0.9:
            pieces.append(" ".join(cur))
            cur = []
    if cur:
        pieces.append(" ".join(cur))
    return pieces


@dataclass
class Unit:
    text: str
    page: int
    element: str
    bbox: list[float]
    tokens: int = 0

    def __post_init__(self):
        self.tokens = count_tokens(self.text)


def pack(units: list[Unit], size: int, overlap: int) -> list[list[Unit]]:
    chunks, cur, cur_tok = [], [], 0
    for u in units:
        if cur and cur_tok + u.tokens + 1 > size:
            chunks.append(cur)
            tail, tail_tok = [], 0
            for prev in reversed(cur):
                if tail_tok + prev.tokens > overlap:
                    break
                tail.insert(0, prev)
                tail_tok += prev.tokens
            cur, cur_tok = list(tail), tail_tok
        cur.append(u)
        cur_tok += u.tokens + 1
    if cur:
        chunks.append(cur)
    return chunks


def chunk_paper(elements: list[Element], title: str, size: int, overlap: int) -> list[dict]:
    chunks: list[dict] = []
    streams: dict[tuple, list[Unit]] = collections.OrderedDict()
    singles: list[tuple[int, dict]] = []  # (position, chunk) for tables, captions, equations

    for pos, e in enumerate(elements):
        if e.type in ("dropped", "heading"):
            continue
        key = (tuple(e.section_path), e.type, e.subtype)
        if e.type in ("body", "bibliography"):
            parts = [e.text] if e.type == "bibliography" else sentences(e.text)
            units = streams.setdefault(key, [])
            for s in parts:
                for piece in ([s] if count_tokens(s) <= size else split_long(s, size)):
                    units.append(Unit(piece, e.page, e.id, e.bbox))
        elif e.type == "equation":
            body_key = (tuple(e.section_path), "body", "")
            label = f"[equation {e.extra['number']}]" if e.extra.get("number") else "[equation]"
            streams.setdefault(body_key, []).append(Unit(label, e.page, e.id, e.bbox))
            singles.append((pos, make_chunk(e, title, e.text, [e])))
        elif e.type == "table":
            singles.extend((pos, c) for c in table_chunks(e, title, size))
        else:  # caption
            singles.append((pos, make_chunk(e, title, e.text, [e])))

    first_pos = {}
    for pos, e in enumerate(elements):
        first_pos.setdefault((tuple(e.section_path), e.type, e.subtype), pos)
    ordered = []
    for key, units in streams.items():
        for group in pack(units, size, overlap):
            ordered.append((first_pos.get(key, 0), {
                "type": key[1], "subtype": key[2],
                "section": key[0][-1], "section_path": list(key[0]),
                "page": group[0].page, "page_end": group[-1].page,
                "text": " ".join(u.text for u in group),
                "element_ids": list(dict.fromkeys(u.element for u in group)),
                "regions": unique_regions(group),
            }))
    ordered.extend(singles)
    ordered.sort(key=lambda pc: (pc[1]["page"], pc[0]))
    by_id = {e.id: e for e in elements}
    for i, (_, c) in enumerate(ordered):
        c.update({"id": f"{elements[0].paper_id}#{i:04d}", "paper_id": elements[0].paper_id, "paper_title": title,
                  "n_tokens": count_tokens(c["text"]), "setting": {"size": size, "overlap": overlap}})
        mark_chunk_suspects(c, by_id)
        chunks.append(c)
    return chunks


def mark_chunk_suspects(c: dict, by_id: dict[str, Element]) -> None:
    """Copy suspect-number entries from the chunk's elements, keeping only those
    whose token is in this chunk's text (or that have no token). Equation
    placeholders in body text don't carry the equation's entries, because the
    body chunk doesn't contain the equation's numbers."""
    if c["type"] in ("body", "bibliography"):
        sus = [s for eid in c["element_ids"] if by_id[eid].type != "equation"
               for s in by_id[eid].extra.get("suspect_numbers", [])]
    else:
        sus = list(c.get("extra", {}).get("suspect_numbers", []))
    seen, keep = set(), []
    for s in sus:
        key = (s["reason"], s["token"])
        if key not in seen and (not s["token"] or s["token"] in c["text"]):
            seen.add(key)
            keep.append(s)
    extra = dict(c.get("extra", {}))
    extra.pop("suspect_numbers", None)
    if keep:
        extra["suspect_numbers"] = keep
    if extra:
        c["extra"] = extra
    else:
        c.pop("extra", None)


def unique_regions(units: list[Unit]) -> list[dict]:
    seen, out = set(), []
    for u in units:
        if u.element not in seen:
            seen.add(u.element)
            out.append({"page": u.page, "bbox": u.bbox})
    return out


def make_chunk(e: Element, title: str, text: str, els: list[Element]) -> dict:
    return {"type": e.type, "subtype": e.subtype, "section": e.section, "section_path": e.section_path,
            "page": e.page, "page_end": e.page, "text": text, "element_ids": [x.id for x in els],
            "regions": [{"page": e.page, "bbox": e.bbox}], **({"extra": e.extra} if e.extra else {})}


def table_chunks(e: Element, title: str, size: int) -> list[dict]:
    """One chunk per table with its caption. If that exceeds twice the piece
    size, split by rows and repeat the caption and header in each part."""
    if count_tokens(e.text) <= 2 * size:
        return [make_chunk(e, title, e.text, [e])]
    caption, *rows = e.text.split("\n")
    header = rows[0] if rows else ""
    parts, cur = [], []
    budget = size - count_tokens(caption) - count_tokens(header) - 2
    for r in rows[1:]:
        if cur and count_tokens("\n".join(cur + [r])) > budget:
            parts.append(cur)
            cur = []
        cur.append(r)
    if cur:
        parts.append(cur)
    out = []
    for i, p in enumerate(parts, 1):
        c = make_chunk(e, title, f"{caption} (part {i} of {len(parts)})\n{header}\n" + "\n".join(p), [e])
        out.append(c)
    return out


# ---------------------------------------------------------------------- main


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--papers", default="data/papers", help="directory with manifest.json and the PDFs")
    ap.add_argument("--out", default="data/index")
    ap.add_argument("--size", type=int, default=512, help="max tokens per body/bibliography chunk")
    ap.add_argument("--overlap", type=int, default=64, help="max tokens carried into the next chunk")
    args = ap.parse_args()
    if args.overlap >= args.size:
        ap.error("--overlap must be smaller than --size")

    manifest = json.loads((Path(args.papers) / "manifest.json").read_text(encoding="utf-8"))["papers"]
    out = Path(args.out)
    setting_dir = out / f"s{args.size}-o{args.overlap}"
    setting_dir.mkdir(parents=True, exist_ok=True)

    all_elements, all_chunks, summary = [], [], []
    for p in manifest:
        elements, stats = parse_paper(Path(p["file"]), p["id"])
        chunks = chunk_paper(elements, p["title"], args.size, args.overlap)
        all_elements += elements
        all_chunks += chunks
        stats["chunks"] = collections.Counter(c["type"] for c in chunks)
        stats["headings"] = [e.text for e in elements if e.type == "heading"]
        summary.append(stats)

    with (out / "elements.jsonl").open("w", encoding="utf-8") as f:
        for e in all_elements:
            f.write(json.dumps(asdict(e), ensure_ascii=False) + "\n")
    with (setting_dir / "chunks.jsonl").open("w", encoding="utf-8") as f:
        for c in all_chunks:
            f.write(json.dumps(c, ensure_ascii=False) + "\n")
    (setting_dir / "stats.json").write_text(json.dumps(
        {"tokenizer": TOKENIZER, "size": args.size, "overlap": args.overlap, "papers": summary},
        indent=2, ensure_ascii=False, default=dict) + "\n", encoding="utf-8")

    print(f"tokenizer: {TOKENIZER}; setting s{args.size}-o{args.overlap}")
    for s in summary:
        types = ", ".join(f"{k} {v}" for k, v in sorted(s["chunks"].items()))
        drops = ", ".join(f"{k.split(':')[1]} {v}" for k, v in sorted(s.items()) if k.startswith("dropped:"))
        print(f"{s['paper_id']}: {s['pages']} pages, {len(s['headings'])} headings; chunks: {types}; dropped elements: {drops}")
    toks = [c["n_tokens"] for c in all_chunks if c["type"] == "body"]
    print(f"{len(all_chunks)} chunks -> {setting_dir / 'chunks.jsonl'}; body chunk tokens median {statistics.median(toks):.0f}, max {max(toks)}")
    print(f"{len(all_elements)} elements -> {out / 'elements.jsonl'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
