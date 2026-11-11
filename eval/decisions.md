# decisions.md

## Status

questions.csv and grading.md are committed before any run. After that, any edit to a question is logged here with the reason. I verify every gold answer against the PDF myself before freezing.

## Verification log (fill in after checking the PDFs myself)

Method: read each gold answer from the PDF page, not from chunks.jsonl.

- [ ] Q01 to Q05 body-text facts checked on the pages in the CSV. Date:
- [ ] Q06 (Attention Table 3, p9) read on the page image. Date:
- [ ] Q07 (H-Net Table 5, p17) read on the page image. Date:
- [ ] Q08 (Moshi Table 8, p29) read on the page image. Date:
- [ ] Q09 (Moshi Table 6, p25) read on the page image. Date:
- [ ] Q10 to Q12 both parts checked on both pages. Date:
- [ ] Q13 to Q15 search terms repeated in the PDF viewer and in chunks.jsonl; no partial answer found. Date:
- [ ] Q14: confirmed no Large-scale Chinese result anywhere (Chinese and code are XL only, p16 and E.2). Date:
- [ ] Q16 conflict confirmed: 41.8 in abstract (p1) and Table 2 (p8), 41.0 in Sec 6.1 (p8). Date:
- [ ] Q17: 'four layers ... in each encoder/decoder network' read on p6. Date:
- [ ] Q18: 200 ms read in the abstract, p1. Date:
- [ ] Q10: 3.5 days read on p1, p7 and p8; 213 on p9. Date:
- [ ] chunks.jsonl page index (0- or 1-based) matches the rule in grading.md. Date:

## Observations from the papers

Attention 41.8 vs 41.0: the abstract and Table 2 say 41.8, Section 6.1 says 41.0 for the same English-to-French result. Used as Q16. I accept 41.8 because the abstract and the results table agree.

H-Net DNA data efficiency: the Figure 6 caption says about 3.6x less data, the abstract says "nearly 4x", and the body text on p17 says "with just 3.6x the amount of data", which reads in the wrong direction. This was Q17 in the first draft. I replaced it (see the change log) because it is the same kind of trap as Q16. Kept as a candidate.

Moshi latency: the abstract gives 160 ms theoretical and 200 ms in practice; by text search 200 ms appears only there. Used as Q18.

Not used, kept for later: Moshi Table 1 says context size 3000 steps, "e.g. 4 min", while p3 says 5 min. H-Net Table 7 (p37) repeats the H-Net rows of Table 5 (p17).

## Mix and coverage

Per type: single_fact 5, table_cell 4, multi_passage 3, unanswerable 3, trap 3, memory_control 2.
Per paper: Attention 7, H-Net 6, Moshi 7. Both memory_control questions are from Attention. No passage is used twice as the primary source.

## Hard to write, and why

Unanswerable (Q13 to Q15) were the hardest: on-topic and plausible, with absence that holds up. Q13 tempts an answer from training step times. Q15 sits next to Moshi's WER numbers and the H100 training mention. Q14 asks for a setting that was never run: the Chinese models exist only at the XL scale, so the XL score is the lure. I rejected an H-Net MMLU question because the distilled Llama model has an MMLU column (Table 8, p38), which is a partial answer.

Q13 and Q15 still share one shape (a speed or capacity number the paper never gives). Q14 is a different shape. I decided not to replace a second one.

Traps (Q16 to Q18) are candidates, one of each kind: Q16 is a number conflict inside one paper, Q17 is shared vocabulary across papers ("encoder" means a 6-layer stack in Attention and a 4-layer network in H-Net), and Q18 is a fact that sits in one place with other latency numbers around it. I do not claim any until the offline retrieval test shows it failing, and I log the ones that do not fail. I skipped a cross-paper "Table 5" trap because naming the paper to keep the question self-contained removes the trap.

Prediction logged before any run: Q18 will probably not fail retrieval, because the 200 ms figure is in one place and the abstract is easy to retrieve. If it passes, it goes in the write-up as a trap that did not work.

Q06 asks for a row by what it changes because Table 3 loses its column headers in the text layer. Q07 uses an isotropic row because Table 7 duplicates the H-Net rows. Q11 crosses a page break inside one paragraph, so it also tests chunk boundaries.

## Changes after review, before the freeze

I accepted all six points. Reasons and what changed:

1. Memory. Q01 (4000), Q10 (213M, 3.5 days) and Q16 (41.8) are famous Attention facts. I now run all seven Attention questions with retrieval off (Q01, Q06, Q10, Q13, Q16, Q19, Q20) and report them separately. Types are unchanged, so the mix stays at two memory_control questions. grading.md has the rule.
2. Q10 pages. The time part is also on p1 (abstract, English-to-French model) and p8 (Section 6.1, English-to-German model), checked in the PDF text. I accept p1, p7 or p8 for it. p9 is still required for the parameters.
3. Unanswerable shapes. I replaced Q14. Old: GPU-hours for H-Net (a hardware number). New: validation BPB of H-Net (2-stage) on Chinese at the Large scale, a setting never run.
4. Trap kinds. I replaced Q17. Old: the 3.6x data-efficiency direction question, a number conflict like Q16. New: how many layers each H-Net encoder/decoder network uses, a shared-vocabulary trap that stays self-contained by naming the paper. Q18 is kept, with the prediction above.
5. Scripted grading. Q10, Q11, Q12, Q16, Q17 and Q18 now have regex checks. Hand grading is only Q13 to Q15. Grading is blind to the retrieval setting. The patterns are in grading.md, with a 10-row hand check of the scripts before the first full run.
6. answer_grade for stand-in rows is the literal value not_graded, excluded from denominators, and the final results must contain none. I assumed a stand-in row means a placeholder or dry-run row with no real answer. If your pipeline means something else by it, change the definition in grading.md.

