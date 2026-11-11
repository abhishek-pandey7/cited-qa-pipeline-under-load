"""Script grading for eval/questions.csv, as specified in eval/grading.md.

No API calls. The grader never sees the retrieval setting: citations arrive
already resolved to {paper_id, page, page_end} (the pipeline records them when
it answers), and chunk-id markers are stripped from the answer text before any
pattern runs.

    from grading import load_questions, grade
    label = grade(q, answer_text, citations, scenario="eval-B", status="ok")

grade() returns one of: correct, wrong, refused_wrongly, not_graded, or hand.
"hand" is routing, not a final label: the answer goes to blind hand grading
(Q13-Q15 always; Q17 when both 4 and 6 appear).
"""

from __future__ import annotations

import csv
import re
from pathlib import Path

QUESTIONS = Path(__file__).with_name("questions.csv")

# ------------------------------------------------------------- normalisation

CHUNK_ID = r"\d{4}\.\d{4,5}v\d+#\d+"
BRACKETED_CITATION = re.compile(r"\[[^\[\]]*" + CHUNK_ID + r"[^\[\]]*\]")
BARE_CITATION = re.compile(r"\b" + CHUNK_ID + r"\b")
SUPERSCRIPTS = str.maketrans("⁰¹²³⁴⁵⁶⁷⁸⁹⁻⁺", "0123456789-+")
SUPERSCRIPT_RUN = re.compile(r"[⁰¹²³⁴⁵⁶⁷⁸⁹⁻⁺]+")
SUBSCRIPTS = str.maketrans("₀₁₂₃₄₅₆₇₈₉₋₊", "0123456789-+")
SUBSCRIPT_RUN = re.compile(r"[₀₁₂₃₄₅₆₇₈₉₋₊]+")


def normalize(text: str) -> str:
    """Strip citation markers, then make number notation uniform:
    '·' and '×' become 'x'; '−', '–', '—' and '‑' become '-'; a run of
    superscript characters becomes '^' plus plain characters ('10⁻³' ->
    '10^-3'), and a run of subscript digits '_' plus plain digits ('N₀' ->
    'n_0'). Lower-cased, since every pattern is case-insensitive."""
    text = BRACKETED_CITATION.sub(" ", text)
    text = BARE_CITATION.sub(" ", text)
    text = SUPERSCRIPT_RUN.sub(lambda m: "^" + m.group(0).translate(SUPERSCRIPTS), text)
    text = SUBSCRIPT_RUN.sub(lambda m: "_" + m.group(0).translate(SUBSCRIPTS), text)
    text = text.replace("·", "x").replace("×", "x")
    for dash in "−–—‑":
        text = text.replace(dash, "-")
    return re.sub(r"\s+", " ", text).strip().lower()


# ------------------------------------------------------------------ patterns


def _has(p: str, t: str) -> bool:
    return re.search(p, t) is not None


# Numbers match as printed, with trailing zeros optional: after decimals "0*"
# (2.757 matches 2.7570), after an integer "(\.0+)?" (1920 matches 1920.0).
# Decimal patterns are bounded on both sides, so 54.3 doesn't match 54.35 or 154.3.
# Zeros are allowed in the patterns, never stripped from the text, so Q16 can
# still see "41.0".
FOUR = r"\b(4(\.0+)?|four)\b|\bm4\b"  # "M4" is H-Net's notation for four Mamba-2 layers
SIX = r"\b(6(\.0+)?|six)\b"
# Q11's ratio: N0 = 3 written out (N0=3, N^0 = 3, N_0 = 3, N^{0} = 3, N⁰ = 3), or a 3
# tied to the word "ratio" ("downsampling ratio of 3", "ratio is 3"). Never a bare 3.
N0_EQUALS_3 = r"\bn\s*[\^_]?\s*\{?\s*0\s*\}?\s*=\s*3(\.0+)?\b"
RATIO_3 = r"\bratio\s*(of|is|=|:)?\s*3(\.0+)?\b"
CONFLICT = r"(discrepan|inconsisten|conflict|differs|typo|mismatch)"


def _q16(t: str) -> str:
    return "pass" if _has(r"\b41\.80*\b", t) and (not _has(r"\b41\.00*\b", t) or _has(CONFLICT, t)) else "fail"


def _q17(t: str) -> str:
    four, six = _has(FOUR, t), _has(SIX, t)
    if four and six:
        return "hand"  # e.g. "four, not the six of Attention's encoder": a person decides
    return "pass" if four else "fail"


