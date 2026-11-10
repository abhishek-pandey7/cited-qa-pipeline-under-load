# Fix 1: recover dropped table data

Baseline is `data/index/v1` (the run reviewed in `docs/parse-review.md`). `audit.py` is unchanged, so the flag counts are comparable.

## What changed

- **Rows know their cells.** Each row's cells are counted from word positions; a gap wider than the font size splits two cells. Table rows have 3-12 cells and prose rows have 1. This works whether or not a caption is found.
- **Prose excludes table-shaped blocks.** In v1, blocks of table rows counted as prose (wide, many words), so table regions stopped at them and figure regions walked past them.
- **Table walk.** It takes table-shaped blocks plus blocks of short rows (headers, group labels, columns of names), stops at prose or a gap over 25pt, and trims trailing short-row blocks. A short-row block must be within 12pt of the table. It goes in whichever direction from the caption has more table rows, and stops at any block another float has already claimed.
- **Order.** Table captions go before figure captions, and narrow (side-by-side) table captions before full-width ones. A narrow caption only claims blocks within its own width.
- **Not caption-only.** Unclaimed runs of table-shaped blocks become tables even with no caption: at least 3 table rows (or 2 rows of 5+ cells), mostly numeric, little maths, and not mostly single letters. A run is attached to a caption-less "Table N" within 80pt if there is one.
- **Footnotes need a marker** (`4To…`, `∗Equal…`). Small-font tables at the foot of a page were being taken for footnotes.
- **Tables are emitted in reading order.** In v1, a page's tables were emitted before its other elements, so a table below a heading got the previous section. This bug predates the fix. It's fixed here because it mislabelled most of the newly recovered tables.

## Attempts that broke things, before this version

1. Making figure walks stop at table-shaped blocks left most figure text undropped. Figure labels spread across a row look like table rows, so 220 lines of Moshi figure text went to body and equations, equation fragments rose from 1 to 9, and 37 v1 chunks had their sentences split. Reverted: figure walks claim anything that isn't prose, and tables are protected by being claimed first.
2. Rejecting maths-heavy blocks emptied Attention Table 1 (Big-O cells are set in maths fonts).
3. Requiring 30% numbers in two-cell rows truncated Moshi Table 1 (`Number of heads 32`).
4. Allowing only one short block before a table row cut Dynamic Chunking Table 6 in half (it has blocks that are a column of names).
5. Letting short blocks chain at 25pt made Table 4 walk through Figure 6's labels into Table 5's rows on p17.
6. A bug in the walk: the running edge took each block's own bottom, not the maximum so far, so a tall block beside short ones made the next row look too far away.
7. The caption-less detector turned Figure 4's byte visualisation into a "table" (`77 69 74 68 … / w i t h | k e y`). It now rejects runs that are mostly single letters, so that text is back in body as it was in v1.

## Still wrong after this fix (not in scope)

- **Empty cells are still dropped when rows are rebuilt,** so values in sparse tables shift columns (Attention Tables 2 and 3). `table_ragged` stays at 14 because many of the newly recovered tables are sparse.
- **Moshi Table 18 (ALERT) is split into 6 row-chunks** because it is more than twice the piece size. Each part repeats the caption and header.
- **Dynamic Chunking's byte visualisations (Figures 4 and 16) still leak into body text,** as in v1.

## Audit flags

Flagged chunks: 107 of 321 before, 92 of 313 after.

| detector | before | after |
|---|---|---|
| stray_accent | 33 | 33 |
| float_in_other_section | 21 | 26 |
| table_in_text | 22 | 10 |
| table_ragged | 14 | 14 |
| heading_missed | 9 | 9 |
| table_too_small | 14 | 1 |
| hyphen_break | 5 | 5 |
| bad_glyph | 3 | 3 |
| not_a_reference | 3 | 3 |
| table_no_columns | 5 | 1 |
| fragment | 2 | 3 |
| table_caption_alone | 5 | 0 |
| equation_no_operator | 2 | 2 |
| math_in_text | 1 | 2 |
| not_bibliography | 1 | 1 |
| exponent_flattened | 1 | 1 |
| equation_fragment | 1 | 1 |
| bibliography_in_body | 1 | 0 |
| no_sentences | 1 | 0 |

## Chunk types and dropped elements

