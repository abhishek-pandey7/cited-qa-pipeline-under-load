# Where the time goes: two slow requests

Each request's spans in traces.jsonl are contiguous. Each starts where the one before ended, from arrival to the reply, so their durations add up to `total_ms`. `python -I eval/split_request.py <traces.jsonl> <request_id>` sorts every span into one of three buckets and prints the lines below:

- **Waiting**: queue spans (`send_lag`, `admit`) and limiter spans of first attempts: our own pacing under the per-minute limits.
- **Retrying**: backoff spans (including a retry-after), failed model attempts (a later attempt of the same step and round exists), and limiter spans of retry attempts.
- **Working**: everything else: model calls that were answered, the retrieval tool, and local steps (policy, check, cache, reply, and the sub-millisecond `untracked` gaps between spans). Groq's own queue (`usage.queue_time`) sits inside a model call's span, so it counts here; it is given separately below.

**All of the delay comes before the first token**, in both requests. Nothing is streamed before the check: the draft's text is held until verify passes, then released whole, so `first_token_ms` equals `total_ms`. The draft's own first token (`draft_first_token_ms`) comes earlier, but it never reaches the person.

## A slow load request: overload-faults-retries #006 (stand-in)

`overload-faults-retries-20261111T184415-006`, Q06 (Attention Table 3, row C), s512-ts-k5, answered (`ok`) in 21,627 ms with 1 retry. Source: `data/runs/load/overload-faults-retries/traces.jsonl`.

| Part | ms | Share | What it was |
|---|---|---|---|
| Waiting | 15,398.6 | 71.2% | Decide's turn in the 120b token bucket (1,519.6), then draft's held turn (13,877.8), plus queue and 20b limiter spans (1.2) |
| Working | 3,226.8 | 14.9% | understand 541.3, retrieval 249.5, decide 1,300.8, draft 738.7, verify 396.3, local 0.4. Groq's queue inside these calls: 1,034.2 |
| Retrying | 3,001.4 | 13.9% | Decide's first send refused with a tokens-per-minute 429 (1.1), its 3 s retry-after (3,000.3), and the retry's reuse of its booking (0.0) |
| **Total** | **21,626.9** | | First token = total: the reply was released at 21,626.9 ms. The draft's first token came at 21,133.3 ms. |

What the lines show:
- **The retry cost the person nothing.** When decide was booked (line 7), draft's tokens were held behind it, with its turn `hold_turn_in_ms` 18,179.8 ms after decide's own 1,519.6 ms wait: 791.9 + 1,519.6 + 18,179.8 = 20,491.3 ms. Draft started at 20,491.9 ms (line 14). The 429 and its 3 s retry-after (lines 8-10) fell inside a wait that was coming anyway, so without them the reply would have come at the same time.
- **Why the 429 came**: the limiter booked decide at 2,450 tokens (its prompt estimated at 0.984 x 2,372), but the prompt counted 3,027. The stand-in's bucket had 2,723 left ("Used 5277, Requested 3027"). The retry kept its booking, so it waited only for the retry-after (line 10, 0 ms in the limiter).
- **Most of the time is the 120b budget at 3x capacity**: 15.4 s of the 21.6 s is turns in the token bucket.

