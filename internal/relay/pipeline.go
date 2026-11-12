package relay

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"the-relay/internal/groq"
)

// Request statuses, as results.csv spells them.
const (
	StatusOK          = "ok"
	StatusRateLimited = "rate_limited"
	StatusTimeout     = "timeout"
	StatusError       = "error"
)

// ModelClient streams one chat completion. *groq.Client implements it.
type ModelClient interface {
	Stream(ctx context.Context, req groq.Request) *groq.Record
}

type Question struct {
	ID, Text string
}

// Citation is a cited chunk resolved to where it is in the papers.
type Citation struct {
	ID      string `json:"id"`
	PaperID string `json:"paper_id"`
	Page    int    `json:"page"`
	PageEnd int    `json:"page_end"`
}

// Result is everything one request produced.
type Result struct {
	RequestID, Scenario, Source, Setting string
	QuestionID, Question                 string
	Arrival                              time.Time
	// FirstTokenMS: arrival until the first token of the reply the person
	// receives. Nothing is released before the check passes, so it lands
	// after verify.
	FirstTokenMS, TotalMS float64
	// DraftFirstTokenMS: arrival until the first content token of the first
	// draft, what a reply streamed without checking would have shown. Nil
	// when no draft was made or it came from the cache (no real timing).
	DraftFirstTokenMS   *float64
	Status              string
	Retries             int               // model calls and tool runs sent again; redrafts are not retries
	TokensIn, TokensOut int               // reported usage over every model call, cache hits included
	ModelTokens         map[string][2]int // the same by model: prompt, completion
	Calls, CacheHits    int
	Reply               string
	Citations           []Citation
	Decision            string // answer or refuse, from the decide step
	Rounds              int    // draft rounds run
	Problems            [][]string
	Retrieved           []string
	Parts               []string
	PartsDropped        []string // parts understand wrote with numbers not in the question
	Unverified          bool
	DailyLimited        bool    // ended by a daily limit; a run that stops at the daily budget doesn't record it
	Degraded            bool    // answered with the policy's fallback setting (Setting says which)
	IntendedSetting     string  // the setting asked for; differs from Setting when degraded
	SendLagMS           float64 // actual send minus scheduled arrival: the load generator running late
	ReplayHits          int     // stand-in responses that replayed a recorded reply (x-standin-replay: hit)
	ReplayMisses        int     // stand-in responses with no recording (x-standin-replay: miss)
	UntrackedMS         float64 // time between recorded spans, itself recorded as untracked spans
	GivenUp             bool    // the person left before the reply (the job's context was cancelled with ErrGaveUp)
	CutTokensEst        int     // booked tokens of calls cut off mid-stream when the person left: charged, never reported
	Notes               []string
	Error               string
	Spans               []Span
}

// Pipeline answers questions. One Pipeline is shared by concurrent requests;
// the limiter and the worker slots are what they share.
type Pipeline struct {
	cfg      *Config
	setting  Setting
	source   string
	client   ModelClient
	retr     Retriever
	lim      *Limiter
	cache    *Cache
	sem      chan struct{}
	waiting  *atomic.Int64
	fallback *fallback // the limit policy's smaller retrieval setting, if any
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
}

func NewPipeline(cfg *Config, setting Setting, client ModelClient, retr Retriever) *Pipeline {
	return &Pipeline{
		cfg: cfg, setting: setting, source: cfg.Source(), client: client, retr: retr,
		lim: NewLimiter(time.Now, SleepCtx), cache: NewCache(cfg.Cache, cfg.Source()),
		sem: make(chan struct{}, cfg.MaxConcurrent), waiting: new(atomic.Int64), now: time.Now, sleep: SleepCtx,
	}
}

type fallback struct {
	setting Setting
	retr    Retriever
}

// WithFallback gives the limit policy its smaller setting (degrade.to).
func (p *Pipeline) WithFallback(s Setting, retr Retriever) *Pipeline {
	p.fallback = &fallback{s, retr}
	return p
}

// ForSetting returns a pipeline for another retrieval setting that shares
// this one's client, limiter, worker slots and cache, so settings
// interleaved in one run compete for the same budgets.
func (p *Pipeline) ForSetting(s Setting, retr Retriever) *Pipeline {
	q := *p
	q.setting, q.retr = s, retr
	return &q
}

// Setting is the pipeline's retrieval setting.
func (p *Pipeline) Setting() Setting { return p.setting }

// Limiter exposes the shared limiter (for reports and tests).
func (p *Pipeline) Limiter() *Limiter { return p.lim }

type run struct {
	p       *Pipeline
	tr      *trace
	res     *Result
	setting string // the retrieval setting in use; the fallback's when degraded

	// The limit policy's hold on draft's tokens: holdFor is set when the
	// policy admits the request, decide's first acquire books it (held), and
	// the first draft redeems it. An unused hold is returned when answer ends.
	holdFor *HoldSpec
	held    *Grant

	job context.Context // the job's context: cancelled with ErrGaveUp when the person leaves
}

