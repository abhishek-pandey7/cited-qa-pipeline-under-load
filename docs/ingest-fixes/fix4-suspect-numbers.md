# Fix 4: mark suspect numbers (no repair)

Baseline is `data/index/fix3`. The ids below are fix-3 ids. In v1 they were `1706.03762v7#0029` (Table 2), `2507.07955v2#0018` (eq. 4), `2410.00037v1#0038` (eq. 6), and `2507.07955v2#0040` (footnote 14 and Table 2).

## What changed

Nothing is repaired: chunk text is byte-for-byte the same as after fix 3. Affected chunks get `extra.suspect_numbers`, a list of `{reason, token}` entries. `token` is the exact text as it appears in the chunk, or empty when the reason covers the whole chunk. A number check can match a sentence's numbers against these tokens and treat matches as low confidence. It can ignore entries whose reason is a footnote marker.

How entries are found, from page geometry rather than text patterns:

| Reason | How it's detected |
|---|---|
| superscript with digits flattened into the text | A span with digits, at most 0.85× the row's main font size, raised more than 15% of that size above the row's baseline. Covers `1020` (10^20), `d2`, `6(Ds)2`, `10−4`, and stage superscripts like `E0` (E^0). |
| subscript digits flattened onto a number | Same, but lowered, and only directly after a digit. |
| footnote marker glued to the preceding word | A raised number matching a footnote number on the same page, not after a digit or a minus sign. Examples: `checkpoints6`, `Siri2`. |
| looks like a power of ten with its exponent flattened | Text backup for the above: `3.3 · 1018`. |
| control or private-use glyphs where brackets or braces were lost | U+0000-001F or U+E000-F8FF in the text (eq. 4's big parentheses, Moshi eq. 4's brace). |
| equation assembled from N text blocks | The equation was merged from 2 or more blocks, so fractions and layout may be lost. |
| equation text missing | The equation came out as only its number (Moshi eq. 6). |
| probably holds the flattened content of equation N | Body text overlapping an equation that came out empty. |
| stray piece of equation / part of an equation split into several pieces | A tiny numeric body element, or another equation element, inside an equation's band (eq. 4's `2` and its denominator). |

## Effect

- 90 of 317 chunks carry at least one entry. 61 have a real number risk (34 body, 15 equations, 8 tables, 4 captions); the other 29 carry only footnote markers.
- Everything the audit flags as number damage carries an entry: `exponent_flattened`, `bad_glyph`, and `equation_fragment`.
- The two `equation_no_operator` chunks (Moshi p19) are not marked. They're `{{context}}`, a prompt template misclassified as an equation, and contain no numbers.

## What it broke, or what the marks miss

- Audit flags don't move (90 → 90): the audit has no detector for this metadata, and the text is unchanged.
- **Inline fractions whose numerator isn't raised enough are missed,** and so are subscripts not following a digit (`N0`, `D1` from N_0 and D_1). By design, subscript indices aren't values.
- **Stage superscripts in Dynamic Chunking (`E0`, `D0`, `N0`, `L0`) are marked as "superscript with digits".** They're notation rather than values, and they make up about a third of the remaining superscript entries. A number check that only reads numbers next to units or comparisons won't be affected by them.
- **The first attempt labelled every raised number "superscript"** (63 of 181 body chunks), which would make a number check distrust a third of the body text. Splitting out footnote markers fixed most of that. Finding footnote numbers needed a direct look at small rows, because Moshi's multi-line footnotes don't pass `is_footnote` (a separate, older issue). One exponent, `10−6`, was briefly mislabelled a footnote marker because footnote 6 was on the same page; a raised number after a minus sign or digit is now never a footnote marker.

## Audit flags

Flagged chunks: 90 of 317 before, 90 of 317 after.

| detector | before | after |
|---|---|---|
| stray_accent | 33 | 33 |
| float_in_other_section | 28 | 28 |
| table_ragged | 14 | 14 |
| table_in_text | 10 | 10 |
| hyphen_break | 6 | 6 |
| bad_glyph | 3 | 3 |
| not_a_reference | 3 | 3 |
| fragment | 2 | 2 |
| math_in_text | 2 | 2 |
| equation_no_operator | 2 | 2 |
| table_too_small | 1 | 1 |
| exponent_flattened | 1 | 1 |
| table_no_columns | 1 | 1 |
| equation_fragment | 1 | 1 |
| not_bibliography | 1 | 1 |

