# Stand-in model service

`cmd/standin` (code in `internal/standin`) stands in for Groq's OpenAI-compatible chat completions endpoint. The pipeline runs against it by changing only `base_url`, for example `-base-url http://127.0.0.1:18090/openai/v1`. It never calls Groq, and it never logs an Authorization header.

```
go run ./cmd/standin                      # serve on 127.0.0.1:18090 (8090 is taken on this machine)
go run ./cmd/standin -limit-scale 0.5     # every limit halved
go run ./cmd/standin -daily-spent 1       # start with the daily budgets spent
go run ./cmd/standin -calibrate -write    # refit timing from the real calls into config/standin.json
go run ./cmd/standin -sweep               # concurrency sweep
go run ./cmd/standin -compare             # real vs stand-in for the calibration run
```

`GET /standin/stats` returns the counts so far: replay hits and misses, statuses, limit rejections and faults. The same counts print when the server stops.

## How one request is served

1. **Auth.** No `Bearer` key gives a 401 with Groq's "Invalid API Key" body.
2. **Content.** The stand-in replays a real reply's words and token counts, never its timing. It looks the reply up in this order:
   - **By replay key.** When the source is the stand-in, the pipeline sends `X-Standin-Replay-Key: question=Q01; setting=s512-ts-k5; step=draft; round=1; attempt=1; request=010`. The stand-in looks it up, without `request`, among the 223 real model calls in `data/runs/traces.jsonl`, which keeps the three settings apart.
   - **By the same call's first attempt.** A retry sends the same request again, and the real runs had no retries to record.
   - **By `relay.CacheKey`**, in `data/cache/real` (181 records). Used alone, as in the first calibration run, this left only 27 of 60 requests on their real path. Understand's request is identical under all three settings, but Groq answered each differently, and the cache kept one reply.

   Every response carries `x-standin-replay: hit` or `miss`, plus `x-standin-replay-source` (`trace`, `trace-first-attempt`, `cache` or `none`). The relay's run summary counts hits and misses.
   - **A miss on a pipeline step** gets a minimal valid reply with 40 reasoning tokens. Understand returns the question as its only part, decide refuses, verify fails the draft, memory says "I don't know".
   - **A miss on any other request** (the probe's latency calls) borrows a real (reasoning, content) token count from the probe's t1 calls of the same model and effort.
3. **Random draws.** Every random number the call can use (whether each fault fires, the queue time, the first-content residual, the decode rate) is drawn up front. When the key carries a request index, they come from a generator seeded by a hash of (seed, request, step, round, attempt). The same call then gets the same draws in any run, whatever was called before it or alongside it. That's what makes the retry pair a pair: a retry is a call of its own (attempt 2), and it doesn't shift anyone else's draws. A call without a request index (the probe's) draws from one shared stream, in call order. The draws are echoed in an `x-standin-draw` header.
4. **Faults** (all off by default): an added delay; a 500 or 503 with Groq's error envelope.
5. **Limits.** A request can be rejected with a 413 or a 429.
6. **Queue.** A wait drawn from Groq's measured `queue_time`, then a free generation slot (FIFO).
7. **Stream.**
   - Headers come `headers_after_queue_ms` after the queue, followed by the role chunk.
   - Reasoning deltas start at `first_reasoning_after_queue_ms` and run evenly up to `first_content_after_queue_ms` plus a residual drawn from the fit's real residuals.
   - Content deltas follow at a decode rate drawn from the real distribution, one token per chunk. Decode gaps stretch with the number of streams active on the model.
   - The last content chunk is followed by a final chunk with `finish_reason: stop` and `x_groq.usage`, a usage chunk (with `include_usage`), then `[DONE]`. That is the same `o r… c… u u` chunk sequence the real records show.
   - The drop fault cuts the connection after N chunks; the slow fault replaces every gap with `slow_gap_ms`.
8. **Charging.** Output tokens are charged when the stream ends.

## Knobs

Every value is in `config/standin.json`, each with a note naming its file, its n and the fitted numbers. A test fails if the timing drifts from what the real calls give.

