"""Build the Google Drive submission folder, drive-submission/ (git-ignored).

    python -I eval/build_submission.py

It puts in the folder:
    writeup.pdf          rendered fresh from docs/writeup.md
    results.csv          a copy of data/results.csv, the brief's raw file
    the-relay-code.zip   the committed code at HEAD (git archive), raw runs included
    chat/                the Claude Code session's raw log, plus any
                         chat-*.txt saved with /export in the repo root
    README.txt           what is where

Run it again after the last commit and after /export, then upload the
folder to Google Drive. It warns when the working tree has changes the zip
won't include, and it refuses to finish if anything looks like a Groq key.
"""

from __future__ import annotations

import csv
import re
import shutil
import subprocess
import sys
import zipfile
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "drive-submission"
CHAT_LOGS = Path.home() / ".claude" / "projects" / "E--projects-the-relay"
SESSIONS = {
    "fef655f2-01cf-4edf-bdc8-ea7c33d66357.jsonl": "the session that built the system",
}
KEY = re.compile(rb"gsk_[A-Za-z0-9]{20,}")


def git(*args: str) -> str:
    return subprocess.run(["git", *args], cwd=ROOT, check=True, capture_output=True, text=True).stdout.strip()


def has_key(path: Path) -> bool:
    if path.suffix == ".zip":
        with zipfile.ZipFile(path) as z:
            return any(KEY.search(z.read(n)) for n in z.namelist() if not n.endswith("/"))
    return bool(KEY.search(path.read_bytes()))


def main() -> int:
    dirty = git("status", "--porcelain")
    if dirty:
        print("WARNING: uncommitted changes; the code zip holds HEAD only:\n" + dirty)
    OUT.mkdir(exist_ok=True)
    chat = OUT / "chat"
    chat.mkdir(exist_ok=True)
    for old in [OUT / "writeup.pdf", OUT / "writeup.html", OUT / "results.csv", OUT / "the-relay-code.zip",
                OUT / "README.txt", *chat.iterdir()]:
        old.unlink(missing_ok=True)

    subprocess.run([sys.executable, "-I", str(ROOT / "eval" / "render_writeup.py"),
                    str(ROOT / "docs" / "writeup.md"), str(OUT / "writeup.pdf")], cwd=ROOT, check=True)
    (OUT / "writeup.html").unlink(missing_ok=True)

    shutil.copy2(ROOT / "data" / "results.csv", OUT / "results.csv")
    with (OUT / "results.csv").open(encoding="utf-8", newline="") as f:
        rows = sum(1 for _ in csv.DictReader(f))

    commit = git("rev-parse", "--short", "HEAD")
    git("archive", "--format=zip", "--prefix=the-relay/", "-o", str(OUT / "the-relay-code.zip"), "HEAD")

    chats = []
    for name, what in SESSIONS.items():
        src = CHAT_LOGS / name
        if src.exists():
            shutil.copy2(src, chat / name)
            chats.append(f"  chat/{name}  raw log of {what}")
        else:
            print(f"WARNING: chat log not found: {src}")
    for exp in sorted(ROOT.glob("chat-*.txt")):
        shutil.copy2(exp, chat / exp.name)
        chats.append(f"  chat/{exp.name}  /export text of a session")

    (OUT / "README.txt").write_text("\n".join([
        "The Relay: submission",
        f"Built {datetime.now(timezone.utc):%Y-%m-%d %H:%M} UTC from commit {commit}.",
        "",
        "writeup.pdf         The write-up: pages 1-2 hold every required heading and table;",
        "                    \"How I worked with the assistant\" is on page 3.",
        f"results.csv         One row per request ({rows} rows): the real eval run, its stand-in",
        "                    replay, the 7 stand-in load scenarios and 7 real retrieval-off",
        "                    requests. Every table figure is computed from it.",
        "the-relay-code.zip  The code with all raw results. Start with README.md. Also:",
        "                      docs/tables.md            each table, with the rule for every cell",
        "                      eval/make_tables.py --all regenerates the tables from results.csv",
        "                      data/probe/probe.jsonl    the 92 real probe calls behind Table 1",
        "                      data/runs/                the eval run, the stand-in calibration",
        "                                                and every load run, with traces",
        "chat/               The conversation history with the assistant, unedited:",
        *chats,
        "",
        "The Groq API key is not included anywhere in this folder.",
        "",
    ]), encoding="utf-8")

    found = [p for p in OUT.rglob("*") if p.is_file() and has_key(p)]
    if found:
        print("STOP: something shaped like a Groq key is in: " + ", ".join(str(p) for p in found))
        return 1
    for p in sorted(OUT.rglob("*")):
        if p.is_file():
            print(f"{p.stat().st_size / 1048576:8.1f} MB  {p.relative_to(OUT)}")
    print(f"\n{OUT}: built from {commit}; no key found. Upload this folder to Google Drive.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
