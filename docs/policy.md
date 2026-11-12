# Limit and retry policy

## When a limit is close: who is delayed, who gets a weaker answer, who is dropped

The limiter knows each model's budgets only from Groq's responses: tokens per minute from `x-ratelimit-*-tokens`, requests per day from `x-ratelimit-*-requests`, requests per minute from a 429's body, and retry-after. Before decide, the pipeline asks the limiter how long the request's two 120b calls would wait if booked together now: decide, and draft, which carries the same passages. It then checks whether that wait, plus a 3.5 s reserve for the rest of the request, fits before the request's 30 s deadline. The code is `fitBudget` in `internal/relay/pipeline.go`; the settings are `degrade` in `config/relay.json`.

**Draft's tokens are held from the start.** When decide is admitted, the limiter books draft's tokens right behind decide's, in the same instant (`AcquireHolding` in `internal/relay/limiter.go`). The first draft redeems that hold (`AcquireHeld`): it goes at its booked turn, corrected to its actual prompt, and doesn't queue behind requests that arrived in the meantime. If decide refuses or the request fails, the hold is returned. Without the hold, the load smoke runs had 15 requests that passed the check, spent decide's tokens, and were then refused at draft at 17 to 27 s.

| Case | What happens | Status | What the person gets |
|---|---|---|---|
| The wait plus the reserve fits | **Delayed.** The request waits in the limiter, then runs normally. | `ok` | The checked answer, later |
| It doesn't fit at s512-ts-k5, but s256-ts-k5's smaller context would | **Weaker answer.** It retrieves again at s256-ts-k5 and answers from that. `degraded` is `true` in results.csv and in the trace (`degraded`, `intended_setting`, and two `policy` spans with each wait). | `ok` | A checked answer from fewer, smaller passages |
| Neither fits | **Dropped**, at once, with no 120b call made. | `rate_limited` | "The assistant is at its usage limit right now and couldn't answer in time. Please try again in about N seconds." N is the shorter of the two waits. |
| A model's daily budget is spent | **Dropped** before any model call, until a whole request's booking fits again (below). Only the request whose call gets the first daily 429 has spent anything. | `rate_limited` | The budget reply below, with the time that booking fits |

Why s256-ts-k5 is the fallback, from Table 3 (eval-steady, 20 questions each):

| Setting | Correct and cited | Wrong | Correctly refused | Refused wrongly | Tokens per answer |
|---|---|---|---|---|---|
| s512-ts-k5 (the default) | 75.0% | 0.0% | 15.0% | 10.0% | 5,896 |
| s256-ts-k5 (the fallback) | 65.0% | 5.0% | 15.0% | 15.0% | 4,250 (28% fewer) |
| s512-ts-k3 | 60.0% | 10.0% | 15.0% | 15.0% | 4,142 |

s512-ts-k3 is about as small, but it is wrong twice as often as s256-ts-k5 (10.0% vs 5.0%), so the fallback is s256-ts-k5. The cost of the fallback is 10 points of correct answers and 5 of wrong ones, against about 750 fewer tokens on decide alone. That's what lets a request through when the 120b budget is short.

**The reserve** is 3,500 ms: the p90 of the time from decide's start to the reply over the 45 answered eval-steady requests (p50 2,162 ms, p95 4,417 ms). A request with less than that left after its wait would likely time out anyway, having spent tokens.

**Where it stops short.**
- Only the first decide and the first draft are booked up front. A retry, or a second draft round after a failed check, queues like any new call and can still be refused at the deadline, after tokens are spent.
- Verify (20b) isn't checked: it has its own budget, which the load scenarios never came close to.
- The check runs after understand (20b) and retrieval, so a dropped request has spent one 20b call.
- Requests per minute aren't held. That limit (30) is far from binding at these token budgets.

## The daily budget

Groq reports no tokens-per-day remaining on successful calls: only per-minute tokens and requests per day have headers. So the first daily 429 can't be avoided, and the request that gets it has already spent whatever it sent before. From that 429 on, the limiter models what is left (`DailyFits` in `internal/relay/limiter.go`):

- **Where it starts.** It reads `Limit L, Used U` from the 429's body, Groq's wording, which the stand-in copies. ASSUMPTION: the probe never drew a real tokens-per-day 429. The wording is taken from the real per-minute request 429s it did draw (`(RPM): Limit 30, Used 30, Requested 1`). If the body has no `Used` (a requests-per-day 429, or other wording), the reply falls back to the 429's retry-after, and every call on that model is blocked until then.
- **How it refills.** Used comes down continuously at L / 86,400 tokens a second (2.31 a second for 200,000). ASSUMPTION: this is the stand-in's model; Groq doesn't say how its day refills.
- **What counts.** Every token used since the 429 is added: each call's reported usage, or its booking if it was charged and reported none. Calls booked and not yet settled count too.
- **One need for the promise.** Before understand, a request is refused with the budget reply, with no model call, until each of its models' **daily need** fits what is left. The budget reply names the time it will. The need is `daily_need` in `config/relay.json`: what a whole request is booked for, the p90 over the 20 real eval requests at the setting. On 120b at s512-ts-k5 it is **6,377 tokens**: fitBudget's decide plus draft booking (draft with every passage), rebuilt from each eval request's question, parts and retrieval at the ratios and completion sizes those requests measured. That booking averages 5,278 (max 6,714), against 3,501 actually used per request. On 20b it is 3,343 (understand plus verify). `go run ./cmd/loadtest -daily-need s512-ts-k5` measures it again, and `TestDailyNeedMatchesTheConfig` fails if the config drifts.
- **Before decide** (`fitBudget`), each request's own decide and draft estimate must fit, so no request spends decide's tokens and is then refused at draft. **A request whose estimate is larger than the need** (about one in ten) can still pass the first check at the promised time, spend an understand call (20b), and be refused here with a later time. That refusal holds every new request to its time (`GateDaily`), so the ones after it don't each spend an understand call to learn the same thing.
- **Calls already admitted** aren't refused by the model. Only the provider can refuse them.
- **The reply's time** is when that need fits, both for the request that got the 429 and for every refusal after it.
- **Why the p90 booking and not the mean used.** The second daily run (`data/runs/load/daily-v2-mean-need/`) gated on the mean actually used (3,501), while fitBudget needs the booking estimate, 1.47 times larger on average. Request 086 arrived after the promised 05:58 UTC and passed the first check. It found 3,532 tokens left against its estimate of 5,623, so it was told 06:13 instead. With the p90 booking, the promise holds for about nine requests in ten. The cost is a later promise: about 2,900 more tokens of refill (21 minutes at 200,000 a day) than the mean needed.

