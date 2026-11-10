# Fix 3: missed headings

Baseline is `data/index/fix2`. The ids below are fix-2 ids. In v1 they were `2410.00037v1#0031`, `#0013`, `2507.07955v2#0008` and `#0018`.

## What changed

1. **Small caps count as a heading style.** Moshi sets third-level headings in `CMCSC10` (Computer Modern small caps), not bold, and the heading rule only accepted bold. A heading still needs a section number and a block of at most two short rows, so small-caps text elsewhere can't become a heading.
2. **Hyphens are allowed in heading titles.** `2 H-Net Architecture` is bold 14.3pt, built exactly like `1 Introduction`, which was detected. The pattern only allowed a letter, digit or `(` after the first capital, so the hyphen in `H-Net` failed it. This was a regex bug.

## Effect

| | fix 2 | fix 3 |
|---|---|---|
| Moshi headings | 38 | 46 (+3.2.1, 3.2.2, 3.3.1, 3.3.2, 3.4.1, 3.4.2, 3.4.3, 3.4.4) |
| Dynamic Chunking headings | 36 | 37 (+2 H-Net Architecture) |
| Attention headings | 24 | 24 (no change) |

No heading was removed in any paper. `heading_missed` went from 9 to 0. All of Dynamic Chunking's Section 2 chunks now have paths starting `2 H-Net Architecture > …` instead of `1 Introduction > …`.

## What it broke or exposed

- **`float_in_other_section` 26 → 28.** With finer sections, a float's own section and the section of its first mention differ more often (e.g. a table first cited in `3.2.1 Architecture` but placed under `3.2`). That's the detector reacting to finer sections, not damage.
- **Chunks 312 → 317.** A chunk never crosses a section boundary, so more sections means a few more chunks.

## Audit flags

Flagged chunks: 92 of 312 before, 90 of 317 after.

| detector | before | after |
|---|---|---|
| stray_accent | 33 | 33 |
| float_in_other_section | 26 | 28 |
| table_ragged | 14 | 14 |
| table_in_text | 10 | 10 |
| hyphen_break | 6 | 6 |
| heading_missed | 9 | 0 |
| bad_glyph | 3 | 3 |
| not_a_reference | 3 | 3 |
| fragment | 2 | 2 |
| math_in_text | 2 | 2 |
| equation_no_operator | 2 | 2 |
| table_no_columns | 1 | 1 |
| table_too_small | 1 | 1 |
| equation_fragment | 1 | 1 |
| not_bibliography | 1 | 1 |
| exponent_flattened | 1 | 1 |

## Chunk types and dropped elements

| | before | after |
|---|---|---|
| chunks: bibliography | 44 | 44 |
| chunks: body | 176 | 181 |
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

- `2410.00037v1#0021` (caption, p10, 3.3.1 Architecture): float_in_other_section
- `2410.00037v1#0035` (caption, p15, 3.4.3 Multi-stream modeling): float_in_other_section

## Chosen chunks, before and after (verbatim)

### 2410.00037v1#0030

**Before**

`2410.00037v1#0030`: body, p14-15, `3 Model > 3.4 Generative audio modeling`, 488 tokens; flags: bad_glyph, heading_missed, heading_missed