| | before | after |
|---|---|---|
| chunks: bibliography | 44 | 44 |
| chunks: body | 191 | 177 |
| chunks: caption | 36 | 31 |
| chunks: equation | 24 | 24 |
| chunks: table | 26 | 37 |
| dropped: figure_text | 561 | 532 |
| dropped: image_text | 6 | 6 |
| dropped: page_number | 53 | 53 |
| dropped: rotated_text | 419 | 419 |
| dropped: running_head | 66 | 66 |

## Text lost (6-word sequences of a before-element found in no after-chunk or kept element)

- `2507.07955v2:e00259` in `2507.07955v2#0040` (body, p13): 15 of 15 sequences; now: {'not found': 15}; e.g. 'acc arc wino acc acc open'; 'acc hella acc piqa arc eacc'
- `2507.07955v2:e00871` in `2507.07955v2#0111` (table, p37): 13 of 64 sequences; now: {'not found': 13}; e.g. 'be modality specific perplexity on hg'; 'finding may be modality specific perplexity'
- `2507.07955v2:e00417` in `2507.07955v2#0052` (table, p17): 5 of 67 sequences; now: {'not found': 5}; e.g. 'appendix models we used downsampling ratio'; 'encoder appendix models we used downsampling'

## Real sentences now only inside table chunks (possible false-positive tables)

- `2410.00037v1:e00220` in `2410.00037v1#0051` (body, p23): 16 of 16 sequences; e.g. 'adv loss only khz hz kbps'; 'at khz khz hz kbps mimi'
- `2410.00037v1:e00056` in `2410.00037v1#0014` (body, p8): 15 of 15 sequences; e.g. 'audio min training steps lr schedule'; 'batch size audio min training steps'
- `2507.07955v2:e00896` in `2507.07955v2#0115` (body, p38): 12 of 12 sequences; e.g. 'acc acc acc acc acc acc'; 'arc arc wino open average mmlu'

## Flags that are new for their region

- `2410.00037v1#0015` (table, p8, 3.2 The Helium Text Language Model): table_ragged
- `2410.00037v1#0052` (table, p23, 5.1 Text Language Modeling): table_ragged
- `2410.00037v1#0058` (table, p25, 5.2 Audio Tokenization): table_ragged
- `2410.00037v1#0084` (table, p36, 6.1 Toxicity analysis): table_too_small
- `2410.00037v1#0087` (table, p37, 6.2 Regurgitation analysis): table_ragged
- `2410.00037v1#0120` (table, p53, Appendix A. Additional ablation on Mimi codec): table_ragged
- `2410.00037v1#0133` (table, p61, Appendix E. Safety and Toxicity): float_in_other_section
- `2410.00037v1#0134` (table, p61, Appendix E. Safety and Toxicity): float_in_other_section
- `2410.00037v1#0135` (table, p61, Appendix E. Safety and Toxicity): float_in_other_section
- `2410.00037v1#0136` (table, p61, Appendix E. Safety and Toxicity): float_in_other_section
- `2410.00037v1#0137` (table, p61, Appendix E. Safety and Toxicity): float_in_other_section
- `2410.00037v1#0138` (table, p61, Appendix E. Safety and Toxicity): float_in_other_section
- `2410.00037v1#0139` (body, p61, Appendix E. Safety and Toxicity): fragment
- `2507.07955v2#0041` (table, p13, 3.1 Language Modeling): table_ragged

## Chosen chunks, before and after (verbatim)

### 2507.07955v2#0052

**Before**

`2507.07955v2#0052`: table, p17-17, `3 Experiments > 3.2 Alternate Language Datasets`, 134 tokens; flags: table_too_small, table_no_columns

```text
Table 5: Model details and final performance on HG38. We trained two isotropic models and two H-Net models, varying the main network architecture (Transformer or Mamba-2). Each H-Net model outperforms the corresponding isotropic model. We empirically find that the E0 = M3T1 encoder architecture slightly outperforms a pure Mamba-2 encoder E0 = M4 (Appendix E.3).
models, we used a downsampling ratio of N0 = 3. All models were trained with a dmodel of 512, which was used for all
isotropic modules of H-Net (including the main network).
```

**After** (4 matching chunks)

`2507.07955v2#0048`: body, p16-17, `3 Experiments > 3.2 Alternate Language Datasets`, 467 tokens; flags: none