## Chunk types and dropped elements

| | before | after |
|---|---|---|
| chunks: bibliography | 44 | 44 |
| chunks: body | 181 | 181 |
| chunks: caption | 31 | 31 |
| chunks: equation | 24 | 24 |
| chunks: table | 37 | 37 |
| dropped: figure_text | 532 | 532 |
| dropped: image_text | 6 | 6 |
| dropped: page_number | 119 | 119 |
| dropped: rotated_text | 419 | 419 |
| dropped: running_head | 66 | 66 |

## Text lost (6-word sequences of a before-element found in no after-chunk or kept element)

- none

## Real sentences now only inside table chunks (possible false-positive tables)

- none

## Flags that are new for their region

- none

## Chosen chunks, before and after (verbatim)

### 1706.03762v7#0029

**Before**

`1706.03762v7#0029`: table, p8-8, `5 Training > 5.4 Regularization`, 358 tokens; flags: exponent_flattened, table_ragged, float_in_other_section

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

**After** (1 matching chunk)

`1706.03762v7#0029`: table, p8-8, `5 Training > 5.4 Regularization`, 358 tokens; flags: exponent_flattened, table_ragged, float_in_other_section; suspect_numbers: [{'reason': 'superscript with digits flattened into the text', 'token': '1020'}, {'reason': 'superscript with digits flattened into the text', 'token': '1019'}, {'reason': 'superscript with digits flattened into the text', 'token': '1018'}, {'reason': 'superscript with digits flattened into the text', 'token': '1021'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '1.0 · 1020'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '2.3 · 1019'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '1.4 · 1020'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '9.6 · 1018'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '1.5 · 1020'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '2.0 · 1019'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '1.2 · 1020'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '8.0 · 1020'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '1.8 · 1020'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '1.1 · 1021'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '7.7 · 1019'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '1.2 · 1021'}, {'reason': 'looks like a power of ten with its exponent flattened', 'token': '3.3 · 1018'}]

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

### 2507.07955v2#0019

**Before**

`2507.07955v2#0019`: equation, p6-6, `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 53 tokens; flags: bad_glyph, stray_accent

```text
qt= Wqˆxt, kt= Wkˆxt, pt= 1 1 − q⊤tkt−1  ∈[0, 1], bt= 1{pt≥0.5}, (4)
```

**After** (3 matching chunks)

`2507.07955v2#0018`: body, p6-6, `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 370 tokens; flags: stray_accent; suspect_numbers: [{'reason': 'stray piece of equation', 'token': ''}, {'reason': 'superscript with digits flattened into the text', 'token': 'xs+1'}, {'reason': 'superscript with digits flattened into the text', 'token': 'Ps+1'}]

```text
The chunking layer (Chunk in equation (2)) contains a routing module and downsampler, as illustrated in Figure 1- ( bottom-right ). Routing Module. In natural data, meaningful boundaries tend to emerge at points of contextual or semantic shift. From this observation, we add an inductive bias by measuring the similarity between adjacent representations: when context changes, consecutive vectors should exhibit lower similarity. The routing module implements this intuition through cosine similarity between adjacent encoder outputs. Given encoder outputs ˆX, it calculates boundary probabilities ptand boundary indicators btas follows: [equation] 2 [equation] where p1 = 1.0 by definition, ensuring the sequence begins with a boundary. This formulation scales cosine similarity into a boundary score or probability: ideally, when consecutive vectors ˆxt−1 and ˆxtspan a semantic boundary (e.g., between morphemes, words, or phrases), their projections qtand kt−1 diverge in the latent space, yielding low cosine similarity andconsequently high boundary probability pt. Downsampler. The downsampler compresses encoder outputs ˆxsinto a reduced set of vectors xs+1 using boundary indicators {bsadopt direct selection of boundary-marked vectors for its simplicity and effectiveness (see Appendix E.1 for ablations).t}Lst=1. Among potential compression strategies – including mean pooling, max pooling, or cross-attention – we As illustrated in Figure 1-(b), this approach follows a straightforward selection rule: vectors where bt= 1 are retained in the compressed sequence xs+1, while those where bt= 0 are discarded. Likewise, the same downsampler applies to boundary probabilities, compressing psinto Ps+1 for use in a dechunking layer (see Section 2.2.2).
```