```text
Lemercier et al. (2024) further show a connection between the mutual information between the sub-sequences at a given step, and the quality of the generation: naturally, the more complex the interdependence, the more powerful a model will be needed to estimate them. As shown in Section 5.3, introducing a delay of 1 or 2 steps between the semantic and acoustic features greatly improves the quality of the generation. This allows the Temporal, larger, Transformer to model the inter-dependence between semantic and acoustic features. Formally, given a delay τ ∈N, we have, for all steps s  [equation (4)] Note that using RQ-Transformers to model audio was successfully used by Yang et al. (2023) and Zhu et al. (2024). We introduce here the use of per-codebook weights in the Depth Transformer, and the use of the acoustic delay. Compared with (Zhu et al., 2024) which first generates all the semantic tokens, we generate them jointly with the acoustic tokens, which allows for the first time a streaming modeling of semantic and acoustic tokens jointly. 3.4.3 Multi-stream modeling Modeling a single stream of audio is not sufficient to fully model a conversation. Our framework can be extended to modeling a two-speaker conversation: given two streams of audios (At,q) and (A′t,q), we simply apply the acoustic delay to both, and concatenate them into V , extending Equation 4. In practice, A will correspond to Moshi, while A′ models the user. 3.4.4 Inner Monologue While operating purely in the audio domain already yields convincing results (see Table 7), we observe that having Moshi also model the textual representation of its own speech is providing a scaffolding that increases the linguistic quality of its generation. Formally, we define a text stream W ∈{1, . . . , NW }T derived from the sequence of text tokens obtainedby applying the SentencePiece tokenizer (Kudo and Richardson, 2018) to the transcription of the audio corresponding to Moshi with Whisper (Radford et al., 2023), as described after. We insert W as the first sub-sequence in V , such that it acts as a prefix to the generation of semantic tokens.
```

**After** (4 matching chunks)

`2410.00037v1#0032`: body, p14-14, `3 Model > 3.4 Generative audio modeling > 3.4.2 Audio modeling`, 487 tokens; flags: bad_glyph

```text
The audio codec Mimi described in Section 3.3 outputs Q sub-sequences, with 12.5 steps per second of audio. We denote those sequences by At,q ∈{1, . . . , NA} for 1 ≤t ≤T with T = 12.5 · duration, and 1 ≤q ≤Q with Q = 8. We insert the audio sub-sequences into the multi-sequence V modeled by the RQ-Transformer. Remember that the first codebook At,1 corresponds to the semantic information, as detailed in Section 3.3.2, while the other codebooks correspond to acoustic features. Acoustic delay. We first experimented with simply setting V = A in the modeling. However we find that introducing a slight delay between the semantic and acoustic tokens led to more stable generations. Copet et al. (2023) show that this leads to reduced dependencies between the sub-sequences for a given time step, conditioned on the past, thus allowing to use a weaker model to approximate the joint distribution P [Vs,k|V0, . . . , Vs−1] (in their case, as the product of the conditioned marginals). Lemercier et al. (2024) further show a connection between the mutual information between the sub-sequences at a given step, and the quality of the generation: naturally, the more complex the interdependence, the more powerful a model will be needed to estimate them. As shown in Section 5.3, introducing a delay of 1 or 2 steps between the semantic and acoustic features greatly improves the quality of the generation. This allows the Temporal, larger, Transformer to model the inter-dependence between semantic and acoustic features. Formally, given a delay τ ∈N, we have, for all steps s  [equation (4)] Note that using RQ-Transformers to model audio was successfully used by Yang et al. (2023) and Zhu et al. (2024). We introduce here the use of per-codebook weights in the Depth Transformer, and the use of the acoustic delay. Compared with (Zhu et al., 2024) which first generates all the semantic tokens, we generate them jointly with the acoustic tokens, which allows for the first time a streaming modeling of semantic and acoustic tokens jointly.
```

`2410.00037v1#0033`: equation, p14-14, `3 Model > 3.4 Generative audio modeling > 3.4.2 Audio modeling`, 53 tokens; flags: bad_glyph

```text
Vs,1 = As,1 Vs,q = As−τ,q if s ≥τ + 1, q > 1 Vs,q = 0 if s < τ + 1, q > 1.  (4)
```

`2410.00037v1#0034`: body, p14-15, `3 Model > 3.4 Generative audio modeling > 3.4.3 Multi-stream modeling`, 83 tokens; flags: none

```text
Modeling a single stream of audio is not sufficient to fully model a conversation. Our framework can be extended to modeling a two-speaker conversation: given two streams of audios (At,q) and (A′t,q), we simply apply the acoustic delay to both, and concatenate them into V , extending Equation 4. In practice, A will correspond to Moshi, while A′ models the user.
```

