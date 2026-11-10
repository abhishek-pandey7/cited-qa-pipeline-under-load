# The Relay: checklist

Built from [brief.md](brief.md). Each item says how a reviewer would check it. "The table script" means a script, still to be written, that rebuilds every table from `results.csv`. Reviewers will effectively run their own version of it.

## 1. Pipeline

- [ ] Written in Python, C++ or Go. *Verify:* repo contents.
- [ ] At least four steps (e.g. understand → retrieve → decide → draft → check). *Verify:* a per-step trace of one request shows at least four named steps with timestamps.
- [ ] At least one tool call. *Verify:* the trace shows the call, its latency, and what happens when it times out.
- [ ] At least one branch or loop, and loops are capped. *Verify:* two traces take different paths (answerable vs. unanswerable). A question that loops stops at the cap.
- [ ] One step retrieves passages from the library. *Verify:* the trace lists chunk IDs, and each maps to a paper plus page or section.
- [ ] Papers fetched at exactly 1706.03762v7, 2410.00037v1 and 2507.07955v2. *Verify:* the fetch script uses the `vN` URLs and records each PDF's SHA-256. The PDFs are gitignored, so a reviewer re-fetches them and compares hashes.
- [ ] Every answer cites where it came from. *Verify:* each citation resolves to a chunk, and the claim can be found at that location in the PDF.
- [ ] When the papers don't say, it says so. *Verify:* unanswerable eval questions are graded `refused_correctly`.
- [ ] A draft that fails the check is never sent. *Verify:* force the checker to reject a draft. The person gets a refusal or a redraft, never the rejected text.

## 2. Real service (Groq free tier)

- [ ] Uses your own free account. The key comes from `.env` and never appears in git or the Drive folder. *Verify:* `git log -p --all | grep -i gsk_` prints nothing. Run the same grep over the submission folder.
- [ ] Model IDs are pinned in config and named in the write-up. *Verify:* config file.
- [ ] A modest probe run records how latency is spread. *Verify:* rows with `source=real` in `results.csv` and a probe row in Table 2a.
- [ ] Limits come from the docs **and** from what the service sends when you hit one. *Verify:* for each limit you hit, a saved raw 429 (status, headers, body, timestamp).
- [ ] Recovery time is measured, not just read from `retry-after`. *Verify:* the log shows the 429, the first success after it, and the gap between them.
- [ ] The daily budget is planned before spending it. *Verify:* a sheet of model calls × tokens per run against RPD and TPD. The real rows fit inside it.

## 3. Stand-in model service

- [ ] Can be slow. *Verify:* a config knob, plus a request that shows the injected delay.
- [ ] Can fail (error status and dropped connection). *Verify:* same as above.
- [ ] Can succeed slowly. The brief lists this separately from failing. *Verify:* rows with `ok` status and a long `total_ms`.
- [ ] Refuses at a limit the way Groq does: 429, `retry-after`, `x-ratelimit-*` headers. *Verify:* its 429 and a saved real 429, side by side.
- [ ] Gets slower under load. *Verify:* a concurrency sweep shows p50 rising.
- [ ] Streams its reply in pieces. *Verify:* `first_token_ms` < `total_ms`, and the gap grows with output length.
- [ ] Calibrated from real measurements. *Verify:* each stand-in parameter cites a real measurement. The same low-rate scenario run on both services gives matching TTFT and total-time distributions (two rows in Table 2a).
- [ ] The write-up says where it is least like Groq. *Verify:* heading 2.

## 4. Runs and evaluation

- [ ] All five Table 2a scenarios run: steady, burst, sustained overload, per-minute limit halved, daily budget exhausted. Five satisfies the "at least three" in the brief. *Verify:* `scenario` values in `results.csv`.
- [ ] The load generator is open-loop: arrivals follow a schedule, not completions. *Verify:* under overload, the offered rate in Table 2a matches the plan instead of falling to match throughput.
- [ ] Each scenario has enough requests for the percentiles quoted. With fewer than about 100, p99 is just the maximum. *Verify:* the `Requests sent` column.
- [ ] Each run is labelled real or stand-in. *Verify:* the `source` column. Any scenario that mixes the two says so.
- [ ] At least 15 self-written questions, some the papers don't answer and some that can't be answered from memory. *Verify:* a questions file with the expected answer and location, or "not in papers".
- [ ] The grading rule is written before grading. *Verify:* rubric file. Spot-check a few grades against it.
- [ ] At least three retrieval settings, varying piece size, pieces fetched and re-ranking, all on the same question set. *Verify:* `retrieval_setting` has three or more values with the same questions under each.

## 5. `results.csv`

