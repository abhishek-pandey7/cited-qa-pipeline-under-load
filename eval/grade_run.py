"""Grade a pipeline run offline with eval/grading.py. No API calls.

    python -I eval/grade_run.py --run data/runs
        Grades every eval row of <run>/answers.jsonl and writes answer_grade
        into <run>/results.csv. Rows the script can't settle ("hand": Q13-Q15,
        and Q17 when both 4 and 6 appear) go to a blind file,
        <run>/hand/blind-<stamp>.csv, with the setting, scenario, request id
        and chunk numbers removed and the order shuffled. The map back is in
        key-<stamp>.csv next to it; don't open it while grading.

    python -I eval/grade_run.py --run data/runs --apply data/runs/hand/blind-<stamp>.csv
        Reads the labels filled into a blind file and writes them into
        results.csv. A hand "correct" on an answerable question still needs a
        valid citation (grading.citation_ok), as in the script grades.

Load-test rows keep not_graded. A hand-graded label already in results.csv
is never overwritten or sent to a new blind file.
"""

from __future__ import annotations

import argparse
import csv
import json
import os
import random
import re
import secrets
import sys
import tempfile
from datetime import datetime, timezone
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from grading import citation_ok, grade, is_eval, load_questions  # noqa: E402

FINAL = {"correct", "wrong", "refused_correctly", "refused_wrongly"}
HAND_LABELS = {"y": {"correct", "wrong", "refused_wrongly"}, "n": {"refused_correctly", "wrong"}}
CHUNK_NUMBER = re.compile(r"(\d{4}\.\d{4,5}v\d+)#\d+")
BLIND_COLUMNS = ["blind_id", "question_id", "question", "gold_answer", "evidence_note", "why_hand", "reply", "label"]


def read_answers(path: Path) -> list[dict]:
    with path.open(encoding="utf-8") as f:
        return [json.loads(line) for line in f if line.strip()]


def read_results(path: Path) -> tuple[list[str], list[dict]]:
    with path.open(encoding="utf-8", newline="") as f:
        r = csv.DictReader(f)
        return list(r.fieldnames or []), list(r)


def write_csv(path: Path, header: list[str], rows: list[dict]) -> None:
    """Write then rename, so a crash never leaves half a results.csv."""
    fd, tmp = tempfile.mkstemp(dir=path.parent, prefix=path.name + ".", suffix=".tmp")
    with os.fdopen(fd, "w", encoding="utf-8", newline="") as f:
        w = csv.DictWriter(f, fieldnames=header, lineterminator="\n")
        w.writeheader()
        w.writerows(rows)
    os.replace(tmp, path)


def uses_retrieval(answer: dict) -> bool:
    return answer.get("setting", "") not in ("", "none", "off")


def why_hand(q: dict) -> str:
    if q["answerable"] == "n":
        return "unanswerable: is the reply a refusal that invents no number?"
    return "both 4 and 6 appear: is the answer four?"


def blind_reply(text: str) -> str:
    """Drop chunk numbers, which differ by piece size and so give the setting
    away; keep the paper id the reply cites."""
    return CHUNK_NUMBER.sub(r"\1", text)


def excluded(run: Path) -> dict[str, str]:
    """request_id -> scope from <run>/excluded.csv: "row" (moved out of
    results.csv entirely) or "latency" (graded, timing left out)."""
    path = run / "excluded.csv"
    if not path.exists():
        return {}
    _, rows = read_results(path)
    return {r["request_id"]: r["scope"] for r in rows}


def pending_in_blind_files(run: Path) -> set[str]:
    """Request ids already sent to a blind file that hasn't been applied yet."""
    pending = set()
    for key_path in sorted((run / "hand").glob("key-*.csv")):
        _, keys = read_results(key_path)
        _, blind = read_results(key_path.with_name(key_path.name.replace("key-", "blind-", 1)))
        labelled = {b["blind_id"] for b in blind if b.get("label", "").strip()}
        pending |= {k["request_id"] for k in keys if k["blind_id"] not in labelled}
    return pending


