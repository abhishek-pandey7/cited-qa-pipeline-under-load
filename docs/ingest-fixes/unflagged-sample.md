# 15 chunks the audit did not flag

Seeded random sample (seed 20261110) from the 227 of 317 chunks in `data\index\s512-o64\chunks.jsonl` with no detector hit. Verbatim.

## 2410.00037v1#0009

body, page 5-6, section `2 Related Work`, 495 tokens; suspect_numbers: 0

```text
Finally, we show in Section 3.4.4 how Inner Monologue, when combined with a delay between token types, allows deriving streaming TTS and ASR systems from Moshi. Spoken Dialogue Models. Spoken dialogue is one of the less explored tasks in speech generation, as it requires addressing several challenges: 1) The model should run in real time and allow for long conversations in full-duplex—the model always listens and can speak at any moment; 2) it should be speech-to-speech to handle paralinguistic communication; 3) it should display knowledge and reasoning abilities that make it amenable to helpful and enjoyable conversations. Spectron benefits from its underlying text LLM (as measured by spoken question answering), however it is not compatible with real-time generation due to Chain-of-Modality. PSLM proposes generating speech and text tokens in parallel to reduce this latency, however it reduces the quality of answers, and the model still relies on ASR, which removes paralinguistic information. More importantly, these models cannot handle full-duplex communication, where there is no boundary between speaker turns, as any side of the conversation can be active at any time. An attempt at modeling these dynamics has been proposed by Wang et al. (2024), with an ASR system running in parallel to a text generator that feeds into a streaming TTS. While this allows modeling more complex scenarios than previous approaches, it still relies on a cascaded pipeline and models both the user’s and the system’s speech into a single token stream, which is challenging in presence of significant overlap. The only previous full-duplex dialogue system is dGSLM (Nguyen et al., 2023), which models user and system speech as separate audio token streams and proposes a Siamese architecture to process both streams jointly. While dGSLM is full-duplex, it remains a proof-of-concept: it does not run in an online fashion, it does not benefit from the knowledge of a text language model, and it does not model acoustic information as it only models semantic tokens. Moshi addresses these limitations altogether: by modeling two streams of semantic and acoustic tokens hierarchically, Moshi is full duplex and can exploit all the information from the user (linguistic and non-linguistic) while producing speech in real time. Thanks to text pretraining and Inner Monologue, Moshi benefits from the knowledge of its Helium backbone.
```

## 2410.00037v1#0012

body, page 6-7, section `3 Model > 3.1 Overview`, 374 tokens; suspect_numbers: 0

```text
Moshi is a multi-stream speech-to-speech Transformer model, which allows for full-duplex spoken dialogue with a user thanks to an innovative architecture summarized in Figure 1. Moshi is built on top of Helium, a text LLM which we build from scratch (Section 3.2), relying on high-quality text data to provide strong reasoning abilities to the model. We also propose Inner Monologue (Section 3.4.4), a training and inference procedure in which we jointly model text and audio tokens. This allows the model to fully exploit the knowledge imparted from the text modality, while remaining a speech-to-speech system. To enable real-time dialogue, we also design Moshi as a multi-stream architecture from the get-go (Section 3.4.3): The model is able to both speak and listen to the user at the same time, and does not need to explicitly model speaker turns. In addition, to capture the input user audio and output Moshi’s voice with high quality and in an efficient manner, we propose Mimi (Section 3.3), a neural audio codec combining semantic and acoustic information into a single tokenizer by using residual vector quantization and knowledge distillation. To jointly model the audio streams from Moshi and the user, as well as Moshi’s text tokens, we rely on a Depth Transformer compatible with streaming inference (Sections 3.4.1, 3.4.2). In this section, we further detail each of these components. We then describe the training datasets and the different training phases we used to train Moshi in Section 4. Finally, in Section 5, we report thorough evaluation results on Moshi’s abilities, both linguistic and acoustic, as well as ablation experiments on its main components, while Section 6 provides analyses on the safety of our system.
```

## 2410.00037v1#0054