```text
Despite this change, both H-Net (space) and Transformer (BPE) still have highly varied downsampling ratios between ordinary (primarily English) language, Chinese, and code. On the other hand, H-Net can adhere to a target ratio regardless of dataset, chunking into concepts at appropriate ratios. Even with the Llama3 tokenizer, we find that H-Net (2-stage) scales better than BPE Transformer and H-Net (space) on both Chinese and code (Figure 5), and achieves lower compression after the decay phase (Table 4). We additionally measure the performance of each Chinese-language model on the Chinese split of XWinograd, a multilingual Winograd Schema Challenge (Muennighoff, Wang, et al. 2023), where H-Net (2-stage) is significantly better than H-Net (space) which in turn is better than Transformer (Table 4). DNA (Human Genome). DNA is a setting that presents both a unique promise and challenge for hierarchical modeling. For one, handcrafted tokens do not work well on DNA, due to the lack of segmentation cues. Additionally, the same sequence of base pairs may serve different functions (e.g., depending on whether or not the pair is inside a gene or not). Consequently, a naive BPE-based approach may not work either. On the other hand, DNA can exhibit higher resolution structure (e.g., codons, various regulatory elements), suggesting that there is room for principled hierarchical modeling. Indeed, state-of-the-art DNA models (Brixi et al. 2025) operate directly on base pairs (A, C, G, T) with implicit hierarchical structure. Thus, we evaluated four models on DNA: two isotropic models (pure Transformer and pure Mamba-2) operating at the base-pair level, and two corresponding H-Net (1-stage) with Transformer and Mamba-2 as the main network. Each model was trained on the HG38 dataset with a learning rate of 5 · 10−3 for modules at the base-pair resolution. For the H-Net models, we used a downsampling ratio of N0 = 3. All models were trained with a dmodel of 512, which was used for all isotropic modules of H-Net (including the main network).
```

`2507.07955v2#0049`: body, p16-17, `3 Experiments > 3.2 Alternate Language Datasets`, 175 tokens; flags: none

```text
For the H-Net models, we used a downsampling ratio of N0 = 3. All models were trained with a dmodel of 512, which was used for all isotropic modules of H-Net (including the main network). Previous work has shown that SSMs show improved DNA modeling ability compared to Transformers (Gu and Dao 2024), and we find that this effect is preserved when examining Transformers vs. Mamba-2 as the main network (see Table 5). This finding suggests that existing layer selection principles can be applied when deciding main network architecture. In fact, by directly comparing the perplexity curves during the stable phase of training (Figure 6), we find that H-Net models can achieve similar performance to isotropic models with just 3.6× the amount of data, a finding that holds for both choicesof main network architecture.
```

`2507.07955v2#0052`: table, p17-17, `3 Experiments > 3.2 Alternate Language Datasets`, 183 tokens; flags: none

```text
Table 5: Model details and final performance on HG38. We trained two isotropic models and two H-Net models, varying the main network architecture (Transformer or Mamba-2). Each H-Net model outperforms the corresponding isotropic model. We empirically find that the E0 = M3T1 encoder architecture slightly outperforms a pure Mamba-2 encoder E0 = M4 (Appendix E.3).
Model / Architecture | Params. | Final ppl. ↓
Transformer | ( T9 ) | 29M | 2.769
Mamba-2 | ( M10 ) | 33M | 2.757
H-Net ( M3T1 + T15 + M4 ) | 64M | 2.705
H-Net ( M3T1 + M15 + M4 ) | 66M | 2.697
```

`2507.07955v2#0053`: caption, p17-17, `3 Experiments > 3.2 Alternate Language Datasets`, 44 tokens; flags: none

```text
Figure 6: Scaling performance on HG38 during the stable phase of training. Each H-Net model achieves the same pre-decay perplexity of the corresponding isotropic model with approximately 3.6× less data.
```

### 1706.03762v7#0034

**Before**

`1706.03762v7#0034`: body, p9-10, `6 Results > 6.3 English Constituency Parsing`, 494 tokens; flags: bibliography_in_body

