package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"time"

	"the-relay/internal/groq"
)

var (
	errFatal = errors.New("request rejected as malformed or unauthorised; stopping so no more calls are wasted")
	errDaily = errors.New("daily limit reached; stopping")
)

var testOrder = []string{"t0", "t1", "t2", "t3", "t45", "t6"}

var testTitles = map[string]string{
	"t0":  "shared budgets",
	"t1":  "latency spread",
	"t2":  "is max_completion_tokens charged up front?",
	"t3":  "one request larger than the per-minute token limit",
	"t45": "requests in flight (5, then 10 at once), then requests per minute and retry-after",
	"t6":  "cached tokens",
}

// fixedCalls is the most calls each test can make. t1 depends on -latency-n.
func fixedCalls(id string, burstExtra int) int {
	switch id {
	case "t0", "t2":
		return 4
	case "t3":
		return 2
	case "t45":
		return 15 + burstExtra + 2
	case "t6":
		return 3
	}
	return 0
}

type runner struct {
	cfg          config
	c            *groq.Client
	st           *store
	pc           *pacer
	logw         *jsonlWriter
	logPath      string
	out          io.Writer
	now          func() time.Time
	sleep        func(time.Duration)
	rng          *rand.Rand
	src          []string
	latencyN     int
	includeUsage bool

	mu sync.Mutex // serialises progress output
}

func (r *runner) runTest(ctx context.Context, id string) error {
	switch id {
	case "t0":
		return r.t0(ctx)
	case "t1":
		return r.t1(ctx)
	case "t2":
		return r.t2(ctx)
	case "t3":
		return r.t3(ctx)
	case "t45":
		return r.t45(ctx)
	case "t6":
		return r.t6(ctx)
	}
	return fmt.Errorf("unknown test %q", id)
}

func projected(req groq.Request) int {
	return groq.EstimateTokens(req.Messages) + req.MaxCompletionTokens
}

func (r *runner) call(ctx context.Context, test, label string, req groq.Request) (*groq.Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ts, err := r.st.reserve(req.Model, 1, projected(req))
	if err != nil {
		return nil, err
	}
	return r.exec(ctx, ts[0], test, label, req)
}

func (r *runner) exec(ctx context.Context, t ticket, test, label string, req groq.Request) (*groq.Record, error) {
	req.Test, req.Label, req.CallNo = test, label, t.callNo
	req.IncludeUsage = r.includeUsage
	cctx, cancel := context.WithTimeout(ctx, r.cfg.timeout)
	rec := r.c.Stream(cctx, req)
	cancel()
	if err := r.logw.write(rec); err != nil {
		return rec, fmt.Errorf("write probe.jsonl: %w", err)
	}
	tokens, est := chargeOf(rec)
	if err := r.st.charge(t, tokens, est); err != nil {
		return rec, err
	}
	r.pc.observe(req.Model, rec)
	r.progress(rec)
	switch {
	case rec.DailyLimit:
		return rec, fmt.Errorf("%w (%s on %s); the full body is in daily_limit_429.jsonl", errDaily, rec.LimitKind, rec.Model)
	case fatalStatus(rec.Status):
		return rec, fmt.Errorf("%w: HTTP %d: %s", errFatal, rec.Status, groq.ErrorMessage(rec))
	case ctx.Err() != nil:
		return rec, ctx.Err()
	}
	return rec, nil
}

type timed struct {
	rec *groq.Record
	at  time.Time // runner clock when the call finished
}

// parallel reserves n calls, then releases them together.
func (r *runner) parallel(ctx context.Context, test, label string, n int, mk func() groq.Request) ([]timed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reqs := make([]groq.Request, n)
	for i := range reqs {
		reqs[i] = mk()
	}
	ts, err := r.st.reserve(reqs[0].Model, n, projected(reqs[0]))
	if err != nil {
		return nil, err
	}
	out := make([]timed, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range reqs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rec, err := r.exec(ctx, ts[i], test, label, reqs[i])
			out[i], errs[i] = timed{rec, r.now()}, err
		}(i)
	}
	close(start)
	wg.Wait()
	return out, errors.Join(errs...)
}

