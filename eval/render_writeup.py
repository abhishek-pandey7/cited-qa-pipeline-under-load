"""Render the write-up to an A4 PDF with headless Chrome. No network.

    python -I eval/render_writeup.py docs/writeup.md writeup.pdf [--prose=9.8] [--table=7.2]

It handles the Markdown subset docs/writeup.md uses: # and ## headings,
paragraphs, "- " lists, | tables, **bold**, *italic* and `code`. Tables are
set smaller than the prose. "How I worked with the assistant" starts a new
page, so the pages before it hold everything up to "Your feedback on Vaani".
At the default sizes (9.8 pt prose, 7.2 pt tables) the draft of 2026-11-12
fits that in two pages with room for about 140 words of Vaani feedback; at
10.6 pt it needs three.
It writes the HTML next to the PDF, then prints the page count and the page
each heading starts on.
"""

from __future__ import annotations

import html
import os
import re
import subprocess
import sys
from pathlib import Path

NEW_PAGE = "How I worked with the assistant"
CHROME = [r"C:\Program Files\Google\Chrome\Application\chrome.exe",
          r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe",
          "/usr/bin/google-chrome", "/usr/bin/chromium"]

CSS = """
@page { size: A4; margin: 10mm 11mm; }
body { font-family: "Segoe UI", Arial, sans-serif; font-size: PROSEpt; line-height: 1.28; color: #000; margin: 0; }
h1 { font-size: 12pt; margin: 0 0 3pt; }
h2 { font-size: 9.4pt; margin: 6pt 0 1.5pt; }
h2.newpage { break-before: page; }
p { margin: 0 0 3pt; }
ul { margin: 0 0 3pt 12pt; padding: 0; }
li { margin: 0; }
table { border-collapse: collapse; font-size: TABLEpt; line-height: 1.18; margin: 1pt 0 4pt; width: 100%; }
th, td { border: 0.4pt solid #888; padding: 0.6pt 2.4pt; text-align: left; vertical-align: top; }
th { background: #eee; font-weight: 600; }
p.caption { font-size: 7.4pt; margin: 3pt 0 1pt; }
p.note { font-size: 6.6pt; line-height: 1.2; color: #222; }
code { font-family: Consolas, monospace; font-size: 0.95em; }
"""


def inline(s: str) -> str:
    s = html.escape(s, quote=False)
    s = re.sub(r"`([^`]+)`", r"<code>\1</code>", s)
    s = re.sub(r"\*\*(.+?)\*\*", r"<strong>\1</strong>", s)
    s = re.sub(r"(?<![\w*])\*(?!\s)(.+?)(?<!\s)\*(?![\w*])", r"<em>\1</em>", s)
    return s


def cells(line: str) -> list[str]:
    return [c.strip() for c in line.strip().strip("|").split("|")]


def to_html(md: str) -> str:
    out, lines, i = [], md.splitlines(), 0
    while i < len(lines):
        line = lines[i]
        if not line.strip():
            i += 1
        elif line.startswith("# "):
            out.append(f"<h1>{inline(line[2:])}</h1>")
            i += 1
        elif line.startswith("## "):
            title = line[3:]
            cls = ' class="newpage"' if title.startswith(NEW_PAGE) else ""
            out.append(f"<h2{cls}>{inline(title)}</h2>")
            i += 1
        elif line.startswith("|"):
            rows = []
            while i < len(lines) and lines[i].startswith("|"):
                rows.append(cells(lines[i]))
                i += 1
            head, body = rows[0], [r for r in rows[1:] if not all(re.fullmatch(r":?-+:?", c) for c in r)]
            out.append("<table><thead><tr>" + "".join(f"<th>{inline(c)}</th>" for c in head) + "</tr></thead><tbody>"
                       + "".join("<tr>" + "".join(f"<td>{inline(c)}</td>" for c in r) + "</tr>" for r in body)
                       + "</tbody></table>")
        elif line.startswith("- "):
            items = []
            while i < len(lines) and lines[i].startswith("- "):
                items.append(f"<li>{inline(lines[i][2:])}</li>")
                i += 1
            out.append("<ul>" + "".join(items) + "</ul>")
        else:
            para = []
            while i < len(lines) and lines[i].strip() and not lines[i].startswith(("#", "|", "- ")):
                para.append(lines[i])
                i += 1
            text = " ".join(para)
            cls = ""
            if text.startswith("**Table"):
                cls = ' class="caption"'
            elif text.startswith("*") and text.endswith("*") and not text.startswith("**"):
                cls = ' class="note"'
            out.append(f"<p{cls}>{inline(text)}</p>")
    return "\n".join(out)


def main() -> int:
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    opts = dict(a[2:].split("=", 1) for a in sys.argv[1:] if a.startswith("--"))
    src, pdf = Path(args[0]), Path(args[1]).resolve()
    md = src.read_text(encoding="utf-8")
    css = CSS.replace("PROSE", opts.get("prose", "9.8")).replace("TABLE", opts.get("table", "7.2"))
    page = f"<!doctype html><html><head><meta charset='utf-8'><title>{src.stem}</title><style>{css}</style></head><body>{to_html(md)}</body></html>"
    page_html = pdf.with_suffix(".html")
    page_html.write_text(page, encoding="utf-8")
    chrome = next((c for c in CHROME if os.path.exists(c)), None)
    if chrome is None:
        print("no Chrome or Edge found", file=sys.stderr)
        return 1
    subprocess.run([chrome, "--headless=new", "--disable-gpu", "--no-pdf-header-footer", "--print-to-pdf-no-header",
                    f"--print-to-pdf={pdf}", page_html.as_uri()], check=True, timeout=120,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    from pypdf import PdfReader
    pages = [p.extract_text() or "" for p in PdfReader(str(pdf)).pages]
    print(f"{pdf}: {len(pages)} A4 pages")
    for h in re.findall(r"^## (.+)$", md, flags=re.M):
        at = next((n + 1 for n, t in enumerate(pages) if h[:30] in " ".join(t.split())), None)
        print(f"  page {at}: {h}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
