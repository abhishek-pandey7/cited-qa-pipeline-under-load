# Fix 2: page numbers leaking into body text

Baseline is `data/index/fix1` (the state after fix 1). The ids below are fix-1 ids. In v1 the same chunks were `2410.00037v1#0031` (p14), `#0050` (p22) and `#0058` (p24).

## What changed

Page numbers are now matched by what they are rather than only by a margin cut-off. A page number is a digit-only line that:
- equals the page index plus an offset that's consistent across the paper (the most common offset, found on at least half the pages);
- sits centred in the bottom 15% of the page, or anywhere in the top 10%.

Moshi's numbers sit at 91.5% of the page height, just above v1's 92% cut-off, so all of them leaked. The old cut-off rule is still in place as a fallback.

## Effect

| | fix 1 | fix 2 |
|---|---|---|
| Moshi page numbers dropped | 0 | 66 (one per page) |
| Moshi body elements that are a lone number | 55 | 0 |
| Dynamic Chunking body elements that are a lone number | 1 | 1 |

The remaining Dynamic Chunking one is the `2` of equation (4)'s ½ on p6, an equation fragment that is correctly kept (see fix 4). Some Moshi page numbers had been inside other blocks rather than on their own (`perceived quality. 24`), which is why 66 were dropped against 55 lone ones.

## What it broke or exposed

- **`hyphen_break` 5 → 6.** Moshi `#0067` now reads `re- ported`. The word was hyphenated across a page break, and the page number used to sit between the halves (so the old text was `re- 29 ported`, also wrong). Hyphens are only joined within an element, not across a page break. Not fixed here; it's outside the four fixes.
- **No numbers dropped wrongly.** The rule never fired on a table cell or body line: every one of the 66 dropped numbers equals its page index and sits at the foot of the page.

## Audit flags

Flagged chunks: 92 of 313 before, 92 of 312 after.

| detector | before | after |
|---|---|---|
| stray_accent | 33 | 33 |
| float_in_other_section | 26 | 26 |
| table_ragged | 14 | 14 |
| table_in_text | 10 | 10 |
| heading_missed | 9 | 9 |
| hyphen_break | 5 | 6 |
| not_a_reference | 3 | 3 |
| bad_glyph | 3 | 3 |
| fragment | 3 | 2 |
| equation_no_operator | 2 | 2 |
| math_in_text | 2 | 2 |
| not_bibliography | 1 | 1 |
| table_no_columns | 1 | 1 |
| exponent_flattened | 1 | 1 |
| equation_fragment | 1 | 1 |
| table_too_small | 1 | 1 |

## Chunk types and dropped elements

| | before | after |
|---|---|---|
| chunks: bibliography | 44 | 44 |
| chunks: body | 177 | 176 |
| chunks: caption | 31 | 31 |
| chunks: equation | 24 | 24 |
| chunks: table | 37 | 37 |
| dropped: figure_text | 532 | 532 |
| dropped: image_text | 6 | 6 |
| dropped: page_number | 53 | 119 |
| dropped: rotated_text | 419 | 419 |
| dropped: running_head | 66 | 66 |

## Text lost (6-word sequences of a before-element found in no after-chunk or kept element)

- none

## Real sentences now only inside table chunks (possible false-positive tables)

- none

## Flags that are new for their region

- `2410.00037v1#0067` (body, p29, 5.5 Spoken question answering): hyphen_break

## Chosen chunks, before and after (verbatim)

### 2410.00037v1#0030

**Before**

`2410.00037v1#0030`: body, p14-15, `3 Model > 3.4 Generative audio modeling`, 490 tokens; flags: bad_glyph, heading_missed, heading_missed