`2507.07955v2#0019`: equation, p6-6, `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 53 tokens; flags: bad_glyph, stray_accent; suspect_numbers: [{'reason': 'equation assembled from 3 text blocks; fractions, sub/superscripts and layout may be lost', 'token': ''}, {'reason': 'control or private-use glyphs where brackets or braces were lost', 'token': ''}, {'reason': 'a piece of this equation was parsed as separate text', 'token': ''}, {'reason': 'part of an equation split into several pieces', 'token': ''}, {'reason': 'part of an equation split into several pieces (near equation)', 'token': ''}]

```text
qt= Wqˆxt, kt= Wkˆxt, pt= 1 1 − q⊤tkt−1  ∈[0, 1], bt= 1{pt≥0.5}, (4)
```

`2507.07955v2#0020`: equation, p6-6, `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 12 tokens; flags: none; suspect_numbers: [{'reason': 'part of an equation split into several pieces (near equation)', 'token': ''}, {'reason': 'part of an equation split into several pieces', 'token': ''}, {'reason': 'a piece of this equation was parsed as separate text', 'token': ''}]

```text
∥qt∥∥kt−1∥
```

### 2410.00037v1#0040

**Before**

`2410.00037v1#0040`: equation, p16-16, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 3 tokens; flags: equation_fragment

```text
 (6)
```

**After** (2 matching chunks)

`2410.00037v1#0038`: body, p16-17, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 471 tokens; flags: stray_accent; suspect_numbers: [{'reason': 'probably holds the flattened content of equation (6), which came out empty', 'token': ''}, {'reason': 'superscript with digits flattened into the text', 'token': 'V1'}, {'reason': 'superscript with digits flattened into the text', 'token': 'Vs−1'}]

```text
Joint sequence modeling for Moshi. Putting together the multi-stream and inner monologue, we have the final set V of sequences to model defined as Vs,1 = Ws aligned text tokens. Vs,2 = As,1 semantic tokens of Moshi. Vs,1+qVs,1+Q+1 = As−τ,q= A′s,1 if s ≥τ + 1, 1 < q ≤Q delayed acoustic tok. of Moshi.semantic tokens of other. Vs,1+Q+q = A′s−τ,q if s ≥τ + 1, 1 < q ≤Q delayed acoustic tok. of other, [equation (6)] amounting to a total number of K = 2Q + 1 streams, with Q = 8 in the experiments. A summary is provided in Figure 4. Inference of Moshi. The joint sequence given by Equation 6 is the target for our modeling task at train time: At any time step s, the model is input with 0, V1, . . . , Vs−1 and output Vs,k for all the sub-sequence indexes that corresponds to outputs of Moshi: i.e., for k = 1 foran estimated probability distribution ˆˆ Vs(0, V1, . . . , Vs−1). At inference time, we sample from the text tokens corresponding to Moshi’s speech, and for k ∈{2, . . . , 2+Q} for Moshi’s audio tokens. In an application setting, prediction for the audio coming from the user (k > 2+Q) is actually ignored, as the actual user audio is used instead. However, modeling the user stream as output allows generating simulated dialogues, which is necessary for offline evaluation as in Section 5.6. Interestingly, there is no explicit boundaries for the change of turns between the user and Moshi: Moshi can speak and listen at all time, and do both at once if needed. In particular, when the user speaks and Moshi stays silent, the corresponding audio tokens for Moshi’s stream decode into “natural silence”, a near silent waveform, instead of having a fixed, well defined value; At the same time, Moshi’s text stream will be filled with PAD tokens.
```

`2410.00037v1#0040`: equation, p16-16, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 3 tokens; flags: equation_fragment; suspect_numbers: [{'reason': 'equation text missing; its content is probably in nearby body text', 'token': ''}]

```text
 (6)
```

### 2410.00037v1#0037

**Before**

`2410.00037v1#0037`: body, p16-16, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 489 tokens; flags: none

