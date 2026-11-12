# API budget plan (before any real calls)

Written Mon 9 Nov 2026. Nothing spent yet. Every number below comes from the formulas in section 1. After the probe, replace the per-call figures with measured ones and redo sections 2 to 5.

## 1. Inputs and formulas

**Limits** (from the account's limits page). Both models have the same limits: RPM 30, RPD 1,000, TPM 8,000, TPD 200,000.

- `gpt-oss-120b`: understand, decide-with-claims, draft. 3 calls per answer.
- `gpt-oss-20b`: verify. 1 call per answer.

**Per-call tokens (input + output).** X is the retrieved context.

| Call | Formula | Default |
|---|---|---|
| understand | 400 + 100 | 500 |
| decide-with-claims | (400 + X) + 300 | 700 + X |
| draft | (600 + X) + 400 | 1,000 + X |
| verify | (400 + X + 400 draft) + 150 | 950 + X |

**Per answer.**

- 120b: 500 + (700 + X) + (1,000 + X) = **2,200 + 2X**
- 20b: **950 + X**
- If each 120b call also produces R reasoning tokens, 120b becomes 2,200 + 2X + 3R. See section 7.

| Setting | X | 120b tokens per answer | 20b tokens per answer | Total |
|---|---|---|---|---|
| A (256 × 4) | 1,000 | 2,200 + 2,000 = **4,200** | 950 + 1,000 = **1,950** | 6,150 |
| B (512 × 6) | 3,000 | 2,200 + 6,000 = **8,200** | 950 + 3,000 = **3,950** | 12,150 |
| C (512 × 20 → 8) | 4,000 | 2,200 + 8,000 = **10,200** | 950 + 4,000 = **4,950** | 15,150 |

Grading is offline, so it costs 0 calls.

## 2. The plan as requested

**Probe.** 60 calls, broken down in section 6: 21 on 120b (≈58K tokens) and 39 on 20b (≈22K tokens).

| Item | 120b calls | 120b tokens | 20b calls | 20b tokens |
|---|---|---|---|---|
| Probe | 21 | 58,000 | 39 | 22,000 |
| Eval A: 20 answers | 20 × 3 = 60 | 20 × 4,200 = 84,000 | 20 | 20 × 1,950 = 39,000 |
| Eval B: 20 answers | 60 | 20 × 8,200 = 164,000 | 20 | 20 × 3,950 = 79,000 |
| Eval C: 20 answers | 60 | 20 × 10,200 = 204,000 | 20 | 20 × 4,950 = 99,000 |
| Real load: 60 answers at B | 180 | 60 × 8,200 = 492,000 | 60 | 60 × 3,950 = 237,000 |
| **Subtotal** | **381** | **1,002,000** | **159** | **476,000** |
| Spare (× 0.3) | 114 | 300,600 | 48 | 142,800 |
| **Total** | **495** | **1,302,600** | **207** | **618,800** |

**Supply on 120b before the deadline.** Real calls run from Mon evening to Fri morning.

| Reset model | How many 200K budgets | Supply | Short by (with spare) | Short by (no spare) |
|---|---|---|---|---|
| Rolling 24 h | 4 windows (Mon, Tue, Wed, Thu) | 800,000 | 502,600 | 202,000 |
| Fixed daily reset | 5 buckets (Mon, Tue, Wed, Thu, Fri morning) | 1,000,000 | 302,600 | 2,000 |

On 20b, 618,800 tokens is under 800,000 either way, so it fits.

## 3. What runs out first

**TPD on gpt-oss-120b, inside Monday's window.** If you run probe → eval A → eval B:

- After the probe and eval A, 58,000 + 84,000 = 142,000 tokens are spent, leaving 200,000 − 142,000 = 58,000.
- 58,000 ÷ 8,200 = 7.07, so the window runs out during **eval B question 8**.
- Eval C alone (204,000) doesn't fit in any single window.
- The real load run needs 492,000 ÷ 200,000 = 2.46 windows. On a fresh window, TPD stops it at answer 200,000 ÷ 8,200 = 24 of 60.

The other limits are not close:

- **RPD:** 495 calls over four windows against 4,000 available, about 12%.
- **TPM** never runs out, but it sets the pace (section 5).
- **RPM:** 30 ÷ 3 = 10 answers per minute, five to ten times more than TPM allows.

## 4. A plan that fits: what to do offline instead

| Requested | Replace with | 120b tokens saved |
|---|---|---|
| Real load run, 60 at B | Run all five load shapes on the stand-in. On the real service, run eval B at a paced rate and label it as the real **steady** run, then add a **real burst** of 5 answers at B sent at once. | 492,000 − 41,000 = 451,000 |
| Sentence-gate replay, 3 calls per answer | **0 calls.** Log every streamed chunk with its timestamp during the eval, keeping reasoning and content separate, and replay the log through the gate offline. The verify verdict is in the same log. | All of it |
| Picking which settings to test by spending calls | Measure retrieval recall@k offline against each question's expected location. Spend API calls only on the three settings that survive. | Not in budget; avoids waste |
| Reruns that repeat the whole pipeline | Cache each call's response under a hash of (model, messages, params). A bug in step k then reruns only steps k onward. | Most of the spare |
| Prompt iteration on 120b | Iterate on 20b, which has about 460K of unused budget, then confirm on 120b. | Unplanned spend |

**Fitted plan:**

| Item | 120b calls | 120b tokens | 20b calls | 20b tokens |
|---|---|---|---|---|
| Probe | 21 | 58,000 | 39 | 22,000 |
| Eval A, B and C (B doubles as the real steady run) | 180 | 452,000 | 60 | 217,000 |
| Real burst: 5 at B | 15 | 5 × 8,200 = 41,000 | 5 | 5 × 3,950 = 19,750 |
| Sentence-gate replay | 0 | 0 | 0 | 0 |
| **Subtotal** | **216** | **551,000** | **104** | **258,750** |
| Spare (× 0.3) | 65 | 165,300 | 31 | 77,625 |
| **Total** | **281** | **716,300** | **135** | **336,375** |

716,300 < 800,000, so the fitted plan fits even with rolling windows.

**Interleave the settings.** Ask each question under A, then B, then C before moving to the next question. One question across all three settings costs 4,200 + 8,200 + 10,200 = **22,600** on 120b. If each setting ran on a different day, Table 3's time-to-first-token column would mix the setting's effect with Groq's load that day. Interleaved, the whole eval is one steady, paced real run, and its B rows serve as the real "steady" row in Table 2a.

**Schedule (rolling).** Window k opens 24 h after window k−1 started.

| Window | Work | 120b tokens | Headroom | 20b tokens |
|---|---|---|---|---|
| W1 Mon | Probe, then **re-plan with measured numbers**, then questions 1–5 × A/B/C | 58,000 + 5 × 22,600 = 171,000 | 29,000 | 22,000 + 5 × 10,850 = 76,250 |
| W2 Tue | Questions 6–11 | 6 × 22,600 = 135,600 | 64,400 | 65,100 |
| W3 Wed | Questions 12–17 | 135,600 | 64,400 | 65,100 |
| W4 Thu | Questions 18–20, then the real burst | 3 × 22,600 + 41,000 = 108,800 | 91,200 | 32,550 + 19,750 = 52,300 |
| Fri | Leftover only (rolling) or a full 200K (fixed reset) | Reruns | | |

10,850 is one question's verify calls across all three settings: 1,950 + 3,950 + 4,950. The 120b total is 551,000, matching the fitted plan.

Total headroom is 29,000 + 64,400 + 64,400 + 91,200 = 249,000, which covers the 165,300 spare. But no single window can absorb a full rerun of one setting: the largest headroom is 91,200, about 11 answers at B. Reruns have to be per question.

## 5. Pacing under TPM

The 20b column assumes verify has its own budget. The "shared" column is what happens if the test in section 6 shows one budget for both models.

| Setting | 120b answers/min (8,000 ÷ 120b tokens per answer) | Seconds per answer | 20b answers/min | If verify shares the 120b budget | 20 eval answers | 60-answer load run |
|---|---|---|---|---|---|---|
| A | 8,000 ÷ 4,200 = **1.90** | 31.5 | 4.10 | 8,000 ÷ 6,150 = 1.30 | 10.5 min | 31.5 min |
| B | 8,000 ÷ 8,200 = **0.98** | 61.5 | 2.03 | 8,000 ÷ 12,150 = 0.66 | 20.5 min | **61.5 min** (91 min if shared) |
| C | 8,000 ÷ 10,200 = **0.78** | 76.5 | 1.62 | 8,000 ÷ 15,150 = 0.53 | 25.5 min | 76.5 min |

- One B answer (8,200) is larger than one minute of TPM (8,000). Whether a single answer can run its three calls back to back depends on whether TPM is a strict 60-second window or a bucket that refills continuously at about 133 tokens/s. Probe step P3 settles this.
- The 60-answer B load run takes 61.5 min if paced, but TPD stops it after about 24 answers, around 25 minutes in.
- The real burst (5 × 8,200 = 41,000) needs at least 41,000 ÷ 8,000 = 5.1 min to drain at TPM, so expect 429s and queueing. That is the behaviour the burst row should show.

## 6. Probe: 60 calls, including the separate-budget test

**Run P1 first.** The counters are only clean before anything else has been spent.

| Step | Calls | 120b tokens | 20b tokens | What it tells you |
|---|---|---|---|---|
| P1: header and budget test | 2 × 120b, 2 × 20b | ~3,500 | ~200 | Whether each model has its own RPD and TPM budget, whether the limit values match the console, what the reset header means, and whether TPM charges `max_completion_tokens` up front |
| P2: 5 pipeline answers at B, ~70 s apart | 15 × 120b, 5 × 20b | 5 × 8,200 = 41,000 | 5 × 3,950 = 19,750 | Real tokens per call type, including reasoning. Latency spread. Time to first reasoning token vs. first content token. |
| P3: TPM 429 on 120b | 3 × 120b | ≤ 13,500 | — | The TPM 429 body and headers, `retry-after`, recovery time, whether a 429 counts toward RPD |
| P4: RPM 429 on 20b | 32 × 20b, 1 × 120b | ~100 | ~1,700 | The RPM 429 body, whether RPM is separate per model, recovery time |
| **Total** | **21 × 120b + 39 × 20b = 60** | **≈ 58,000** | **≈ 22,000** | |

**P1, step by step.** Log all six `x-ratelimit-*` headers and `usage` from every response.

1. **120b**, tiny prompt, `max_completion_tokens` = 2,000. Expect `remaining-requests` = 999.
   - If `remaining-tokens` fell by about 2,000 + input instead of by `usage.total_tokens`, TPM reserves `max_completion_tokens` up front. In that case, set it tight for each step.
2. **20b**, tiny prompt.
   - `remaining-requests` = 999 means each model has its own RPD budget.
   - 998 means they share one.
3. **120b**, about 3,000 input tokens and a short output. Expect `remaining-requests` = 998.
4. **20b**, immediately after.
   - `remaining-tokens` ≈ 8,000 minus its own small use means separate TPM budgets.
   - About 5,000 means shared.
   - The budget refills at only about 133 tokens/s, so a 3,000-token gap stands out within a few seconds.

**P3.** Send two input-heavy calls of about 4,500 tokens each back to back. One of them should get a 429. Save its status, headers and body. Wait for `retry-after`, resend, and record the time until it succeeds. Compare `remaining-requests` before and after to see whether the rejected call counted toward RPD.

**P4.** Fire 31 tiny 20b calls within 60 s. While 20b is limited, send one tiny 120b call. If it succeeds, the two models have separate RPM budgets. Then send one 20b call after `retry-after` to time recovery. This costs 32 of 20b's 1,000 requests for the day, which is cheap because 20b is underused.

**What the headers can't tell you:**

- **RPM** appears in no header. Only P4 shows it.
- **TPD** appears in no header, and hitting it on purpose costs a whole window. Keep a **ledger** instead: one line per call with model, timestamp, status and usage. Sum it over the last 24 h, and have scripts refuse to start a run whose projected tokens exceed what's left, with about 10K margin. If a run does hit TPD, save that 429. It fills the per-day row of Table 1 for free.
- Assume TPD shares RPD's budget and reset behaviour until the ledger shows otherwise.

**If P1 shows the two models share one budget,** verify's 258,750 tokens join 120b's. The fitted subtotal becomes 551,000 + 258,750 = 809,750, which is over 800,000 even before spare. You would then need to shrink verify's input (check against the claim spans rather than the full context) or cut to 15 questions per setting.

## 7. Reasoning tokens: the biggest risk to these numbers

Both models are reasoning models, and the output figures in section 1 almost certainly leave reasoning out. Groq's docs say:

- Reasoning is returned by default in a `reasoning` field, and `include_reasoning: false` hides it.
- `reasoning_effort` can be `low`, `medium` or `high`.
- The default `max_completion_tokens` is 1,024.

They don't say whether reasoning counts toward `usage` or the rate limits. Assume it does until P2 shows otherwise.

- **Measure:** in P2, compare `usage.completion_tokens` with the length of the visible content. Set `reasoning_effort` explicitly, to `low` unless quality suffers.
- **Break-even:** the fitted plan has 210 answer-level 120b calls (70 answers × 3). Its spare still fits 800K only if (551,000 + 210R) × 1.3 ≤ 800,000, which means **R ≤ about 300 reasoning tokens per call**. With no spare, R can reach about 1,185.
- **Truncation:** if reasoning plus the draft's 400 output tokens exceed 1,024, the draft comes back truncated. Set `max_completion_tokens` per step.
- **Time to first token:** reasoning streams before the content. Record the first content token as `first_token_ms`, not the first reasoning token.

**Levers if P2 comes in high**, roughly in order of cost to the write-up:

| Lever | 120b tokens saved |
|---|---|
| `reasoning_effort: low` | 3 × (reduction in R) per answer |
| Move understand to 20b | 500 per answer, ≈ 35,000 over the plan |
| Make C re-rank 20 down to 6 pieces (3,000 tokens). This compares re-ranking at equal cost to B, which is the cleaner experiment. | 2,000 per C answer, 40,000 total |
| 15 questions per setting instead of 20 (each question is then worth 6.7 points instead of 5) | 5 × 22,600 = 113,000 |

## 8. Rolling vs. fixed reset

| | Rolling 24 h (planned for) | Fixed daily reset |
|---|---|---|
| Budgets before the deadline | 4 (800K). A fifth needs your first call before Mon 18:01 IST and runs into Fri afternoon. | 5 including Fri morning (1M), if the reset falls before your last real call |
| Unspent budget | Not lost. Tokens come back 24 h after they were spent, so start each day's run no earlier than the previous one. | Lost at the reset, so spend something every day |
| Most tokens in one sitting | 200K | 400K, by straddling a reset (e.g. all of eval C in one session) |
| Friday | Only what's left of W4 | A full 200K for reruns |

**A third possibility is a budget that refills continuously.** The example value in Groq's docs for the requests reset header is `2m59.56s`, which looks like refill rather than a 24-hour countdown. If so, about 8,300 tokens per hour come back on 120b: roughly one B answer per hour after you hit the cap, and about 930K over the whole period.

**How to tell which it is:** read `x-ratelimit-reset-requests` on the first call (P1) and again about 10 minutes later (P2).

- Seconds to minutes: it refills continuously.
- Close to 24 h: rolling window.
- Counting down to the same clock time from every call: fixed reset.

## 9. Prices, for Table 2b's cost per 1,000 answers

Groq's published on-demand prices, USD per million tokens, read on 2026-11-12 from https://console.groq.com/docs/models (the production models table), with the cached-input rate from each model's page: https://console.groq.com/docs/model/openai/gpt-oss-120b and https://console.groq.com/docs/model/openai/gpt-oss-20b. https://groq.com/pricing showed no per-model prices that day.

| Model | Input | Cached input | Output |
|---|---|---|---|
| openai/gpt-oss-120b | $0.15 | $0.075 | $0.60 |
| openai/gpt-oss-20b | $0.075 | $0.037 | $0.30 |

- Every run in this project used the free tier, so its actual cost is **$0**. These prices put a number on the same tokens at the paid rate.
- results.csv splits `tokens_in` and `tokens_out` by model (`tokens_in_120b`, `tokens_out_120b`, `tokens_in_20b`, `tokens_out_20b`), because the two models are priced differently.
- results.csv doesn't say which input tokens were cached, so Table 2b prices every input token at the full input rate: an upper bound.
- The constants are `PRICES` in `eval/make_tables.py`.