```text
To evaluate if the Transformer can generalize to other tasks we performed experiments on English constituency parsing. This task presents specific challenges: the output is subject to strong structural constraints and is significantly longer than the input. Furthermore, RNN sequence-to-sequence models have not been able to attain state-of-the-art results in small-data regimes [37]. We trained a 4-layer transformer with dmodel = 1024 on the Wall Street Journal (WSJ) portion of the Penn Treebank [25], about 40K training sentences. We also trained it in a semi-supervised setting, using the larger high-confidence and BerkleyParser corpora from with approximately 17M sentences [37]. We used a vocabulary of 16K tokens for the WSJ only setting and a vocabulary of 32K tokens for the semi-supervised setting. We performed only a small number of experiments to select the dropout, both attention and residual (section 5.4), learning rates and beam size on the Section 22 development set, all other parameters remained unchanged from the English-to-German base translation model. During inference, we Vinyals & Kaiser el al. (2014) [37] WSJ only, discriminative 88.3 Petrov et al. (2006) [29] WSJ only, discriminative 90.4 Zhu et al. (2013) [40] WSJ only, discriminative 90.4 Dyer et al. (2016) [8] WSJ only, discriminative 91.7 Transformer (4 layers) WSJ only, discriminative 91.3 Zhu et al. (2013) [40] semi-supervised 91.3 Huang & Harper (2009) [14] semi-supervised 91.3 McClosky et al. (2006) [26] semi-supervised 92.1 Vinyals & Kaiser el al. (2014) [37] semi-supervised 92.1 Transformer (4 layers) semi-supervised 92.7 Luong et al. (2015) [23] multi-task 93.0 Dyer et al. (2016) [8] generative 93.3 increased the maximum output length to input length + 300. We used a beam size of 21 and α = 0.3 for both WSJ only and the semi-supervised setting.
```

**After** (2 matching chunks)

`1706.03762v7#0034`: body, p9-10, `6 Results > 6.3 English Constituency Parsing`, 350 tokens; flags: none

```text
To evaluate if the Transformer can generalize to other tasks we performed experiments on English constituency parsing. This task presents specific challenges: the output is subject to strong structural constraints and is significantly longer than the input. Furthermore, RNN sequence-to-sequence models have not been able to attain state-of-the-art results in small-data regimes [37]. We trained a 4-layer transformer with dmodel = 1024 on the Wall Street Journal (WSJ) portion of the Penn Treebank [25], about 40K training sentences. We also trained it in a semi-supervised setting, using the larger high-confidence and BerkleyParser corpora from with approximately 17M sentences [37]. We used a vocabulary of 16K tokens for the WSJ only setting and a vocabulary of 32K tokens for the semi-supervised setting. We performed only a small number of experiments to select the dropout, both attention and residual (section 5.4), learning rates and beam size on the Section 22 development set, all other parameters remained unchanged from the English-to-German base translation model. During inference, we increased the maximum output length to input length + 300. We used a beam size of 21 and α = 0.3 for both WSJ only and the semi-supervised setting. Our results in Table 4 show that despite the lack of task-specific tuning our model performs sur-prisingly well, yielding better results than all previously reported models with the exception of the Recurrent Neural Network Grammar [8]. In contrast to RNN sequence-to-sequence models [37], the Transformer outperforms the Berkeley- Parser [29] even when training only on the WSJ training set of 40K sentences.
```

`1706.03762v7#0035`: table, p10-10, `6 Results > 6.3 English Constituency Parsing`, 302 tokens; flags: none

```text
Table 4: The Transformer generalizes well to English constituency parsing (Results are on Section 23 of WSJ)
Parser | Training | WSJ 23 F1
Vinyals & Kaiser el al. (2014) [37] | WSJ only, discriminative | 88.3
Petrov et al. (2006) [29] | WSJ only, discriminative | 90.4
Zhu et al. (2013) [40] | WSJ only, discriminative | 90.4
Dyer et al. (2016) [8] | WSJ only, discriminative | 91.7
Transformer (4 layers) | WSJ only, discriminative | 91.3
Zhu et al. (2013) [40] | semi-supervised | 91.3
Huang & Harper (2009) [14] | semi-supervised | 91.3
McClosky et al. (2006) [26] | semi-supervised | 92.1
Vinyals & Kaiser el al. (2014) [37] | semi-supervised | 92.1
Transformer (4 layers) | semi-supervised | 92.7
Luong et al. (2015) [23] | multi-task | 93.0
Dyer et al. (2016) [8] | generative | 93.3
```

### 1706.03762v7#0036

**Before**

`1706.03762v7#0036`: table, p10-10, `6 Results > 6.3 English Constituency Parsing`, 34 tokens; flags: table_too_small

```text
Table 4: The Transformer generalizes well to English constituency parsing (Results are on Section 23 of WSJ)
Parser | Training | WSJ 23 F1
```