```text
EPAD is inserted before the next word to indicate the end of the padding. While not strictly necessary, we observed this provided a useful guidance to the model by splitting the decision of ending a word, and which one should follow, into two steps. modify it iteratively as follows. For each word i and its start index ti, we update W asFirst, the sequence (Wt) is initialized with PAD tokens, e.g. ∀t, Wt ←PAD. Then, we [equation] Note that if ti = 1, we instead insert EPAD at index 1, and shift the text tokens. We do not insert an EPAD token if it would overwrite a text token from a previous word. As text tokens are more compact than the corresponding audio tokens, there is usually no overlap between words in Wt. In English conversational speech, we observe that padding tokens represent about 65% of the tokens. Deriving streaming ASR and TTS. One can further introduce some delay between the text sequence (Wt), and the audio tokens (At,q). This controls in which modality the language model will take the decision about the content of the generated audio. By setting the audio ahead of the text, the content of the text will be dictated by what audio has been sampled in the previous steps. In particular, by sampling only the text tokens, while using the ground truth audio tokens and discarding the prediction of the model for them, one obtain a streaming Automatic Speech Recognition model, which also provides precise word level alignment. On the other hand, by changing the text delay so that the text is ahead of the audio tokens, the content of the audio is dictated by the text content. Once more, given a sequence of properly padded text tokens, one obtain a streaming Text-To-Speech model. We further describe in Appendix C how one can adapt the inference of a language model with delayed text to obtain a zero-shot properly padded text tokens sequence. Experiments in Section 5.7 show how a single delay hyper-parameter allows for switching from an ASR to a TTS model with no changes in the loss, architecture, or training data. Joint sequence modeling for Moshi. Putting together the multi-stream and inner monologue, we have the final set V of sequences to model defined as Vs,1 = Ws aligned text tokens. Vs,2 = As,1 semantic tokens of Moshi.
```

**After** (4 matching chunks)

`2410.00037v1#0036`: body, p15-16, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 470 tokens; flags: none

```text
While operating purely in the audio domain already yields convincing results (see Table 7), we observe that having Moshi also model the textual representation of its own speech is providing a scaffolding that increases the linguistic quality of its generation. Formally, we define a text stream W ∈{1, . . . , NW }T derived from the sequence of text tokens obtainedby applying the SentencePiece tokenizer (Kudo and Richardson, 2018) to the transcription of the audio corresponding to Moshi with Whisper (Radford et al., 2023), as described after. We insert W as the first sub-sequence in V , such that it acts as a prefix to the generation of semantic tokens. This can be seen as an extension of the hierarchical semantic-to-acoustic generation introduced by Borsos et al. (2022). Note that we do not use the textual representation corresponding to the stream of the user, as transcribing this flux in real time would be challenging, and relying on an external ASR system contradicts our end-to-end speech-to-speech approach. Ablation studies in Section 5.3 show that among the design choices made for Moshi, Inner Monologue has one of the most critical impacts on the quality of generated speech. Aligning text and audio tokens. To integrate text tokens with audio tokens that operate at a constant framerate of 12.5Hz, we need to align them to this framerate. For that, we leverage the word-level timestamp provided by Whisper. The i-th word in the transcript is mapped to ni ∈N∗text tokens wi,j, j ≤ni, along with a start index ti ∈{1, . . . T}, simplydefined as its start timestamp divided by the framerate of 12.5 Hz. We define two special tokens: PAD and EPAD, that never appear in any of the word tokens. We build W such that when a word starts, (Wt) contains its text tokens, followed by PAD until the next word. EPAD is inserted before the next word to indicate the end of the padding. While not strictly necessary, we observed this provided a useful guidance to the model by splitting the decision of ending a word, and which one should follow, into two steps. modify it iteratively as follows.
```

`2410.00037v1#0037`: body, p16-16, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 489 tokens; flags: none; suspect_numbers: [{'reason': 'probably holds the flattened content of equation (6), which came out empty', 'token': ''}]