```text
Lemercier et al. (2024) further show a connection between the mutual information between the sub-sequences at a given step, and the quality of the generation: naturally, the more complex the interdependence, the more powerful a model will be needed to estimate them. As shown in Section 5.3, introducing a delay of 1 or 2 steps between the semantic and acoustic features greatly improves the quality of the generation. This allows the Temporal, larger, Transformer to model the inter-dependence between semantic and acoustic features. Formally, given a delay τ ∈N, we have, for all steps s  [equation (4)] Note that using RQ-Transformers to model audio was successfully used by Yang et al. (2023) and Zhu et al. (2024). We introduce here the use of per-codebook weights in the Depth Transformer, and the use of the acoustic delay. Compared with (Zhu et al., 2024) which first generates all the semantic tokens, we generate them jointly with the acoustic tokens, which allows for the first time a streaming modeling of semantic and acoustic tokens jointly. 3.4.3 Multi-stream modeling Modeling a single stream of audio is not sufficient to fully model a conversation. Our framework can be extended to modeling a two-speaker conversation: given two streams of audios 14 (At,q) and (A′t,q), we simply apply the acoustic delay to both, and concatenate them into V , extending Equation 4. In practice, A will correspond to Moshi, while A′ models the user. 3.4.4 Inner Monologue While operating purely in the audio domain already yields convincing results (see Table 7), we observe that having Moshi also model the textual representation of its own speech is providing a scaffolding that increases the linguistic quality of its generation. Formally, we define a text stream W ∈{1, . . . , NW }T derived from the sequence of text tokens obtainedby applying the SentencePiece tokenizer (Kudo and Richardson, 2018) to the transcription of the audio corresponding to Moshi with Whisper (Radford et al., 2023), as described after. We insert W as the first sub-sequence in V , such that it acts as a prefix to the generation of semantic tokens.
```

**After** (4 matching chunks)

`2410.00037v1#0026`: body, p13-14, `3 Model > 3.4 Generative audio modeling`, 476 tokens; flags: heading_missed

```text
Vs,k−1] if k > 1. (3) Importantly, the number of steps in the Temporal Transformer is always equal to S, rather than K · S, and the number of steps in the Depth Transformer is at most K. In practice, the Temporal Transformer receives at each step s as input the sum of K learnt embedding tables representing the value for the last Vs−1. Given 1 < k ≤K, the Depth Transformer receives as input the sum of zs and of a learnt embedding representing Vs,k−1. As detailed in Table 1, the Depth Transformer used for Moshi has 6 layers, a dimension of 1024, and 16 attention heads. Unlike Lee et al. (2022), we use a different set of weights for each index k for the linear layers, projection and fully connected, in the Depth Transformer. Indeed, different sub-sequences might require different transformations. Given the smaller size of this transformer, this has no impact on both training and inference time, while Table 6 shows that this depthwise parametrization improves the quality of generated sequences. 3.4.2 Audio modeling The audio codec Mimi described in Section 3.3 outputs Q sub-sequences, with 12.5 steps per second of audio. We denote those sequences by At,q ∈{1, . . . , NA} for 1 ≤t ≤T with T = 12.5 · duration, and 1 ≤q ≤Q with Q = 8. We insert the audio sub-sequences into the multi-sequence V modeled by the RQ-Transformer. Remember that the first codebook At,1 corresponds to the semantic information, as detailed in Section 3.3.2, while the other codebooks correspond to acoustic features. Acoustic delay. We first experimented with simply setting V = A in the modeling. However we find that introducing a slight delay between the semantic and acoustic tokens led to more stable generations. Copet et al. (2023) show that this leads to reduced dependencies between the sub-sequences for a given time step, conditioned on the past, thus allowing to use a weaker model to approximate the joint distribution P [Vs,k|V0, . . . , Vs−1] (in their case, as the product of the conditioned marginals).
```

`2410.00037v1#0030`: body, p14-15, `3 Model > 3.4 Generative audio modeling`, 488 tokens; flags: bad_glyph, heading_missed, heading_missed

