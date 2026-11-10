# Parse review: the 10 worst chunks (setting s512-o64)

Nothing has been fixed. These chunks come from the first version of `ingest/ingest.py`, exactly as it ran. The page renders are in `data/index/audit_clips/` (gitignored, along with the rest of `data/index/`).

## How they were chosen

1. `ingest/audit.py` runs named detectors over all 321 chunks: flattened exponents, bad glyphs, numbers running in a row inside prose, ragged or one-column tables, Table captions with no table, empty or operator-free equations, lone-letter maths in prose, missed headings, floats filed under another section, non-references under References, and others. 107 chunks were flagged. The full ranking with evidence is in `data/index/s512-o64/audit.jsonl`.
2. Detectors that mostly flag non-damage were set aside: floats placed away from their first mention (LaTeX does that), page back-references in Moshi's bibliography, and split accents in author names (real, 33 chunks, but rarely what a question depends on).
3. I read the top 25 or so in full, and traced missing pieces in `elements.jsonl` to see where they went (dropped, moved to another chunk, or split across types).
4. I rendered the PDF region for each finalist and compared it with the chunk text. All ten are confirmed against the page image.
5. Ranked by consequence: would a question that depends on this content get no answer or a wrong one? One example per systemic cause, with the cause's scope noted.

## Causes behind them (diagnosis only; nothing changed yet)

- **Table regions anchored on captions** stop too early when table rows extract as full-width lines that look like prose (Moshi). They also swallow a table that sits beside a figure (Dynamic Chunking p17), and lose a table that starts right where a paragraph continues across a page break (Attention p10). Five Table captions have no table chunk, and 14 table chunks have two rows or fewer.
- **Empty cells are dropped** when rebuilding rows, so values shift into the wrong columns (Attention Tables 2 and 3).
- **Superscripts are flattened** into the base text: 10^18 becomes 1018, and (D^s)^2 becomes (Ds)2.
- **The heading rule needs bold**, so Moshi's small-caps third-level headings (8) and Dynamic Chunking's '2 H-Net Architecture' were missed.
- **Page numbers sit above the 92% bottom-margin cut-off** in Moshi: 54 leaked into body text.
- **Equations are assembled per block**, so a multi-block equation is split across types, and an equation with notes beside it is taken for prose.