table, page 22-22, section `5 Evaluation > 5.1 Text Language Modeling`, 458 tokens; suspect_numbers: 0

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

## 2410.00037v1#0064

body, page 25-25, section `5 Evaluation > 5.3 Ablations on generative modeling`, 21 tokens; suspect_numbers: 0

```text
14. https://huggingface.co/ahxt/LiteLlama-460M-1T
```

## 2410.00037v1#0067

body, page 27-28, section `5 Evaluation > 5.4 Audio language modeling`, 466 tokens; suspect_numbers: 0

```text
The first category encompasses audio-only models starting from a random initialization, including GSLM (Lakhotia et al., 2021), AudioLM (Borsos et al., 2022) and TWIST-1.3B (Hassid et al., 2023). In this case, we report metrics for a single-stream Moshi initialized randomly and pretrained only on audio data and without Inner Monologue. The second category includes models that start from a pretrained text LM and are then only trained on audio. This includes TWIST-13B as well as the audio-only version of VoxtLM (first row of (Maiti et al., 2023, Table 3)) and that of Spirit-LM (reported as “Speech Only” in (Nguyen et al., 2024, Table 5)). The corresponding Moshi model is similar to the one mentioned above (audio-only data, no Inner Monologue) but starts from the pretrained Helium checkpoint. The last category is composed of actual multimodal models that are trained jointly on speech and text data. In this context we report results for three configurations of Moshi. First, we report results for Moshi pretrained on single-stream data. Then, we report results for the final model after multi-stream post-training and finetuning using real recordings from a voice actor to condition the creating of synthetic data in Moshi’s voice. The last model is identical to the previous one except for the fact that it uses a synthetic voice for Moshi. We remind the reader that even if these models are trained with Inner Monologue, they are evaluated without, to provide a fair comparison with baselines. Results. Table 7 reports results on audio language modeling. In the “Audio only - Cold Start” setting, Moshi already provides a strong baseline, in particular considerably improving over precious work in sTopic-StoryCloze. When initialized with an Helium checkpoint and then trained on audio-only data, Moshi outperforms previous work in this category on most metrics. Finally, while multimodal training improves common sense reasoning from speech (as shown by sStoryCloze performance), we observe mixed effects on lexical and syntactic judgments (sWUGGY and sBLIMP) compared to models trained only on audio data.
```

## 2410.00037v1#0083

caption, page 34-34, section `5 Evaluation > 5.8 Compressing Moshi and Impact on Speech Quality`, 58 tokens; suspect_numbers: 0

```text
Figure 5: Acoustic impact of model compression on Moshi. MOSNet evaluation of samples generated by models compressed for different bitwidths. We evaluate the MOSNet scores across non overlapping windows of 5s, and report the distribution of these scores over 500 samples for each model.
```

## 2410.00037v1#0132

body, page 58-58, section `Appendix D. Characterizing Audio Artifacts Caused by Quantization`, 467 tokens; suspect_numbers: 1 (superscript with digits flattened into the text)

```text
First, recall that Moshi jointly outputs two streams of tokens, Wk for text, and As,k for audio, where 1 ≤k ≤Q corresponds to the semantic+acoustic tokens of Moshi, while Q + 1 ≤k ≤2Q are the tokens predicting the other speaker’s voice. We first compute the Shannon entropy H across windows of fixed size C at each timestep i for each of this stream independently. This yields H0i = H(W[i−C:i]) for text, and Hki = H(A[i−C:i],k) for audio. Note that we only consider the stream of Moshi (k ≤Q). We use C = 64 in practice, which corresponds to roughly 4.5 seconds of audio once decoded, and ignore all the leading C tokens as they have a shorted context (and include the prompt used for generation). We observe qualitatively that the entropy spectrum is often indicative of artifacts or degradations of the audio samples. Formally we define three types of artifacts from the entropy statistics, as described below. In practice, we characterize the presence or absence of each artifact over non-overlapping windows of ω = 64 tokens, as illustrated in Figure 10. Repetitive text A first observed degradation is the model quickly repeating short sentences or words. This characterized by the text entropy being almost flat over a window H0i:i+ω, but non zero (as more than one token is repeated), as seen in Figure 10 (c). We measure the “flatness” of H0i:i+ω by fitting a linear regression model to it and verifying whether the slope is below a certain threshold hyperparameter ηflat = 1e−3. Silence vs Background Noise By design, Moshi being silent corresponds to a constant stream of PAD text tokens (hence H0i:i+ω = 0), while simultaneously, the corresponding audio tokens decode to a near silent waveform: The audio tokens are not constant, but fall into a small subset of “silence tokens”, which results in a lower overall entropy for the audio tokens as seen for instance in the short silences of Figure 10 (a). We measure this behavior as mediank>1,i(Hki:i+ω) ≤ηaudio silence = 2.
```