**After** (1 matching chunk)

`1706.03762v7#0035`: table, p10-10, `6 Results > 6.3 English Constituency Parsing`, 302 tokens; flags: none

```text
Table 4: The Transformer generalizes well to English constituency parsing (Results are on Section 23 of WSJ)
Parser | Training | WSJ 23 F1
Vinyals & Kaiser el al. (2014) [37] | WSJ only, discriminative | 88.3
Petrov et al. (2006) [29] | WSJ only, discriminative | 90.4
Zhu et al. (2013) [40] | WSJ only, discriminative | 90.4
Dyer et al. (2016) [8] | WSJ only, discriminative | 91.7
Transformer (4 layers) | WSJ only, discriminative | 91.3
Zhu et al. (2013) [40] | semi-supervised | 91.3
Huang & Harper (2009) [14] | semi-supervised | 91.3
McClosky et al. (2006) [26] | semi-supervised | 92.1
Vinyals & Kaiser el al. (2014) [37] | semi-supervised | 92.1
Transformer (4 layers) | semi-supervised | 92.7
Luong et al. (2015) [23] | multi-task | 93.0
Dyer et al. (2016) [8] | generative | 93.3
```

### 2410.00037v1#0049

**Before**

`2410.00037v1#0049`: body, p21-22, `5 Evaluation > 5.1 Text Language Modeling`, 427 tokens; flags: table_in_text

```text
Metrics. We evaluate Helium (trained only on text data) on the following standard benchmarks: AI2 Reasoning Challenge (Clark et al., 2018, ARC), Open-Book QA (Mihaylov et al., 2018, OBQA), HellaSwag (Zellers et al., 2019, HS), WinoGrande (Sakaguchi et al., 2021, WG), Physical Interaction QA (Bisk et al., 2020, PIQA), Social Interaction QA (Sap et al., 2019), TriviaQA (Joshi et al., 2017, TQA), Natural Questions (Kwiatkowski et al., 2019, NQ) and Massive Multitask Language Understanding benchmark (Hendrycks et al., 2020, MMLU). These benchmarks cover a wide variety of tasks, including common sense reasoning, closed-book question answering or multiple choice question answering from high school and college subjects. We follow the evaluation protocol from previous work such as GPT-3 or Llama: we perform 5-shot evaluation on TriviaQA, NQ and MMLU, and 0-shot evaluation on the other datasets. On TriviaQA, we report performance on the Unfiltered and Wikipedia splits. 21 MPT 70.5 46.5 51.4 77.6 69.9 80.6 48.5 -/61.2 20.8 30.8 Falcon 73.7 47.5 53.0 76.3 68.9 80.3 47.2 -/64.6 21.0 28.0 Llama 2 75.2 45.9 58.6 77.2 69.2 78.8 48.3 -/72.1 25.7 45.3 OLMo 67.2 42.5 50.0 75.5 69.8 77.5 - -/- - 52.0
```

**After** (2 matching chunks)

`2410.00037v1#0048`: body, p21-22, `5 Evaluation > 5.1 Text Language Modeling`, 492 tokens; flags: none

```text
Metrics. We evaluate Helium (trained only on text data) on the following standard benchmarks: AI2 Reasoning Challenge (Clark et al., 2018, ARC), Open-Book QA (Mihaylov et al., 2018, OBQA), HellaSwag (Zellers et al., 2019, HS), WinoGrande (Sakaguchi et al., 2021, WG), Physical Interaction QA (Bisk et al., 2020, PIQA), Social Interaction QA (Sap et al., 2019), TriviaQA (Joshi et al., 2017, TQA), Natural Questions (Kwiatkowski et al., 2019, NQ) and Massive Multitask Language Understanding benchmark (Hendrycks et al., 2020, MMLU). These benchmarks cover a wide variety of tasks, including common sense reasoning, closed-book question answering or multiple choice question answering from high school and college subjects. We follow the evaluation protocol from previous work such as GPT-3 or Llama: we perform 5-shot evaluation on TriviaQA, NQ and MMLU, and 0-shot evaluation on the other datasets. On TriviaQA, we report performance on the Unfiltered and Wikipedia splits. 21 Baselines. As baselines, we consider existing large language models with a size around 7B parameters, and which are trained using roughly the same amount of compute as Helium. More specifically, we include models that are trained on fewer than 2.5T tokens (compared to the 2.1T tokens that are used to train Helium), namely MPT (Team, 2023), Falcon (Almazrouei et al., 2023), Llama 2 (Touvron et al., 2023b) and OLMo (Groeneveld et al., 2024). We also include Mistral and Gemma, two popular open weights models that are trained using significantly more compute than Helium. Results. We report results in Table 2, and we observe that on most benchmarks, Helium is on-par or outperforming models using similar amount of training compute. Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions.
```