// ErrGaveUp is the cause a load run cancels a request with when its
// simulated person stops waiting.
var ErrGaveUp = errors.New("the person gave up waiting")

func (rs *run) gaveUp() bool {
	return rs.job != nil && errors.Is(context.Cause(rs.job), ErrGaveUp)
}

// ReplayKeyHeader carries a stand-in call's replay key: which real call of
// which request it stands for. Sent only when the source is the stand-in.
const ReplayKeyHeader = "X-Standin-Replay-Key"

// ReplayKey names one model call of one request: question, retrieval
// setting, step, round and attempt, as the traces record them.
func ReplayKey(question, setting, step string, round, attempt int) string {
	return fmt.Sprintf("question=%s; setting=%s; step=%s; round=%d; attempt=%d", question, setting, step, round, attempt)
}

// WithRequest adds the request's index in its batch ("010") to a replay
// key. The stand-in looks replies up without it, and draws the call's
// random numbers (faults, timing) from a hash of (seed, request, step,
// round, attempt), so the same call gets the same draws in any run, in any
// order.
func WithRequest(key, index string) string { return key + "; request=" + index }

// requestIndex is the batch index at the end of a request id
// ("overload-20261111T133554-010" -> "010"), or the whole id.
func requestIndex(id string) string {
	if i := strings.LastIndexByte(id, '-'); i >= 0 {
		return id[i+1:]
	}
	return id
}

// Run answers one question that arrived at arrival. The deadline counts
// from arrival and is passed to every step.
func (p *Pipeline) Run(parent context.Context, id, scenario string, q Question, arrival time.Time) *Result {
	rs := &run{p: p, setting: p.setting.Name, job: parent, tr: &trace{id: id, arrival: arrival, now: p.now}, res: &Result{
		RequestID: id, Scenario: scenario, Source: p.source, Setting: p.setting.Name,
		QuestionID: q.ID, Question: q.Text, Arrival: arrival, IntendedSetting: p.setting.Name,
	}}
	// Arrival is the scheduled time. If the request starts late (a paused
	// process, a sleeping machine), the lag is a span of its own.
	lag := rs.tr.startAt(KindQueue, "send_lag", arrival).end(nil)
	rs.res.SendLagMS = lag.DurMS
	ctx, cancel := context.WithDeadline(parent, arrival.Add(p.cfg.Deadline()))
	defer cancel()
	if !rs.admit(ctx) {
		return rs.finish(StatusTimeout, replyTimeout, ctx.Err())
	}
	defer func() { <-p.sem }()
	if p.setting.Name == SettingNone {
		return rs.memory(ctx, q)
	}
	return rs.answer(ctx, q)
}

// memory answers with retrieval off, for grading.md's memory runs: one call
// with the question and no passages, no checks, graded on the answer alone.
func (rs *run) memory(ctx context.Context, q Question) *Result {
	if err := rs.p.lim.DailyBlocked(rs.p.cfg.Models.For(StepMemory)); err != nil {
		return rs.fail(err)
	}
	rec, err := rs.call(ctx, StepMemory, 0, memoryMessages(q.Text), false)
	if err != nil {
		return rs.fail(err)
	}
	rs.res.Decision = "memory"
	return rs.finish(StatusOK, strings.TrimSpace(rec.Content), nil)
}

func (rs *run) admit(ctx context.Context) bool {
	sp := rs.tr.start(KindQueue, "admit")
	ahead := rs.p.waiting.Add(1) - 1
	attrs := map[string]any{"waiting_ahead": ahead, "in_flight": len(rs.p.sem)}
	defer rs.p.waiting.Add(-1)
	select {
	case rs.p.sem <- struct{}{}:
		sp.end(attrs)
		return true
	case <-ctx.Done():
		attrs["gave_up"] = true
		sp.end(attrs)
		return false
	}
}