```text
EPAD is inserted before the next word to indicate the end of the padding. While not strictly necessary, we observed this provided a useful guidance to the model by splitting the decision of ending a word, and which one should follow, into two steps. modify it iteratively as follows. For each word i and its start index ti, we update W asFirst, the sequence (Wt) is initialized with PAD tokens, e.g. ∀t, Wt ←PAD. Then, we [equation] Note that if ti = 1, we instead insert EPAD at index 1, and shift the text tokens. We do not insert an EPAD token if it would overwrite a text token from a previous word. As text tokens are more compact than the corresponding audio tokens, there is usually no overlap between words in Wt. In English conversational speech, we observe that padding tokens represent about 65% of the tokens. Deriving streaming ASR and TTS. One can further introduce some delay between the text sequence (Wt), and the audio tokens (At,q). This controls in which modality the language model will take the decision about the content of the generated audio. By setting the audio ahead of the text, the content of the text will be dictated by what audio has been sampled in the previous steps. In particular, by sampling only the text tokens, while using the ground truth audio tokens and discarding the prediction of the model for them, one obtain a streaming Automatic Speech Recognition model, which also provides precise word level alignment. On the other hand, by changing the text delay so that the text is ahead of the audio tokens, the content of the audio is dictated by the text content. Once more, given a sequence of properly padded text tokens, one obtain a streaming Text-To-Speech model. We further describe in Appendix C how one can adapt the inference of a language model with delayed text to obtain a zero-shot properly padded text tokens sequence. Experiments in Section 5.7 show how a single delay hyper-parameter allows for switching from an ASR to a TTS model with no changes in the loss, architecture, or training data. Joint sequence modeling for Moshi. Putting together the multi-stream and inner monologue, we have the final set V of sequences to model defined as Vs,1 = Ws aligned text tokens. Vs,2 = As,1 semantic tokens of Moshi.
```

`2410.00037v1#0038`: body, p16-17, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 471 tokens; flags: stray_accent; suspect_numbers: [{'reason': 'probably holds the flattened content of equation (6), which came out empty', 'token': ''}, {'reason': 'superscript with digits flattened into the text', 'token': 'V1'}, {'reason': 'superscript with digits flattened into the text', 'token': 'Vs−1'}]

```text
Joint sequence modeling for Moshi. Putting together the multi-stream and inner monologue, we have the final set V of sequences to model defined as Vs,1 = Ws aligned text tokens. Vs,2 = As,1 semantic tokens of Moshi. Vs,1+qVs,1+Q+1 = As−τ,q= A′s,1 if s ≥τ + 1, 1 < q ≤Q delayed acoustic tok. of Moshi.semantic tokens of other. Vs,1+Q+q = A′s−τ,q if s ≥τ + 1, 1 < q ≤Q delayed acoustic tok. of other, [equation (6)] amounting to a total number of K = 2Q + 1 streams, with Q = 8 in the experiments. A summary is provided in Figure 4. Inference of Moshi. The joint sequence given by Equation 6 is the target for our modeling task at train time: At any time step s, the model is input with 0, V1, . . . , Vs−1 and output Vs,k for all the sub-sequence indexes that corresponds to outputs of Moshi: i.e., for k = 1 foran estimated probability distribution ˆˆ Vs(0, V1, . . . , Vs−1). At inference time, we sample from the text tokens corresponding to Moshi’s speech, and for k ∈{2, . . . , 2+Q} for Moshi’s audio tokens. In an application setting, prediction for the audio coming from the user (k > 2+Q) is actually ignored, as the actual user audio is used instead. However, modeling the user stream as output allows generating simulated dialogues, which is necessary for offline evaluation as in Section 5.6. Interestingly, there is no explicit boundaries for the change of turns between the user and Moshi: Moshi can speak and listen at all time, and do both at once if needed. In particular, when the user speaks and Moshi stays silent, the corresponding audio tokens for Moshi’s stream decode into “natural silence”, a near silent waveform, instead of having a fixed, well defined value; At the same time, Moshi’s text stream will be filled with PAD tokens.
```

`2410.00037v1#0039`: equation, p16-16, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 22 tokens; flags: none

```text
Wti−1 ←EPAD (5) Wti+j ←wi,j ∀j ≤ni.
```

### 2507.07955v2#0040

**Before**

`2507.07955v2#0040`: body, p12-14, `3 Experiments > 3.1 Language Modeling`, 473 tokens; flags: none