Runners-up not in the ten: hex bytes and spaced-out letters from Figure 4 in Dynamic Chunking leaking into prose (#0044); Moshi Table 18 (ALERT) as four body chunks with no column names (#0142-#0145); Attention Figures 3-5 captions filed under References (#0043-#0045).

Not a parse error, but worth knowing for the retrieval write-up: Attention v7 says 41.8 BLEU on English-to-French in the abstract and Table 2, and 41.0 in Section 6.1.

## 1. Broken table: rows missing entirely

`2507.07955v2#0052`: table, page 17, section `3 Experiments > 3.2 Alternate Language Datasets`, 134 tokens. Render: `data/index/audit_clips/hnet_p17_t4_t5_fig6.png`

**What's wrong.** The chunk labelled Table 5 holds the caption plus two lines of body text, and none of the table. Table 5 sits beside Figure 6, and the region assigned to Figure 6's caption swallowed it, so all four rows (Transformer (T9) 29M 2.769; Mamba-2 (M10) 33M 2.757; H-Net (M3T1+T15+M4) 64M 2.705; H-Net (M3T1+M15+M4) 66M 2.697) were dropped as figure text. The last row of Table 4 on the same page (H-Net (2-stage) 5.81 T30 0.7032 0.663 7.23 T28 0.3161, the best Chinese result) was dropped the same way. No chunk contains the HG38 final perplexities.

**A question it breaks.** What final perplexity did the Mamba-based H-Net reach on HG38? (2.697)

**Chunk text, verbatim:**

```text
Table 5: Model details and final performance on HG38. We trained two isotropic models and two H-Net models, varying the main network architecture (Transformer or Mamba-2). Each H-Net model outperforms the corresponding isotropic model. We empirically find that the E0 = M3T1 encoder architecture slightly outperforms a pure Mamba-2 encoder E0 = M4 (Appendix E.3).
models, we used a downsampling ratio of N0 = 3. All models were trained with a dmodel of 512, which was used for all
isotropic modules of H-Net (including the main network).
```

## 2. Broken table: rows spliced into a sentence

`1706.03762v7#0034`: body, page 9-10, section `6 Results > 6.3 English Constituency Parsing`, 494 tokens. Render: `data/index/audit_clips/attn_p10_table4.png`

**What's wrong.** Table 4's 13 rows were parsed as body text and inserted into the sentence that crosses the page break: "During inference, we Vinyals & Kaiser el al. (2014) [37] WSJ only, discriminative 88.3 ... Dyer et al. (2016) [8] generative 93.3 increased the maximum output length to input length + 300." The Table 4 chunk (1706.03762v7#0036) holds only the caption and the header row 'Parser | Training | WSJ 23 F1'.

**A question it breaks.** What F1 did the 4-layer Transformer reach in the semi-supervised setting? (92.7: present, but cut off from its table, inside a broken sentence)

**Chunk text, verbatim:**

```text
To evaluate if the Transformer can generalize to other tasks we performed experiments on English constituency parsing. This task presents specific challenges: the output is subject to strong structural constraints and is significantly longer than the input. Furthermore, RNN sequence-to-sequence models have not been able to attain state-of-the-art results in small-data regimes [37]. We trained a 4-layer transformer with dmodel = 1024 on the Wall Street Journal (WSJ) portion of the Penn Treebank [25], about 40K training sentences. We also trained it in a semi-supervised setting, using the larger high-confidence and BerkleyParser corpora from with approximately 17M sentences [37]. We used a vocabulary of 16K tokens for the WSJ only setting and a vocabulary of 32K tokens for the semi-supervised setting. We performed only a small number of experiments to select the dropout, both attention and residual (section 5.4), learning rates and beam size on the Section 22 development set, all other parameters remained unchanged from the English-to-German base translation model. During inference, we Vinyals & Kaiser el al. (2014) [37] WSJ only, discriminative 88.3 Petrov et al. (2006) [29] WSJ only, discriminative 90.4 Zhu et al. (2013) [40] WSJ only, discriminative 90.4 Dyer et al. (2016) [8] WSJ only, discriminative 91.7 Transformer (4 layers) WSJ only, discriminative 91.3 Zhu et al. (2013) [40] semi-supervised 91.3 Huang & Harper (2009) [14] semi-supervised 91.3 McClosky et al. (2006) [26] semi-supervised 92.1 Vinyals & Kaiser el al. (2014) [37] semi-supervised 92.1 Transformer (4 layers) semi-supervised 92.7 Luong et al. (2015) [23] multi-task 93.0 Dyer et al. (2016) [8] generative 93.3 increased the maximum output length to input length + 300. We used a beam size of 21 and α = 0.3 for both WSJ only and the semi-supervised setting.
```

## 3. Broken table: two tables run together, column positions lost

`2410.00037v1#0050`: body, page 22, section `5 Evaluation > 5.1 Text Language Modeling`, 484 tokens. Render: `data/index/audit_clips/moshi_p22_t2_t3.png`

**What's wrong.** Starts with the last two rows of Table 2 (Mistral, Gemma 1), then all six rows of Table 3 as an unlabelled run ('✓ ✓ ✓ 23.3% 2.91 2.89 65.9±1.7 ✓ ✓ ✓ ✓ 6.5% ...'), then prose, then the page number '22'. Table 3's checkmarks mean something only by column (which ablation component is switched on), and the columns are gone, so the six rows can't be told apart. The Table 2 chunk (#0052) keeps the header and only the Helium row. MPT, Falcon, Llama 2 and OLMo are at the end of body chunk #0049, after the page number '21'. The Table 3 chunk (#0053) keeps only its two header rows.

**A question it breaks.** Which Mimi codec ablation has the lowest ABX error? / What MMLU score did Llama 2 get?

**Chunk text, verbatim:**

```text
Mistral 80.5 54.9 52.2 81.0 74.2 82.2 47.0∗ 62.5/- 23.2 62.5 Gemma 1 81.5 53.2 52.8 81.2 72.3 81.2 51.8 63.4/- 23.0 64.3 ✓ ✓ ✓ 23.3% 2.91 2.89 65.9±1.7 ✓ ✓ ✓ ✓ 6.5% 2.22 2.87 57.8±1.8 ✓ ✓ ✓ ✓ 10.8% 2.79 2.85 59.7±1.7 ✓ ✓ ✓ ✓ 8.1% 2.59 2.72 48.4±1.7 ✓ ✓ ✓ ✓ 8.0% 2.45 2.88 68.3±1.7 ✓ ✓ ✓ ✓ ✓ 8.1% 2.82 2.89 64.0±1.7 Baselines. As baselines, we consider existing large language models with a size around 7B parameters, and which are trained using roughly the same amount of compute as Helium. More specifically, we include models that are trained on fewer than 2.5T tokens (compared to the 2.1T tokens that are used to train Helium), namely MPT (Team, 2023), Falcon (Almazrouei et al., 2023), Llama 2 (Touvron et al., 2023b) and OLMo (Groeneveld et al., 2024). We also include Mistral and Gemma, two popular open weights models that are trained using significantly more compute than Helium. Results. We report results in Table 2, and we observe that on most benchmarks, Helium is on-par or outperforming models using similar amount of training compute. Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions. This validates the quality of our pre-training text data. 22
```

## 4. Garbled numbers: every exponent flattened, columns shifted

`1706.03762v7#0029`: table, page 8, section `5 Training > 5.4 Regularization`, 358 tokens. Render: `data/index/audit_clips/attn_p8_table2.png`

**What's wrong.** All 14 training costs lose their exponent: 3.3·10^18 reads '3.3 · 1018' and 1.0·10^20 reads '1.0 · 1020'. Empty cells are dropped, so values slide left: 'Deep-Att + PosUnk [39] | 39.2 | 1.0 · 1020' no longer says that 39.2 is EN-FR or that the cost is the EN-FR cost. The header is broken across three rows. The table is filed under 5.4 Regularization, although the text first discusses it in 6.1 Machine Translation.

**A question it breaks.** How much did it cost to train the base Transformer? (3.3·10^18 FLOPs; the chunk says '3.3 · 1018')

**Chunk text, verbatim:**

```text
Table 2: The Transformer achieves better BLEU scores than previous state-of-the-art models on the English-to-German and English-to-French newstest2014 tests at a fraction of the training cost.
BLEU | Training Cost (FLOPs)
Model
EN-DE | EN-FR | EN-DE | EN-FR
ByteNet [18] | 23.75
Deep-Att + PosUnk [39] | 39.2 | 1.0 · 1020
GNMT + RL [38] | 24.6 | 39.92 | 2.3 · 1019 | 1.4 · 1020
ConvS2S [9] | 25.16 | 40.46 | 9.6 · 1018 | 1.5 · 1020
MoE [32] | 26.03 | 40.56 | 2.0 · 1019 | 1.2 · 1020
Deep-Att + PosUnk Ensemble [39] | 40.4 | 8.0 · 1020
GNMT + RL Ensemble [38] | 26.30 | 41.16 | 1.8 · 1020 | 1.1 · 1021
ConvS2S Ensemble [9] | 26.36 | 41.29 | 7.7 · 1019 | 1.2 · 1021
Transformer (base model) | 27.3 | 38.1 | 3.3 · 1018
Transformer (big) | 28.4 | 41.8 | 2.3 · 1019
```

## 5. Broken table: blank cells dropped, values lose their columns

`1706.03762v7#0033`: table, page 9, section `6 Results > 6.2 Model Variations`, 507 tokens. Render: `data/index/audit_clips/attn_p9_table3.png`

**What's wrong.** Blank cells (meaning 'same as base') are dropped, so each variant's values slide left and lose their column. In group (D), '0.0 | 5.77 | 24.6' sets P_drop = 0 and '0.0 | 4.67 | 25.3' sets ε_ls = 0. They look identical in shape, and nothing says which column changed. The group labels (A), (B) and (D) sit on rows of their own, and 'params ×10^6' became '×106'.

**A question it breaks.** What happens to BLEU without label smoothing? (25.3, indistinguishable from the no-dropout row, 24.6)

**Chunk text, verbatim:**

```text
Table 3: Variations on the Transformer architecture. Unlisted values are identical to those of the base model. All metrics are on the English-to-German translation development set, newstest2013. Listed perplexities are per-wordpiece, according to our byte-pair encoding, and should not be compared to per-word perplexities.
train | PPL | BLEU | params
N | dmodel | dff | h | dk | dv | Pdrop | ϵls | steps | (dev) | (dev) | ×106
base | 6 | 512 | 2048 | 8 | 64 | 64 | 0.1 | 0.1 | 100K | 4.92 | 25.8 | 65
1 | 512 | 512 | 5.29 | 24.9
4 | 128 | 128 | 5.00 | 25.5
(A)
16 | 32 | 32 | 4.91 | 25.8
32 | 16 | 16 | 5.01 | 25.4
16 | 5.16 | 25.1 | 58
(B)
32 | 5.01 | 25.4 | 60
2 | 6.11 | 23.7 | 36
4 | 5.19 | 25.3 | 50
8 | 4.88 | 25.5 | 80
(C) | 256 | 32 | 32 | 5.75 | 24.5 | 28
1024 | 128 | 128 | 4.66 | 26.0 | 168
1024 | 5.12 | 25.4 | 53
4096 | 4.75 | 26.2 | 90
0.0 | 5.77 | 24.6
0.2 | 4.95 | 25.5
(D)
0.0 | 4.67 | 25.3
0.2 | 5.47 | 25.7
(E) | positional embedding instead of sinusoids | 4.92 | 25.7
big | 6 | 1024 | 4096 | 16 | 0.3 | 300K | 4.33 | 26.4 | 213
```

## 6. Lost equation: fraction and denominator gone

`2507.07955v2#0018`: equation, page 6, section `1 Introduction > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 53 tokens. Render: `data/index/audit_clips/hnet_p6_eq4.png`

**What's wrong.** Equation (4) is p_t = ½(1 − q_tᵀk_{t−1} / (‖q_t‖‖k_{t−1}‖)). The chunk reads 'pt= 1 1 − q⊤tkt−1 ∈[0, 1]', with two invisible control characters (U+0012, U+0013) where the large parentheses were. The '2' went into a separate body element and '∥qt∥∥kt−1∥' into a separate equation element, so the ½ and the cosine-similarity normalisation are missing. The section path also starts with '1 Introduction' (see item 9).

**A question it breaks.** How does the routing module compute boundary probabilities?

**Chunk text, verbatim:**

```text
qt= Wqˆxt, kt= Wkˆxt, pt= 1 1 − q⊤tkt−1  ∈[0, 1], bt= 1{pt≥0.5}, (4)
```

## 7. Lost equation: chunk is empty

`2410.00037v1#0038`: equation, page 16, section `3 Model > 3.4 Generative audio modeling`, 3 tokens. Render: `data/index/audit_clips/moshi_p16_eq6.png`

**What's wrong.** The equation (6) chunk contains only ' (6)'. The five-line definition of V (V_{s,1} = W_s aligned text tokens; V_{s,2} = A_{s,1} ...; V_{s,1+Q+q} = A′_{s−τ,q} ...) has notes on the right, so it was classified as prose and merged into body text with the lines interleaved: 'Vs,1+qVs,1+Q+1 = As−τ,q= A′s,1 if s ≥τ + 1, 1 < q ≤Q ...'.

**A question it breaks.** Which streams does Moshi model jointly, and in what order?

**Chunk text, verbatim:**

```text
 (6)
```

## 8. Wrong section, plus a page number inside a sentence

`2410.00037v1#0031`: body, page 14-15, section `3 Model > 3.4 Generative audio modeling`, 490 tokens. Render: `data/index/audit_clips/moshi_p14_bottom.png`

**What's wrong.** The headings '3.4.3 Multi-stream modeling' and '3.4.4 Inner Monologue' are inside this chunk's text, so the Inner Monologue description is filed under 3.4. Moshi sets third-level headings in small caps, not bold, and the heading rule needs bold, so all eight of them were missed. The page number '14' sits mid-sentence ('given two streams of audios 14 (At,q)'). Moshi's page numbers are just above the bottom-margin cut-off, and 54 leaked into the text. Equation (4) appears here only as the placeholder '[equation (4)]'.

**A question it breaks.** Anything filtered by section, e.g. 'What is Inner Monologue?' restricted to its own section.

**Chunk text, verbatim:**

```text
Lemercier et al. (2024) further show a connection between the mutual information between the sub-sequences at a given step, and the quality of the generation: naturally, the more complex the interdependence, the more powerful a model will be needed to estimate them. As shown in Section 5.3, introducing a delay of 1 or 2 steps between the semantic and acoustic features greatly improves the quality of the generation. This allows the Temporal, larger, Transformer to model the inter-dependence between semantic and acoustic features. Formally, given a delay τ ∈N, we have, for all steps s  [equation (4)] Note that using RQ-Transformers to model audio was successfully used by Yang et al. (2023) and Zhu et al. (2024). We introduce here the use of per-codebook weights in the Depth Transformer, and the use of the acoustic delay. Compared with (Zhu et al., 2024) which first generates all the semantic tokens, we generate them jointly with the acoustic tokens, which allows for the first time a streaming modeling of semantic and acoustic tokens jointly. 3.4.3 Multi-stream modeling Modeling a single stream of audio is not sufficient to fully model a conversation. Our framework can be extended to modeling a two-speaker conversation: given two streams of audios 14 (At,q) and (A′t,q), we simply apply the acoustic delay to both, and concatenate them into V , extending Equation 4. In practice, A will correspond to Moshi, while A′ models the user. 3.4.4 Inner Monologue While operating purely in the audio domain already yields convincing results (see Table 7), we observe that having Moshi also model the textual representation of its own speech is providing a scaffolding that increases the linguistic quality of its generation. Formally, we define a text stream W ∈{1, . . . , NW }T derived from the sequence of text tokens obtainedby applying the SentencePiece tokenizer (Kudo and Richardson, 2018) to the transcription of the audio corresponding to Moshi with Whisper (Radford et al., 2023), as described after. We insert W as the first sub-sequence in V , such that it acts as a prefix to the generation of semantic tokens.
```

## 9. Wrong section: a top-level heading missed

`2507.07955v2#0008`: body, page 4, section `1 Introduction`, 350 tokens. Render: `data/index/audit_clips/hnet_p4_heading.png`

**What's wrong.** The heading '2 H-Net Architecture' is inside an Introduction chunk, so Section 2's opening paragraph is filed under '1 Introduction', and every 2.x chunk's path starts '1 Introduction > ...'. Footnote markers are glued to words: 'code5', 'checkpoints6'.

**A question it breaks.** What does Section 2 describe? / any section filter on Section 2.

**Chunk text, verbatim:**

```text
A byte-level 2-stage H-Net overtakes the perplexity of a strong tokenized Transformer after just 30B training bytes, with the gap widening throughout training, and matches the downstream evaluations of the tokenized Transformer of twice its size. Finally, H-Nets realize the benefits of overcoming tokenization: • Robustness. Without special data mixes, the pretrained H-Net is dramatically more robust to textual perturbations than the token-based Transformer, as evaluated on the noisy HellaSwag suite of benchmarks. • Interpretability. Qualitative visualizations of learned boundaries reveal that H-Net automatically discovers semantically coherent units without explicit supervision, validating that end-to-end learning successfully detects the structural patterns traditionally imposed through handcrafted tokenization. • Other languages. H-Net’s improvements are even more pronounced on languages without obvious segmentation cues, including Chinese and code (59.9 →66.3 on XWinograd-zh compared to tokenized Transformer) and DNA language modeling (3.6× improved data efficiency compared to isotropic models). We publicly release model code5 and pretrained checkpoints6. 2 H-Net Architecture H-Nets are defined as hierarchical U-Net-like networks, but with data-dependent dynamic subsampling that is learned end-to-end together with the rest of the model. We first introduce H-Net’s hierarchical architecture for multi-level processing, establishing key design principles (Section 2.1). We then present our dynamic chunking mechanism that learns content-aware compression through standard optimization (Section 2.2). Next, we detail architectural and optimization enhancements specifically tailored for hierarchical sequence modeling (Section 2.3). Finally, we explain how H-Net preserves autoregressive properties throughout its hierarchical structure during both training and inference (Section 2.4).
```

## 10. Garbled numbers and a table in body text

`2507.07955v2#0040`: body, page 12-13, section `3 Experiments > 3.1 Language Modeling`, 468 tokens. Render: `data/index/audit_clips/hnet_p13_table2.png`

**What's wrong.** Footnote 14's two lines come out in reverse order and lose their superscripts: 12(D^s)^2 reads '12(Ds)2' and 6(D^s)^2 reads '6(Ds)2'. The footnote marker is glued on ('stage s.14Just'). Then Table 2's header and first nine rows run on as body text, with the header scrambled ('acc ↑LMB. acc_n ↑Hella. acc ↑PIQA ARC-eacc ↑'), so each number's column is lost. The merged 'Byte' input cell attaches to 'SpaceByte++'. The rest of the table is in #0041, and the caption is alone in #0043.

**A question it breaks.** What HellaSwag accuracy did H-Net (2-stage) reach at XL scale? (62.2)

**Chunk text, verbatim:**

```text
Transformer layers have 12(Ds)2 parameters in stage s.14Just as in the original Mamba (Gu and Dao 2024) and Mamba-2 (Dao and Gu 2024) blocks, our Mamba layers have roughly 6(Ds)2 parameters and Model Input GFLOPs/Byte F-Edubpb ↓ acc ↑LMB. acc_n ↑Hella. acc ↑PIQA ARC-eacc ↑ acc_n ↑ARC-c Wino.acc ↑ acc_n ↑Open. Averageacc ↑ #FLOPs matched to GPT-3 Large Transformer Token 0.42 0.756 45.0 54.5 72.3 69.9 36.3 55.9 38.8 53.3 LlamaByte 0.42 0.859 37.0 40.5 64.7 55.1 26.7 52.3 32.4 44.1 LlamaByte (Global) 0.95 0.845 36.4 41.5 65.7 57.2 27.1 49.8 32.2 44.3 MambaByte 0.42 0.845 32.9 42.0 66.2 55.9 28.1 51.7 33.2 44.3 SpaceByte 0.41 0.791 43.0 49.0 69.0 63.3 33.5 53.3 35.0 49.4 SpaceByte++ Byte 0.42 0.760 48.0 55.7 71.3 67.9 35.4 57.5 39.6 53.6 H-Net (pool) 0.42 0.780 43.2 54.7 69.7 67.9 34.7 54.8 36.4 51.6 H-Net (space) 0.42 0.755 46.7 55.9 72.4 68.8 34.6 57.6 38.0 53.4
```