```
  1 queue    send_lag   r0 a0 start       0.0  dur       0.6  [waiting] {}
  2 queue    admit      r0 a0 start       0.6  dur       0.0  [waiting] {"in_flight": 0, "waiting_ahead": 0}
  3 limiter  understand r0 a1 start       0.6  dur       0.6  [waiting] {"model": "openai/gpt-oss-20b", "waited_ms": 0}
  4 model    understand r0 a1 start       1.2  dur     541.3  [working] {"model": "openai/gpt-oss-20b", "status": 200, "first_content_ms": 443.4, "queue_time_ms": 317.8, "prompt_tokens": 384, "completion_tokens": 155}
  5 tool     retrieve   r0 a1 start     542.4  dur     249.5  [working] {}
  6 local    policy     r0 a0 start     791.9  dur       0.0  [working] {"wait_ms": 19699, "decision": "fits"}
  7 limiter  decide     r0 a1 start     791.9  dur    1519.6  [waiting] {"model": "openai/gpt-oss-120b", "waited_ms": 1519.5, "reason": "tpm", "hold_for": "draft", "hold_turn_in_ms": 18179.8}
  8 model    decide     r0 a1 start    2311.6  dur       1.1  [retrying] {"model": "openai/gpt-oss-120b", "status": 429, "limit_kind": "TPM"}
  9 backoff  decide     r0 a1 start    2312.6  dur    3000.3  [retrying] {"kept_booking": true, "wait_ms": 3000, "after": "rate_limited"}
 10 limiter  decide     r0 a2 start    5313.0  dur       0.0  [retrying] {"model": "openai/gpt-oss-120b", "waited_ms": 0, "kept_booking": true}
 11 model    decide     r0 a2 start    5313.0  dur    1300.8  [working] {"model": "openai/gpt-oss-120b", "status": 200, "first_content_ms": 1039.2, "queue_time_ms": 307.0, "prompt_tokens": 3027, "completion_tokens": 247}
 12 local    untracked  r0 a0 start    6613.8  dur       0.4  [working] {}
 13 limiter  draft      r1 a1 start    6614.1  dur   13877.8  [waiting] {"model": "openai/gpt-oss-120b", "waited_ms": 13877.3, "reason": "tpm", "redeemed_hold": true}
 14 model    draft      r1 a1 start   20491.9  dur     738.7  [working] {"model": "openai/gpt-oss-120b", "status": 200, "first_content_ms": 641.4, "queue_time_ms": 319.5, "prompt_tokens": 1391, "completion_tokens": 194}
 15 local    check      r1 a0 start   21230.6  dur       0.0  [working] {}
 16 limiter  verify     r1 a1 start   21230.6  dur       0.0  [waiting] {"model": "openai/gpt-oss-20b", "waited_ms": 0}
 17 model    verify     r1 a1 start   21230.6  dur     396.3  [working] {"model": "openai/gpt-oss-20b", "status": 200, "first_content_ms": 378.1, "queue_time_ms": 89.9, "prompt_tokens": 2822, "completion_tokens": 120}
 18 local    reply      r0 a0 start   21626.9  dur       0.0  [working] {"status": "ok"}
 19 request  request    start       0.0  dur   21626.9  first_token_ms 21626.9
```

## The slowest real request: eval-steady #046

`eval-steady-20261111T100533-046`, Q16 (Transformer big, WMT14 English-French BLEU), s256-ts-k5, 8,624 ms, no retries. It is Table 2a's real p99. #036 (9,222 ms) was slower, but it was sent 6.6 s late after Modern Standby, and excluded.csv keeps it out of the percentiles. Source: `data/runs/traces.jsonl`.

| Part | ms | Share | What it was |
|---|---|---|---|
| Waiting | 0.8 | 0.0% | Admission only: at one request every 30 s the limiter never made it wait |
| Working | 8,623.1 | 100.0% | understand 516.0, retrieval 195.8, decide 3,175.4, two draft-and-verify rounds (982.8 + 1,495.5, then 1,442.4 + 784.8), local 30.3. Groq's own queue inside these calls: 3,137.3 |
| Retrying | 0.0 | 0.0% | No failed call, no backoff |
| **Total** | **8,623.9** | | First token = total: released at 8,623.9 ms. The first draft's first token came at 4,690.6 ms. |

What the lines show:
- **The check loop, not a retry, doubled the back half.** The first verify's reply couldn't be read (line 15), so the pipeline drafted and verified again (lines 18-23: 2,227 ms more in model calls). The second verify's reply couldn't be read either, so the person got "I cannot answer this reliably". Q16 is the 41.0-vs-41.8 BLEU trap. The answer was graded `refused_wrongly`.
- **Decide alone took 3,175 ms** (median decide about 755 ms), with its first content at 2,843 ms and 814 ms in Groq's queue.
- **Groq's own queue is 36% of the request** (3,137 ms over six calls), all of it inside "working". Our side waited 0.8 ms. The stand-in's slow end is shorter than this: its replay of the same run has a p99 of 5,416 ms against the real 8,624 ms (Table 2a).
- **Before the first token**: the first draft started streaming at 4,690.6 ms. Holding it for the check cost 3,933 ms (8,623.9 - 4,690.6), all before the person saw anything.