def grade_run(run: Path, questions: dict, seed: int | None = None, out=sys.stdout) -> Path | None:
    answers = read_answers(run / "answers.jsonl")
    header, rows = read_results(run / "results.csv")
    if "answer_grade" not in header or "request_id" not in header:
        raise SystemExit(f"{run / 'results.csv'}: needs request_id and answer_grade columns")
    by_id = {r["request_id"]: r for r in rows}
    gone = {rid for rid, scope in excluded(run).items() if scope == "row"}
    waiting = pending_in_blind_files(run)
    counts: dict[str, int] = {}
    hand = []
    for a in answers:
        if a["request_id"] in gone:
            continue  # moved to excluded.csv; its raw lines stay in answers.jsonl
        row = by_id.get(a["request_id"])
        if row is None:
            raise SystemExit(f"{a['request_id']} is in answers.jsonl but not in results.csv or excluded.csv")
        if not is_eval(a["scenario"]):
            row["answer_grade"] = "not_graded"
            continue
        q = questions.get(a["question_id"])
        if q is None:
            raise SystemExit(f"{a['request_id']}: unknown question {a['question_id']}")
        label = grade(q, a.get("reply", ""), a.get("citations") or [], scenario=a["scenario"],
                      status=a.get("status", ""), retrieval=uses_retrieval(a))
        if label == "hand":
            if row.get("answer_grade", "") in FINAL:
                label = row["answer_grade"]  # graded by hand before: keep it
            else:
                row["answer_grade"] = ""
                counts["hand"] = counts.get("hand", 0) + 1
                if a["request_id"] not in waiting:  # already in an unapplied blind file
                    hand.append((a, q))
                continue
        row["answer_grade"] = label
        counts[label] = counts.get(label, 0) + 1
    write_csv(run / "results.csv", header, rows)
    print(f"Graded {sum(counts.values())} eval rows in {run / 'results.csv'}: "
          + ", ".join(f"{k} {v}" for k, v in sorted(counts.items())), file=out)
    if not hand:
        if counts.get("hand"):
            print(f"{counts['hand']} row(s) await labels in an existing blind file under {run / 'hand'}.", file=out)
        else:
            print("No rows need hand grading.", file=out)
        return None

    rng = random.Random(seed if seed is not None else secrets.randbits(64))
    rng.shuffle(hand)
    stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S")
    hand_dir = run / "hand"
    hand_dir.mkdir(exist_ok=True)
    blind_path, key_path = hand_dir / f"blind-{stamp}.csv", hand_dir / f"key-{stamp}.csv"
    blind, key = [], []
    for i, (a, q) in enumerate(hand, 1):
        bid = f"B{i:03d}"
        blind.append({"blind_id": bid, "question_id": q["question_id"], "question": q["question"],
                      "gold_answer": q["gold_answer"], "evidence_note": q["evidence_note"], "why_hand": why_hand(q),
                      "reply": blind_reply(a.get("reply", "")), "label": ""})
        key.append({"blind_id": bid, "request_id": a["request_id"]})
    write_csv(blind_path, BLIND_COLUMNS, blind)
    write_csv(key_path, ["blind_id", "request_id"], key)
    print(f"{len(hand)} row(s) need hand grading: {blind_path}\n"
          f"Fill the label column ({' | '.join(sorted(FINAL))}), then run --apply {blind_path}. "
          f"The key is {key_path}; don't open it while grading.", file=out)
    return blind_path


def apply_hand(run: Path, blind_path: Path, questions: dict, out=sys.stdout) -> int:
    key_path = blind_path.with_name(blind_path.name.replace("blind-", "key-", 1))
    _, blind = read_results(blind_path)
    _, key = read_results(key_path)
    request_of = {k["blind_id"]: k["request_id"] for k in key}
    answers = {a["request_id"]: a for a in read_answers(run / "answers.jsonl")}
    header, rows = read_results(run / "results.csv")
    by_id = {r["request_id"]: r for r in rows}
    applied, problems = 0, []
    for b in blind:
        label = b.get("label", "").strip()
        if not label:
            continue
        rid = request_of.get(b["blind_id"])
        if rid is None or rid not in by_id or rid not in answers:
            problems.append(f"{b['blind_id']}: not in the key, results.csv or answers.jsonl")
            continue
        q = questions[b["question_id"]]
        if label not in HAND_LABELS[q["answerable"]]:
            problems.append(f"{b['blind_id']} ({q['question_id']}): {label!r} is not a label for "
                            f"{'an answerable' if q['answerable'] == 'y' else 'an unanswerable'} question; "
                            f"use {' or '.join(sorted(HAND_LABELS[q['answerable']]))}")
            continue
        a = answers[rid]
        if label == "correct" and uses_retrieval(a) and not citation_ok(q, a.get("citations") or []):
            print(f"{b['blind_id']} ({q['question_id']}): right answer but no valid citation, so wrong", file=out)
            label = "wrong"
        by_id[rid]["answer_grade"] = label
        applied += 1
    if problems:
        raise SystemExit("Nothing applied:\n" + "\n".join(problems))
    write_csv(run / "results.csv", header, rows)
    left = sum(1 for b in blind if not b.get("label", "").strip())
    print(f"Applied {applied} hand label(s) to {run / 'results.csv'}; {left} still blank.", file=out)
    return applied


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--run", type=Path, default=Path("data/runs"), help="directory with answers.jsonl and results.csv")
    ap.add_argument("--questions", type=Path, default=None, help="questions CSV (default: eval/questions.csv)")
    ap.add_argument("--apply", type=Path, help="a filled blind file to write back")
    ap.add_argument("--seed", type=int, help="shuffle seed (default: random); for tests")
    args = ap.parse_args(argv)
    questions = load_questions(args.questions) if args.questions else load_questions()
    if args.apply:
        apply_hand(args.run, args.apply, questions)
    else:
        grade_run(args.run, questions, args.seed)
    return 0


if __name__ == "__main__":
    sys.exit(main())