```text
Lemercier et al. (2024) further show a connection between the mutual information between the sub-sequences at a given step, and the quality of the generation: naturally, the more complex the interdependence, the more powerful a model will be needed to estimate them. As shown in Section 5.3, introducing a delay of 1 or 2 steps between the semantic and acoustic features greatly improves the quality of the generation. This allows the Temporal, larger, Transformer to model the inter-dependence between semantic and acoustic features. Formally, given a delay τ ∈N, we have, for all steps s  [equation (4)] Note that using RQ-Transformers to model audio was successfully used by Yang et al. (2023) and Zhu et al. (2024). We introduce here the use of per-codebook weights in the Depth Transformer, and the use of the acoustic delay. Compared with (Zhu et al., 2024) which first generates all the semantic tokens, we generate them jointly with the acoustic tokens, which allows for the first time a streaming modeling of semantic and acoustic tokens jointly. 3.4.3 Multi-stream modeling Modeling a single stream of audio is not sufficient to fully model a conversation. Our framework can be extended to modeling a two-speaker conversation: given two streams of audios (At,q) and (A′t,q), we simply apply the acoustic delay to both, and concatenate them into V , extending Equation 4. In practice, A will correspond to Moshi, while A′ models the user. 3.4.4 Inner Monologue While operating purely in the audio domain already yields convincing results (see Table 7), we observe that having Moshi also model the textual representation of its own speech is providing a scaffolding that increases the linguistic quality of its generation. Formally, we define a text stream W ∈{1, . . . , NW }T derived from the sequence of text tokens obtainedby applying the SentencePiece tokenizer (Kudo and Richardson, 2018) to the transcription of the audio corresponding to Moshi with Whisper (Radford et al., 2023), as described after. We insert W as the first sub-sequence in V , such that it acts as a prefix to the generation of semantic tokens.
```

`2410.00037v1#0031`: equation, p14-14, `3 Model > 3.4 Generative audio modeling`, 53 tokens; flags: bad_glyph

```text
Vs,1 = As,1 Vs,q = As−τ,q if s ≥τ + 1, q > 1 Vs,q = 0 if s < τ + 1, q > 1.  (4)
```

`2410.00037v1#0032`: body, p15-16, `3 Model > 3.4 Generative audio modeling`, 485 tokens; flags: none

```text
We insert W as the first sub-sequence in V , such that it acts as a prefix to the generation of semantic tokens. This can be seen as an extension of the hierarchical semantic-to-acoustic generation introduced by Borsos et al. (2022). Note that we do not use the textual representation corresponding to the stream of the user, as transcribing this flux in real time would be challenging, and relying on an external ASR system contradicts our end-to-end speech-to-speech approach. Ablation studies in Section 5.3 show that among the design choices made for Moshi, Inner Monologue has one of the most critical impacts on the quality of generated speech. Aligning text and audio tokens. To integrate text tokens with audio tokens that operate at a constant framerate of 12.5Hz, we need to align them to this framerate. For that, we leverage the word-level timestamp provided by Whisper. The i-th word in the transcript is mapped to ni ∈N∗text tokens wi,j, j ≤ni, along with a start index ti ∈{1, . . . T}, simplydefined as its start timestamp divided by the framerate of 12.5 Hz. We define two special tokens: PAD and EPAD, that never appear in any of the word tokens. We build W such that when a word starts, (Wt) contains its text tokens, followed by PAD until the next word. EPAD is inserted before the next word to indicate the end of the padding. While not strictly necessary, we observed this provided a useful guidance to the model by splitting the decision of ending a word, and which one should follow, into two steps. modify it iteratively as follows. For each word i and its start index ti, we update W asFirst, the sequence (Wt) is initialized with PAD tokens, e.g. ∀t, Wt ←PAD. Then, we [equation] Note that if ti = 1, we instead insert EPAD at index 1, and shift the text tokens. We do not insert an EPAD token if it would overwrite a text token from a previous word. As text tokens are more compact than the corresponding audio tokens, there is usually no overlap between words in Wt. In English conversational speech, we observe that padding tokens represent about 65% of the tokens.
```

### 2410.00037v1#0049

**Before**

`2410.00037v1#0049`: body, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 55 tokens; flags: none

```text
Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions. This validates the quality of our pre-training text data. 22
```

**After** (2 matching chunks)