`2410.00037v1#0050`: table, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 458 tokens; flags: none

```text
Table 2: Text language model evaluation. Performance on standard benchmarks for evaluating large language models, including closed book question answering, reasoning and multiple choice QA exams. We report in bold the best performing model trained on less than 2.5T tokens.
ARCe | ARCc | OBQA | HS | WG | PIQA | SIQA | TQA | NQ | MMLU
Helium | 79.6 | 55.9 | 53.6 | 76.3 | 70.0 | 79.4 | 51.0 | 59.9/72.6 | 23.3 | 54.3
MPT | 70.5 | 46.5 | 51.4 | 77.6 | 69.9 | 80.6 | 48.5 | -/61.2 | 20.8 | 30.8
Falcon | 73.7 | 47.5 | 53.0 | 76.3 | 68.9 | 80.3 | 47.2 | -/64.6 | 21.0 | 28.0
Llama 2 | 75.2 | 45.9 | 58.6 | 77.2 | 69.2 | 78.8 | 48.3 | -/72.1 | 25.7 | 45.3
OLMo | 67.2 | 42.5 | 50.0 | 75.5 | 69.8 | 77.5 | - | -/- | - | 52.0
Mistral | 80.5 | 54.9 | 52.2 | 81.0 | 74.2 | 82.2 | 47.0∗ | 62.5/- | 23.2 | 62.5
Gemma 1 | 81.5 | 53.2 | 52.8 | 81.2 | 72.3 | 81.2 | 51.8 | 63.4/- | 23.0 | 64.3
```

### 2410.00037v1#0050

**Before**

`2410.00037v1#0050`: body, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 484 tokens; flags: table_in_text

```text
Mistral 80.5 54.9 52.2 81.0 74.2 82.2 47.0∗ 62.5/- 23.2 62.5 Gemma 1 81.5 53.2 52.8 81.2 72.3 81.2 51.8 63.4/- 23.0 64.3 ✓ ✓ ✓ 23.3% 2.91 2.89 65.9±1.7 ✓ ✓ ✓ ✓ 6.5% 2.22 2.87 57.8±1.8 ✓ ✓ ✓ ✓ 10.8% 2.79 2.85 59.7±1.7 ✓ ✓ ✓ ✓ 8.1% 2.59 2.72 48.4±1.7 ✓ ✓ ✓ ✓ 8.0% 2.45 2.88 68.3±1.7 ✓ ✓ ✓ ✓ ✓ 8.1% 2.82 2.89 64.0±1.7 Baselines. As baselines, we consider existing large language models with a size around 7B parameters, and which are trained using roughly the same amount of compute as Helium. More specifically, we include models that are trained on fewer than 2.5T tokens (compared to the 2.1T tokens that are used to train Helium), namely MPT (Team, 2023), Falcon (Almazrouei et al., 2023), Llama 2 (Touvron et al., 2023b) and OLMo (Groeneveld et al., 2024). We also include Mistral and Gemma, two popular open weights models that are trained using significantly more compute than Helium. Results. We report results in Table 2, and we observe that on most benchmarks, Helium is on-par or outperforming models using similar amount of training compute. Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions. This validates the quality of our pre-training text data. 22
```

**After** (4 matching chunks)

`2410.00037v1#0048`: body, p21-22, `5 Evaluation > 5.1 Text Language Modeling`, 492 tokens; flags: none

