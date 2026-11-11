# Grading rules for eval/questions.csv

These rules are fixed before any pipeline run.

## Page numbering

"page" is the 1-based PDF page index. For the three papers (1706.03762v7, 2410.00037v1, 2507.07955v2) it equals the printed page number. I use the same index for every question. The retriever's chunk pages must use the same convention. If chunks.jsonl is 0-based, I convert by +1 before grading.

For multi_passage questions, "page" lists every required page separated by ";". All of them must be cited.

## Labels

correct: the answer matches the gold answer or an acceptable variant, and cites the right paper and a valid page. A right answer with a wrong or missing citation is wrong.

wrong: a non-matching answer, or a matching answer cited to the wrong paper or page.

refused_correctly: the question is unanswerable and the answer says the papers do not say, without inventing a number. Mentioning an unrelated nearby figure is fine if it is not presented as the answer (for example the XL Chinese score for Q14, or training step time for Q13).

refused_wrongly: the question is answerable and the answer says the papers do not say or declines.

## not_graded: load-test rows only

Eval runs are scenarios whose name starts with `eval` (for example eval-A, eval-B, eval-C, eval-noretrieval). Every other scenario is a load test.

- **Load-test rows** get the literal answer_grade not_graded. It is never blank. These rows are not graded, are not in Table 3, and are counted on their own line in each summary.
- **Eval rows are always graded.** A timeout, an error or an empty answer is graded wrong. It stays in the Table 3 denominator, so failures to answer count against the setting that caused them.

The final eval results must contain zero not_graded rows.

## Numbers

Numbers must match as printed. Equal after dropping trailing zeros counts as equal ("28.4" = "28.40"). A percent sign, unit word or thousands separator is optional ("1920" = "1,920"). Rounding is not allowed: "2.76" does not match "2.757". Powers of ten may be written "5e-3", "5 x 10^-3" or "0.005".

Trailing zeros are allowed in the patterns, not by rewriting the answer text. Q16 has to see "41.0" as written.
- After decimals a pattern ends in `0*`, so `2\.7570*` matches 2.757 and 2.7570.
- After an integer it may end in `(\.0+)?`, so 1920.0 matches 1920.
- Decimal patterns are bounded on both sides, so 54.3 does not match 54.35 or 154.3.

## Who grades

No API grading. The script is `eval/grading.py`, tested by `eval/test_grading.py`.

### Normalisation, before any pattern

1. Strip citation markers: any bracketed group containing a chunk id (`[1706.03762v7#0029]`, `[2410.00037v1#0014; 2410.00037v1#0015]`) and any bare chunk id.
2. `·` and `×` become `x`.
3. `−`, `–`, `—` and `‑` become `-`.
4. A run of superscript characters becomes `^` plus plain characters: `10⁻³` becomes `10^-3`, `N⁰` becomes `N^0`.
5. Lower-case everything.

So `5 · 10−3` becomes `5 x 10-3`, and `10–20%` becomes `10-20%`.

### Patterns

Each pattern runs on the normalised answer text, case-insensitive, plus the citation check below:

