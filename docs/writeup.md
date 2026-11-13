# The Relay: cited answers over three papers, on a free-tier budget

## 1. What I built and why

The Relay answers questions about three arXiv papers, with citations, in Go. Understand (gpt-oss-20b) splits the question into parts. Retrieve (BM25) fetches five 512-token pieces. Decide (gpt-oss-120b) answers or refuses, tying each claim to a passage. Draft (120b) writes the reply, and verify (20b) checks it, with one redraft if it fails. The decision that shaped it most is verify-then-send: nothing reaches the person until the check passes. So the first token is the whole answer, and a doubtful draft becomes a refusal, never a retraction.

## 2. The real service and my stand-in

92 probe calls found the limits in Table 1, from headers and 429 bodies; the 200,000 tokens a day is from the account page, never reached. A limit returns a 429 with retry-after; an oversized request got a 413 whose 12 s retry-after can never succeed. The stand-in replays real calls' words and token counts locally, draws timing fitted to the 303 real calls of the probe and the eval, and enforces the same limits. Replaying the eval run, its median is also 2,696 ms, by coincidence (a different request). It differs most at the slow end: p99 5,416 ms against 8,624 ms (Table 2a).

**Table 1: Limits found in the real service** (from the probe log, data/probe/probe.jsonl)

| Limit | Value you found | How you found it | Confidence (high, medium, low) |
|---|---|---|---|
| Requests per minute | 30 | 429 bodies in a 20-request burst (#79, #84, #86) | high |
| Tokens per minute | 8,000 | `x-ratelimit-limit-tokens`; the 413 body (#91) | high |
| Requests per day | 1,000 | `x-ratelimit-limit-requests` | high |
| Tokens per day | 200,000 | Account limits page; never reached | medium |
| Requests in flight at once | None found up to 10 | Batches of 5 and 10 sent at once, all answered | low |
| What it returns when a limit is hit | 429 with `retry-after`; 413 for one oversized request | Probe #79 (429), #91 (413) | high |
| Time until it recovers | Per minute: the retry-after (2 s), tokens at 133.3/s; requests per day: one per 86.4 s; tokens per day: not measured | Retries at half and at the retry-after (#86, #87); reset headers | high (per minute); medium (per day) |

## 3. Results

Table 2a has one real run (eval-steady, 60 requests at 2 a minute), its stand-in replay, and seven stand-in load runs of 100 requests. Steady answered all 100 (p95 4,385 ms). Burst, overload and halved answered 69%, 28% and 71%; the rest were dropped at once or gave up (patience 5 to 30 s, assumed). On 20 questions I wrote (Table 3), s512-ts-k5 was 75.0% correct and cited and 0.0% wrong, at 5,896 tokens per answer. The number I couldn't have guessed: 200,000 tokens a day ÷ 3,501 per answer is 57 answers a day. An earlier steady run with the daily limit on ran out at request 59 (data/runs/load/attempt1-killed/steady).

**Table 2a: Latency, one row per load scenario**

| Scenario | Real or stand-in | Requests sent | Duration (s) | Offered rate (per min) | First token p50 / p95 / p99 (ms) | Total time p50 / p95 / p99 (ms) |
|---|---|---|---|---|---|---|
| eval-steady (real) | real | 60 | 1,774 | 1.97 | 2,696 / 5,202 / 8,624 | 2,696 / 5,202 / 8,624 |
| eval-steady (stand-in replay) | stand-in | 60 | 1,772 | 2.00 | 2,696 / 4,358 / 5,416 | 2,696 / 4,358 / 5,416 |
| steady | stand-in | 100 | 3,716 | 1.60 | 2,599 / 4,385 / 5,750 | 2,599 / 4,385 / 5,750 |
| burst | stand-in | 100 | 3,543 | 1.68 | 2,434 / 15,433 / 24,729 | 2,434 / 15,433 / 24,729 |
| overload | stand-in | 100 | 880 | 6.86 | 5,366 / 23,882 / 26,392 | 5,366 / 23,882 / 26,392 |
| halved | stand-in | 100 | 3,716 | 1.60 | 2,979 / 20,172 / 22,674 | 2,979 / 20,172 / 22,674 |
| daily | stand-in | 100 | 3,713 | 1.60 | 1,077 / 4,012 / 5,441 | 1,077 / 4,012 / 5,441 |
| overload-faults-retries | stand-in | 100 | 870 | 6.86 | 5,325 / 24,601 / 28,157 | 5,325 / 24,601 / 28,157 |
| overload-faults-noretries | stand-in | 100 | 877 | 6.86 | 5,738 / 23,276 / 27,933 | 5,738 / 23,276 / 27,933 |

**Table 2b: Outcomes, same rows**

| Scenario | Succeeded % | Rate-limited % | Timed out or given up % | Retries per request | Peak queue length | Tokens per answer | Cost per 1,000 answers | Error % |
|---|---|---|---|---|---|---|---|---|
| eval-steady (real) | 100.0 | 0.0 | 0.0 | 0.00 | 1 | 4,763 | $0.71 | 0.0 |
| eval-steady (stand-in replay) | 100.0 | 0.0 | 0.0 | 0.00 | 1 | 4,763 | $0.71 | 0.0 |
| steady | 100.0 | 0.0 | 0.0 | 0.00 | 1 | 5,896 | $0.85 | 0.0 |
| burst | 69.0 | 27.0 | 4.0 | 0.00 | 3 | 5,898 | $0.85 | 0.0 |
| overload | 28.0 | 44.0 | 28.0 | 0.02 | 3 | 7,035 | $1.10 | 0.0 |
| halved | 71.0 | 7.0 | 22.0 | 0.02 | 1 | 5,043 | $0.77 | 0.0 |
| daily | 50.0 | 50.0 | 0.0 | 0.00 | 1 | 6,059 | $0.87 | 0.0 |
| overload-faults-retries | 24.0 | 44.0 | 32.0 | 0.21 | 3 | 7,905 | $1.24 | 0.0 |
| overload-faults-noretries | 28.0 | 36.0 | 29.0 | 0.00 | 3 | 7,145 | $1.10 | 7.0 |

*All figures come from data/results.csv; the rules are in docs/tables.md. Percentiles are nearest-rank over every request. First token equals total time: the reply is released only after the check. Peak queue length is the most requests arrived and not yet replied to at once. Cost uses Groq's on-demand prices per million tokens (120b $0.15 in, $0.60 out; 20b $0.075 in, $0.30 out); the free tier cost $0. eval-steady mixes three retrieval settings (20 requests each); the load runs use s512-ts-k5. Load and replay rows are not_graded: the stand-in replays the eval's real replies, so grading them would count the eval again.*

## 4. Where the time goes

docs/slow-request.md splits two requests from their spans. Overload-with-faults #006 took 21,627 ms: 71% waiting for 120b token turns, 15% working and 14% retrying (a 429 and its 3 s retry-after). The 3 s fell inside a wait it had anyway, so the answer came no later: draft's turn had been booked for 20,491 ms when decide was admitted. The slowest real request (#046, 8,624 ms) waited under 1 ms and never retried. Its time went to two draft-and-verify rounds and 3,137 ms in Groq's own queue. In both, all the delay comes before the first token, because the check releases nothing earlier.

## 5. When a limit is hit

Before decide, the limiter says when this request's decide and draft tokens could go. If that wait plus 3.5 s fits the 30 s deadline, the request is **delayed**. If not, it retrieves again at s256-ts-k5, a **weaker answer** with 28% fewer tokens. If that doesn't fit either, it is **dropped** at once ("try again in N seconds"). With the per-minute limit halved, 71% were answered (45 degraded), 7% were dropped and 22% gave up waiting. The first daily 429 can't be foreseen, because no header reports tokens left. After it, requests are refused before any call until a whole request's booking fits.

## Retrieval: quality versus cost

Table 3 runs the same 20 questions at three settings. 512 × 5 is the only one with no wrong answers (75.0% correct), and the costliest: 5,896 tokens and 3,059 ms median. 256 × 5 and 512 × 3 save about 30% of the tokens, but are wrong 5.0% and 10.0% of the time. I chose 512 × 5 because the company "never wants to send a wrong or embarrassing answer just to stay fast". The wrong rates are 0, 1 and 2 questions of 20, though, so the gap is small. Near the limit, the policy falls back to 256 × 5, which is wrong half as often as 512 × 3 for the same saving.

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

A per-minute 429 is retried after exactly its retry-after; the probe found earlier retries fail. A 5xx, a dropped stream or a missing first token is retried after a short backoff, with at most three sends and never past the deadline. 413s, daily 429s and stalls are never retried. In the overload-with-faults pair (same arrivals, people and faults), retries removed every error but answered 24% against 28%, at 7,905 tokens per answer against 7,145. Request 079 was answered at 23.3 s without retries. With them, it waited 6.7 s behind request 075's booking, kept alive by two 503 retries, and its person left at 24.6 s. Keeping a booking through retries protects the retrying request: it keeps its place, at the cost of the people behind it.

## 7. What the person sees

At 3pm the daily budget is gone. Someone who asks gets this at once, with no model call: "The assistant has used up today's model budget, so it can't look this up in the papers right now. It will be able to answer again in about N minutes (after HH:MM UTC)." The time is when a whole request's booking (6,377 tokens, the p90) will have refilled, at 200,000 tokens a day. In the daily run, the one unavoidable 429 came at request 51, with 495 tokens left. The 49 requests after it all got this reply, naming 07:41 UTC, and none called a model. The run ended before 07:41, so the promise itself was checked by TestDailyRefusesUntilAWholeAnswerFits, not seen in the run.

## 8. What I'm unsure about, what I left out, what I learned

My least certain assumption is how the daily token budget refills. No call reached it, so the continuous refill (200,000 over 24 hours) and the 429's "Used" wording are assumptions, copied into the stand-in. If Groq resets at a fixed time, every budget-reply time is wrong. I left out two things on purpose: streaming the draft before its check, and a re-ranker. No load run used the stand-in's slow-success fault either, so how slow successes add up under load is unmeasured. New to me was open-loop load. A closed-loop test waits for each reply before sending the next request, so overload just slows the test. Fixed send times let it pile up, as it would with real people.

## Your feedback on Vaani

What I liked about Vaani was the feature of switching between languages and dialects mid call. In India, callers very frequently move from English to Hindi, sometimes even within the same sentence. Because of this, a lot of voice bots break there. I have worked on a voice agent system earlier, so I could relate to this problem. When a speaker speaks and a translator follows, the voice bots tend to get confused, which impacts the user experience. Maybe, one thing would be to add what languages and features are supported with a sample call that switches languages, so that a buyer could hear it working.

## How I worked with the assistant

I built this with Claude Code. I used only one session to build and run everything. I checked each result against the raw data before accepting. 
Three prompts that mattered the most (which can be seen in the chat history):
1. "Plan my API budget before any real calls. Nothing has been spent yet…" - The daily limit is shared by everything so planning first kept the probe and eval run inside it.
2.  "Write a streaming probe for Groq's OpenAI-compatible chat API in Go… For every call, append one raw JSONL line to probe.jsonl…" - It produced Table 1 and the #86/#87 finding that a retry works at exactly the retry-after and not before.
3. "Make the retry pair a real pair. Faults and timing samples come from one shared random stream… which is why retries-on drew 28 503s against 16…" - Without it, heading 6's case couldn't be pinned on retrying.

One thing it got wrong that I caught - The "per-minute limit halved" scenario also halved the daily budget, against the brief. I caught it by sorting halved's 21 rate-limited replies: 19 were "used up today" replies, not per-minute drops.

One decision where I overruled it - When low memory killed the runs, it proposed rerunning only the four stopped scenarios. I had all seven rerun, so every row in Table 2a comes from the same code.

What is distinctly mine: the Go backend's design. I chose Go and specified each part in the prompts above (the pipeline's steps and budgets, the probe's tests, the stand-in's behaviour, the limit and retry rules); Claude wrote the code to those specs, and I checked every result against the raw data. 