```
  1 queue    admit      r0 a0 start       0.0  dur       0.8  [waiting] {"in_flight": 0, "waiting_ahead": 0}
  2 limiter  understand r0 a1 start       0.8  dur       0.0  [waiting] {"model": "openai/gpt-oss-20b", "waited_ms": 0}
  3 model    understand r0 a1 start       0.8  dur     516.0  [working] {"model": "openai/gpt-oss-20b", "status": 200, "first_content_ms": 449.2, "queue_time_ms": 368.4, "prompt_tokens": 347, "completion_tokens": 86}
  4 local    cache      r0 a0 start     516.8  dur       2.7  [working] {}
  5 tool     retrieve   r0 a1 start     519.5  dur     195.8  [working] {}
  6 local    untracked  r0 a0 start     715.3  dur       0.5  [working] {}
  7 limiter  decide     r0 a1 start     715.8  dur       0.0  [waiting] {"model": "openai/gpt-oss-120b", "waited_ms": 0}
  8 model    decide     r0 a1 start     715.8  dur    3175.4  [working] {"model": "openai/gpt-oss-120b", "status": 200, "first_content_ms": 2843.1, "queue_time_ms": 813.8, "prompt_tokens": 1892, "completion_tokens": 214}
  9 local    cache      r0 a0 start    3891.3  dur       2.0  [working] {}
 10 limiter  draft      r1 a1 start    3893.3  dur       0.0  [waiting] {"model": "openai/gpt-oss-120b", "waited_ms": 0}
 11 model    draft      r1 a1 start    3893.3  dur     982.8  [working] {"model": "openai/gpt-oss-120b", "status": 200, "first_content_ms": 797.3, "queue_time_ms": 318.3, "prompt_tokens": 1395, "completion_tokens": 140}
 12 local    cache      r1 a0 start    4876.1  dur       1.1  [working] {}
 13 local    check      r1 a0 start    4877.2  dur       0.5  [working] {}
 14 limiter  verify     r1 a1 start    4877.7  dur       0.0  [waiting] {"model": "openai/gpt-oss-20b", "waited_ms": 0}
 15 model    verify     r1 a1 start    4877.7  dur    1495.5  [working] {"model": "openai/gpt-oss-20b", "status": 200, "first_content_ms": 1311.6, "queue_time_ms": 995.7, "prompt_tokens": 1744, "completion_tokens": 299}
 16 local    cache      r1 a0 start    6373.2  dur      18.8  [working] {}
 17 local    untracked  r0 a0 start    6392.0  dur       0.5  [working] {}
 18 limiter  draft      r2 a1 start    6392.6  dur       0.0  [waiting] {"model": "openai/gpt-oss-120b", "waited_ms": 0}
 19 model    draft      r2 a1 start    6392.6  dur    1442.4  [working] {"model": "openai/gpt-oss-120b", "status": 200, "first_content_ms": 1255.1, "queue_time_ms": 317.7, "prompt_tokens": 1517, "completion_tokens": 117}
 20 local    cache      r2 a0 start    7834.9  dur       2.3  [working] {}
 21 local    check      r2 a0 start    7837.2  dur       0.4  [working] {}
 22 limiter  verify     r2 a1 start    7837.6  dur       0.0  [waiting] {"model": "openai/gpt-oss-20b", "waited_ms": 0}
 23 model    verify     r2 a1 start    7837.6  dur     784.8  [working] {"model": "openai/gpt-oss-20b", "status": 200, "first_content_ms": 595.2, "queue_time_ms": 323.3, "prompt_tokens": 1744, "completion_tokens": 236}
 24 local    cache      r2 a0 start    8622.4  dur       1.5  [working] {}
 25 local    reply      r0 a0 start    8623.9  dur       0.0  [working] {"status": "ok"}
 26 request  request    start       0.0  dur    8623.9  first_token_ms 8623.9
```
