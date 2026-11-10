"""Download the three library papers at pinned arXiv versions.

Writes each PDF to data/papers/<id>.pdf and records its URL, size and SHA-256
in data/papers/manifest.json. On a rerun, files whose hash already matches
the manifest are left alone, and a hash that has changed is an error.

    python -I ingest/fetch_papers.py            # download or verify
    python -I ingest/fetch_papers.py --verify   # verify only, no network
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
import time
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

PAPERS = [
    {"id": "1706.03762v7", "title": "Attention Is All You Need",
     "url": "https://arxiv.org/pdf/1706.03762v7"},
    {"id": "2410.00037v1", "title": "Moshi: a speech-text foundation model for real-time dialogue",
     "url": "https://arxiv.org/pdf/2410.00037v1"},
    {"id": "2507.07955v2", "title": "Dynamic Chunking for End-to-End Hierarchical Sequence Modeling",
     "url": "https://arxiv.org/pdf/2507.07955v2"},
]

VERSIONED = re.compile(r"https://arxiv\.org/pdf/\d{4}\.\d{4,5}v\d+")
USER_AGENT ="the-relay-ingest/0.1 (research-assignment paper fetch)"


def sha256(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def download(url: str, dest: Path) -> dict:
    if not VERSIONED.fullmatch(url):
        raise ValueError(f"refusing unversioned or unexpected URL: {url}")
    req = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    with urllib.request.urlopen(req, timeout=120) as resp:
        final_url = resp.geturl()
        ctype = resp.headers.get("Content-Type", "")
        data = resp.read()
    if not data.startswith(b"%PDF-"):
        raise RuntimeError(f"{url} did not return a PDF (Content-Type {ctype!r}, {len(data)} bytes)")
    tmp = dest.with_suffix(".part")
    tmp.write_bytes(data)
    tmp.replace(dest)
    return {"final_url": final_url, "content_type": ctype}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", default="data/papers")
    ap.add_argument("--verify", action="store_true", help="only check files against the manifest")
    args = ap.parse_args()

    out = Path(args.dir)
    out.mkdir(parents=True, exist_ok=True)
    manifest_path = out / "manifest.json"
    old = {}
    if manifest_path.exists():
        old = {p["id"]: p for p in json.loads(manifest_path.read_text(encoding="utf-8"))["papers"]}

    entries, failed = [], False
    for paper in PAPERS:
        dest = out / f"{paper['id']}.pdf"
        prev = old.get(paper["id"])
        if dest.exists() and prev:
            got = sha256(dest)
            if got != prev["sha256"]:
                print(f"MISMATCH {dest}: {got} != manifest {prev['sha256']}", file=sys.stderr)
                failed = True
            else:
                print(f"ok       {dest} {got}")
            entries.append(prev)
            continue
        if args.verify:
            print(f"MISSING  {dest}", file=sys.stderr)
            failed = True
            continue
        meta = download(paper["url"], dest)
        entry = {
            **paper,
            "file": dest.as_posix(),
            "bytes": dest.stat().st_size,
            "sha256": sha256(dest),
            "retrieved_at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
            **meta,
        }
        print(f"fetched  {dest} {entry['sha256']} ({entry['bytes']} bytes)")
        entries.append(entry)
        time.sleep(3)  # be polite to arXiv between requests

    if not args.verify:
        manifest_path.write_text(json.dumps({"papers": entries}, indent=2) + "\n", encoding="utf-8")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