func (rs *run) answer(ctx context.Context, q Question) *Result {
	defer func() {
		if rs.held != nil {
			rs.p.lim.Release(rs.held)
			rs.held = nil
		}
	}()
	// Spend nothing on an answer that can't be finished: if a required
	// model's daily budget has no room for a whole request (its daily_need at
	// this setting, the p90 booking), say so now. understand is optional.
	seen := map[string]bool{}
	for _, s := range []string{StepDecide, StepDraft, StepVerify} {
		m := rs.p.cfg.Models.For(s)
		if seen[m] || (s == StepVerify && rs.p.cfg.OnVerifyUnavailable == "send_unverified") {
			continue
		}
		seen[m] = true
		if err := rs.p.lim.DailyFits(m, rs.dailyNeed(m)); err != nil {
			return rs.fail(err)
		}
	}
	u := rs.understand(ctx, q.Text)
	parts := u.Parts
	if len(parts) == 0 {
		parts = []string{q.Text}
	}
	rs.res.Parts = parts

	// The query is the question as asked: the offline recall check measured
	// exactly that. The understand step's search terms are kept in the trace.
	chunks, err := rs.retrieve(ctx, q.Text)
	if err != nil {
		return rs.fail(err)
	}
	if rs.p.cfg.Degrade.On() && len(chunks) > 0 {
		if chunks, err = rs.fitBudget(ctx, q.Text, parts, chunks); err != nil {
			return rs.fail(err)
		}
	}
	retrieved := map[string]Chunk{}
	for _, c := range chunks {
		retrieved[c.ID] = c
		rs.res.Retrieved = append(rs.res.Retrieved, c.ID)
	}
	if len(chunks) == 0 {
		rs.res.Decision = "refuse"
		return rs.finish(StatusOK, replyNotInPapers, nil)
	}

	rec, err := rs.call(ctx, StepDecide, 0, decideMessages(q.Text, parts, chunks), false)
	if err != nil {
		return rs.fail(err)
	}
	var dec decision
	if err := parseJSON(rec.Content, &dec); err != nil || (dec.Decision != "answer" && dec.Decision != "refuse") {
		return rs.fail(fmt.Errorf("decide step: unreadable reply (%v): %s", err, clip(rec.Content, 200)))
	}
	rs.res.Decision = dec.Decision
	if dec.Decision == "refuse" {
		return rs.finish(StatusOK, replyNotInPapers, nil)
	}
	claims, ctxChunks := validClaims(dec.Claims, retrieved, chunks)

	var prev string
	var problems []string
	for round := 1; round <= rs.p.cfg.CheckRounds; round++ {
		rs.res.Rounds = round
		rec, err := rs.call(ctx, StepDraft, round, draftMessages(q.Text, claims, ctxChunks, prev, problems), true)
		if err != nil {
			return rs.fail(err)
		}
		draft := strings.TrimSpace(rec.Content)
		if round == 1 {
			rs.res.DraftFirstTokenMS = rs.draftFirstToken(rec)
		}

		sp := rs.tr.start(KindLocal, "check")
		sp.s.Round = round
		problems = CheckDraft(draft, q.Text, retrieved)
		sp.end(map[string]any{"passed": len(problems) == 0, "problems": problems})

		if len(problems) == 0 {
			vrec, err := rs.call(ctx, StepVerify, round, verifyMessages(q.Text, rs.verifyChunks(draft, chunks, retrieved), draft), false)
			if err != nil {
				if rs.p.cfg.OnVerifyUnavailable == "send_unverified" && ctx.Err() == nil {
					rs.res.Unverified = true
					rs.res.Notes = append(rs.res.Notes, "sent without verify: "+redact(err.Error()))
					return rs.finishAnswer(draft, retrieved)
				}
				return rs.fail(err)
			}
			var v verdict
			switch err := parseJSON(vrec.Content, &v); {
			case err != nil || (v.Verdict != "pass" && v.Verdict != "fail"):
				problems = []string{"the verify step's reply could not be read, so the draft is unverified"}
			case v.Verdict == "pass":
				rs.res.Problems = append(rs.res.Problems, nil)
				return rs.finishAnswer(draft, retrieved)
			default:
				problems = v.Problems
				if len(problems) == 0 {
					problems = []string{"the verify step failed the draft without saying why"}
				}
			}
		}
		rs.res.Problems = append(rs.res.Problems, problems)
		prev = draft
	}
	return rs.finish(StatusOK, replyCannotVerify, nil)
}

// understand never fails the request: without it, the question itself is
// the only part.
func (rs *run) understand(ctx context.Context, question string) understanding {
	var u understanding
	rec, err := rs.call(ctx, StepUnderstand, 0, understandMessages(question), false)
	if err != nil {
		rs.res.Notes = append(rs.res.Notes, "understand skipped: "+redact(err.Error()))
		return u
	}
	if err := parseJSON(rec.Content, &u); err != nil {
		rs.res.Notes = append(rs.res.Notes, "understand reply unreadable: "+err.Error())
		return understanding{}
	}
	var dropped []string
	u.Parts, dropped = GuardParts(u.Parts, question)
	if len(dropped) > 0 {
		rs.res.PartsDropped = dropped
		rs.res.Notes = append(rs.res.Notes, fmt.Sprintf("understand: dropped %d part(s) holding a number the question doesn't", len(dropped)))
	}
	return u
}

func (rs *run) retrieve(ctx context.Context, query string) ([]Chunk, error) {
	return rs.retrieveWith(ctx, rs.p.retr, rs.p.setting.Name, query)
}

func (rs *run) retrieveWith(ctx context.Context, retr Retriever, setting, query string) ([]Chunk, error) {
	var lastErr error
	for attempt := 1; attempt <= rs.p.cfg.Retrieval.MaxAttempts; attempt++ {
		if attempt > 1 {
			rs.res.Retries++
		}
		sp := rs.tr.start(KindTool, "retrieve")
		sp.s.Attempt = attempt
		tctx, cancel := context.WithTimeout(ctx, rs.p.cfg.ToolTimeout())
		chunks, err := retr.Retrieve(tctx, query)
		cancel()
		attrs := map[string]any{"setting": setting, "timeout_ms": rs.p.cfg.Retrieval.TimeoutMS}
		if err != nil {
			attrs["error"] = err.Error()
			sp.end(attrs)
			if ctx.Err() != nil {
				return nil, ctx.Err() // the request's deadline, not the tool's
			}
			lastErr = err
			continue
		}
		var got []string
		ctxTokens := 0
		for _, c := range chunks {
			got = append(got, fmt.Sprintf("%s p%d-%d", c.ID, c.Page, c.PageEnd))
			ctxTokens += c.NTokens
		}
		attrs["chunks"], attrs["context_tokens"] = got, ctxTokens // context_tokens is X in docs/budget.md
		sp.end(attrs)
		return chunks, nil
	}
	return nil, lastErr
}

