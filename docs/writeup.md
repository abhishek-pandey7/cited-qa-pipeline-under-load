# The Relay: cited answers over three papers, on a free-tier budget

## 1. What I built and why

The Relay answers questions about three arXiv papers, with citations, in Go. Understand (gpt-oss-20b) splits the question into parts. Retrieve (BM25) fetches five 512-token pieces. Decide (gpt-oss-120b) answers or refuses, tying each claim to a passage. Draft (120b) writes the reply, and verify (20b) checks it, with one redraft if it fails. The decision that shaped it most is verify-then-send: nothing reaches the person until the check passes. So the first token is the whole answer, and a doubtful draft becomes a refusal, never a retraction.

## 2. The real service and my stand-in

92 probe calls found the limits in Table 1, from headers and 429 bodies; the 200,000 tokens a day is from the account page, never reached. A limit returns a 429 with retry-after; an oversized request got a 413 whose 12 s retry-after can never succeed. The stand-in replays real calls' words and token counts locally, draws timing fitted to the 303 real calls of the probe and the eval, and enforces the same limits. Replaying the eval run, it matches the median (2,696 ms) but differs most at the slow end: p99 5,416 ms against 8,624 ms (Table 2a).

**Table 1: Limits found in the real service** (from the probe log, data/probe/probe.jsonl)