- [ ] One file, one row per request, required columns spelled and ordered as in the brief. Any extra columns go after them. *Verify:* header check.
- [ ] `status` and `answer_grade` use only the allowed values. Blank `answer_grade` for ungraded rows is documented. *Verify:* value counts.
- [ ] `start_time` is the arrival time, in ISO 8601 with milliseconds and a timezone (or epoch ms). *Verify:* the format check passes, and duration and offered rate recompute.
- [ ] Every table cell recomputes from the file. *Verify:* the table script's output diffs clean against the write-up.
- [ ] The percentile method is stated (e.g. nearest-rank). *Verify:* a reviewer's recompute matches to the millisecond.
- [ ] Times are in ms, percentages have one decimal, and every unmeasured cell says "not measured". *Verify:* read the tables.

## 6. Write-up (2 pages max)

Heading order: 1 to 5, then **Retrieval: quality versus cost**, **How this library will mislead a naive retriever**, then 6 to 8, **Your feedback on Vaani**, **How I worked with the assistant**. The brief doesn't fix where the Vaani heading goes. After heading 8 and before the final section is the safe reading.

- [ ] Fits in 2 pages with all four tables. *Verify:* page count of the exported PDF.
- [ ] Defines "fast" with a number. *Verify:* heading 1 or 3.
- [ ] Names every goal given up for another and points to the measurement. *Verify:* each tradeoff cites a table row.
- [ ] **1.** The design, and the one decision that shaped it most. *Verify:* read.
- [ ] **2.** Limits and how they were found. The stand-in's behaviour, its calibration, and its biggest gap. *Verify:* consistent with Table 1 and section 3 above.
- [ ] **3.** TTFT and total time at p50 and a named tail percentile, with n. Failures and given-up requests per scenario, real vs. stand-in. Quality on 15+ questions, tokens per answer, and one number you couldn't have guessed. *Verify:* every number is in a table.
- [ ] **4.** One slow request split into waiting, working and retrying, saying whether the delay came before or after the first token, with evidence. *Verify:* its `request_id` is in `results.csv` and the parts add up to its `total_ms`.
- [ ] **5.** Behaviour at the per-minute and per-day limits: who is delayed, who is dropped, who gets a weaker answer, and why. *Verify:* consistent with the halved-limit and budget-exhausted rows.
- [ ] **Retrieval.** Three or more settings with quality, tokens and TTFT for each. The chosen setting and why. What retrieval does near the limit. *Verify:* Table 3.
- [ ] **Naive retriever.** Three failure modes, each with an example question. *Verify:* run each question through a naive setting and watch it fail.
- [ ] **6.** Retry policy, plus one case where retrying made things worse. *Verify:* request IDs where retries raised `total_ms` or tokens, or set off more 429s.
- [ ] **7.** The reply a waiting person gets at 3pm once the daily budget is gone. *Verify:* the exact text appears in the budget-exhausted run.
- [ ] **8.** Least certain assumption and what breaks if it's wrong. Two things deliberately not built. One new thing, explained in your own words. *Verify:* read.
- [ ] **Vaani.** What stood out, what confused you, one change. *Verify:* read.
- [ ] **How I worked.** The raw conversation history, three prompts that mattered and why, one mistake you caught and how, one overrule, and what is distinctly yours. *Verify:* the history is an unedited export.

## 7. Submission

- [ ] Submitted by Fri 13 Nov 2026, 18:01 IST.
- [ ] The Drive folder holds the write-up, code, `results.csv` and conversation history, and is set to "Anyone with the link can view". *Verify:* open the link in a private window.
- [ ] Submitted with the same email you applied with.

---

## Table figures `results.csv` can't produce

### Not computable at all

| Figure | Why | Workaround |
|---|---|---|
| Table 1, all seven rows | Limits come from docs, headers and 429 bodies, not from per-request rows. Groq's headers only report **RPD** (`x-ratelimit-*-requests`) and **TPM** (`x-ratelimit-*-tokens`). RPM and TPD come only from the docs or console, or from hitting them. Groq documents no in-flight limit, and on the free tier RPM cuts in before you could find one. Limits also differ by model, and the table has one value column. | Keep a probe log with raw headers and bodies, and cite it under "How you found it". One value per model, or name the model. |
| 2b Peak queue length | No column. Overlapping `start_time` to `start_time + total_ms` gives how many requests were in the system, but not how many of them were waiting rather than being served. | Extra column `queue_depth_at_arrival`. Peak = max. |
| 2b Cost per 1,000 answers | No price column, and the free tier costs $0. There's no model column either, so a pipeline that uses two models can't be priced from a single `tokens_in`/`tokens_out` pair. | Price at Groq's paid rate for each model and state the constant. Add `model` or per-model token columns. |
| 3 "Correct and **cited**" % | `answer_grade` has `correct` but says nothing about citations. | Define `correct` as right **and** cited to the right place, with anything else graded `wrong`. Or add a `cited` column. |

### Computable only once you pick a convention the brief leaves open