// draftFirstToken is the draft's first content token, from arrival: the
// successful draft call's span start plus the client's first_content_ms.
func (rs *run) draftFirstToken(rec *groq.Record) *float64 {
	if rec.FirstContentMS == nil {
		return nil
	}
	for i := len(rs.tr.spans) - 1; i >= 0; i-- {
		s := rs.tr.spans[i]
		if s.Kind != KindModel || s.Step != StepDraft {
			continue
		}
		if s.Attrs["cache_hit"] == true {
			return nil
		}
		v := s.StartMS + *rec.FirstContentMS
		return &v
	}
	return nil
}

// fitBudget is the limit policy, run before decide (docs/policy.md):
//   - delayed: if decide's wait on its model's budget, plus the reserve the
//     rest of the request needs, fits the deadline, go on (the limiter waits);
//   - weaker answer: else, at degrade.from, retrieve with degrade.to's smaller
//     context and go on with it if that fits;
//   - dropped: else refuse at once (rate_limited, "try again in ...") rather
//     than wait out the deadline;
//   - daily budget gone: the limiter says so and the request gets the budget reply.
func (rs *run) fitBudget(ctx context.Context, question string, parts []string, chunks []Chunk) ([]Chunk, error) {
	p := rs.p
	model, maxOut := p.cfg.Models.Decide, p.cfg.Steps[StepDecide].MaxCompletionTokens
	// Draft carries the same passages on the same model (120b), so the check
	// covers both calls, and draft's tokens are booked behind decide's.
	// Before decide there are no claims yet: the estimate uses every passage.
	draftToo := p.cfg.Models.For(StepDraft) == model
	draftMax := p.cfg.Steps[StepDraft].MaxCompletionTokens
	reserve := time.Duration(p.cfg.Degrade.ReserveMS) * time.Millisecond
	check := func(setting string, cs []Chunk) (time.Duration, time.Duration, error) {
		sp := rs.tr.start(KindLocal, "policy")
		decEst, est := BookingPromptEstimates(question, parts, cs)
		need := p.lim.Need(model, StepDecide, decEst, maxOut)
		needs := []int{need}
		attrs := map[string]any{"setting": setting, "need_tokens": need}
		rs.holdFor = nil
		if draftToo {
			dn := p.lim.Need(model, StepDraft, est, draftMax)
			needs = append(needs, dn)
			attrs["need_tokens"], attrs["decide_tokens"], attrs["draft_tokens"] = need+dn, need, dn
			rs.holdFor = &HoldSpec{Step: StepDraft, PromptEst: est, MaxOut: draftMax}
		}
		// The daily budget, if a daily 429 has said how much is used, must
		// hold decide and draft both: no request spends decide's tokens and
		// is then refused at draft. A refusal gates the requests after it.
		total := 0
		for _, n := range needs {
			total += n
		}
		if err := p.lim.DailyFits(model, total); err != nil {
			var d *DailyBudgetError
			if errors.As(err, &d) && d.Modelled {
				p.lim.GateDaily(model, d.Until)
				attrs["daily_left"] = math.Round(d.Left)
			}
			attrs["decision"], attrs["error"] = "daily budget spent", err.Error()
			sp.end(attrs)
			return 0, 0, err
		}
		wait, err := p.lim.Wait(model, needs...)
		left := time.Until(rs.deadline(ctx)) - reserve
		attrs["wait_ms"], attrs["left_ms"], attrs["reserve_ms"] = wait.Milliseconds(), left.Milliseconds(), p.cfg.Degrade.ReserveMS
		switch {
		case err != nil:
			attrs["decision"], attrs["error"] = "daily budget spent", err.Error()
		case wait <= left:
			attrs["decision"] = "fits"
		default:
			attrs["decision"] = "does not fit"
		}
		sp.end(attrs)
		return wait, left, err
	}
	wait, left, err := check(rs.setting, chunks)
	if err != nil {
		rs.holdFor = nil
		return nil, err
	}
	if wait <= left {
		return chunks, nil
	}
	rs.holdFor = nil
	best := wait
	if fb := p.fallback; fb != nil && rs.setting == p.cfg.Degrade.From {
		fbChunks, err := rs.retrieveWith(ctx, fb.retr, fb.setting.Name, question)
		if err == nil && len(fbChunks) > 0 {
			w, l, err := check(fb.setting.Name, fbChunks)
			if err != nil {
				rs.holdFor = nil
				return nil, err
			}
			if w <= l {
				rs.res.Degraded, rs.res.Setting, rs.setting = true, fb.setting.Name, fb.setting.Name
				rs.res.Retrieved = nil
				return fbChunks, nil
			}
			best = min(best, w)
		}
	}
	rs.holdFor = nil
	return nil, &LimitWaitError{Model: model, Reason: "tpm", Wait: best}
}