```text
Metrics. We evaluate Helium (trained only on text data) on the following standard benchmarks: AI2 Reasoning Challenge (Clark et al., 2018, ARC), Open-Book QA (Mihaylov et al., 2018, OBQA), HellaSwag (Zellers et al., 2019, HS), WinoGrande (Sakaguchi et al., 2021, WG), Physical Interaction QA (Bisk et al., 2020, PIQA), Social Interaction QA (Sap et al., 2019), TriviaQA (Joshi et al., 2017, TQA), Natural Questions (Kwiatkowski et al., 2019, NQ) and Massive Multitask Language Understanding benchmark (Hendrycks et al., 2020, MMLU). These benchmarks cover a wide variety of tasks, including common sense reasoning, closed-book question answering or multiple choice question answering from high school and college subjects. We follow the evaluation protocol from previous work such as GPT-3 or Llama: we perform 5-shot evaluation on TriviaQA, NQ and MMLU, and 0-shot evaluation on the other datasets. On TriviaQA, we report performance on the Unfiltered and Wikipedia splits. 21 Baselines. As baselines, we consider existing large language models with a size around 7B parameters, and which are trained using roughly the same amount of compute as Helium. More specifically, we include models that are trained on fewer than 2.5T tokens (compared to the 2.1T tokens that are used to train Helium), namely MPT (Team, 2023), Falcon (Almazrouei et al., 2023), Llama 2 (Touvron et al., 2023b) and OLMo (Groeneveld et al., 2024). We also include Mistral and Gemma, two popular open weights models that are trained using significantly more compute than Helium. Results. We report results in Table 2, and we observe that on most benchmarks, Helium is on-par or outperforming models using similar amount of training compute. Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions.
```

`2410.00037v1#0049`: body, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 55 tokens; flags: none

```text
Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions. This validates the quality of our pre-training text data. 22
```

`2410.00037v1#0050`: table, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 458 tokens; flags: none

```text
Table 2: Text language model evaluation. Performance on standard benchmarks for evaluating large language models, including closed book question answering, reasoning and multiple choice QA exams. We report in bold the best performing model trained on less than 2.5T tokens.
ARCe | ARCc | OBQA | HS | WG | PIQA | SIQA | TQA | NQ | MMLU
Helium | 79.6 | 55.9 | 53.6 | 76.3 | 70.0 | 79.4 | 51.0 | 59.9/72.6 | 23.3 | 54.3
MPT | 70.5 | 46.5 | 51.4 | 77.6 | 69.9 | 80.6 | 48.5 | -/61.2 | 20.8 | 30.8
Falcon | 73.7 | 47.5 | 53.0 | 76.3 | 68.9 | 80.3 | 47.2 | -/64.6 | 21.0 | 28.0
Llama 2 | 75.2 | 45.9 | 58.6 | 77.2 | 69.2 | 78.8 | 48.3 | -/72.1 | 25.7 | 45.3
OLMo | 67.2 | 42.5 | 50.0 | 75.5 | 69.8 | 77.5 | - | -/- | - | 52.0
Mistral | 80.5 | 54.9 | 52.2 | 81.0 | 74.2 | 82.2 | 47.0∗ | 62.5/- | 23.2 | 62.5
Gemma 1 | 81.5 | 53.2 | 52.8 | 81.2 | 72.3 | 81.2 | 51.8 | 63.4/- | 23.0 | 64.3
```

`2410.00037v1#0051`: table, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 348 tokens; flags: table_ragged, float_in_other_section

```text
Table 3: Ablation study on hyperparameters of the Mimi codec. We evaluate semantic modeling by reporting the error rate on a phonetic ABX discriminability task. To evaluate reconstruction quality, we compute VisQOL and MOSNet and collect human judgments with a MUSHRA protocol. “Quantization rate” refers to applying quantization to the latent space only 50% of the time during training (independently from quantizer dropout), as described in Section 3.3.
Quantization | Transformer | Transformer | WavLM | Split
Rate | in encoder | in decoder | distillation | quantizer | ABX (↓) | VisQOL (↑) | MOSNet (↑) | MUSHRA (↑)
✓ | ✓ | ✓ | 23.3% | 2.91 | 2.89 | 65.9±1.7
✓ | ✓ | ✓ | ✓ | 6.5% | 2.22 | 2.87 | 57.8±1.8
✓ | ✓ | ✓ | ✓ | 10.8% | 2.79 | 2.85 | 59.7±1.7
✓ | ✓ | ✓ | ✓ | 8.1% | 2.59 | 2.72 | 48.4±1.7
✓ | ✓ | ✓ | ✓ | 8.0% | 2.45 | 2.88 | 68.3±1.7
✓ | ✓ | ✓ | ✓ | ✓ | 8.1% | 2.82 | 2.89 | 64.0±1.7
```

### 2410.00037v1#0052

**Before**