`2410.00037v1#0036`: body, p15-16, `3 Model > 3.4 Generative audio modeling > 3.4.4 Inner Monologue`, 470 tokens; flags: none

```text
While operating purely in the audio domain already yields convincing results (see Table 7), we observe that having Moshi also model the textual representation of its own speech is providing a scaffolding that increases the linguistic quality of its generation. Formally, we define a text stream W ∈{1, . . . , NW }T derived from the sequence of text tokens obtainedby applying the SentencePiece tokenizer (Kudo and Richardson, 2018) to the transcription of the audio corresponding to Moshi with Whisper (Radford et al., 2023), as described after. We insert W as the first sub-sequence in V , such that it acts as a prefix to the generation of semantic tokens. This can be seen as an extension of the hierarchical semantic-to-acoustic generation introduced by Borsos et al. (2022). Note that we do not use the textual representation corresponding to the stream of the user, as transcribing this flux in real time would be challenging, and relying on an external ASR system contradicts our end-to-end speech-to-speech approach. Ablation studies in Section 5.3 show that among the design choices made for Moshi, Inner Monologue has one of the most critical impacts on the quality of generated speech. Aligning text and audio tokens. To integrate text tokens with audio tokens that operate at a constant framerate of 12.5Hz, we need to align them to this framerate. For that, we leverage the word-level timestamp provided by Whisper. The i-th word in the transcript is mapped to ni ∈N∗text tokens wi,j, j ≤ni, along with a start index ti ∈{1, . . . T}, simplydefined as its start timestamp divided by the framerate of 12.5 Hz. We define two special tokens: PAD and EPAD, that never appear in any of the word tokens. We build W such that when a word starts, (Wt) contains its text tokens, followed by PAD until the next word. EPAD is inserted before the next word to indicate the end of the padding. While not strictly necessary, we observed this provided a useful guidance to the model by splitting the decision of ending a word, and which one should follow, into two steps. modify it iteratively as follows.
```

### 2410.00037v1#0013

**Before**

`2410.00037v1#0013`: body, p7-8, `3 Model > 3.2 The Helium Text Language Model`, 485 tokens; flags: heading_missed, heading_missed

```text
3.2.1 Architecture Helium is an autoregressive language model, based on the Transformer architecture (Vaswani et al., 2017). Following previous work in this area, we make the following changes to the original architecture: First, we use RMS normalization (Zhang and Sennrich, 2019) at the input of the attention blocks, the feed-forward blocks and the output linear layer of the model. We use rotation positional embeddings (Su et al., 2024, RoPE), a context length of 4,096 tokens and FlashAttention (Dao et al., 2022) for efficient training. Finally, we change the architecture of the feed-forward blocks and use Gated Linear Units (Shazeer, 2020), with the SiLU activation as a gating function (Hendrycks and Gimpel, 2016b). Our tokenizer is based on the unigram model from SentencePiece (Kudo and Richardson, 2018), and contains 32,000 elements mostly targeting English. We split all numbers into single digits, and use byte-backoff to ensure that our tokenizer does not lose information. We train the model with the AdamW (Loshchilov and Hutter, 2017) optimizer, with a fixed learning rate followed by a cosine learning rate decay (Loshchilov and Hutter, 2016). 3.2.2 Pre-training data filtering Training data is one of the critical ingredients to train LLMs: we now describe our method to obtain a large and high-quality text dataset. We start from high-quality data sources, such as Wikipedia, Stack Exchange and a large collection of scientific articles. As the quantity of data from these sources is too small to train a LLM, we also rely on web crawled data, specifically from CommonCrawl, to extend our dataset. See more details on data sources in Section 4.1. Web data requires extensive processing to obtain a high-quality training set: we perform deduplication, language identification and quality filtering. In the following, we describe each operation in more details. Deduplication. We start from the WET files, which contain only the text content of webpages, which was extracted by the CommonCrawl project. Because this format contains all the text of a page, it includes a lot of boilerplate such as navigation menus.
```

