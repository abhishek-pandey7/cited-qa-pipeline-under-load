# decisions.md

## Status

questions.csv and grading.md are committed before any run. After that, any edit to a question is logged here with the reason. Every gold answer is verified against the PDF before freezing; the log below records how.

## Verification log

Method: each gold answer is read from the PDF, not from chunks.jsonl. Body text was searched in the PDF text layer (PyMuPDF). Tables were read on page images rendered from the PDF, because the text layer loses table columns.

- [x] Q01 to Q05 body-text facts checked on the pages in the CSV. 2026-11-11. Q01 p7 "warmup_steps = 4000"; Q02 p8 "We fixed α = 0.03 in all experiments"; Q03 p17 "36B tokens randomly sampled from FineWeb-Edu"; Q04 p2 "10 to 20% of spoken time"; Q05 p9 "threshold (0.85)".
- [x] Q06 (Attention Table 3, p9) read on the page image. 2026-11-11. Row (C) d_ff = 1024: PPL 5.12, BLEU 25.4, params 53. BLEU 25.4 is also in rows (A) h = 32 and (B) d_k = 32; PPL 5.12 is only in row (C).
- [x] Q07 (H-Net Table 5, p17) read on the page image. 2026-11-11. Mamba-2 (M10), 33M, final ppl 2.757.
- [x] Q08 (Moshi Table 8, p29) read on the page image. 2026-11-11. Moshi (no Inner Monologue): Web Q. 9.2, LlaMA Q. 21.0, Audio Trivia QA 7.3.
- [x] Q09 (Moshi Table 6, p25) read on the page image. 2026-11-11. Only the last row ticks Inner Monologue: NLL 2.77, length 1920. The row above ticks only Depthwise Parametrization (length 602), the likely wrong answer when the columns are lost.
- [x] Q10 to Q12 both parts checked on both pages. 2026-11-11. Q11: "5 · 10−3" ends p16 and "N0 = 3" is on p17; the text layer puts the Figure 6 caption between them. Q12: 54.3 in Table 2 (p22), 49.7 in Table 7 (p27); restated across p29-30 (49.7 on p29, 54.3 on p30); both on p33.
- [x] Q13 to Q15 search terms repeated in the PDF text layer and in chunks.jsonl (piece sizes 256, 512 and 1024); no partial answer found. 2026-11-11. Q13: no hit for sentences or tokens per second, inference speed, decoding speed, latency or throughput. Q15: "users" only as motivation for quantization (p31), "simultaneous" only in silence modelling (p58), H100 only for training (p20).
- [x] Q14: confirmed no Large-scale Chinese result anywhere (Chinese and code are XL only, p16 and E.2). 2026-11-11. "Chinese" appears on p1, p4, p10, p15-17, p30 (references) and p37 (E.2): XL results or no number. p16: "train three models at the 1.3B" scale.
- [x] Q16 conflict confirmed: 41.8 in abstract (p1) and Table 2 (p8), 41.0 in Sec 6.1 (p8). 2026-11-11.
- [x] Q17: 'four layers ... in each encoder/decoder network' read on p6. 2026-11-11.
- [x] Q18: 200 ms read in the abstract, p1. 2026-11-11. "theoretical latency of 160ms, 200ms in practice".
- [x] Q10: 3.5 days read on p1, p7 and p8; 213 on p9. 2026-11-11. 213 is the params column of Table 3's big row.
- [x] chunks.jsonl page index (0- or 1-based) matches the rule in grading.md. 2026-11-11. 1-based: the chunk holding "warmup_steps = 4000" has page 7, the PDF page it is on.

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
12. **Q08's evidence note no longer says "not checked by eye".** Table 8 was read on the page image on 2026-11-11 (verification log above). Gold and pages are unchanged.

## Probe Test 3: invalid result, rerun (2026-11-11)

The first probe summary said a ~9,620-token request to gpt-oss-20b was accepted, so the per-minute token limit "isn't a hard cap on a single request of this size", and that the "rejected request spent tokens". Both conclusions were wrong:
- 9,620 was the chars/4 estimate. probe.jsonl records usage.prompt_tokens = 7,436 for #49, under the 8,000 limit, and the follow-up #50 saw 552 of 8,000 tokens left, which fits about 7.4K counted. Nothing oversized was sent, and the request was not rejected.
- Found by comparing the summary's claim with usage.prompt_tokens in the raw line for #49. chars/4 overestimates real tokens by about 21% (median real/estimate 0.79 on calls of 3,000+ estimated tokens), and the ratio shrinks with size: 0.773 at #49.