// BookingPromptEstimates are fitBudget's chars/4 prompt estimates for a
// request's decide call and its draft (with every passage: before decide
// there are no claims yet). The limiter turns them into bookings with its
// learned ratios; loadtest.MeasureDailyNeed uses the same function offline.
func BookingPromptEstimates(question string, parts []string, chunks []Chunk) (decide, draft int) {
	return groq.EstimateTokens(decideMessages(question, parts, chunks)), groq.EstimateTokens(draftMessages(question, nil, chunks, "", nil))
}

// dailyNeed is the tokens a whole request is booked for on model at the
// request's intended setting (config daily_need), or 0 if not configured.
func (rs *run) dailyNeed(model string) int {
	return rs.p.cfg.DailyNeed[model][rs.res.IntendedSetting]
}

// deadline is the request's deadline (the context always has one in Run).
func (rs *run) deadline(ctx context.Context) time.Time {
	if dl, ok := ctx.Deadline(); ok {
		return dl
	}
	return time.Now().Add(rs.p.cfg.Deadline())
}

func (rs *run) verifyChunks(draft string, all []Chunk, retrieved map[string]Chunk) []Chunk {
	if rs.p.cfg.VerifyContext == "retrieved" {
		return all
	}
	var out []Chunk
	for _, id := range Citations(draft) {
		if c, ok := retrieved[id]; ok {
			out = append(out, c)
		}
	}
	return out
}

func validClaims(cs []claim, retrieved map[string]Chunk, all []Chunk) ([]claim, []Chunk) {
	var out []claim
	used := map[string]bool{}
	for _, c := range cs {
		var ids []string
		for _, id := range c.ChunkIDs {
			id = strings.Trim(id, "[] ")
			if _, ok := retrieved[id]; ok {
				ids = append(ids, id)
				used[id] = true
			}
		}
		if len(ids) == 0 || strings.TrimSpace(c.Claim) == "" {
			continue
		}
		c.ChunkIDs = ids
		out = append(out, c)
	}
	var chunks []Chunk
	for _, c := range all {
		if used[c.ID] {
			chunks = append(chunks, c)
		}
	}
	if len(chunks) == 0 {
		chunks = all
	}
	return out, chunks
}

// ---------------------------------------------------------------- model calls

// Error classes of a model call. Retried: rate_limited (after retry-after),
// first_token_timeout, server_error, transport. Everything else is final.
const (
	classRateLimited = "rate_limited"
	classDaily       = "daily_limit"
	classTooLarge    = "too_large"
	classFirstToken  = "first_token_timeout"
	classStall       = "stall_timeout"
	classTotal       = "total_timeout"
	classDeadline    = "deadline"
	classServer      = "server_error"
	classTransport   = "transport"
	classClient      = "client_error"
	classTruncated   = "truncated"
)

// Classify names how a model call failed ("" for success), the way the
// pipeline decides what to do next. Exported for the stand-in's tests.
func Classify(rec *groq.Record) string { return classify(rec) }

// Retryable reports whether the pipeline resends a call that failed this way.
func Retryable(class string) bool { return retryable(class) }

func retryable(class string) bool {
	switch class {
	case classRateLimited, classFirstToken, classServer, classTransport:
		return true
	}
	return false
}

// CallError is a model call that failed for good.
type CallError struct {
	Step, Class string
	Status      int
	Msg         string
	Attempts    int
	RetryAfter  time.Duration // for rate limits: what the provider asked for
	Until       time.Time     // for daily limits
}

func (e *CallError) Error() string {
	return fmt.Sprintf("%s: %s (HTTP %d, %d attempt(s)): %s", e.Step, e.Class, e.Status, e.Attempts, e.Msg)
}

// chargedNothing: the provider refused the call before doing any work, so
// it charged no tokens: a per-minute 429, or a 5xx answered before any
// stream (the stand-in's 503 comes before admission). A stream that broke
// after it started was charged, and isn't one of these.
func chargedNothing(rec *groq.Record, class string) bool {
	return class == classRateLimited || (class == classServer && rec.Status >= 500)
}

func classify(rec *groq.Record) string {
	switch {
	case rec.TimedOut == "first_token":
		return classFirstToken
	case rec.TimedOut == "stall":
		return classStall
	case rec.TimedOut == "total":
		return classTotal
	case rec.TimedOut == "deadline":
		return classDeadline
	case rec.Status == 413:
		return classTooLarge
	case rec.Status == 429 && rec.DailyLimit:
		return classDaily
	case rec.Status == 429:
		return classRateLimited
	case rec.Status >= 500:
		return classServer
	case rec.Status >= 400:
		return classClient
	case rec.Status == 0 || rec.TransportError != "":
		return classTransport
	case len(rec.StreamError) > 0:
		return classServer
	case rec.FinishReason == "length":
		return classTruncated
	case rec.FinishReason != "stop":
		return classTransport // the stream ended without finishing
	}
	return ""
}