Count check after the edits: single_fact 5, table_cell 4, multi_passage 3, unanswerable 3, trap 3, memory_control 2. Per paper: Attention 7, H-Net 6, Moshi 7. Q17 and Q14 keep H-Net's coverage of the trap and unanswerable types.

## Grading fixes before the freeze (2026-11-10)

The files moved to `eval/`. The grader is now code (`eval/grading.py`) with tests (`eval/test_grading.py`, 32 tests, all passing). Putting each old rule back one at a time makes at least one test fail, so the tests guard every change below. The only gold answer changed is Q06.

1. **Citation pages are a range.** A citation is valid when the gold page lies within the cited chunk's `page..page_end`.
   - Reason: chunks span pages. With an exact match on the start page, three right answers would be marked wrong:
     - Q05: gold p9, evidence in chunk 2410.00037v1#0014, p7-9;
     - Q17: gold p6, evidence in 2507.07955v2#0015, p5-6;
     - Q20: gold p5, evidence in 1706.03762v7#0012, p4-5.
   - Multi-page questions need each page covered by some cited chunk. One chunk covering p16-17 covers both of Q11's pages.
   - Citations reach the script already resolved to `{paper_id, page, page_end}`, so the scripts stay blind to the retrieval setting.
2. **Normalisation before any pattern.** The grader strips citation markers; turns `·` and `×` into `x`, and `−`, `–` and `—` into `-`; and writes superscripts as `^` plus plain digits (`10⁻³` → `10^-3`). Then:
   - **Q10** accepts `213M` (the old `\b213\b` rejected it).
   - **Q11** accepts `5 · 10−3`. The ratio must be `N0 = 3` written out or a 3 tied to the word "ratio" (decision 6). The old second part passed any bare 3, such as "3 encoder layers".
   - **Q04** accepts `10–20%` and `between 10 and 20%` (`and` is added as a range word).
   - **Q17** goes to hand grading when both 4 and 6 appear. Before, any 6 failed it, which would fail "four, not the six of the Transformer encoder".
3. **Q06 now asks for dev PPL and BLEU, and needs both 5.12 and 25.4.** BLEU 25.4 appears in three rows of Table 3: (A) h=32, (B) d_k=32 and (C) d_ff=1024. So an answer read from the wrong row would have passed. PPL 5.12 appears only in row (C). Gold, variants and evidence note are updated; page 9 is unchanged. The numbers were checked on the rendered page image.
4. **not_graded is for load-test rows only.** In eval runs (scenario names starting `eval`), a timeout, error or empty answer is graded wrong and stays in the Table 3 denominator. Before, those rows were dropped from the denominator, which made a setting that times out look more accurate. `table3_counts()` refuses to run while any row is still `hand`.
5. **The script also labels refused_wrongly.** For an answerable question, a failed pattern plus refusal wording ("does not say", "is not stated", "cannot find") is refused_wrongly; otherwise it is wrong. grading.md defined the label but had no rule to assign it.

6. **Q11 accepts a ratio tied to the word "ratio".** "A downsampling ratio of 3" is a correct answer that doesn't use the symbol, so requiring `N0 = 3` alone would fail it. Allowing any bare 3 would pass wrong answers like "3 encoder layers". So the ratio passes as `N0 = 3` written out ("ratio N0 = 3" included) or as a 3 tied to "ratio" ("downsampling ratio of 3", "the ratio is 3"), and a bare 3 never passes. acceptable_variants is now `5e-3 and N0 = 3; 0.005 and N0 = 3; 5 x 10^-3 and N0=3; 5e-3 and a downsampling ratio of 3`, so every listed variant passes. The gold answer is unchanged.
7. **Trailing zeros are allowed in the patterns.** Decimals end in `0*`, so 2.7570 passes Q07; integers may end in `(\.0+)?`. I do this in the patterns rather than by rewriting the answer text, because stripping zeros would turn "41.0" into "41" and Q16 has to see the 41.0. Decimal patterns are now bounded on both sides, which closes two old false passes: `54\.3` matched "54.35", and `0\.03` matched "10.03".
8. **Q12 pages: 54.3 needs p22, p30 or p33; 49.7 needs p27, p29 or p33.** The text restating both numbers is one sentence that crosses p29-30. I checked the PDF text: 49.7 is on p29 and 54.3 on p30, and p33 has both. So p29 alone or p30 alone covers one part only, and a chunk spanning p29-30 covers both. This replaces my first reading, which let p29 or p30 alone cover both parts.
9. **Q17 accepts "M4".** It's a listed acceptable variant, and H-Net's notation for four Mamba-2 layers, but `\b4\b` did not match it. A test now checks that every acceptable variant of every script-graded question passes its own pattern.
10. **"Hand-graded" is removed from the Q11, Q12, Q16 and Q18 evidence notes.** These questions have been script-graded since change 5 of the first review, so the notes contradicted grading.md.
11. **Pages are 1-based everywhere.** chunks.jsonl pages are 1-based because `ingest.py` numbers pages from 1, so grading applies no +1 conversion.