```text
Beyond these points, H-Net’s performance advantage widens progressively, demonstrating that the benefits of learnable dynamic chunking get strengthened with additional training data, as the model continuously refines its chunking strategy. Downstream Evaluations. Table 2 presents zero-shot accuracy across diverse downstream benchmarks (Paperno et al. 2016; Zellers et al. 2019; Bisk et al. 2020; Clark, Cowhey, et al. 2018; Sakaguchi et al. 2021; Mihaylov et al. 2018) using lm-evaluation-harness (Gao, Tow, et al. 2024) for models at Large and XL scales. SpaceByte++, H-Net (space), and H-Net (1-stage) all have similar performance to the BPE Transformer at Large scale, and slightly outperform it at the XL scale, consistent with their close training curves (and possibly reflecting some noise in the evaluations). H-Net (2-stage) consistently achieves the highest performance across most tasks, outperforming 2.2% and 2.6% over the Transformer baseline at Large and XL scales respectively. Notably, the Large H-Net (2-stage) matches the average downstream performance of the XL BPE Transformer. Transformer layers have 12(Ds)2 parameters in stage s.14Just as in the original Mamba (Gu and Dao 2024) and Mamba-2 (Dao and Gu 2024) blocks, our Mamba layers have roughly 6(Ds)2 parameters and Robustness to Textual Perturbations. Table 3 evaluates model robustness on HellaSwag with various textual perturbations, following protocols from BLT (Pagnoni et al. 2024). Importantly, these are the same checkpoints trained on clean FineWeb-Edu data used to evaluate Table 2), without any form of special data mix or augmentations that may improve character-level robustness. H-Net (2-stage) demonstrates substantially improved robustness compared to all baselines, with performance gaps exceeding those observed in standard benchmarks. Visualization of Tokenized Positions. In Figure 4, we provide visualizations of the boundaries dynamically drawn by H- Net (1-stage) and H-Net (2-stage). The visualization offers several insights about how the model decides boundaries.
```

**After** (3 matching chunks)

`2507.07955v2#0039`: body, p12-12, `3 Experiments > 3.1 Language Modeling`, 490 tokens; flags: none

```text
Training Curves. Figure 3 presents validation BPB metrics throughout training for both Large and XL model scales. Large Scale. At the Large scale, we make note of the following comparisons. • All isotropic models severely underperform hierarchical models. Among these, MambaByte is significantly better than LlamaByte, both the FLOP-matched sliding window attention (SWA) variant and even the global attention variant that is data-matched but uses 2× the FLOPs. • H-Net (pool) is much worse than all other H-Net variants, validating that fixed-width chunking is not effective. • SpaceByte is much worse than SpaceByte++, validating our strategy for network design as well as usage of Mamba in the outer networks (Section 2.1). SpaceByte++ is in turn worse than H-Net (space), validating our improved signal propagation techniques (Section 2.3). • H-Net (space) is a very strong model reaching the performance of the BPE Transformer, validating the effect of data-dependent chunking strategies together with a well-designed hierarchical architecture. • H-Net (1-stage) is stronger than H-Net (space), validating that our dynamic chunking mechanism successfully learns how to segment data in a context-dependent way that improves over strong heuristics. • H-Net (2-stage) is significantly better than H-Net (1-stage), validating that iterated dynamic chunking can potentially learn a nested hierarchy of useful features, and leverage compute and parameters even more effectively. XL Scale. At the XL scale, we zoom in more closely and compare only the strongest set of methods: SpaceByte++, H-Net (space), H-Net (1-stage), and H-Net (2-stage). The same trends hold as at the Large scale. Our SpaceByte++ baseline is strong, but slightly worse than the BPE Transformer baseline. On the other hand, all byte-level H-Net methods start off worse than the token-level Transformer, but scale better after enough data. H-Net (space), H-Net (1-stage), and H-Net (2-stage) cross over the tokenized Transformer after just 200B bytes, 100B bytes, and 30B bytes respectively. Beyond these points, H-Net’s performance advantage widens progressively, demonstrating that the benefits of learnable dynamic chunking get strengthened with additional training data, as the model continuously refines its chunking strategy. Downstream Evaluations.
```