func (rs *run) call(ctx context.Context, step string, round int, msgs []groq.Message, keepDeltas bool) (*groq.Record, error) {
	p := rs.p
	sc := p.cfg.Steps[step]
	req := groq.Request{
		Model: p.cfg.Models.For(step), Messages: msgs, MaxCompletionTokens: sc.MaxCompletionTokens,
		ReasoningEffort: sc.ReasoningEffort, IncludeUsage: true, KeepDeltas: keepDeltas, Label: step,
	}
	req.FirstTokenTimeout, req.StallTimeout, req.TotalTimeout = p.cfg.CallTimeouts(step)
	key := CacheKey(req)
	if p.cache.Reads() {
		// Disk reads are work too, so they get a span of their own.
		sp := rs.tr.start(KindLocal, "cache")
		sp.s.Round = round
		rec, ok := p.cache.Get(key)
		sp.end(map[string]any{"for": step, "op": "read", "hit": ok})
		if ok {
			sp := rs.tr.start(KindModel, step)
			sp.s.Round, sp.s.Attempt = round, 1
			rs.res.CacheHits++
			rs.count(rec)
			attrs := modelAttrs(rec, req, "")
			attrs["cache_hit"], attrs["cached_from"] = true, rec.SendTime
			sp.end(attrs)
			return rec, nil
		}
	}
	est := groq.EstimateTokens(msgs)
	var kept *Grant // a booking the provider charged nothing for, kept for the retry
	for attempt := 1; ; attempt++ {
		// Send nothing for a request that is already over (the person left,
		// or the deadline passed): an Acquire with no wait wouldn't notice.
		if err := ctx.Err(); err != nil {
			if kept != nil {
				p.lim.Release(kept)
			}
			return nil, err
		}
		sp := rs.tr.start(KindLimiter, step)
		sp.s.Round, sp.s.Attempt = round, attempt
		var g *Grant
		var err error
		attrs := map[string]any{}
		switch {
		case kept != nil:
			g, err = p.lim.Reuse(ctx, kept)
			kept = nil
			attrs["kept_booking"] = true
		case step == StepDecide && attempt == 1 && rs.holdFor != nil:
			var h *Grant
			g, h, err = p.lim.AcquireHolding(ctx, req.Model, step, est, req.MaxCompletionTokens, *rs.holdFor)
			rs.holdFor, rs.held = nil, h
			if h != nil {
				attrs["hold_for"], attrs["hold_tokens"] = h.Step, h.Need
				attrs["hold_turn_in_ms"] = float64(h.ready.Sub(p.now()).Microseconds()) / 1000 // after decide's own wait
			}
		case step == StepDraft && attempt == 1 && round == 1 && rs.held != nil:
			g, err = p.lim.AcquireHeld(ctx, rs.held, est, req.MaxCompletionTokens)
			rs.held = nil
			attrs["redeemed_hold"] = true
		default:
			g, err = p.lim.Acquire(ctx, req.Model, step, est, req.MaxCompletionTokens)
		}
		la := limiterAttrs(req.Model, g, err)
		for k, v := range attrs {
			la[k] = v
		}
		sp.end(la)
		if err != nil {
			return nil, err
		}

		sp = rs.tr.start(KindModel, step)
		sp.s.Round, sp.s.Attempt = round, attempt
		if p.source == "stand-in" {
			req.Header = map[string]string{ReplayKeyHeader: WithRequest(ReplayKey(rs.res.QuestionID, rs.setting, step, round, attempt), requestIndex(rs.res.RequestID))}
		}
		rec := p.client.Stream(ctx, req)
		class := classify(rec)
		free := chargedNothing(rec, class)
		if free {
			p.lim.ObserveKeep(g, rec)
			kept = g
		} else {
			p.lim.Observe(g, rec)
		}
		rs.res.Calls++
		switch rec.Headers.Get("x-standin-replay") {
		case "hit":
			rs.res.ReplayHits++
		case "miss":
			rs.res.ReplayMisses++
		}
		rs.count(rec)
		ma := modelAttrs(rec, req, class)
		if class != "" && !free && rs.gaveUp() {
			// Cut off when the person left: the provider charged it, but no
			// usage came back. The booking stands in for it.
			rs.res.CutTokensEst += g.Need
			ma["cut_by_give_up"], ma["charged_est"] = true, g.Need
		}
		sp.end(ma)
		if class == "" {
			if p.cache.Writes() && Cacheable(rec) {
				sp := rs.tr.start(KindLocal, "cache")
				sp.s.Round = round
				attrs := map[string]any{"for": step, "op": "write"}
				if err := p.cache.Put(key, rec); err != nil {
					attrs["error"] = err.Error()
					rs.res.Notes = append(rs.res.Notes, "cache write failed: "+err.Error())
				}
				sp.end(attrs)
			}
			return rec, nil
		}

		cerr := &CallError{Step: step, Class: class, Status: rec.Status, Msg: redact(groq.ErrorMessage(rec)), Attempts: attempt}
		ra, hasRA := groq.HeaderDuration(rec.Headers, "retry-after")
		if !hasRA {
			ra = tryAgainIn(rec)
		}
		if class == classDaily {
			// When a whole answer fits again, if the 429 said how much of the
			// day is used; else its retry-after (when this one call would fit).
			// The request ends here, so its draft hold (if decide got the 429)
			// goes back first and doesn't count against its own reply's time.
			cerr.Until = p.now().Add(ra)
			if rs.held != nil {
				p.lim.Release(rs.held)
				rs.held = nil
			}
			var d *DailyBudgetError
			if errors.As(p.lim.DailyFits(req.Model, rs.dailyNeed(req.Model)), &d) && d.Modelled {
				cerr.Until = d.Until
			}
		}
		// Without a retry, a kept booking goes back: nothing was charged.
		giveBack := func() {
			if kept != nil {
				p.lim.Release(kept)
				kept = nil
			}
		}
		if !retryable(class) || attempt >= p.cfg.MaxAttempts || ctx.Err() != nil {
			giveBack()
			return rec, cerr
		}
		wait := backoff(attempt)
		if class == classRateLimited {
			wait, cerr.RetryAfter = ra, ra
		}
		if dl, ok := ctx.Deadline(); ok && p.now().Add(wait).After(dl) {
			giveBack()
			cerr.Msg += fmt.Sprintf("; not retried: waiting %v would pass the deadline", wait.Round(time.Millisecond))
			return rec, cerr
		}
		sp = rs.tr.start(KindBackoff, step)
		sp.s.Round, sp.s.Attempt = round, attempt
		err = p.sleep(ctx, wait)
		sp.end(map[string]any{"wait_ms": float64(wait.Microseconds()) / 1000, "after": class, "kept_booking": kept != nil})
		if err != nil {
			giveBack()
			return rec, err
		}
		rs.res.Retries++
	}
}