`2410.00037v1#0048`: body, p21-22, `5 Evaluation > 5.1 Text Language Modeling`, 490 tokens; flags: none

```text
Metrics. We evaluate Helium (trained only on text data) on the following standard benchmarks: AI2 Reasoning Challenge (Clark et al., 2018, ARC), Open-Book QA (Mihaylov et al., 2018, OBQA), HellaSwag (Zellers et al., 2019, HS), WinoGrande (Sakaguchi et al., 2021, WG), Physical Interaction QA (Bisk et al., 2020, PIQA), Social Interaction QA (Sap et al., 2019), TriviaQA (Joshi et al., 2017, TQA), Natural Questions (Kwiatkowski et al., 2019, NQ) and Massive Multitask Language Understanding benchmark (Hendrycks et al., 2020, MMLU). These benchmarks cover a wide variety of tasks, including common sense reasoning, closed-book question answering or multiple choice question answering from high school and college subjects. We follow the evaluation protocol from previous work such as GPT-3 or Llama: we perform 5-shot evaluation on TriviaQA, NQ and MMLU, and 0-shot evaluation on the other datasets. On TriviaQA, we report performance on the Unfiltered and Wikipedia splits. Baselines. As baselines, we consider existing large language models with a size around 7B parameters, and which are trained using roughly the same amount of compute as Helium. More specifically, we include models that are trained on fewer than 2.5T tokens (compared to the 2.1T tokens that are used to train Helium), namely MPT (Team, 2023), Falcon (Almazrouei et al., 2023), Llama 2 (Touvron et al., 2023b) and OLMo (Groeneveld et al., 2024). We also include Mistral and Gemma, two popular open weights models that are trained using significantly more compute than Helium. Results. We report results in Table 2, and we observe that on most benchmarks, Helium is on-par or outperforming models using similar amount of training compute. Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions.
```

`2410.00037v1#0049`: body, p22-22, `5 Evaluation > 5.1 Text Language Modeling`, 53 tokens; flags: none

```text
Even compared to Mistral and Gemma, which use up to 3x more compute for training, Helium obtains competitive results on some benchmarks such as ARC, Open-Book QA or Natural Questions. This validates the quality of our pre-training text data.
```

### 2410.00037v1#0056

**Before**

`2410.00037v1#0056`: body, p24-24, `5 Evaluation > 5.2 Audio Tokenization`, 395 tokens; flags: none

```text
More generally, we observe a poor correlation between VisQOL and MOSNet. In particular, Table 4 shows that training Mimi with adversarial losses only leads to a very low VisQOL of 1.84 which does not account for the high perceived audio quality. We thus rely on MUSHRA where raters are asked to judge the similarity of a reconstructed audio to its ground-truth anchor, with a score between 0 and 100. This human evaluation shows a significant improvement from using adversarial losses only, with a MUSHRA score of 81.0 against 58.8 when using the mix of loss functions used in Encodec. Mimi moreover significantly outperforms RVQGAN (Kumar et al., 2023) despite operating at a lower bitrate and modeling semantic information. Mimi also provides higher reconstruction quality than SemantiCodec (Liu et al., 2024) while operating at a 4× lower framerate. This property is crucial to achieve the low latency of Moshi, since generating one temporal frame of audio tokens with Moshi requires a full forward pass through the Temporal Transformer. Finally, both RVQGAN and SemantiCodec are non-causal, while Mimi is fully causal and thus compatible with streaming inference and modeling of real-time conversations. Discussion. Mimi overall provides high reconstruction quality while encoding semantic information, being fully causal, and operating at low framerate and bitrate. In consequence, Mimi proves to be a well-fitted audio tokenizer to train real-time audio language models. A collateral finding of our study is a concerning lack of correlation between objective and subjective audio quality metrics. In particular, while we find VisQOL to provide a reliable proxy for perceived quality when modifying the generator architecture, changing the training objective (e.g. removing reconstruction losses) moves the score in directions that are completely decorrelated from human perception. This observation underscores the open challenge of designing reliable objective proxies for perceived quality. 24
```