## 2507.07955v2#0017

body, page 6-6, section `2 H-Net Architecture > 2.2 Dynamic Chunking (DC)`, 52 tokens; suspect_numbers: 0

```text
H-Net learns chunking boundaries through end-to-end training, allowing it to identify semantically meaningful units adaptively. Furthermore, this dynamic approach enables the model to allocate computational resources efficiently by compressing low-information regions while preserving high-information content at appropriate granularity.
```

## 2507.07955v2#0020

equation, page 6-6, section `2 H-Net Architecture > 2.2 Dynamic Chunking (DC) > 2.2.1 Chunking Layer`, 12 tokens; suspect_numbers: 3 (a piece of this equation was parsed as separate text, part of an equation split into several pieces, part of an equation split into several pieces (near equation))

```text
∥qt∥∥kt−1∥
```

## 2507.07955v2#0050

body, page 16-17, section `3 Experiments > 3.2 Alternate Language Datasets`, 175 tokens; suspect_numbers: 1 (superscript with digits flattened into the text)

```text
For the H-Net models, we used a downsampling ratio of N0 = 3. All models were trained with a dmodel of 512, which was used for all isotropic modules of H-Net (including the main network). Previous work has shown that SSMs show improved DNA modeling ability compared to Transformers (Gu and Dao 2024), and we find that this effect is preserved when examining Transformers vs. Mamba-2 as the main network (see Table 5). This finding suggests that existing layer selection principles can be applied when deciding main network architecture. In fact, by directly comparing the perplexity curves during the stable phase of training (Figure 6), we find that H-Net models can achieve similar performance to isotropic models with just 3.6× the amount of data, a finding that holds for both choicesof main network architecture.
```

## 2507.07955v2#0054

caption, page 17-17, section `3 Experiments > 3.2 Alternate Language Datasets`, 44 tokens; suspect_numbers: 0

```text
Figure 6: Scaling performance on HG38 during the stable phase of training. Each H-Net model achieves the same pre-decay perplexity of the corresponding isotropic model with approximately 3.6× less data.
```

## 2507.07955v2#0070

body, page 23-23, section `4 Discussion`, 93 tokens; suspect_numbers: 0

```text
There are an exponential number of these, so computing the exact BPB is intractable; however, concurrent work (Vieira et al. 2024) shows that the standard BPB calculation indeed overestimates BPB. Due to the high computational overhead of estimating the true BPB, we only provide the standard (inexact) value; nevertheless, H-Net’s superior performance on downstreams provides supporting evidence that it scales better than BPE models.
```

## 2507.07955v2#0073

bibliography, page 25-25, section `References`, 449 tokens; suspect_numbers: 0