// backoff before resending after a server error, transport failure or a
// missing first token: 250 ms doubled per attempt, with half of it random.
func backoff(attempt int) time.Duration {
	base := 250 * time.Millisecond << (attempt - 1)
	return base/2 + time.Duration(rand.Int64N(int64(base/2)+1))
}

func (rs *run) count(rec *groq.Record) {
	if u, ok := rec.ParsedUsage(); ok {
		rs.res.TokensIn += u.PromptTokens
		rs.res.TokensOut += u.CompletionTokens
		if rs.res.ModelTokens == nil {
			rs.res.ModelTokens = map[string][2]int{}
		}
		t := rs.res.ModelTokens[rec.Model]
		t[0], t[1] = t[0]+u.PromptTokens, t[1]+u.CompletionTokens
		rs.res.ModelTokens[rec.Model] = t
	}
}

var orgRe = regexp.MustCompile(`org_[A-Za-z0-9]+`)

// redact hides the organization id Groq puts in error messages.
func redact(s string) string { return orgRe.ReplaceAllString(s, "org_[redacted]") }

func modelAttrs(rec *groq.Record, req groq.Request, class string) map[string]any {
	first, stall, total := req.FirstTokenTimeout, req.StallTimeout, req.TotalTimeout
	m := map[string]any{
		"model": rec.Model, "status": rec.Status, "prompt_tokens_est": rec.PromptTokensEst,
		"max_completion_tokens": req.MaxCompletionTokens, "reasoning_effort": req.ReasoningEffort,
		"timeouts_ms":   []int64{first.Milliseconds(), stall.Milliseconds(), total.Milliseconds()},
		"finish_reason": rec.FinishReason, "end_ms": rec.EndMS, "content": rec.Content,
	}
	if req.Label == StepDecide || req.Label == StepVerify {
		m["reasoning"] = rec.Reasoning // why it answered, refused or failed a draft
	}
	for k, v := range map[string]*float64{"headers_ms": rec.HeadersMS, "first_reasoning_ms": rec.FirstReasoningMS, "first_content_ms": rec.FirstContentMS} {
		if v != nil {
			m[k] = *v
		}
	}
	if class != "" {
		m["error_class"], m["error"] = class, redact(groq.ErrorMessage(rec))
	}
	if rec.TimedOut != "" {
		m["timed_out"] = rec.TimedOut
	}
	if rec.LimitKind != "" {
		m["limit_kind"] = rec.LimitKind
	}
	if u, ok := rec.ParsedUsage(); ok {
		m["prompt_tokens"], m["completion_tokens"], m["queue_time_ms"] = u.PromptTokens, u.CompletionTokens, u.QueueTime*1000
		if n, ok := u.ReasoningTokens(); ok {
			m["reasoning_tokens"] = n
		}
		if n, ok := u.CachedTokens(); ok {
			m["cached_tokens"] = n
		}
	}
	h := map[string]string{}
	for _, k := range []string{"retry-after", "x-ratelimit-limit-tokens", "x-ratelimit-remaining-tokens", "x-ratelimit-reset-tokens",
		"x-ratelimit-limit-requests", "x-ratelimit-remaining-requests", "x-ratelimit-reset-requests", "x-standin-replay"} {
		if v := rec.Headers.Get(k); v != "" {
			h[k] = v
		}
	}
	if len(h) > 0 {
		m["headers"] = h
	}
	var deltas [][2]any
	for _, d := range rec.Deltas {
		if d.Content != "" {
			deltas = append(deltas, [2]any{d.MS, d.Content})
		}
	}
	if len(deltas) > 0 {
		m["content_deltas"] = deltas // the draft as it streamed, for the sentence-gate replay
	}
	return m
}