`2507.07955v2#0040`: body, p12-14, `3 Experiments > 3.1 Language Modeling`, 473 tokens; flags: none; suspect_numbers: [{'reason': 'superscript with digits flattened into the text', 'token': 's.14'}, {'reason': 'superscript with digits flattened into the text', 'token': '6(Ds)2'}]

```text
Beyond these points, H-Net’s performance advantage widens progressively, demonstrating that the benefits of learnable dynamic chunking get strengthened with additional training data, as the model continuously refines its chunking strategy. Downstream Evaluations. Table 2 presents zero-shot accuracy across diverse downstream benchmarks (Paperno et al. 2016; Zellers et al. 2019; Bisk et al. 2020; Clark, Cowhey, et al. 2018; Sakaguchi et al. 2021; Mihaylov et al. 2018) using lm-evaluation-harness (Gao, Tow, et al. 2024) for models at Large and XL scales. SpaceByte++, H-Net (space), and H-Net (1-stage) all have similar performance to the BPE Transformer at Large scale, and slightly outperform it at the XL scale, consistent with their close training curves (and possibly reflecting some noise in the evaluations). H-Net (2-stage) consistently achieves the highest performance across most tasks, outperforming 2.2% and 2.6% over the Transformer baseline at Large and XL scales respectively. Notably, the Large H-Net (2-stage) matches the average downstream performance of the XL BPE Transformer. Transformer layers have 12(Ds)2 parameters in stage s.14Just as in the original Mamba (Gu and Dao 2024) and Mamba-2 (Dao and Gu 2024) blocks, our Mamba layers have roughly 6(Ds)2 parameters and Robustness to Textual Perturbations. Table 3 evaluates model robustness on HellaSwag with various textual perturbations, following protocols from BLT (Pagnoni et al. 2024). Importantly, these are the same checkpoints trained on clean FineWeb-Edu data used to evaluate Table 2), without any form of special data mix or augmentations that may improve character-level robustness. H-Net (2-stage) demonstrates substantially improved robustness compared to all baselines, with performance gaps exceeding those observed in standard benchmarks. Visualization of Tokenized Positions. In Figure 4, we provide visualizations of the boundaries dynamically drawn by H- Net (1-stage) and H-Net (2-stage). The visualization offers several insights about how the model decides boundaries.
```

`2507.07955v2#0043`: body, p14-15, `3 Experiments > 3.1 Language Modeling`, 496 tokens; flags: table_in_text

```text
Visualization of Tokenized Positions. In Figure 4, we provide visualizations of the boundaries dynamically drawn by H- Net (1-stage) and H-Net (2-stage). The visualization offers several insights about how the model decides boundaries. • Single-stage behavior: H-Net (1-stage) predominantly places boundaries at whitespace characters, closely mirroring the delimiters used by SpaceByte. This indicates that H-Net learns that word boundaries represent natural semantic units in text. This convergence to spacelike boundaries, discovered purely through end-to-end training, conversely validates SpaceByte’s strong empirical performance. • Hierarchical chunking patterns: The first stage of H-Net (2-stage) combines spacelike boundaries with first few characters of each word. This strategy helps the model because once the initial positions of a word are identified, the remaining characters become highly predictable. • Content-aware chunking: One might question if H-Net’s chunking decisions follow static rules, such as drawing boundaries only at certain fixed bytes (e.g., whitespace). However, as shown in the figure, H-Net often merges multiple words and spacelike characters based on content (examples include the backbone, such as, and (ii)). • Perturbation behavior: Figure 16 shows the same example with textual perturbations such as removing whitespaces, which more prominently demonstrates that boundaries drawn by H-Net are based on content and context. In particular, it often still chunks in between semantic words even if the space is removed. 77 69 74 68 20 6b 65 79 20 70 72 6f 70 65 72 74 69 65 73 20 74 68 61 w i t h k e y p r o p e r t i e s t h a Stage 0 Stage 1 74 20 6d 61 6b 65 20 74 68 65 6d 20 73 75 69 74 61 62 6c 65 20 61 73 t m a k e t h e m s u i t a b l e a s Stage 0 Stage 1 20 74 68 65 20 62 61 63 6b 62 6f 6e 65 20 6f 66 20 67 65 6e 65 72 61
```