func chargeOf(rec *groq.Record) (int, bool) {
	if u, ok := rec.ParsedUsage(); ok {
		return u.TotalTokens, false
	}
	if rec.Status == http.StatusOK {
		return rec.PromptTokensEst + (len(rec.Content)+len(rec.Reasoning))/4, true
	}
	return 0, false
}

func fatalStatus(s int) bool {
	switch s {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

func (r *runner) progress(rec *groq.Record) {
	fc := "-"
	if rec.FirstContentMS != nil {
		fc = fmt.Sprintf("%.0fms", *rec.FirstContentMS)
	}
	tok := "-"
	if u, ok := rec.ParsedUsage(); ok {
		tok = strconv.Itoa(u.TotalTokens)
	}
	extra := ""
	if rec.Status != http.StatusOK && rec.Status != 0 {
		extra = "  " + rec.LimitKind + " " + truncate(groq.ErrorMessage(rec), 100)
	}
	if rec.TransportError != "" {
		extra += "  transport: " + truncate(rec.TransportError, 100)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.out, "#%-3d %-4s %-16s %-13s HTTP %3d  first content %-8s total %6.0fms  tokens %s%s\n",
		rec.CallNo, rec.Test, rec.Label, short(rec.Model), rec.Status, fc, rec.EndMS, tok, extra)
}

func (r *runner) wait(d time.Duration, why string) {
	if d <= 0 {
		return
	}
	if d >= 2*time.Second {
		r.mu.Lock()
		fmt.Fprintf(r.out, "     waiting %.0fs %s\n", d.Seconds(), why)
		r.mu.Unlock()
	}
	r.sleep(d)
}

func (r *runner) waitIdle(model string) {
	r.wait(r.pc.idleDelay(model, r.cfg.idle), "for "+short(model)+"'s per-minute budget to refill")
}

func (r *runner) sleepUntil(t time.Time, why string) { r.wait(t.Sub(r.now()), why) }

// t0: which budgets do the two models share? Runs first, while the counters
// are untouched.
func (r *runner) t0(ctx context.Context) error {
	big, small := r.cfg.big, r.cfg.small
	steps := []struct {
		label string
		req   groq.Request
	}{
		{"big-tiny", r.tiny(big, 64)},
		{"small-tiny", r.tiny(small, 64)},
		{"big-3k", r.realistic(big, 3000, "low", 256)},
		{"small-after", r.tiny(small, 64)}, // immediately after, no pacing
	}
	var recs []*groq.Record
	for _, s := range steps {
		rec, err := r.call(ctx, "t0", s.label, s.req)
		if err != nil {
			return err
		}
		recs = append(recs, rec)
	}
	if _, shared := analyzeT0(recs); shared != nil && *shared {
		r.pc.share(big, small)
		fmt.Fprintln(r.out, "     the models share one per-minute token budget; pacing them together from now on")
	}
	return nil
}

var latencyCells = []struct {
	size   int
	effort string
}{{700, "low"}, {700, "medium"}, {3000, "low"}, {3000, "medium"}, {4000, "low"}, {4000, "medium"}}

// t1: sequential calls at realistic sizes. The models alternate so one
// model's budget refills while the other runs. Each model's own calls are
// still strictly one after another.
func (r *runner) t1(ctx context.Context) error {
	for i := range r.latencyN {
		cell := latencyCells[i%len(latencyCells)]
		for _, m := range []string{r.cfg.big, r.cfg.small} {
			req := r.realistic(m, cell.size, cell.effort, 2048)
			r.wait(r.pc.delay(m, projected(req)), "for "+short(m)+"'s per-minute token budget")
			if _, err := r.call(ctx, "t1", fmt.Sprintf("%d.%s", cell.size, cell.effort), req); err != nil {
				return err
			}
		}
	}
	return nil
}

// t2: same-sized prompt with a small and a large max_completion_tokens, each
// sent into a full budget and followed at once by a tiny call whose headers
// show what is still counted.
func (r *runner) t2(ctx context.Context) error {
	m := r.cfg.big
	for _, v := range []struct {
		label string
		max   int
	}{{"small", 256}, {"large", 4096}} {
		r.waitIdle(m)
		// Same size and question, but a fresh tag. An identical prompt would be
		// served partly from cache, and cached tokens don't count toward limits.
		if _, err := r.call(ctx, "t2", v.label, r.askOK(m, 500, v.max)); err != nil {
			return err
		}
		if _, err := r.call(ctx, "t2", v.label+"-follow", r.tiny(m, 32)); err != nil {
			return err
		}
	}
	return nil
}

// t3: a single request bigger than the whole per-minute token budget, then a
// tiny call to see whether the rejected one spent anything. The size aims at
// -t3-tokens real tokens. chars/4 overshoots the real count, and the first
// attempt, sized by chars/4 alone, was only 7,436 real tokens: under the
// 8,000 limit. So the chars/4 size to send comes from earlier calls' usage.
func (r *runner) t3(ctx context.Context) error {
	m := r.cfg.small
	r.waitIdle(m)
	limit := r.pc.limit(m)
	if r.cfg.t3Tokens <= limit {
		return fmt.Errorf("-t3-tokens %d is not above the per-minute limit (%d), so the test would prove nothing", r.cfg.t3Tokens, limit)
	}
	hist, _ := readRecords(r.logPath)
	size, how := estimateFor(r.cfg.t3Tokens, hist)
	fmt.Fprintf(r.out, "     aiming for %d real tokens against a limit of %d: %s, so sending about %d by chars/4\n",
		r.cfg.t3Tokens, limit, how, size)
	if _, err := r.call(ctx, "t3", "oversize", r.askOK(m, size, 64)); err != nil {
		return err
	}
	_, err := r.call(ctx, "t3", "follow", r.tiny(m, 32))
	return err
}

// t45: starting from an idle minute, 5 then 10 tiny calls at once (in
// flight), then batches of 10 until a 429 (per minute). Then one call at half
// of retry-after and, if that fails, one at retry-after. max_completion_tokens
// is tiny so the per-minute token budget can't trip first.
func (r *runner) t45(ctx context.Context) error {
	m := r.cfg.small
	r.wait(r.pc.idleDelayAll(r.cfg.idle), "for an idle minute on every model")
	mk := func() groq.Request { return r.tiny(m, 32) }
	var all []timed
	for _, b := range []struct {
		label string
		n     int
	}{{"inflight5", 5}, {"inflight10", 10}} {
		res, err := r.parallel(ctx, "t45", b.label, b.n, mk)
		all = append(all, res...)
		if err != nil {
			return err
		}
	}
	for sent, batch := 0, 1; first429(all) == nil && sent < r.cfg.burstExtra; batch++ {
		n := min(10, r.cfg.burstExtra-sent)
		res, err := r.parallel(ctx, "t45", fmt.Sprintf("rpm-batch%d", batch), n, mk)
		all = append(all, res...)
		sent += n
		if err != nil {
			return err
		}
	}
	f := first429(all)
	if f == nil {
		return nil
	}
	ra, ok := groq.HeaderDuration(f.rec.Headers, "retry-after")
	if !ok {
		return nil
	}
	if ra >= 2*time.Second {
		r.sleepUntil(f.at.Add(ra/2), "until half of retry-after")
		rec, err := r.call(ctx, "t45", "retry-half", mk())
		if err != nil || rec.Status == http.StatusOK {
			return err
		}
	}
	r.sleepUntil(f.at.Add(ra), "until retry-after")
	_, err := r.call(ctx, "t45", "retry-at", mk())
	return err
}

func first429(all []timed) *timed {
	var f *timed
	for i := range all {
		t := &all[i]
		if t.rec != nil && t.rec.Status == http.StatusTooManyRequests && (f == nil || t.at.Before(f.at)) {
			f = t
		}
	}
	return f
}

// t6: the same ~3,000-token prefix twice, each into a full budget, then a
// tiny call to read what the repeat was charged.
func (r *runner) t6(ctx context.Context) error {
	m := r.cfg.big
	tag := nonce()
	for i, label := range []string{"prime", "repeat"} {
		r.waitIdle(m)
		if _, err := r.call(ctx, "t6", label, r.cachePrompt(m, tag, cacheQuestions[i])); err != nil {
			return err
		}
	}
	_, err := r.call(ctx, "t6", "follow", r.tiny(m, 32))
	return err
}