**After** (2 matching chunks)

`2410.00037v1#0013`: body, p7-7, `3 Model > 3.2 The Helium Text Language Model > 3.2.1 Architecture`, 277 tokens; flags: none

```text
Helium is an autoregressive language model, based on the Transformer architecture (Vaswani et al., 2017). Following previous work in this area, we make the following changes to the original architecture: First, we use RMS normalization (Zhang and Sennrich, 2019) at the input of the attention blocks, the feed-forward blocks and the output linear layer of the model. We use rotation positional embeddings (Su et al., 2024, RoPE), a context length of 4,096 tokens and FlashAttention (Dao et al., 2022) for efficient training. Finally, we change the architecture of the feed-forward blocks and use Gated Linear Units (Shazeer, 2020), with the SiLU activation as a gating function (Hendrycks and Gimpel, 2016b). Our tokenizer is based on the unigram model from SentencePiece (Kudo and Richardson, 2018), and contains 32,000 elements mostly targeting English. We split all numbers into single digits, and use byte-backoff to ensure that our tokenizer does not lose information. We train the model with the AdamW (Loshchilov and Hutter, 2017) optimizer, with a fixed learning rate followed by a cosine learning rate decay (Loshchilov and Hutter, 2016).
```

`2410.00037v1#0014`: body, p7-9, `3 Model > 3.2 The Helium Text Language Model > 3.2.2 Pre-training data filtering`, 468 tokens; flags: none

```text
Training data is one of the critical ingredients to train LLMs: we now describe our method to obtain a large and high-quality text dataset. We start from high-quality data sources, such as Wikipedia, Stack Exchange and a large collection of scientific articles. As the quantity of data from these sources is too small to train a LLM, we also rely on web crawled data, specifically from CommonCrawl, to extend our dataset. See more details on data sources in Section 4.1. Web data requires extensive processing to obtain a high-quality training set: we perform deduplication, language identification and quality filtering. In the following, we describe each operation in more details. Deduplication. We start from the WET files, which contain only the text content of webpages, which was extracted by the CommonCrawl project. Because this format contains all the text of a page, it includes a lot of boilerplate such as navigation menus. Thus, the first step of our pipeline is to deduplicate each shard (there is 100 shards per crawl) at the line level, to remove this boilerplate. To do so, we compute the FNV-1a6 hash of each line, and use a bloom filter to remove duplicates. We also train a fastText (Joulin et al., 2016) classifier on duplicates vs. non-duplicates, to perform fuzzy deduplication: here we only remove blocks of at least 3 consecutive lines that are classified as duplicates. Language identification. Once deduplication is performed, we apply a language identi-fier based on fastText to keep English data only. Language identification is performed at the document level, and we only keep documents above a certain threshold (0.85). Quality filtering. The last step is to filter the remaining data, to keep high-quality webpages only. To perform this step, we train a fastText classifier on lines from our high quality data sources and from random CommonCrawl webpages. We obtain a classifier with 9 categories, corresponding to our different high quality sources such as Wikipedia or Wikibooks and to subsets of StackExchange such as STEM or humanities. The motivation is to obtain a finer control over which documents to keep, not only based on similarity to high quality sources, but also based on their domains.
```

### 2507.07955v2#0008

**Before**

`2507.07955v2#0008`: body, p4-4, `1 Introduction`, 350 tokens; flags: heading_missed