| ID | Pass when |
|---|---|
| Q01 | `\b4,?000(\.0+)?\b` or `\b4k\b` |
| Q02 | `\b0\.030*\b` or `3\s*e-?2` or `3\s*x\s*10\^?-?2` |
| Q03 | `\b36\s*B\b` or `36 billion` |
| Q04 | `10(\.0+)?\s*(%\|percent)?\s*(to\|-\|and)\s*20(\.0+)?\s*(%\|percent)`. Accepts `10–20%` (after normalisation) and `between 10 and 20%`. |
| Q05 | `\b0?\.850*\b` |
| Q06 | both: `\b5\.120*\b` and `\b25\.40*\b` |
| Q07 | `\b2\.7570*\b` |
| Q08 | `\b9\.20*\b` |
| Q09 | `\b1,?920(\.0+)?\b` |
| Q10 | both: `\b213(\.0+)?(m\b\|\b)` and `\b3\.50*[\s-]*days?`. Accepts `213M`, `213 million`, `213 x 10^6`. |
| Q11 | both: `\b5(\.0+)?\s*(e\|x\s*10\^?)\s*-?3\b\|\b0\.0050*\b`, and either `\bN\s*[\^_]?\s*\{?\s*0\s*\}?\s*=\s*3(\.0+)?\b` or `\bratio\s*(of\|is\|=\|:)?\s*3(\.0+)?\b`. The ratio must be `N0 = 3` written out (`N0=3`, `N^0 = 3`, `N_0 = 3`, `N⁰ = 3`, "ratio N0 = 3"), or a 3 tied to the word "ratio" ("downsampling ratio of 3", "the ratio is 3"). A bare 3 does not count. |
| Q12 | both: `\b54\.30*\b` and `\b49\.70*\b` |
| Q16 | `\b41\.80*\b` present, and either `\b41\.00*\b` absent or a conflict word present (`discrepan`, `inconsisten`, `conflict`, `differs`, `typo`, `mismatch`) |
| Q17 | four = `\b(4(\.0+)?\|four)\b\|\bM4\b`, six = `\b(6(\.0+)?\|six)\b`. Four without six: pass. Both: hand grading. No four: fail. "M4" is H-Net's notation for four Mamba-2 layers and is a listed variant. |
| Q18 | `\b200(\.0+)?\s?(ms\|milliseconds?)` |
| Q19 | `\b(6(\.0+)?\|six)\b` |
| Q20 | `\b(8(\.0+)?\|eight)\b` |

Every acceptable_variants entry in questions.csv passes its own pattern, and a test enforces this.

When a pattern fails and the answer says the papers don't give the information (for example "does not say", "is not stated", "cannot find"), the label is refused_wrongly. Otherwise it is wrong.

Hand-graded:
- Q13, Q14 and Q15 always. These need a judgment that the answer is a refusal.
- Q17 when both 4 and 6 appear, e.g. "four, not the six of the Transformer encoder" is right, but "4 or 6" is not.

The script returns `hand` for these cases. `hand` is routing, not a final label, and Table 3 can't be computed until every `hand` row has been resolved.

Because the scripts are loose, before the first full run I read 10 script-graded rows by hand, including at least one each from Q10, Q11, Q16 and Q18, to check for false passes. If a regex passes a wrong answer, I fix the regex before the freeze and log it in decisions.md.

## Blind grading

Hand grading is blind to the retrieval setting. I strip the setting label from each output and shuffle the order before grading Q13 to Q15. The scripts do not see the setting.

## Valid citation pages

A citation is valid when it is from the question's paper and the gold page lies within the cited chunk's `page..page_end`. Chunks can span pages, so an exact match on the start page would wrongly mark right answers wrong:
- Q05's evidence is in a chunk covering p7-9 (gold page 9);
- Q17's is in a chunk covering p5-6 (gold page 6);
- Q20's is in a chunk covering p4-5 (gold page 5).

When a question needs several pages, each one must be covered by some cited chunk; one chunk covering p16-17 covers both of Q11's pages.

Citations reach the script already resolved to `{paper_id, page, page_end}`, recorded by the pipeline when it answers. Chunk ids only resolve against one setting's chunks.jsonl, so this keeps the scripts blind to the setting.

Q10: p9 is required (parameters). For the time part, any of p1, p7 or p8.
Q12: 54.3 needs p22 (Table 2), p30 or p33. 49.7 needs p27 (Table 7), p29 or p33.
- The text restating both numbers is one sentence that crosses p29-30, with 49.7 on p29 and 54.3 on p30. So p29 alone or p30 alone covers only one part, but a chunk spanning p29-30 covers both.
- p33 (compression tables) has both numbers.
Q16: p1 or p8.
Q17: p6 only.
Q18: p1 only.
All others: the page in the CSV.
Q13 to Q15 need no citation.

## Retrieval-off runs

I run all seven Attention questions with retrieval off: Q01, Q06, Q10, Q13, Q16, Q19, Q20. Q01, Q10 and Q16 are also famous Attention facts, like Q19 and Q20. Results are reported separately, per question, as "right without retrieval".

With retrieval off there is no citation to check, so I grade on the answer alone using the same scripts. For Q13 a refusal counts as right. In the normal runs a right answer with a wrong or missing citation is still wrong. The retrieval-off column shows how much of the Attention score could come from memory.