What changed in the probe:
- Test 3 aims at a real token count (`-t3-tokens`, default 9,500). It converts that to a chars/4 size with a straight-line fit of real against estimated tokens over the earlier calls: real = 0.7662 × chars/4 + 55, from 28 calls. The fit predicts #49 at 7,426 against 7,436 actual. Sizing from 0.79 alone would have landed near 9,270.
- The summary marks an attempt as invalid when its counted tokens are at or under the limit. #49/#50 stay in probe.jsonl and are listed as invalid instead of being used.

Rerun, #91/#92 (`go run ./cmd/probe -only t3 -redo -cap 94`):
- HTTP 413: "Request too large for model openai/gpt-oss-20b ... on tokens per minute (TPM): Limit 8000, Requested 9556". Groq's 9,556 matches the fit's prediction for the prompt alone (9,554), so max_completion_tokens (64) does not appear to be counted in it. One data point.
- The 413 response showed 8,000 tokens and 1,000 daily requests remaining, and the follow-up saw 7,879 of 8,000. The rejected request spent no tokens and no daily request.
- It still sent retry-after: 12, although a retry can never succeed.

For the pipeline: treat 413 as final and never retry it, whatever retry-after says. Keep every request under 8,000 counted tokens on gpt-oss-20b, measured with the real-token ratio, not chars/4.

## Offline retrieval check: trap results (2026-11-11)

From `docs/retrieval-check.md` (`python -I retrieval/check.py`, no API calls): BM25 over piece sizes 256, 512 and 1024, each indexed as chunk text only and as text with the paper title and section prepended. Six settings.

Traps, judged by the rule above (claimed only if the offline test shows them failing):
- **Q16 is claimed.** It fails at k=1 in all six settings. Rank 1 is the §6.1 sentence "our big model achieves a BLEU score of 41.0" (p8). The abstract with 41.8 is rank 2. From k=2 on, both numbers reach the model, so the draft has to choose between them.
- **Q17 is not claimed.** The designed lure, Attention's 6-layer encoder (p3), never appears near the top, because the question names H-Net. Naming the paper keeps the question self-contained and also removes the cross-paper lure for BM25. What does happen: in 5 of 6 settings, rank 1 is another H-Net chunk about encoders and decoders without the "four layers" sentence, and the gold chunk is at rank 2 to 4. That is a within-paper miss at k=1, not the trap I designed.
- **Q18 is not claimed.** The abstract is rank 1 in all six settings, as predicted before the run.

Failures found that were not designed as traps (candidates for "How this library will mislead a naive retriever"):
- **Q10, vocabulary mismatch.** The question says "parameters"; Table 3's header says "params ×10⁶". The chunk holding 213 first appears at rank 3 to 8, depending on the setting.
- **Q12, answer split across chunks.** The sentence holding both 49.7 and 54.3 (p29-30) ranks 21st at 256/text and 10th at 256/title+section. A page-level hit is misleading here: p33 has both numbers, but in two chunks (Tables 11a and 11b), so one chunk on p33 covers both page groups while holding only 49.7.

Recall@k alone cannot choose between settings: every setting retrieves all 17 answerable questions' pages by k=5. The questions reuse the papers' own wording. What separates the settings is whether a top-k chunk holds the gold value, and the context size.

## Pipeline changes after the smoke run (2026-11-11)

The smoke run is 3 real requests at s512-ts-k5 (Q01, Q12, Q13). It is kept unchanged in `data/runs/smoke/` as the before. I made two changes after seeing Q01's and Q12's outputs there. Both are general rules, not patches for those questions. Because they were made after looking at eval outputs, a later pass on Q01 or Q12 can show only whether a fix works on the case that prompted it, not that it generalises.

1. **decide: a value stated outside the named table counts.** Q12 was graded refused_wrongly. Decide replied "The passages do not provide the 5-shot MMLU score of the Helium text model from Table 2". But passage 2410.00037v1#0071 (p29-30, rank 3) says "reduced MMLU of 49.7 re- ported in Table 7 from 54.3 with Helium". Table 2 itself was not retrieved, and decide read "refuse if any part is not stated" as requiring the named table. New rule in the decide prompt: a part counts as answered when a passage states the value, even if the question names a table, figure or section that is not among the passages. The claim cites the passage that states the value.
2. **understand must not answer.** For Q01, gpt-oss-20b returned `"parts": ["4000"]`, the answer from memory, and that part went into decide's prompt as something to answer. Two changes:
   - A prompt line: each part is written in the question's own words, never with a value, number or name the question doesn't contain.
   - A deterministic guard (`GuardParts`): any part holding a number that is not in the question is dropped and logged as `parts_dropped` in answers.jsonl. If every part is dropped, the question itself is the only part. Numbers compare as in the draft's number check (4,000 = 4000, trailing zeros dropped).

   The guard catches numbers only. A remembered name or word would still get through, which is what the prompt line is for.