| Limit | Value you found | How you found it | Confidence (high, medium, low) |
|---|---|---|---|
| Requests per minute | 30 | The 429 bodies in a 20-request burst on gpt-oss-20b say "(RPM): Limit 30" (#79, #84, #86). No header carries it. | high |
| Tokens per minute | 8,000 | `x-ratelimit-limit-tokens` on every response, and a single oversized request's 413 "(TPM): Limit 8000" (#91). | high |
| Requests per day | 1,000 | `x-ratelimit-limit-requests` on every response (the `-requests` headers count the day). | high |
| Tokens per day | 200,000 | The account's limits page (docs/budget.md). No header reports it and no call reached it, so its 429 and its refill were never seen. | medium |
| Requests in flight at once | No limit found up to 10 | Batches of 5 and 10 requests sent in the same instant were all answered (200). Groq documents no in-flight limit, and the 30-a-minute limit cuts in first. | low |
| What it returns when a limit is hit | HTTP 429 with `retry-after` and a JSON error naming the limit; HTTP 413 for one request over the per-minute token limit | #79: "Rate limit reached for model `openai/gpt-oss-20b` on requests per minute (RPM): Limit 30, Used 30, Requested 1. Please try again in 2s." with `retry-after: 2`. #91: "Request too large for model `openai/gpt-oss-20b` on tokens per minute (TPM): Limit 8000, Requested 9556, please reduce your message size and try again." with `retry-after: 12`, though it can never succeed. Daily 429s were never drawn. | high (per minute, 413); not measured (daily) |
| Time until it recovers | Requests per minute: the `retry-after`, 2 s. Tokens per minute: continuous, 133.3 tokens/s (8,000 / 60). Requests per day: continuous, one per 86.4 s. Tokens per day: not measured | A retry at half the retry-after was refused again (#86, 429); one at the retry-after went through (#87, 200). `x-ratelimit-reset-tokens` is the tokens used / 133.3 a second (#3: 133.3/s, #5: 133.3/s). `x-ratelimit-reset-requests` was 1m26.4s with one request used (#1). | high (per minute); medium (per day, from headers); not measured (tokens per day) |

## 3. Results

Table 2a has one real run (eval-steady, 60 requests at 2 a minute), its stand-in replay, and seven stand-in load runs of 100 requests. Steady answered all 100 (p95 4,385 ms). Burst, overload and halved answered 69%, 28% and 71%; the rest were dropped at once or gave up (patience 5 to 30 s, assumed). On 20 questions I wrote (Table 3), s512-ts-k5 was 75.0% correct and cited and 0.0% wrong, at 5,896 tokens per answer. The number I couldn't have guessed: 200,000 tokens a day ÷ 3,501 per answer is 57 answers a day. Steady with the daily limit on ran out at request 59.

**Table 2a: Latency, one row per load scenario**

| Scenario | Real or stand-in | Requests sent | Duration (s) | Offered rate (per min) | First token p50 / p95 / p99 (ms) | Total time p50 / p95 / p99 (ms) | Answered only: total p50 / p95 / p99 (ms) |
|---|---|---|---|---|---|---|---|
| eval-steady (real) | real | 60 | 1,774 | 1.97 | 2,696 / 5,202 / 8,624 | 2,696 / 5,202 / 8,624 | 2,696 / 5,202 / 8,624 |
| eval-steady (stand-in replay) | stand-in | 60 | 1,772 | 2.00 | 2,696 / 4,358 / 5,416 | 2,696 / 4,358 / 5,416 | 2,696 / 4,358 / 5,416 |
| steady | stand-in | 100 | 3,716 | 1.60 | 2,599 / 4,385 / 5,750 | 2,599 / 4,385 / 5,750 | 2,599 / 4,385 / 5,750 |
| burst | stand-in | 100 | 3,543 | 1.68 | 2,434 / 15,433 / 24,729 | 2,434 / 15,433 / 24,729 | 2,816 / 22,508 / 26,103 |
| overload | stand-in | 100 | 880 | 6.86 | 5,366 / 23,882 / 26,392 | 5,366 / 23,882 / 26,392 | 11,983 / 26,392 / 26,512 |
| halved | stand-in | 100 | 3,716 | 1.60 | 2,979 / 20,172 / 22,674 | 2,979 / 20,172 / 22,674 | 2,628 / 20,016 / 25,976 |
| daily | stand-in | 100 | 3,713 | 1.60 | 1,077 / 4,012 / 5,441 | 1,077 / 4,012 / 5,441 | 2,933 / 4,826 / 5,472 |
| overload-faults-retries | stand-in | 100 | 870 | 6.86 | 5,325 / 24,601 / 28,157 | 5,325 / 24,601 / 28,157 | 10,905 / 25,631 / 26,632 |
| overload-faults-noretries | stand-in | 100 | 877 | 6.86 | 5,738 / 23,276 / 27,933 | 5,738 / 23,276 / 27,933 | 10,438 / 26,614 / 27,933 |

**Table 2b: Outcomes, same rows**

| Scenario | Succeeded % | Rate-limited % | Timed out or given up % | Retries per request | Peak queue length | Tokens per answer | Cost per 1,000 answers | Error % | Degraded (requests) | 120b tokens per answer | 20b tokens per answer |
|---|---|---|---|---|---|---|---|---|---|---|---|
| eval-steady (real) | 100.0 | 0.0 | 0.0 | 0.00 | 1 | 4,763 | $0.71 | 0.0 | 0 | 2,830 | 1,932 |
| eval-steady (stand-in replay) | 100.0 | 0.0 | 0.0 | 0.00 | 1 | 4,763 | $0.71 | 0.0 | 0 | 2,830 | 1,932 |
| steady | 100.0 | 0.0 | 0.0 | 0.00 | 1 | 5,896 | $0.85 | 0.0 | 0 | 3,501 | 2,395 |
| burst | 69.0 | 27.0 | 4.0 | 0.00 | 3 | 5,898 | $0.85 | 0.0 | 9 | 3,433 | 2,465 |
| overload | 28.0 | 44.0 | 28.0 | 0.02 | 3 | 7,035 | $1.10 | 0.0 | 39 | 4,266 | 2,770 |
| halved | 71.0 | 7.0 | 22.0 | 0.02 | 1 | 5,043 | $0.77 | 0.0 | 48 | 3,245 | 1,798 |
| daily | 50.0 | 50.0 | 0.0 | 0.00 | 1 | 6,059 | $0.87 | 0.0 | 0 | 3,578 | 2,482 |
| overload-faults-retries | 24.0 | 44.0 | 32.0 | 0.21 | 3 | 7,905 | $1.24 | 0.0 | 37 | 4,798 | 3,106 |
| overload-faults-noretries | 28.0 | 36.0 | 29.0 | 0.00 | 3 | 7,145 | $1.10 | 7.0 | 40 | 4,306 | 2,839 |

*Rules for every cell are under each table in docs/tables.md; all figures come from data/results.csv. Percentiles are nearest-rank over every request, whatever its status. First token equals total time: the reply is released only after the check. Peak queue length is the most requests arrived and not yet replied to at once. Cost prices the tokens at Groq's on-demand rates (120b $0.15/$0.60, 20b $0.075/$0.30 per million in/out); the free tier these runs used cost $0. eval-steady mixes the three retrieval settings (20 requests each); every load scenario runs at s512-ts-k5.*

## 4. Where the time goes

docs/slow-request.md splits two requests from their spans. Overload-with-faults #006 took 21,627 ms: 71% waiting for 120b token turns, 15% working and 14% retrying (a 429 and its 3 s retry-after). The retry cost nothing: draft's turn had been booked for 20,491 ms when decide was admitted. The slowest real request (#046, 8,624 ms) waited under 1 ms and never retried. Its time went to two draft-and-verify rounds and 3,137 ms in Groq's own queue. In both, all the delay comes before the first token, because the check releases nothing earlier.

## 5. When a limit is hit

Before decide, the limiter says when this request's decide and draft tokens could go. If that wait plus 3.5 s fits the 30 s deadline, the request is **delayed**. If not, it retrieves again at s256-ts-k5, a **weaker answer** with 28% fewer tokens. If that doesn't fit either, it is **dropped** at once ("try again in N seconds"). With the per-minute limit halved, 71% were answered (45 degraded), 7% were dropped and 22% gave up waiting. The first daily 429 can't be foreseen, because no header reports tokens left. After it, requests are refused before any call until a whole request's booking fits.

## Retrieval: quality versus cost

Table 3 runs the same 20 questions at three settings. 512 × 5 is the only one with no wrong answers (75.0% correct), and the costliest: 5,896 tokens and 3,059 ms median. 256 × 5 and 512 × 3 save about 30% of the tokens, but are wrong 5.0% and 10.0% of the time. I chose 512 × 5 because a wrong answer is the outcome the brief forbids. Near the limit, the policy falls back to 256 × 5, which is wrong half as often as 512 × 3 for the same saving.

**Table 3: Retrieval settings** (eval-steady, real, 20 questions each)

| Setting (piece size, pieces fetched, re-rank yes or no) | Questions asked | Correct and cited % | Wrong % | Correctly refused % | Tokens per answer | First token p50 / p95 (ms) | Total time p50 / p95 (ms) |
|---|---|---|---|---|---|---|---|
| 256, 5, no (title+section index) | 20 | 65.0 | 5.0 | 15.0 | 4,250 | 2,502 / 4,338 | 2,502 / 4,338 |
| 512, 3, no (title+section index) | 20 | 60.0 | 10.0 | 15.0 | 4,142 | 2,482 / 4,435 | 2,482 / 4,435 |
| 512, 5, no (title+section index) | 20 | 75.0 | 0.0 | 15.0 | 5,896 | 3,059 / 5,202 | 3,059 / 5,202 |

## How this library will mislead a naive retriever

BM25 over these papers fails in three ways (docs/retrieval-check.md).
- **Conflicting numbers.** For "What BLEU score does the Transformer (big) model achieve on WMT 2014 English-to-French?", section 6.1's 41.0 outranks the abstract's 41.8 in every setting.
- **Different words.** For "How many parameters does the big Transformer have?", the table header says "params ×10⁶", so the piece holding 213 ranks 3rd to 8th.
- **Split answers.** For Moshi's two MMLU scores, 49.7 and 54.3 share one sentence across pages 29 and 30. At 256-token pieces it ranks 10th to 21st.

## 6. Retries

A per-minute 429 is retried after exactly its retry-after; the probe found earlier retries fail. A 5xx, a dropped stream or a missing first token is retried after a short backoff, with at most three sends and never past the deadline. 413s, daily 429s and stalls are never retried. In the overload-with-faults pair (same arrivals, people and faults), retries removed every error but answered 24% against 28%, at 7,905 tokens per answer against 7,145. Request 079 was answered at 23.3 s without retries. With them, it waited 6.7 s behind request 075's booking, kept alive by two 503 retries, and its person left at 24.6 s.

## 7. What the person sees

At 3pm the daily budget is gone. Someone who asks gets this at once, with no model call: "The assistant has used up today's model budget, so it can't look this up in the papers right now. It will be able to answer again in about N minutes (after HH:MM UTC)." The time is when a whole request's booking (6,377 tokens, the p90) will have refilled, at 200,000 tokens a day. In the daily run, the one unavoidable 429 came at request 51, with 495 tokens left. The 49 requests after it all got this reply, naming 07:41 UTC, and none called a model.

## 8. What I'm unsure about, what I left out, what I learned

My least certain assumption is how the daily token budget refills. No call reached it, so the continuous refill (200,000 over 24 hours) and the 429's "Used" wording are assumptions, copied into the stand-in. If Groq resets at a fixed time, every budget-reply time is wrong. I left out two things on purpose: streaming the draft before its check, and a re-ranker. New to me was open-loop load. A closed-loop test waits for each reply before sending the next request, so overload just slows the test. Fixed send times let it pile up, as it would with real people.

## Your feedback on Vaani

(to be written by me)

## How I worked with the assistant

(to be written by me)