```text
A byte-level 2-stage H-Net overtakes the perplexity of a strong tokenized Transformer after just 30B training bytes, with the gap widening throughout training, and matches the downstream evaluations of the tokenized Transformer of twice its size. Finally, H-Nets realize the benefits of overcoming tokenization: • Robustness. Without special data mixes, the pretrained H-Net is dramatically more robust to textual perturbations than the token-based Transformer, as evaluated on the noisy HellaSwag suite of benchmarks. • Interpretability. Qualitative visualizations of learned boundaries reveal that H-Net automatically discovers semantically coherent units without explicit supervision, validating that end-to-end learning successfully detects the structural patterns traditionally imposed through handcrafted tokenization. • Other languages. H-Net’s improvements are even more pronounced on languages without obvious segmentation cues, including Chinese and code (59.9 →66.3 on XWinograd-zh compared to tokenized Transformer) and DNA language modeling (3.6× improved data efficiency compared to isotropic models). We publicly release model code5 and pretrained checkpoints6. 2 H-Net Architecture H-Nets are defined as hierarchical U-Net-like networks, but with data-dependent dynamic subsampling that is learned end-to-end together with the rest of the model. We first introduce H-Net’s hierarchical architecture for multi-level processing, establishing key design principles (Section 2.1). We then present our dynamic chunking mechanism that learns content-aware compression through standard optimization (Section 2.2). Next, we detail architectural and optimization enhancements specifically tailored for hierarchical sequence modeling (Section 2.3). Finally, we explain how H-Net preserves autoregressive properties throughout its hierarchical structure during both training and inference (Section 2.4).
```

**After** (3 matching chunks)

`2507.07955v2#0005`: body, p2-4, `1 Introduction`, 494 tokens; flags: none

```text
Signal Propagation. We introduce several architectural and training techniques to improve stability and scalability during end-to-end optimization. These include: (i) carefully placing projections and normalization layers to balance signal propagation between interacting sub-networks, and (ii) adjusting optimization parameters for each layer based on its dimensionality and effective batch size, which changes between stages of the hierarchical structure. Altogether, H-Net learns segmentation strategies optimized jointly with the main backbone, dynamically compressing input vectors based on contextual information into meaningful chunks. H-Net represents the first truly end-to-end, tokenizer-free language model: with a single stage of dynamic chunking, a byte-level H-Net matches the perplexity and downstream performance of a strong BPE-tokenized Transformer at sizes exceeding 1B parameters. Empirically, the dynamic chunking module naturally compresses data to a similar resolution as BPE tokenizers (4.5-5 bytes/chunk) and qualitatively learns meaningful boundaries, all without any external supervision or heuristics. Hierarchical Chunking: From Data to Abstractions Beyond addressing tokenization, H-Net improves general sequence modeling across a wide range of settings. Subword tokenization in language models is a special case of chunking—the process of building higher-level abstractions from low-level data—and is a central component of intelligence.4 Crucially, because H-Net is fully end-to-end, it can be iterated recursively: the main network can itself be an H-Net. Intuitively, more stages of chunking represent higher order meanings; just as characters can be combined into words, words can be combined into clauses, sentences, and beyond. Iterating the hierarchy should therefore lead to even more efficient use of compute and parameters, and more effective reasoning over compressed representations. Recursive H-Nets represent a new class of foundation model architectures that not only overcome tokenization, but discover and operate over abstractions learned from raw data, leading to higher-quality models with less pre-processing. Iterating the 1-stage H-Net to 2 hierarchical stages further improves its capabilities and strongly outperforms all baselines, with steeper training curves and better scaling with data. A byte-level 2-stage H-Net overtakes the perplexity of a strong tokenized Transformer after just 30B training bytes, with the gap widening throughout training, and matches the downstream evaluations of the tokenized Transformer of twice its size. Finally, H-Nets realize the benefits of overcoming tokenization:
```

`2507.07955v2#0008`: body, p4-4, `1 Introduction`, 217 tokens; flags: none