Rerun of Q01 and Q12 at s512-ts-k5 after both changes (`data/runs/smoke-after/`). The cache was written but not read, so every call was real.
- **Q01: fix 2 holds.** understand's parts were the question's own words ("how many warmup steps (warmup_steps) are used in the learning rate schedule?"), so the guard dropped nothing; the prompt line alone did it. The answer is unchanged and graded correct.
- **Q12: fix 1 did not work.** The same 5 chunks were retrieved, including #0071 at rank 3. Decide refused again: "The passages do not provide the Helium text model's 5-shot MMLU score from Table 2." Still refused_wrongly. #0071 gives 54.3 "with Helium" but doesn't say 5-shot; only Table 7's caption (#0068) says "MMLU is evaluated in a 5-shot setting". Decide ran at reasoning_effort low and used 54 reasoning tokens. Not fixed yet.

**Q12 is left as refused_wrongly; I stopped tuning it.** #0071 gives 54.3 "with Helium" but never says 5-shot, so decide has to join it with Table 7's caption (#0068) to answer. The options left were to raise decide's reasoning effort for every question or to keep rewording its prompt until Q12 passes. Either would be tuning on the test set to fix one question. Q12 is reported as the pipeline answers it, and it goes in the write-up as a failure: the answer is split across chunks, and the table the question names is never retrieved (Table 2 ranks 20th at s512-ts-k5). decide's and verify's reasoning is now kept in the trace, so the next refusal can be read rather than guessed at.

## After the eval run (2026-11-11)

**Grader bug fix: subscript digits.** I found this after the run, in `data/runs/` from `eval-steady`. Both s512 Q11 replies wrote the ratio as "N₀ = 3", with a subscript zero. `normalize()` turned superscripts into plain digits but not subscripts, so `N0_EQUALS_3` never matched and two correct answers were graded wrong. Fix: a run of subscript digits (and ₋ ₊) becomes `_` plus plain digits, the way superscripts become `^` plus plain digits ("N₀" → "n_0"). A test checks "N₀ = 3", and a bare 3 still fails ("N₀ = 30"). No gold answer and no pattern changed.
- eval-steady-20261111T100533-032 (Q11, s512-ts-k3): wrong → correct.
- eval-steady-20261111T100533-033 (Q11, s512-ts-k5): wrong → correct.
- Q11 at s256-ts-k5 wrote "N^0 = 3" and was already correct.

**Q16's rule is unchanged.** The s512-ts-k3 reply (eval-steady-20261111T100533-047) stays wrong. It says "achieves a BLEU score of 41.0 … another statement reports 41.8 … so the values differ": it names both values but picks 41.0. The gold note says an answer that notes the conflict and picks 41.8 is correct, and that 41.0 alone is wrong. Widening the conflict words to include "differ" would pass this reply, so I left the list as it is.

**Modern Standby during the run.** The Windows System log shows Kernel-Power 506 "The system is entering Modern Standby" at 15:52:24 IST and 507 "The system is exiting Modern Standby" at 15:53:11 IST. Both affected rows are listed in `data/runs/excluded.csv` with the reason; their raw lines stay in traces.jsonl and answers.jsonl.
- eval-steady-20261111T100533-035 (Q12, s512-ts-k3), scope **row**. It was scheduled at 15:52:33 IST and sent on resume about 37 s late, after its 30 s deadline had passed: a timeout with 0 calls. This is not a measurement of the pipeline, so the row was moved out of results.csv and rerun with `-resume` as eval-steady-20261111T111330-001. That rerun was refused like the other two settings ("The three papers do not say"), refused_wrongly.
- eval-steady-20261111T100533-036 (Q12, s512-ts-k5), scope **latency**. It was scheduled at 15:53:03 IST and sent 6.6 s late on resume. Its answer and grade stand (refused_wrongly), but its timing is left out of the Table 3 percentiles.

Runs now ask Windows to stay awake (SetThreadExecutionState). Each request also records its send lag (actual send minus scheduled arrival) as a span, and the run summary flags any lag over 1 s.