```text
[1] Orevaoghene Ahia, Sachin Kumar, Hila Gonen, Valentin Hofmann, Tomasz Limisiewicz, Yulia Tsvetkov, and Noah A Smith. “MAGNET: Improving the Multilingual Fairness of Language Models with Adaptive Gradient-based Tokenization”. In: Advances in Neural Information Processing Systems 37 (2024), pp. 47790–47814. [2] Orevaoghene Ahia, Sachin Kumar, Hila Gonen, Jungo Kasai, David R Mortensen, Noah A Smith, and Yulia Tsvetkov. “Do All Languages Cost the Same? Tokenization in the Era of Commercial Language Models”. In: arXiv preprint arXiv:2305.13707 (2023). [3] Yonatan Belinkov and Yonatan Bisk. “Synthetic and Natural Noise Both Break Neural Machine Translation”. In: arXiv preprint arXiv:1711.02173 (2017). [4] Iz Beltagy, Matthew E Peters, and Arman Cohan. “Longformer: The Long-document Transformer”. In: arXiv preprint arXiv:2004.05150 (2020). [5] Yoshua Bengio, Nicholas Léonard, and Aaron Courville. “Estimating or Propagating Gradients Through Stochastic Neurons for Conditional Computation”. In: arXiv preprint arXiv:1308.3432 (2013). [6] Aviv Bick, Kevin Li, Eric Xing, J Zico Kolter, and Albert Gu. “Transformers to SSMs: Distilling Quadratic Knowledge to Subquadratic Models”. In: Advances in Neural Information Processing Systems 37 (2024), pp. 31788–31812. [7] Yonatan Bisk, Rowan Zellers, Jianfeng Gao, Yejin Choi, et al. “PIQA: Reasoning About Physical Commonsense in Natural Language”. In: Proceedings of the AAAI conference on artificial intelligence. Vol. 34. 05. 2020, pp. 7432–7439.
```

## 2507.07955v2#0074

bibliography, page 25-25, section `References`, 473 tokens; suspect_numbers: 0

```text
[8] Daniel Bolya, Cheng-Yang Fu, Xiaoliang Dai, Peizhao Zhang, Christoph Feichtenhofer, and Judy Hoffman. “Token Merging: Your VIT but Faster”. In: arXiv preprint arXiv:2210.09461 (2022). [9] Garyk Brixi et al. “Genome Modeling and Design Across All Domains of Life with Evo 2”. In: bioRxiv preprint biorXiv:2025.02.18.638918 (2025). [10] Tom Brown, Benjamin Mann, Nick Ryder, Melanie Subbiah, Jared D Kaplan, Prafulla Dhariwal, Arvind Neelakantan, Pranav Shyam, Girish Sastry, Amanda Askell, et al. “Language Models are Few-shot Learners”. In: Advances in neural information processing systems 33 (2020), pp. 1877–1901. [11] Shiyu Chang, Yang Zhang, Wei Han, Mo Yu, Xiaoxiao Guo, Wei Tan, Xiaodong Cui, Michael Witbrock, Mark A Hasegawa-Johnson, and Thomas S Huang. “Dilated Recurrent Neural Networks”. In: Advances in Neural Information Processing Systems 30 (2017). [12] Charlie Chen, Sebastian Borgeaud, Geoffrey Irving, Jean-Baptiste Lespiau, Laurent Sifre, and John Jumper. “Accel-erating Large Language Model Decoding with Speculative Sampling”. In: arXiv preprint arXiv:2302.01318 (2023). [13] Rohan Choudhury, Guanglei Zhu, Sihan Liu, Koichiro Niinuma, Kris Kitani, and László Jeni. “Don’t Look Twice: Faster Video Transformers with Run-Length Tokenization”. In: Advances in Neural Information Processing Systems 37 (2024), pp. 28127–28149. [14] Jonathan H Clark, Dan Garrette, Iulia Turc, and John Wieting. “Canine: Pre-training an Efficient Tokenization-free Encoder for Language Representation”. In: Transactions of the Association for Computational Linguistics 10 (2022), pp. 73–91.
```

## 2507.07955v2#0103

equation, page 35-35, section `B FLOPs Computation`, 105 tokens; suspect_numbers: 2 (a piece of this equation was parsed as separate text, equation assembled from 5 text blocks; fractions, sub/superscripts and layout may be lost)

```text
– QKVprojections: 2 × 3 × seq_len × d_model × (num_heads × head_dim) – Attention Logit Calculation: 2 × seq_len × seq_len × (num_heads × head_dim) – Attention Score Softmax: 3 × num_heads × seq_len × seq_len – Score @ Query: 2 × seq_len × seq_len × (num_heads × head_dim) – Output projection: 2 × seq_len × (num_heads × head_dim) × d_model
```