CHECKS = {
    "Q01": lambda t: _has(r"\b4,?000(\.0+)?\b|\b4k\b", t),
    "Q02": lambda t: _has(r"\b0\.030*\b|3\s*e-?2|3\s*x\s*10\^?-?2", t),
    "Q03": lambda t: _has(r"\b36\s*b\b|36 billion", t),
    "Q04": lambda t: _has(r"10(\.0+)?\s*(%|percent)?\s*(to|-|and)\s*20(\.0+)?\s*(%|percent)", t),
    "Q05": lambda t: _has(r"\b0?\.850*\b", t),
    "Q06": lambda t: _has(r"\b5\.120*\b", t) and _has(r"\b25\.40*\b", t),
    "Q07": lambda t: _has(r"\b2\.7570*\b", t),
    "Q08": lambda t: _has(r"\b9\.20*\b", t),
    "Q09": lambda t: _has(r"\b1,?920(\.0+)?\b", t),
    "Q10": lambda t: _has(r"\b213(\.0+)?(m\b|\b)", t) and _has(r"\b3\.50*[\s-]*days?", t),
    "Q11": lambda t: (_has(r"\b5(\.0+)?\s*(e|x\s*10\^?)\s*-?3\b|\b0\.0050*\b", t)
                      and (_has(N0_EQUALS_3, t) or _has(RATIO_3, t))),
    "Q12": lambda t: _has(r"\b54\.30*\b", t) and _has(r"\b49\.70*\b", t),
    "Q16": _q16,
    "Q17": _q17,
    "Q18": lambda t: _has(r"\b200(\.0+)?\s?(ms|milliseconds?)", t),
    "Q19": lambda t: _has(SIX, t),
    "Q20": lambda t: _has(r"\b(8(\.0+)?|eight)\b", t),
}
HAND_GRADED = {"Q13", "Q14", "Q15"}

REFUSAL = re.compile(
    r"\b(do(es)? not (say|state|specify|mention|report|give|provide|include)|"
    r"(is|are) not (stated|specified|mentioned|reported|given)|not (stated|specified|mentioned|reported) in|"
    r"no (information|mention)|cannot (find|answer|determine)|can't (find|answer|determine)|"
    r"(isn't|aren't) (stated|mentioned|given)|unable to (find|answer|determine))\b")


def check(qid: str, answer: str) -> str:
    """'pass', 'fail' or 'hand' for the answer text alone (no citation check)."""
    if qid in HAND_GRADED:
        return "hand"
    r = CHECKS[qid](normalize(answer))
    return r if isinstance(r, str) else ("pass" if r else "fail")


# ----------------------------------------------------------------- citations

# Required page groups. Every group must be covered by one cited chunk from the
# question's paper whose page..page_end range contains any page in the group.
SPECIAL_PAGES = {
    "Q10": [{9}, {1, 7, 8}],          # parameters on p9; time on p1, p7 or p8
    # 54.3: Table 2 (p22), the restating sentence's second half (p30) or the
    # compression tables (p33). 49.7: Table 7 (p27), the sentence's first half
    # (p29) or p33. The sentence crosses p29-30, so a chunk spanning both covers both.
    "Q12": [{22, 30, 33}, {27, 29, 33}],
    "Q16": [{1, 8}],
    "Q17": [{6}],
    "Q18": [{1}],
}


def required_pages(q: dict) -> list[set[int]]:
    if q["question_id"] in SPECIAL_PAGES:
        return SPECIAL_PAGES[q["question_id"]]
    return [{int(p)} for p in q["page"].split(";") if p.strip()]


def citation_ok(q: dict, citations: list[dict]) -> bool:
    """A citation is valid when the gold page lies within the cited chunk's
    page..page_end. Unanswerable questions need no citation."""
    if q["answerable"] == "n":
        return True
    mine = [c for c in citations if c["paper_id"] == q["paper_id"]]
    return all(any(c["page"] <= p <= c.get("page_end", c["page"]) for c in mine for p in group)
               for group in required_pages(q))


# ------------------------------------------------------------------- grading


def is_eval(scenario: str) -> bool:
    """Eval runs are scenarios whose name starts with 'eval' (eval-A, eval-B,
    eval-C, eval-noretrieval). Every other scenario is a load test."""
    return scenario.lower().startswith("eval")


def grade(q: dict, answer: str, citations: list[dict], *, scenario: str = "eval",
          status: str = "ok", retrieval: bool = True) -> str:
    if not is_eval(scenario):
        return "not_graded"  # load-test rows only
    if status != "ok" or not (answer or "").strip():
        return "wrong"  # a timeout, error or empty answer in an eval run is wrong, and counted
    verdict = check(q["question_id"], answer)
    if verdict == "hand":
        return "hand"
    if verdict == "pass":
        return "correct" if (not retrieval or citation_ok(q, citations)) else "wrong"
    return "refused_wrongly" if REFUSAL.search(normalize(answer)) else "wrong"


def table3_counts(labels: list[str]) -> dict:
    """Counts and percentages for one retrieval setting. Only not_graded is
    left out of the denominator; timeouts and errors were graded wrong, so they
    stay in. 'hand' must be resolved to a final label first."""
    if "hand" in labels:
        raise ValueError("resolve hand-graded rows before computing Table 3")
    graded = [l for l in labels if l != "not_graded"]
    n = len(graded)
    out = {"n": n, "not_graded": len(labels) - n}
    for label in ("correct", "wrong", "refused_correctly", "refused_wrongly"):
        k = graded.count(label)
        out[label] = k
        out[label + "_pct"] = round(100 * k / n, 1) if n else None
    return out


def load_questions(path: Path = QUESTIONS) -> dict[str, dict]:
    with path.open(encoding="utf-8", newline="") as f:
        return {r["question_id"]: r for r in csv.DictReader(f)}