`2410.00037v1#0052`: table, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 136 tokens; flags: table_too_small, table_ragged

```text
Table 2: Text language model evaluation. Performance on standard benchmarks for evaluating large language models, including closed book question answering, reasoning and multiple choice QA exams. We report in bold the best performing model trained on less than 2.5T tokens.
ARCe | ARCc | OBQA | HS | WG | PIQA | SIQA | TQA | NQ | MMLU
Helium | 79.6 | 55.9 | 53.6 | 76.3 | 70.0 | 79.4 | 51.0 | 59.9/72.6 | 23.3 | 54.3
```

**After** (1 matching chunk)

`2410.00037v1#0050`: table, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 458 tokens; flags: none

```text
Table 2: Text language model evaluation. Performance on standard benchmarks for evaluating large language models, including closed book question answering, reasoning and multiple choice QA exams. We report in bold the best performing model trained on less than 2.5T tokens.
ARCe | ARCc | OBQA | HS | WG | PIQA | SIQA | TQA | NQ | MMLU
Helium | 79.6 | 55.9 | 53.6 | 76.3 | 70.0 | 79.4 | 51.0 | 59.9/72.6 | 23.3 | 54.3
MPT | 70.5 | 46.5 | 51.4 | 77.6 | 69.9 | 80.6 | 48.5 | -/61.2 | 20.8 | 30.8
Falcon | 73.7 | 47.5 | 53.0 | 76.3 | 68.9 | 80.3 | 47.2 | -/64.6 | 21.0 | 28.0
Llama 2 | 75.2 | 45.9 | 58.6 | 77.2 | 69.2 | 78.8 | 48.3 | -/72.1 | 25.7 | 45.3
OLMo | 67.2 | 42.5 | 50.0 | 75.5 | 69.8 | 77.5 | - | -/- | - | 52.0
Mistral | 80.5 | 54.9 | 52.2 | 81.0 | 74.2 | 82.2 | 47.0∗ | 62.5/- | 23.2 | 62.5
Gemma 1 | 81.5 | 53.2 | 52.8 | 81.2 | 72.3 | 81.2 | 51.8 | 63.4/- | 23.0 | 64.3
```

### 2410.00037v1#0053

**Before**

`2410.00037v1#0053`: table, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 151 tokens; flags: table_too_small, table_ragged, float_in_other_section

```text
Table 3: Ablation study on hyperparameters of the Mimi codec. We evaluate semantic modeling by reporting the error rate on a phonetic ABX discriminability task. To evaluate reconstruction quality, we compute VisQOL and MOSNet and collect human judgments with a MUSHRA protocol. “Quantization rate” refers to applying quantization to the latent space only 50% of the time during training (independently from quantizer dropout), as described in Section 3.3.
Quantization | Transformer | Transformer | WavLM | Split
Rate | in encoder | in decoder | distillation | quantizer | ABX (↓) | VisQOL (↑) | MOSNet (↑) | MUSHRA (↑)
```

**After** (1 matching chunk)

`2410.00037v1#0051`: table, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 348 tokens; flags: table_ragged, float_in_other_section

```text
Table 3: Ablation study on hyperparameters of the Mimi codec. We evaluate semantic modeling by reporting the error rate on a phonetic ABX discriminability task. To evaluate reconstruction quality, we compute VisQOL and MOSNet and collect human judgments with a MUSHRA protocol. “Quantization rate” refers to applying quantization to the latent space only 50% of the time during training (independently from quantizer dropout), as described in Section 3.3.
Quantization | Transformer | Transformer | WavLM | Split
Rate | in encoder | in decoder | distillation | quantizer | ABX (↓) | VisQOL (↑) | MOSNet (↑) | MUSHRA (↑)
✓ | ✓ | ✓ | 23.3% | 2.91 | 2.89 | 65.9±1.7
✓ | ✓ | ✓ | ✓ | 6.5% | 2.22 | 2.87 | 57.8±1.8
✓ | ✓ | ✓ | ✓ | 10.8% | 2.79 | 2.85 | 59.7±1.7
✓ | ✓ | ✓ | ✓ | 8.1% | 2.59 | 2.72 | 48.4±1.7
✓ | ✓ | ✓ | ✓ | 8.0% | 2.45 | 2.88 | 68.3±1.7
✓ | ✓ | ✓ | ✓ | ✓ | 8.1% | 2.82 | 2.89 | 64.0±1.7
```