Why: the first daily load run (`data/runs/load/daily-v1-retry-after/`) told people the 429's retry-after. That is only when the one refused call's shortfall refills, 500 to 1,800 tokens, not a whole answer. Each time the wait ran out, the next request tried again. That run had five daily 429s in 31 minutes. Two of them (051 and 078) came at draft, after decide had spent 2,961 and 2,627 tokens, and no request was answered.

**The budget reply** (the "3pm" reply) is `replyBudgetGone` in `internal/relay/prompts.go`: "The assistant has used up today's model budget, so it can't look this up in the papers right now. It will be able to answer again in about N minutes (after HH:MM UTC)."

## Retries

| What failed | Retried? | How many times | Wait before the retry | The retry's tokens |
|---|---|---|---|---|
| 429, per-minute (RPM or TPM) | Yes | Up to `max_attempts` = 3 sends in all | **Exactly retry-after**, or the body's "try again in" if there's no header. The probe found the call works at retry-after and not before. The limiter then also holds every call to that model until then. | **Keeps its booking**: refused before any work, so nothing was charged |
| 5xx answered before any stream | Yes | Up to 3 sends | 250 ms × 2^(n−1), half fixed and half random: 125–250 ms, then 250–500 ms | **Keeps its booking** (the stand-in's 503 comes before admission) |
| An error event inside the stream | Yes | Up to 3 sends | Same backoff | Books again: the stream had started, so it was charged |
| Connection failed, or the stream ended without finishing (a dropped stream) | Yes | Up to 3 sends | Same backoff | Books again: charged |
| No first token within 4 s | Yes | Up to 3 sends | Same backoff. Nothing streamed, so little time is lost. | Books again: admitted, so charged |
| 413 (request too large) | **Never**, whatever retry-after says (#91 sent 12) | — | — |
| 429, daily (RPD or TPD) | Never; the request gets the budget reply | — | — |
| Stall (1.5 s gap) or total timeout | Never: the tokens are already spent | — | — |
| Other 4xx, or `finish_reason: length` | Never: the same request fails the same way | — | — |
| Retrieval tool error or timeout | Yes | `retrieval.max_attempts` = 2 runs | None (a run costs about 0.3 s and no tokens) |

**Keeping a booking.** A call's tokens are booked in the limiter before it is sent (`internal/relay/limiter.go`). When the provider charged nothing (a per-minute 429, or a 5xx before any stream), the booking isn't settled, refunded or booked again. The retry reuses it where it stood, so it waits only for retry-after or the backoff, never behind calls booked since (`ObserveKeep` and `Reuse`). Without this, a retry after a 429 that asked for 343 ms queued behind 10.8 s of other requests' bookings and was refused (overload smoke, request 010). If the call isn't retried (attempts used up, the deadline, the person gone), the kept booking is returned. A call that was charged (its stream had started) settles its booking as spent, and its retry books again like a new call.

**The deadline beats every retry.** If the wait before a retry would pass the request's deadline, the call isn't retried and the request fails at once: `rate_limited` for a 429, otherwise `timeout` or `error`.

**Not retries:**
- A failed check gets a redraft, at most `check_rounds` = 2. That's the check loop, not a retry, and it isn't counted in `retries`.
- Each retry counts once in the `retries` column. A retried call's tokens count in `tokens_in` and `tokens_out` when the provider reported usage. An aborted stream reports none.

**Switch:** `go run ./cmd/relay -retries=false` sends every model call and tool run once (`max_attempts` and `retrieval.max_attempts` set to 1). The load scenarios use it for the retry pair.

## When the person gives up

In the load runs, each simulated person waits a time drawn uniformly from 5 to 30 s after arrival, then leaves (`patience_s` in `config/load.json`). That range is an assumption, not a measurement. The pipeline never knows it in advance. Leaving cancels the request the way a disconnect would: the job's context is cancelled with cause `ErrGaveUp`.
- Any wait (in the limiter, a backoff, the admission queue) ends at once, and its booking is returned. Draft's hold is returned too.
- A call in flight is cut. The provider charged it (the stand-in charges an admitted call in full), so its booking stays spent. The pipeline doesn't see usage for it, so the trace records its booking as `charged_est`, marked `cut_by_give_up`.
- Nothing more is sent. Tokens already spent stay counted.
- The request ends as `timeout`, with `given_up` in the trace. The load summary counts given-up requests apart from other timeouts, with the tokens spent on them.

**Token estimates** for bookings use a prompt-token ratio (real tokens per chars/4) learned per model and step. The steps differ (smoke medians: understand 1.20, verify 0.96, decide 0.97, draft 1.03), so the split matters most for 20b. What's left is per question: Q06's prompts run up to 1.75, so a booking can still be about 40% short and draw a 429. The retry then keeps its booking and waits only for retry-after.