**After** (2 matching chunks)

`2410.00037v1#0054`: body, p23-24, `5 Evaluation > 5.2 Audio Tokenization`, 476 tokens; flags: none

```text
RVQGAN is a pure acoustic tokenizer, in the sense that it does not encode semantic information. Thus, we only evaluate it in terms of audio quality. RVQGAN produces tokens at 75Hz, so we only keep the first two levels of RVQ to obtain a bitrate of 1.5kbps, closer to that of Mimi. On the other hand, SpeechTokenizer relies on distillation to encode semantic information into its first token such that we can evaluate both its semantic and acoustic properties. We keep its first 3 RVQ levels to obtain a 1.5kbps bitrate. Similarly, SemantiCodec also encodes semantic and acoustic information such that it can be evaluated along both axes. Results - Semantic tokens. Table 3 shows that Mimi’s phonetic discriminability of semantic tokens, as measured by ABX, is poor in the absence of distillation and comparable to acoustic tokens of previous work (Borsos et al., 2022): This means these semantic tokens are not amenable to capturing linguistic content from speech. In contrast, distilling WavLM into the semantic tokens significantly improves their phonetic discriminability, in particular when using a Transformer in Mimi’s encoder. This can be explained by the fact that distilling a large Transformer based encoder into a purely convolutional one is challenging, while increasing the capacity and receptive field of the encoder helps. Yet, we observe a con-flict between acoustic losses and semantic distillation, as improving ABX implies reducing reconstruction quality (as measured by MUSHRA). Using a split RVQ as described in Section 3.3.2 improves the trade-off between semantic properties and audio quality, improving MUSHRA from 57.8 to 64.0 while moderately degrading ABX from 6.5% to 8.1%. Results - Acoustic tokens. Table 3 also shows a significant improvement in MUSHRA when adding a Transformer in the decoder. Similarly, using a quantization rate of 50% significantly improves VisQOL. Quantization rate however does not improve perceived quality. More generally, we observe a poor correlation between VisQOL and MOSNet. In particular, Table 4 shows that training Mimi with adversarial losses only leads to a very low VisQOL of 1.84 which does not account for the high perceived audio quality.
```

`2410.00037v1#0056`: body, p24-24, `5 Evaluation > 5.2 Audio Tokenization`, 393 tokens; flags: none

```text
More generally, we observe a poor correlation between VisQOL and MOSNet. In particular, Table 4 shows that training Mimi with adversarial losses only leads to a very low VisQOL of 1.84 which does not account for the high perceived audio quality. We thus rely on MUSHRA where raters are asked to judge the similarity of a reconstructed audio to its ground-truth anchor, with a score between 0 and 100. This human evaluation shows a significant improvement from using adversarial losses only, with a MUSHRA score of 81.0 against 58.8 when using the mix of loss functions used in Encodec. Mimi moreover significantly outperforms RVQGAN (Kumar et al., 2023) despite operating at a lower bitrate and modeling semantic information. Mimi also provides higher reconstruction quality than SemantiCodec (Liu et al., 2024) while operating at a 4× lower framerate. This property is crucial to achieve the low latency of Moshi, since generating one temporal frame of audio tokens with Moshi requires a full forward pass through the Temporal Transformer. Finally, both RVQGAN and SemantiCodec are non-causal, while Mimi is fully causal and thus compatible with streaming inference and modeling of real-time conversations. Discussion. Mimi overall provides high reconstruction quality while encoding semantic information, being fully causal, and operating at low framerate and bitrate. In consequence, Mimi proves to be a well-fitted audio tokenizer to train real-time audio language models. A collateral finding of our study is a concerning lack of correlation between objective and subjective audio quality metrics. In particular, while we find VisQOL to provide a reliable proxy for perceived quality when modifying the generator architecture, changing the training objective (e.g. removing reconstruction losses) moves the score in directions that are completely decorrelated from human perception. This observation underscores the open challenge of designing reliable objective proxies for perceived quality.
```
