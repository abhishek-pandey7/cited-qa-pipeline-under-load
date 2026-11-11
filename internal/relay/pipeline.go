package relay

import (
	"context"
	"errors"
	"fmt"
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
	Retries             int // model calls and tool runs sent again; redrafts are not retries
	TokensIn, TokensOut int // reported usage over every model call, cache hits included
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
	SendLagMS           float64 // actual send minus scheduled arrival: the load generator running late
	ReplayHits          int     // stand-in responses that replayed a recorded reply (x-standin-replay: hit)
	ReplayMisses        int     // stand-in responses with no recording (x-standin-replay: miss)
	UntrackedMS         float64 // time between recorded spans, itself recorded as untracked spans
	Notes               []string
	Error               string
	Spans               []Span
}

// Pipeline answers questions. One Pipeline is shared by concurrent requests;
// the limiter and the worker slots are what they share.
type Pipeline struct {
	cfg     *Config
	setting Setting
	source  string
	client  ModelClient
	retr    Retriever
	lim     *Limiter
	cache   *Cache
	sem     chan struct{}
	waiting *atomic.Int64
	now     func() time.Time
	sleep   func(context.Context, time.Duration) error
}

func NewPipeline(cfg *Config, setting Setting, client ModelClient, retr Retriever) *Pipeline {
	return &Pipeline{
		cfg: cfg, setting: setting, source: cfg.Source(), client: client, retr: retr,
		lim: NewLimiter(time.Now, SleepCtx), cache: NewCache(cfg.Cache, cfg.Source()),
		sem: make(chan struct{}, cfg.MaxConcurrent), waiting: new(atomic.Int64), now: time.Now, sleep: SleepCtx,
	}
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
	p   *Pipeline
	tr  *trace
	res *Result
}

// Run answers one question that arrived at arrival. The deadline counts
// from arrival and is passed to every step.
func (p *Pipeline) Run(parent context.Context, id, scenario string, q Question, arrival time.Time) *Result {
	rs := &run{p: p, tr: &trace{id: id, arrival: arrival, now: p.now}, res: &Result{
		RequestID: id, Scenario: scenario, Source: p.source, Setting: p.setting.Name,
		QuestionID: q.ID, Question: q.Text, Arrival: arrival,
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
	// Spend nothing on an answer that can't be finished: if a required
	// model's daily budget is gone, say so now. understand is optional.
	for _, s := range []string{StepDecide, StepDraft, StepVerify} {
		if s == StepVerify && rs.p.cfg.OnVerifyUnavailable == "send_unverified" {
			continue
		}
		if err := rs.p.lim.DailyBlocked(rs.p.cfg.Models.For(s)); err != nil {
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
	var lastErr error
	for attempt := 1; attempt <= rs.p.cfg.Retrieval.MaxAttempts; attempt++ {
		if attempt > 1 {
			rs.res.Retries++
		}
		sp := rs.tr.start(KindTool, "retrieve")
		sp.s.Attempt = attempt
		tctx, cancel := context.WithTimeout(ctx, rs.p.cfg.ToolTimeout())
		chunks, err := rs.p.retr.Retrieve(tctx, query)
		cancel()
		attrs := map[string]any{"setting": rs.p.setting.Name, "timeout_ms": rs.p.cfg.Retrieval.TimeoutMS}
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
	for attempt := 1; ; attempt++ {
		sp := rs.tr.start(KindLimiter, step)
		sp.s.Round, sp.s.Attempt = round, attempt
		g, err := p.lim.Acquire(ctx, req.Model, step, est, req.MaxCompletionTokens)
		sp.end(limiterAttrs(req.Model, g, err))
		if err != nil {
			return nil, err
		}

		sp = rs.tr.start(KindModel, step)
		sp.s.Round, sp.s.Attempt = round, attempt
		rec := p.client.Stream(ctx, req)
		p.lim.Observe(g, rec)
		rs.res.Calls++
		switch rec.Headers.Get("x-standin-replay") {
		case "hit":
			rs.res.ReplayHits++
		case "miss":
			rs.res.ReplayMisses++
		}
		rs.count(rec)
		class := classify(rec)
		sp.end(modelAttrs(rec, req, class))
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
			cerr.Until = p.now().Add(ra)
		}
		if !retryable(class) || attempt >= p.cfg.MaxAttempts {
			return rec, cerr
		}
		wait := backoff(attempt)
		if class == classRateLimited {
			wait, cerr.RetryAfter = ra, ra
		}
		if dl, ok := ctx.Deadline(); ok && p.now().Add(wait).After(dl) {
			cerr.Msg += fmt.Sprintf("; not retried: waiting %v would pass the deadline", wait.Round(time.Millisecond))
			return rec, cerr
		}
		sp = rs.tr.start(KindBackoff, step)
		sp.s.Round, sp.s.Attempt = round, attempt
		err = p.sleep(ctx, wait)
		sp.end(map[string]any{"wait_ms": float64(wait.Microseconds()) / 1000, "after": class})
		if err != nil {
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
	status, reply := statusFor(err)
	return rs.finish(status, reply, err)
}

// statusFor maps a failure to the request's status and what the person is told.
func statusFor(err error) (string, string) {
	var daily *DailyBudgetError
	var wait *LimitWaitError
	var call *CallError
	var tool *ToolError
	switch {
	case errors.As(err, &daily):
		return StatusRateLimited, replyBudgetGone(daily.Until.UTC().Format("15:04 UTC"))
	case errors.As(err, &wait):
		return StatusRateLimited, replyBusy(humanWait(wait.Wait))
	case errors.As(err, &call):
		switch call.Class {
		case classDaily:
			return StatusRateLimited, replyBudgetGone(call.Until.UTC().Format("15:04 UTC"))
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

func humanWait(d time.Duration) string {
	switch {
	case d < 2*time.Second:
		return "a few seconds"
	case d < 90*time.Second:
		return fmt.Sprintf("%d seconds", int(d.Seconds()+0.5))
	}
	return fmt.Sprintf("%d minutes", int(d.Minutes()+0.5))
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