| Knob | Default | Source |
|---|---|---|
| `models.*.limits.rpm` | 30 | Probe t45 429s: "(RPM): Limit 30" (#79, #84, #86) |
| `models.*.limits.tpm` | 8,000 | `x-ratelimit-limit-tokens`; #91's 413, "Limit 8000" |
| `models.*.limits.rpd` | 1,000 | `x-ratelimit-limit-requests` |
| `models.*.limits.tpd` | 200,000 | The account's limits page (`docs/budget.md`). No header reports it and it was never hit. |
| Refill | Continuous, all four | `reset-tokens` = (8,000 − remaining) ÷ 133.3/s (#85: 5,341 left, "19.942s"). `reset-requests` = used × 86.4 s (#92: "1m26.4s"). A burst of 30 got "try again in 2s". **Assumption:** tokens per day refills the same way; no header shows it. |
| Counting | Prompt charged on admission, output at the end; rejected requests free | #91's 413 "Requested 9556" was the prompt alone, and Test 2 found the output isn't reserved up front. #91's 413 left 8,000 tokens and 1,000 requests; #79's 429 left remaining-requests at 947. |
| 429 and 413 responses | Real wording, `org_standin` | #79 RPM 429 and #91 413, word for word. The RPM 429 carries only the `*-requests` headers plus `retry-after`, as #79 did. TPM, RPD and TPD 429s were never seen and are assumed to carry all six headers. |
| `limit_scale` | 1 | Scenario knob: 0.5 halves the per-minute limits (RPM, TPM) and their refill; the daily budgets stay as measured |
| `daily_spent` | 0 | Scenario knob: 1 starts with RPD and TPD spent |
| `daily_limits_off` | false | Scenario knob: true never checks or charges RPD and TPD, so a run measures the per-minute limits alone |
| `limits_enabled` | true | Off only for the sweep |
| `retry_after_413_s` | 12 | #91 (one observation) |
| `prompt_tokens_fit` | 183.4 + 0.8112 × chars/4 | Least squares over 303 real calls. The probe's 28-call Test 3 fit was 55 + 0.7662 ×. Used for a miss's prompt tokens; a hit uses the recording's own count. |
| `timing.queue_ms` | 120b p50 296.8 ms, 20b p50 315.1 ms | `x_groq` `queue_time` of 143 (120b) and 160 (20b) real calls in `data/runs/traces.jsonl` and `data/probe/probe.jsonl`. 21 quantiles, inverse CDF. |
| `timing.headers_after_queue_ms` | 23.4 / 23.9 ms | Median of headers minus queue |
| `timing.first_reasoning_after_queue_ms` | 186.9 + 0.03987·P / 78.5 + 0.04988·P ms | Least squares on prompt tokens P |
| `timing.first_content_after_queue_ms` | 209.6 + 0.06949·P + 1.2178·R / 86.1 + 0.04654·P + 1.2399·R ms | Least squares on prompt (P) and reasoning (R) tokens; R² 0.11 / 0.47 |
| `timing.first_content_residual_ms` | 120b p50 −108.9, p90 315.9; 20b p50 −43.3, p90 90.5 ms | That fit's residuals, added per request |
| `timing.content_tokens_per_s` | p50 540.5 / 1,007.1 tok/s | 135 / 85 calls with 20+ content tokens |
| `models.*.load.slots` | 8 | **Not calibrated** (see Load) |
| `models.*.load.slowdown_per_extra_stream` | 0.05 | **Not calibrated:** +5% on every decode gap per extra active stream |
| `faults.delay_rate`, `delay_ms` | 0, 0 | Scenario knobs |
| `faults.error_rate`, `error_status` | 0, 503 | Groq's envelope, wording by HTTP status. No real 5xx was seen. |
| `faults.drop_rate`, `drop_after_chunks` | 0, 5 | Connection closed mid-stream |
| `faults.slow_rate`, `slow_gap_ms` | 0, 1,200 | Must stay under the pipeline's 1,500 ms stall timeout, so the call succeeds slowly |
| `replay_dir` | `data/cache/real` | 181 recorded replies |
| `miss_lengths_in` | `data/probe/probe.jsonl` | t1 calls, n = 10 per model and effort |
| `time_scale` | 1 | Tests use 0.2; limits refill in real time |
| `seed` | 0 (clock) | Set it to repeat a run's samples |

## Load: slots and slowdown

Real data can't calibrate this, because our load never moved Groq's queue time. On 20b, `queue_time` p50 was 315 ms one call at a time (t1), 285 ms with 10 in flight and 156 ms with 5, and 315 ms over the whole eval run. So the 8 slots and +5% per extra stream are choices, and the sweep shows what they do.

`go run ./cmd/standin -sweep`: closed loop, decide-shaped requests (about 1,500 prompt tokens, minimal reply), limits and faults off, the same seed at every level. p50 in ms, client-measured from send:

| In flight | 120b time to first token | 120b total | 120b queue_time | 20b time to first token | 20b total | 20b queue_time |
|---|---|---|---|---|---|---|
| 1 | 532 | 578 | 292 | 512 | 539 | 313 |
| 2 | 538 | 582 | 295 | 474 | 501 | 287 |
| 4 | 542 | 590 | 318 | 524 | 552 | 360 |
| 8 | 529 | 589 | 208 | 528 | 562 | 337 |
| 16 | 653 | 708 | 395 | 519 | 565 | 337 |
| 32 (extra, n = 64) | 1,603 | 1,678 | 1,273 | 912 | 950 | 665 |
| 64 (extra, n = 64) | 1,944 | 1,994 | 1,487 | 1,184 | 1,220 | 932 |

Up to 16 in flight the effect is small: each request spends about 300 ms in Groq's own queue before it takes a slot and then holds it for only about 250 ms, so 16 in flight fill about 7 of the 8 slots. Past that, the slot queue dominates. Shorter requests (20b) saturate later.

## Calibration check

Both runs went to their own stand-in instance, so they didn't share limits or slots. Reproduce the tables with `go run ./cmd/standin -compare`; they are saved in `data/runs/standin-calibration/comparison.md`.
- **The eval schedule**, replayed exactly: the same 60 jobs, the same interleave, one every 30 s, scenario `eval-steady`, cache off, written to `data/runs/standin-calibration/` (source `stand-in`).
- **The probe's low-rate test**: `cmd/probe -only t1 -latency-n 20`, written to `data/runs/standin-calibration/probe/`. A first attempt stopped after 7 calls on a Windows file lock; it is kept in `probe/attempt1-rename-failed/`.

**Replay.** 216 calls hit a recording by replay key and none missed: all 60 requests replayed the real run's calls, with the same tokens. The first run looked replies up by CacheKey only and missed 37 calls (27 of 60 requests replayed fully). Understand's request is identical across the three settings of a question, so the cache kept one of Groq's three replies, and the other settings' decide prompts then matched nothing. That run is kept in `data/runs/standin-calibration/run1-cachekey-replay/`.

Per step: model calls, ms from send, p50 / p90 / max. Like for like: only calls of the requests that replayed fully, on both sides (here, all of them).

| Step | n real / stand-in | First content, real | First content, stand-in | Total, real | Total, stand-in |
|---|---|---|---|---|---|
| understand | 60 / 60 | 466 / 978 / 1757 | 461 / 730 / 1818 | 534 / 1059 / 1818 | 518 / 820 / 1878 |
| decide | 60 / 60 | 601 / 1130 / 2843 | 609 / 1183 / 1724 | 755 / 1449 / 3175 | 796 / 1410 / 1827 |
| draft | 48 / 48 | 476 / 941 / 2305 | 508 / 997 / 1872 | 596 / 1076 / 2371 | 596 / 1260 / 1937 |
| verify | 48 / 48 | 560 / 908 / 1376 | 565 / 1324 / 1546 | 575 / 919 / 1495 | 589 / 1341 / 1566 |

Per request: ms from arrival, p50 / p90 / max. `first_token_ms` is the release of the checked reply, so it equals `total_ms`. The real rows exclude the standby-hit #035 and the latency-excluded #036, and include #035's rerun. The stand-in rows leave out #036's twin (Q12 at s512-ts-k5), so both sides time the same 59 requests.

| Requests | n real / stand-in | Total, real | Total, stand-in |
|---|---|---|---|
| all (every one replayed fully) | 59 / 59 | 2696 / 4338 / 8624 | 2696 / 4074 / 5416 |

Probe t1: ms from send, p50 / p90 / max.

| Model | n real / stand-in | First content, real | First content, stand-in | Total, real | Total, stand-in |
|---|---|---|---|---|---|
| openai/gpt-oss-120b | 20 / 20 | 616 / 1083 / 1496 | 696 / 1361 / 1903 | 737 / 1317 / 1700 | 868 / 1730 / 2245 |
| openai/gpt-oss-20b | 20 / 20 | 583 / 937 / 1402 | 652 / 1116 / 1687 | 710 / 1000 / 1898 | 716 / 1147 / 1741 |

Streaming: first content always comes before the end, and the gap between them grows with output length. Median gap in ms by content tokens, all t1 calls (n in brackets):

| Content tokens | Gap, real | Gap, stand-in |
|---|---|---|
| 0-50 | 31 (12) | 38 (15) |
| 50-150 | 125 (23) | 131 (22) |
| 150-400 | 257 (4) | 342 (3) |
| 400+ | 496 (1) | none sampled (0) |

What this shows:
- **Per step, the medians agree within 41 ms** (first content within 32 ms).
- **The tails differ in both directions.** The stand-in's p90 is 248 ms faster on understand and 416 ms slower on verify. The real maxima are longer: 2.8 s on decide and 2.3 s on draft, against 1.7 and 1.9 s.
- **Per request, the medians agree to the millisecond** (2,696.4 against 2,696.2 ms, from different requests: a coincidence, the neighbouring values differ by 8 to 27 ms). The stand-in's p90 is 264 ms faster, and the real worst case (8.6 s, Q16 at s256 with two redraft rounds) is longer than the stand-in's (5.4 s).
- **On the probe's calls the stand-in is 70 to 80 ms slow at the median, and more at p90.** Part of this is the prompt-token fit: it is fitted mostly on pipeline prompts and overestimates the probe's filler prompts.
- **The independent sampling is not the cause:** queue time and the first-content residual are uncorrelated in the real calls (r = 0.07 on 120b, 0.05 on 20b).

## Where the stand-in is least like Groq

1. **Under load.** The slot and slowdown model is invented. Groq's queue never moved with our load, so we can't tell how real queueing grows with hundreds of users.
2. **Queue time.** It's drawn independently per request from a distribution measured at low load. Real values cluster at about 156, 317 and 370 ms (scheduling ticks, it seems), and interpolating between quantiles invents values between the clusters. Nothing correlates consecutive requests, though real slow spells may.
3. **Chunk cadence.** Tokens are spaced evenly, one per chunk. Groq sends bursts: gaps after the first token are mostly 1 to 2 ms, with occasional 30 to 100 ms pauses.
4. **Content.** Only a recorded call gets real words: one with the same replay key (question, setting, step, round, attempt), or failing that the same request. A path the real run never took, such as a retry's second attempt or a redraft round that didn't happen, gets the first attempt's reply or a minimal one. A miss gets a minimal reply, so stand-in answers say nothing about quality: never grade them. Load scenarios record `not_graded`.
5. **Tokens.** A miss's prompt is estimated, not tokenized. Prompt caching isn't modelled: Groq reported cached tokens on some calls and doesn't count them toward the per-minute limit.
6. **Limits.** Tokens-per-day refill is assumed. The order of checks when several budgets are short is a guess. TPM, RPD and TPD 429 headers are inferred, and the 413's retry-after is one observation.
7. **Faults.** Real 5xx bodies, dropped streams and slow successes were never observed, so their rates and shapes are invented.
8. **Network.** Calls are local: no TLS, connection setup or internet path. The real client-side times include that, and it sits in the fitted intercepts and residuals rather than being modelled.

## Tests

`go test -count=5 ./...` passes. `internal/standin` covers:
- Groq's chunk order and fields;
- minimal replies per step on a miss, and the hit and miss counts;
- timing following the model;
- the gap growing with output length;
- the FIFO slots and decode slowdown;
- RPM and TPM 429s, with charging and wording;
- the 413 charging nothing;
- daily-spent and halved limits;
- a stand-in 429 and the saved real one (#79, org id redacted) getting the same decision from the pipeline's limiter and classifier;
- each fault, auth, and the pipeline running against the stand-in by base URL only;
- the config matching the calibration;
- loading cache files that carry `"stream_error": null`;
- the comparison report.