```text
A byte-level 2-stage H-Net overtakes the perplexity of a strong tokenized Transformer after just 30B training bytes, with the gap widening throughout training, and matches the downstream evaluations of the tokenized Transformer of twice its size. Finally, H-Nets realize the benefits of overcoming tokenization: • Robustness. Without special data mixes, the pretrained H-Net is dramatically more robust to textual perturbations than the token-based Transformer, as evaluated on the noisy HellaSwag suite of benchmarks. • Interpretability. Qualitative visualizations of learned boundaries reveal that H-Net automatically discovers semantically coherent units without explicit supervision, validating that end-to-end learning successfully detects the structural patterns traditionally imposed through handcrafted tokenization. • Other languages. H-Net’s improvements are even more pronounced on languages without obvious segmentation cues, including Chinese and code (59.9 →66.3 on XWinograd-zh compared to tokenized Transformer) and DNA language modeling (3.6× improved data efficiency compared to isotropic models). We publicly release model code5 and pretrained checkpoints6.
```

`2507.07955v2#0009`: body, p4-4, `2 H-Net Architecture`, 128 tokens; flags: none

```text
H-Nets are defined as hierarchical U-Net-like networks, but with data-dependent dynamic subsampling that is learned end-to-end together with the rest of the model. We first introduce H-Net’s hierarchical architecture for multi-level processing, establishing key design principles (Section 2.1). We then present our dynamic chunking mechanism that learns content-aware compression through standard optimization (Section 2.2). Next, we detail architectural and optimization enhancements specifically tailored for hierarchical sequence modeling (Section 2.3). Finally, we explain how H-Net preserves autoregressive properties throughout its hierarchical structure during both training and inference (Section 2.4).
```

### 2507.07955v2#0018

**Before**

`2507.07955v2#0018`: equation, p6-6, `1 Introduction > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 53 tokens; flags: bad_glyph, stray_accent

```text
qt= Wqˆxt, kt= Wkˆxt, pt= 1 1 − q⊤tkt−1  ∈[0, 1], bt= 1{pt≥0.5}, (4)
```

**After** (3 matching chunks)

`2507.07955v2#0018`: body, p6-6, `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 370 tokens; flags: stray_accent

```text
The chunking layer (Chunk in equation (2)) contains a routing module and downsampler, as illustrated in Figure 1- ( bottom-right ). Routing Module. In natural data, meaningful boundaries tend to emerge at points of contextual or semantic shift. From this observation, we add an inductive bias by measuring the similarity between adjacent representations: when context changes, consecutive vectors should exhibit lower similarity. The routing module implements this intuition through cosine similarity between adjacent encoder outputs. Given encoder outputs ˆX, it calculates boundary probabilities ptand boundary indicators btas follows: [equation] 2 [equation] where p1 = 1.0 by definition, ensuring the sequence begins with a boundary. This formulation scales cosine similarity into a boundary score or probability: ideally, when consecutive vectors ˆxt−1 and ˆxtspan a semantic boundary (e.g., between morphemes, words, or phrases), their projections qtand kt−1 diverge in the latent space, yielding low cosine similarity andconsequently high boundary probability pt. Downsampler. The downsampler compresses encoder outputs ˆxsinto a reduced set of vectors xs+1 using boundary indicators {bsadopt direct selection of boundary-marked vectors for its simplicity and effectiveness (see Appendix E.1 for ablations).t}Lst=1. Among potential compression strategies – including mean pooling, max pooling, or cross-attention – we As illustrated in Figure 1-(b), this approach follows a straightforward selection rule: vectors where bt= 1 are retained in the compressed sequence xs+1, while those where bt= 0 are discarded. Likewise, the same downsampler applies to boundary probabilities, compressing psinto Ps+1 for use in a dechunking layer (see Section 2.2.2).
```

`2507.07955v2#0019`: equation, p6-6, `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 53 tokens; flags: bad_glyph, stray_accent

```text
qt= Wqˆxt, kt= Wkˆxt, pt= 1 1 − q⊤tkt−1  ∈[0, 1], bt= 1{pt≥0.5}, (4)
```

`2507.07955v2#0020`: equation, p6-6, `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 12 tokens; flags: none

```text
∥qt∥∥kt−1∥
```