func limiterAttrs(model string, g *Grant, err error) map[string]any {
	m := map[string]any{"model": model}
	if err != nil {
		m["refused"], m["error"] = true, err.Error()
		return m
	}
	m["need_tokens"], m["waited_ms"] = g.Need, float64(g.Waited.Microseconds())/1000
	m["prompt_est"], m["prompt_ratio"] = g.promptEst, math.Round(g.PromptRatio*1000)/1000
	if g.Reason != "" {
		m["reason"] = g.Reason
	}
	return m
}

// ------------------------------------------------------------------ the reply

func (rs *run) fail(err error) *Result {
	var daily *DailyBudgetError
	var call *CallError
	rs.res.DailyLimited = errors.As(err, &daily) || (errors.As(err, &call) && call.Class == classDaily)
	status, reply := statusFor(err, rs.p.now())
	return rs.finish(status, reply, err)
}

// statusFor maps a failure to the request's status and what the person is
// told. now times the budget reply's "in about ...".
func statusFor(err error, now time.Time) (string, string) {
	var daily *DailyBudgetError
	var wait *LimitWaitError
	var call *CallError
	var tool *ToolError
	switch {
	case errors.As(err, &daily):
		return StatusRateLimited, replyBudgetGone(humanWait(daily.Until.Sub(now)), daily.Until)
	case errors.As(err, &wait):
		return StatusRateLimited, replyBusy(humanWait(wait.Wait))
	case errors.As(err, &call):
		switch call.Class {
		case classDaily:
			return StatusRateLimited, replyBudgetGone(humanWait(call.Until.Sub(now)), call.Until)
		case classRateLimited:
			return StatusRateLimited, replyBusy(humanWait(call.RetryAfter))
		case classFirstToken, classStall, classTotal, classDeadline:
			return StatusTimeout, replyTimeout
		}
		return StatusError, replyError
	case errors.As(err, &tool):
		if tool.Timeout {
			return StatusTimeout, replyToolDown
		}
		return StatusError, replyToolDown
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return StatusTimeout, replyTimeout
	}
	return StatusError, replyError
}

// humanWait says how long a wait is, for a reply: "a few seconds",
// "about 12 seconds", "about 49 minutes", "about 3 hours".
func humanWait(d time.Duration) string {
	switch {
	case d < 2*time.Second:
		return "a few seconds"
	case d < 90*time.Second:
		return fmt.Sprintf("about %d seconds", int(d.Seconds()+0.5))
	case d < 90*time.Minute:
		if m := int(d.Minutes() + 0.5); m != 1 {
			return fmt.Sprintf("about %d minutes", m)
		}
		return "about a minute"
	}
	return fmt.Sprintf("about %d hours", int(d.Hours()+0.5))
}

func (rs *run) finishAnswer(draft string, retrieved map[string]Chunk) *Result {
	for _, id := range Citations(draft) {
		if c, ok := retrieved[id]; ok {
			rs.res.Citations = append(rs.res.Citations, Citation{ID: id, PaperID: c.PaperID, Page: c.Page, PageEnd: c.PageEnd})
		}
	}
	return rs.finish(StatusOK, draft, nil)
}

// finish releases the reply. The whole checked reply goes out at once, so
// its first token and its end are the same moment.
func (rs *run) finish(status, reply string, err error) *Result {
	if rs.gaveUp() {
		// The person left before the reply: whatever was under way, it ends
		// here as a timeout. Tokens already spent stay counted.
		rs.res.GivenUp = true
		status, reply, err = StatusTimeout, replyTimeout, fmt.Errorf("%w (while: %v)", ErrGaveUp, err)
	}
	sp := rs.tr.start(KindLocal, "reply")
	rs.res.Reply, rs.res.Status = reply, status
	if err != nil {
		rs.res.Error = redact(err.Error())
	}
	s := sp.end(map[string]any{"status": status, "reply_chars": len(reply)})
	rs.res.FirstTokenMS = s.StartMS
	rs.res.TotalMS = s.StartMS + s.DurMS
	rs.res.UntrackedMS = float64(rs.tr.untracked.Microseconds()) / 1000
	rs.res.Spans = rs.tr.spans
	return rs.res
}