| Figure | Open question |
|---|---|
| 2b row totals | There is no Error % column, so `status=error` rows have nowhere to go and rows can't sum to 100%. This is the same problem as Table 3's missing `refused_wrongly`. |
| 2b Timed out or given up % | Computable if give-ups are logged as `timeout`, but heading 3 asks for given-up requests on their own, and the file can't separate them. |
| 2b Rate-limited % | Final status only. A request that got a 429, retried and succeeded is `ok`, so how often you actually hit the limit can't be recovered. Your own limiter turning a request away and Groq's 429 look the same. |
| 2a Offered rate, Duration (s) | Both depend on `start_time` being the scheduled arrival time, not the dispatch time. Duration could mean first arrival to last arrival, or to last completion. It's also given in seconds, while the brief says "use milliseconds for time". |
| 2a and 3 percentiles | Which rows count: `ok` only, or all? Failures have no `first_token_ms` (blank or 0?). Which percentile method? With 15 questions, p95 is roughly the maximum. Whose first token: the model's, or the first token the person sees after the check? |
| 2b and 3 Tokens per answer | Is the denominator `ok` rows only? Do tokens from failed attempts and retries count? A stream you abort returns no usage, so its tokens are estimates. Groq says cached tokens don't count toward its limits, but they still show in usage. |
| 2b Retries per request | Model-call retries across all steps, or whole-pipeline retries? Do tool retries count? |
| 3 Questions asked | Countable as rows, but with no `question_id` you can't show the same questions were used under each setting, and grades can't be checked against the question file. |
| 3 Setting parameters | `retrieval_setting` is a single string. Encode the parameters in it, e.g. `c512-k5-rr`. |
| `answer_grade` on load-test rows | Stand-in output isn't a real answer and failed requests have no answer, but the allowed values include no blank. |
| 2a Real or stand-in | Undefined for a scenario that falls back from real to stand-in partway through. |

Required by headings but absent from the file: the waiting/working/retrying split (heading 4) needs per-step timing, and "who gets a weaker answer" (heading 5) needs a `degraded` flag. The probe's latency spread (heading 2) has no table at all. Add it as a Table 2a row.

---

## Goals that conflict

The four the company wants are fast, good, cheap and nobody turned away. "Never send a wrong or embarrassing answer" sits above them as a hard rule.

| Pair | How they collide | Where it shows |
|---|---|---|
| Fast ↔ good | More pieces, re-ranking, a bigger model, the check step and extra loop passes all add latency. | Table 3 |
| Fast ↔ cheap | Hedged or duplicate requests and eager retries cut tail latency but burn tokens. A paid tier removes queueing but costs money. (A smaller model and fewer pieces help both, so this isn't universal.) | 2b cost vs. 2a p99 |
| Fast ↔ nobody turned away | Under a burst, admitting everyone means queueing behind a fixed RPM, so everyone is slow. Shedding load keeps admitted requests fast. | 2a burst and overload vs. 2b queue and success |
| Good ↔ cheap | Every quality lever costs tokens: context size, the checker pass, a bigger model. | Table 3 tokens |
| Good ↔ nobody turned away | Serving everyone near the limit means cheaper paths: a smaller model, fewer pieces, no re-ranking. Bigger retrieval also uses up TPM, so fewer requests fit per minute. | Heading 5 |
| Cheap ↔ nobody turned away | The free tier caps throughput. Serving every request at peak means paying, and retrying instead of refusing spends daily budget. | Daily-budget row |
| Never wrong ↔ fast | Checking before sending means the draft can't be streamed, so the first token the person sees lands after the check. Streaming unchecked text risks having to take it back. | 2a TTFT ≈ total |
| Never wrong ↔ nobody turned away | When the budget is gone or the checker can't run, the only safe reply is a non-answer. | Heading 7 |
| Never wrong ↔ good (helpful) | A stricter refusal threshold means fewer wrong answers and more wrongful refusals. Table 3 has no `refused_wrongly` column, so over-refusing looks free. | Table 3 |
| Never wrong ↔ cheap | The checker call, plus a redraft loop when it rejects, costs tokens and TPM. | Tokens per answer |
| Fast median ↔ fair tail | Prioritising short requests improves p50 and throughput but pushes many-step and looping requests into the tail or out entirely. | Heading 5: who is delayed or dropped |

### Brief requirements that pull against each other

| Pair | Conflict |
|---|---|
| Real measurements ↔ one daily budget | The probe, at least 15 questions × at least 3 settings × several model calls each, hitting every limit, and day-to-day development all draw on one daily limit, and running it out is itself a scenario. A real budget-exhausted run ends real testing for that day. |
| Calibrate from real ↔ real can't take load | "Slower under load" can't be observed on the free tier, so that part of the stand-in is extrapolated, not calibrated. |
| Everything computable from `results.csv` ↔ Table 1 and heading 4 | Neither fits a one-row-per-request file. |
| Give up early ↔ slow calls that succeed | A short timeout throws away tokens already spent and adds retries. A long timeout finishes work for people who have already left. Cancelling on give-up needs a give-up signal, and `status` has none. |
| 2 pages ↔ 11 headings and 4 tables | Tables 2a and 2b have at least five rows each, and Table 3 at least three. The tables alone may take most of a page. |
