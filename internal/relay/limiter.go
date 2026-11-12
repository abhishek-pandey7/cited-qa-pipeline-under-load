package relay

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"the-relay/internal/groq"
)

// Limiter paces model calls using only what the provider's responses say:
//   - per-minute tokens from x-ratelimit-limit-tokens and -remaining-tokens,
//     as a bucket that refills at limit/60 per second;
//   - the daily request budget from x-ratelimit-remaining-requests and
//     -reset-requests, and daily 429s (TPD has no header);
//   - after a tokens-per-day 429 whose body says "Limit L, Used U", the daily
//     tokens left: U refilled continuously at L/86,400 a second, plus every
//     token used since (DailyFits; docs/policy.md);
//   - retry-after on a 429;
//   - the per-minute request limit, which no header carries, from the
//     "(RPM): Limit N" text of a 429 body.
//
// A model it has not heard from yet is not paced. Each model has its own
// budget (the probe found 120b and 20b separate). A 413 changes nothing: it
// says the request can never fit, not that the budget is short.
type Limiter struct {
	mu     sync.Mutex
	now    func() time.Time
	sleep  func(context.Context, time.Duration) error
	models map[string]*budget
}

type budget struct {
	tokLimit    int
	level       float64 // tokens available at levelAt; negative while calls wait for it
	levelAt     time.Time
	outstanding float64 // tokens granted to calls whose response hasn't been observed

	rpm   int         // learned from a 429 body; 0 = unknown
	sends []time.Time // granted send times inside the last minute, sorted; may be in the future

	blockedUntil time.Time // retry-after
	dailyUntil   time.Time // a daily 429's retry-after or reset (RPD, or a TPD body without Used): blocks every call
	dailyKind    string

	// The daily token budget, modelled once a TPD 429 has said how much is
	// used (0: not known; Groq reports no tokens-per-day remaining on
	// successful calls). dayGate is a refusal before decide: new requests
	// are refused until then. Neither blocks a call already admitted.
	dayLimit int
	dayUsed  float64 // at dayAt
	dayAt    time.Time
	dayGate  time.Time
	dayRetry time.Time // the TPD 429's retry-after: the gate for a need of 0 (no mean configured)

	ratio     float64            // real prompt tokens per chars/4 estimate, all steps; 0 = not seen yet
	stepRatio map[string]float64 // the same per step: steps' prompts differ in shape (JSON, passages)
	outMean   map[string]float64 // completion tokens per step, learned
}

// Grant is one admitted call.
type Grant struct {
	Model, Step string
	Need        int           // tokens the call is expected to use
	Waited      time.Duration // time spent waiting in Acquire
	Reason      string        // what it waited for: retry-after, tpm, rpm, or ""
	promptEst   int
	take        float64
	slot        time.Time
	hasSlot     bool
	held        bool      // a hold: tokens booked for a later call, not yet sent
	PromptRatio float64   // the real/estimate prompt ratio Need used
	ready       time.Time // a hold's turn: when the debt through its tokens is repaid
}

// DailyBudgetError: the model's daily budget is spent until Until. With a
// modelled budget, Need is the tokens asked for and Left what was left.
type DailyBudgetError struct {
	Model, Kind string
	Until       time.Time
	Need        int
	Left        float64
	Modelled    bool
}

func (e *DailyBudgetError) Error() string {
	s := fmt.Sprintf("%s daily budget (%s) spent until %s", e.Model, e.Kind, e.Until.UTC().Format(time.RFC3339))
	if e.Modelled {
		s += fmt.Sprintf(": %d tokens needed, about %.0f left", e.Need, e.Left)
	}
	return s
}

// LimitWaitError: the call could only go after the request's deadline, so
// it was not queued at all.
type LimitWaitError struct {
	Model, Reason string
	Wait          time.Duration
}

func (e *LimitWaitError) Error() string {
	return fmt.Sprintf("%s: next slot under the %s limit is in %v, after the deadline", e.Model, e.Reason, e.Wait.Round(time.Millisecond))
}

func NewLimiter(now func() time.Time, sleep func(context.Context, time.Duration) error) *Limiter {
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = SleepCtx
	}
	return &Limiter{now: now, sleep: sleep, models: map[string]*budget{}}
}

// SleepCtx sleeps for d or until ctx is done.
func SleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Limiter) budgetLocked(model string) *budget {
	b, ok := l.models[model]
	if !ok {
		b = &budget{outMean: map[string]float64{}, stepRatio: map[string]float64{}}
		l.models[model] = b
	}
	return b
}

func (b *budget) rate() float64 { return float64(b.tokLimit) / 60 }

func (b *budget) promptRatio(step string) float64 {
	if r := b.stepRatio[step]; r > 0 {
		return r
	}
	if b.ratio > 0 {
		return b.ratio
	}
	return 1
}

func (b *budget) refill(now time.Time) {
	if b.tokLimit <= 0 {
		return
	}
	if !b.levelAt.IsZero() && now.After(b.levelAt) {
		b.level = min(b.level+b.rate()*now.Sub(b.levelAt).Seconds(), float64(b.tokLimit))
	}
	b.levelAt = now
}

// need estimates a call's tokens: its prompt at the step's learned
// real/estimate ratio (the model's over all steps until the step has a usage
// report, and 1 before any), plus the step's learned completion size
// (max_completion_tokens until seen).
func (b *budget) need(step string, promptEst, maxOut int) int {
	ratio := b.promptRatio(step)
	out, ok := b.outMean[step]
	if !ok {
		out = float64(maxOut)
	}
	return int(math.Ceil(ratio*float64(promptEst) + out))
}

// Acquire waits until the model's budgets admit a call, or fails at once if
// the daily budget is spent or the wait would pass ctx's deadline.
func (l *Limiter) Acquire(ctx context.Context, model, step string, promptEst, maxOut int) (*Grant, error) {
	g, _, err := l.acquire(ctx, model, step, promptEst, maxOut, nil)
	return g, err
}

// HoldSpec describes a later call of the same request whose tokens are booked
// together with this one.
type HoldSpec struct {
	Step              string
	PromptEst, MaxOut int
}

// AcquireHolding is Acquire, plus a hold for a later call on the same model:
// its tokens are booked right behind this call's, in the same instant, so
// calls that arrive in between queue behind both. It fails at once if the
// held call's turn would come after the deadline. The hold is redeemed with
// AcquireHeld, or returned with Release; it is nil while the model's
// per-minute token limit is unknown.
func (l *Limiter) AcquireHolding(ctx context.Context, model, step string, promptEst, maxOut int, hs HoldSpec) (*Grant, *Grant, error) {
	return l.acquire(ctx, model, step, promptEst, maxOut, &hs)
}

func (l *Limiter) acquire(ctx context.Context, model, step string, promptEst, maxOut int, hs *HoldSpec) (*Grant, *Grant, error) {
	l.mu.Lock()
	b := l.budgetLocked(model)
	now := l.now()
	if now.Before(b.dailyUntil) {
		l.mu.Unlock()
		return nil, nil, &DailyBudgetError{Model: model, Kind: b.dailyKind, Until: b.dailyUntil}
	}
	g := &Grant{Model: model, Step: step, promptEst: promptEst, Need: b.need(step, promptEst, maxOut), PromptRatio: b.promptRatio(step)}
	var wait time.Duration
	if d := b.blockedUntil.Sub(now); d > wait {
		wait, g.Reason = d, "retry-after"
	}
	if b.tokLimit > 0 {
		b.refill(now)
		if d := b.debitLocked(g); d > wait {
			wait, g.Reason = d, "tpm"
		}
	}
	wait = b.bookSlotLocked(now, wait, g)
	var h *Grant
	last, lastReason := wait, g.Reason
	if hs != nil && b.tokLimit > 0 {
		h = &Grant{Model: model, Step: hs.Step, promptEst: hs.PromptEst, Need: b.need(hs.Step, hs.PromptEst, hs.MaxOut), held: true,
			PromptRatio: b.promptRatio(hs.Step)}
		h.ready = now.Add(max(wait, b.debitLocked(h)))
		if d := h.ready.Sub(now); d > last {
			last, lastReason = d, "tpm"
		}
	}
	if dl, ok := ctx.Deadline(); ok && now.Add(last).After(dl) {
		l.refundLocked(b, g)
		if h != nil {
			l.refundLocked(b, h)
		}
		l.mu.Unlock()
		return nil, nil, &LimitWaitError{Model: model, Reason: lastReason, Wait: last}
	}
	l.mu.Unlock()

	if err := l.sleepFor(ctx, b, wait, g, h); err != nil {
		return nil, nil, err
	}
	return g, h, nil
}

// AcquireHeld redeems a hold for the call it was made for. Its tokens were
// booked when the hold was made, so it waits only for the hold's turn (and
// any retry-after or per-minute request slot), not behind calls booked
// since. The booking is corrected to the call's estimate now: a smaller one
// gives tokens back, a larger one waits for the extra. On any error the hold
// is returned.
func (l *Limiter) AcquireHeld(ctx context.Context, h *Grant, promptEst, maxOut int) (*Grant, error) {
	l.mu.Lock()
	b := l.budgetLocked(h.Model)
	now := l.now()
	if now.Before(b.dailyUntil) {
		l.refundLocked(b, h)
		l.mu.Unlock()
		return nil, &DailyBudgetError{Model: h.Model, Kind: b.dailyKind, Until: b.dailyUntil}
	}
	h.held, h.promptEst = false, promptEst
	h.Need, h.PromptRatio = b.need(h.Step, promptEst, maxOut), b.promptRatio(h.Step)
	var wait time.Duration
	if d := h.ready.Sub(now); d > 0 {
		wait, h.Reason = d, "tpm"
	}
	if b.tokLimit > 0 {
		b.refill(now)
		extra := float64(min(h.Need, b.tokLimit)) - h.take
		b.level -= extra
		b.outstanding += extra
		h.take += extra
		if extra > 0 {
			wait += time.Duration(extra / b.rate() * float64(time.Second))
			h.Reason = "tpm"
		}
	}
	if d := b.blockedUntil.Sub(now); d > wait {
		wait, h.Reason = d, "retry-after"
	}
	wait = b.bookSlotLocked(now, wait, h)
	if dl, ok := ctx.Deadline(); ok && now.Add(wait).After(dl) {
		l.refundLocked(b, h)
		l.mu.Unlock()
		return nil, &LimitWaitError{Model: h.Model, Reason: h.Reason, Wait: wait}
	}
	l.mu.Unlock()

	if err := l.sleepFor(ctx, b, wait, h, nil); err != nil {
		return nil, err
	}
	return h, nil
}

// debitLocked takes g's tokens from the bucket and returns how long until
// the debt through them is repaid. A call bigger than the whole bucket waits
// for a full bucket, not forever; the provider then decides (a 413 if it can
// never fit).
func (b *budget) debitLocked(g *Grant) time.Duration {
	g.take = float64(min(g.Need, b.tokLimit))
	b.level -= g.take
	b.outstanding += g.take
	if b.level < 0 {
		return time.Duration(-b.level / b.rate() * float64(time.Second))
	}
	return 0
}

// bookSlotLocked books g's send in the per-minute request window, if that
// limit is known, and returns the wait including it.
func (b *budget) bookSlotLocked(now time.Time, wait time.Duration, g *Grant) time.Duration {
	if b.rpm <= 0 {
		return wait
	}
	cut := now.Add(-time.Minute)
	b.sends = slices.DeleteFunc(b.sends, func(t time.Time) bool { return !t.After(cut) })
	slot := now.Add(wait)
	if n := len(b.sends); n >= b.rpm {
		if earliest := b.sends[n-b.rpm].Add(time.Minute); earliest.After(slot) {
			slot = earliest
			wait, g.Reason = slot.Sub(now), "rpm"
		}
	}
	i, _ := slices.BinarySearchFunc(b.sends, slot, func(a, t time.Time) int { return a.Compare(t) })
	b.sends = slices.Insert(b.sends, i, slot)
	g.slot, g.hasSlot = slot, true
	return wait
}

// sleepFor waits, and on cancellation returns g's booking (and the hold's).
func (l *Limiter) sleepFor(ctx context.Context, b *budget, wait time.Duration, g, h *Grant) error {
	if wait > 0 {
		if err := l.sleep(ctx, wait); err != nil {
			l.mu.Lock()
			l.refundLocked(b, g)
			if h != nil {
				l.refundLocked(b, h)
			}
			l.mu.Unlock()
			return err
		}
	}
	g.Waited = wait
	return nil
}

func (l *Limiter) refundLocked(b *budget, g *Grant) {
	if g.take > 0 {
		b.refill(l.now())
		b.level = min(b.level+g.take, float64(b.tokLimit))
		b.outstanding -= g.take
		g.take = 0
	}
	if g.hasSlot {
		if i := slices.IndexFunc(b.sends, g.slot.Equal); i >= 0 {
			b.sends = slices.Delete(b.sends, i, i+1)
		}
		g.hasSlot = false
	}
}

var (
	limitInBodyRe = regexp.MustCompile(`\((?:RPM|RPD|TPM|TPD)\):\s*Limit\s+(\d+)`)
	// A tokens-per-day 429's "(TPD): Limit L, Used U", which the stand-in
	// copies. ASSUMPTION: the probe never drew a real TPD 429; the wording is
	// taken from the real per-minute request 429s it did draw ("(RPM): Limit
	// L, Used U, Requested R"). Other wording falls back to retry-after.
	dayUsedRe  = regexp.MustCompile(`\(TPD\):\s*Limit\s+(\d+),\s*Used\s+(\d+)`)
	tryAgainRe = regexp.MustCompile(`(?i)try again in\s+([0-9hms.]+?)\.?(?:\s|"|$)`)
)

// Observe updates the model's budgets from a call's response.
func (l *Limiter) Observe(g *Grant, rec *groq.Record) { l.observe(g, rec, false) }

// ObserveKeep learns from a response the provider charged nothing for (a
// per-minute 429, or a 5xx before any stream) without settling the call's
// booking: its tokens stay booked where they were, for the retry to reuse
// with Reuse. If there is no retry, Release returns them.
func (l *Limiter) ObserveKeep(g *Grant, rec *groq.Record) { l.observe(g, rec, true) }

// Reuse readies a kept booking for its retry. The tokens stay booked where
// they were, so the retry waits only for a retry-after still in force and a
// per-minute request slot, never behind calls booked since. On any error the
// booking is returned.
func (l *Limiter) Reuse(ctx context.Context, g *Grant) (*Grant, error) {
	l.mu.Lock()
	b := l.budgetLocked(g.Model)
	now := l.now()
	g.hasSlot = false // the first send used its slot; it stays in the window
	if now.Before(b.dailyUntil) {
		l.refundLocked(b, g)
		l.mu.Unlock()
		return nil, &DailyBudgetError{Model: g.Model, Kind: b.dailyKind, Until: b.dailyUntil}
	}
	var wait time.Duration
	g.Reason, g.Waited = "", 0
	if d := b.blockedUntil.Sub(now); d > 0 {
		wait, g.Reason = d, "retry-after"
	}
	wait = b.bookSlotLocked(now, wait, g)
	if dl, ok := ctx.Deadline(); ok && now.Add(wait).After(dl) {
		l.refundLocked(b, g)
		l.mu.Unlock()
		return nil, &LimitWaitError{Model: g.Model, Reason: g.Reason, Wait: wait}
	}
	l.mu.Unlock()
	if err := l.sleepFor(ctx, b, wait, g, nil); err != nil {
		return nil, err
	}
	return g, nil
}

func (l *Limiter) observe(g *Grant, rec *groq.Record, keep bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.budgetLocked(g.Model)
	now := l.now()
	h := rec.Headers
	usage, hasUsage := rec.ParsedUsage()

	// Settle this call's reservation against what it really used.
	took := g.take
	if keep {
		took = 0
	}
	if took > 0 {
		b.refill(now)
		b.outstanding -= took
		switch {
		case hasUsage:
			used := usage.PromptTokens + usage.CompletionTokens
			if c, ok := usage.CachedTokens(); ok {
				used -= c // the probe found cached tokens don't count toward the limit
			}
			b.level = min(b.level+took-float64(used), float64(b.tokLimit))
		case rec.Status == http.StatusTooManyRequests || rec.Status == http.StatusRequestEntityTooLarge:
			b.level = min(b.level+took, float64(b.tokLimit)) // rejected before any work (the probe saw no tokens spent)
		}
		g.take = 0
	}
	// Count what the call used against the modelled daily budget: its usage,
	// or its booking if it was charged but reported none (a cut stream).
	if b.dayLimit > 0 && !keep {
		spent := took
		switch {
		case hasUsage:
			spent = float64(usage.PromptTokens + usage.CompletionTokens)
			if c, ok := usage.CachedTokens(); ok {
				spent -= float64(c)
			}
		case rec.Status == http.StatusTooManyRequests || rec.Status == http.StatusRequestEntityTooLarge:
			spent = 0
		}
		b.dayRefill(now)
		b.dayUsed += spent
	}
	if hasUsage {
		if g.promptEst > 0 && usage.PromptTokens > 0 {
			r := float64(usage.PromptTokens) / float64(g.promptEst)
			b.ratio = ewma(b.ratio, r)
			b.stepRatio[g.Step] = ewma(b.stepRatio[g.Step], r)
		}
		if rec.Status == http.StatusOK {
			b.outMean[g.Step] = ewma(b.outMean[g.Step], float64(usage.CompletionTokens))
		}
	}

	if lim, ok := groq.HeaderInt(h, "x-ratelimit-limit-tokens"); ok && lim > 0 {
		if b.tokLimit == 0 { // first sighting: start full, then trust remaining-tokens below
			b.level, b.levelAt = float64(lim)-b.outstanding, now
		}
		b.tokLimit = lim
	}
	if rem, ok := groq.HeaderInt(h, "x-ratelimit-remaining-tokens"); ok && b.tokLimit > 0 {
		r := float64(rem)
		if hasUsage && rec.Status == http.StatusOK {
			r -= float64(usage.CompletionTokens) // a stream's headers arrive before its output is counted
		}
		// Calls granted but not yet answered may not be in the provider's count.
		b.refill(now)
		if r -= b.outstanding; r < b.level {
			b.level = r
		}
	}
	if rem, ok := groq.HeaderInt(h, "x-ratelimit-remaining-requests"); ok && rem <= 0 {
		d, _ := groq.HeaderDuration(h, "x-ratelimit-reset-requests")
		l.setDailyLocked(b, now, d, "RPD")
	}

	if rec.Status != http.StatusTooManyRequests {
		return
	}
	ra, hasRA := groq.HeaderDuration(h, "retry-after")
	if rec.DailyLimit {
		d := ra
		if !hasRA {
			d = tryAgainIn(rec)
		}
		if m := dayUsedRe.FindStringSubmatch(groq.ErrorMessage(rec)); m != nil && rec.LimitKind == "TPD" {
			lim, _ := strconv.Atoi(m[1])
			used, _ := strconv.Atoi(m[2])
			if lim > 0 {
				b.dayLimit, b.dayUsed, b.dayAt, b.dayRetry = lim, float64(used), now, now.Add(d)
				return
			}
		}
		if rec.LimitKind == "RPD" {
			if rr, ok := groq.HeaderDuration(h, "x-ratelimit-reset-requests"); ok && rr > d {
				d = rr
			}
		}
		l.setDailyLocked(b, now, d, rec.LimitKind)
		return
	}
	if !hasRA {
		ra = tryAgainIn(rec)
	}
	if t := now.Add(ra); t.After(b.blockedUntil) {
		b.blockedUntil = t
	}
	if m := limitInBodyRe.FindStringSubmatch(groq.ErrorMessage(rec)); m != nil && rec.LimitKind == "RPM" {
		b.rpm, _ = strconv.Atoi(m[1])
	}
	if rec.LimitKind == "TPM" {
		b.refill(now)
		b.level = min(b.level, 0)
	}
}

func (b *budget) dayRate() float64 { return float64(b.dayLimit) / 86400 }

// dayRefill brings dayUsed to now: the provider is taken to give tokens back
// continuously, Limit over 24 h (the stand-in does; ASSUMPTION for Groq).
func (b *budget) dayRefill(now time.Time) {
	if now.After(b.dayAt) {
		b.dayUsed = max(0, b.dayUsed-b.dayRate()*now.Sub(b.dayAt).Seconds())
		b.dayAt = now
	}
}

// DailyFits returns a *DailyBudgetError if need more tokens on model would
// not fit its daily budget now: while a daily 429's retry-after is in force;
// or, once a TPD 429 has said how much is used, until the modelled budget
// has room for need (Until is when it will), counting calls booked and not
// yet settled; or before a refusal's gate (GateDaily). A need of 0 (no mean
// configured) waits for the 429's retry-after instead. It reserves nothing.
func (l *Limiter) DailyFits(model string, need int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.budgetLocked(model)
	now := l.now()
	if now.Before(b.dailyUntil) {
		return &DailyBudgetError{Model: model, Kind: b.dailyKind, Until: b.dailyUntil}
	}
	if b.dayLimit <= 0 {
		return nil
	}
	b.dayRefill(now)
	left := float64(b.dayLimit) - b.dayUsed - b.outstanding
	until := now
	if short := float64(need) - left; short > 0 {
		until = now.Add(time.Duration(math.Ceil(short / b.dayRate() * float64(time.Second))))
	}
	if b.dayGate.After(until) {
		until = b.dayGate
	}
	if need <= 0 && b.dayRetry.After(until) {
		until = b.dayRetry
	}
	if !until.After(now) {
		return nil
	}
	return &DailyBudgetError{Model: model, Kind: "TPD", Until: until, Need: need, Left: left, Modelled: true}
}

// GateDaily refuses new requests on model until t: a request refused before
// decide sets it, so the ones after it are told the same time before they
// spend anything, instead of each spending an understand call to learn it.
func (l *Limiter) GateDaily(model string, t time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if b := l.budgetLocked(model); t.After(b.dayGate) {
		b.dayGate = t
	}
}

func (l *Limiter) setDailyLocked(b *budget, now time.Time, d time.Duration, kind string) {
	if t := now.Add(d); t.After(b.dailyUntil) {
		b.dailyUntil, b.dailyKind = t, kind
	}
}

// tryAgainIn reads "Please try again in 1m30s." from an error message.
func tryAgainIn(rec *groq.Record) time.Duration {
	if m := tryAgainRe.FindStringSubmatch(groq.ErrorMessage(rec)); m != nil {
		if d, err := time.ParseDuration(strings.TrimSuffix(m[1], ".")); err == nil {
			return d
		}
	}
	return 0
}

// Need is the tokens a call is expected to use, as Acquire would count them.
func (l *Limiter) Need(model, step string, promptEst, maxOut int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.budgetLocked(model).need(step, promptEst, maxOut)
}

// Wait is how long calls needing these tokens, booked together, would wait
// in Acquire right now for the last of them (retry-after, tokens per minute,
// requests per minute), without reserving anything. It returns a
// *DailyBudgetError if the daily budget is spent.
func (l *Limiter) Wait(model string, needs ...int) (time.Duration, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.budgetLocked(model)
	now := l.now()
	if now.Before(b.dailyUntil) {
		return 0, &DailyBudgetError{Model: model, Kind: b.dailyKind, Until: b.dailyUntil}
	}
	wait := max(b.blockedUntil.Sub(now), 0)
	if b.tokLimit > 0 {
		b.refill(now)
		short := -b.level
		for _, n := range needs {
			short += float64(min(n, b.tokLimit)) // each call is capped at a full bucket, as in Acquire
		}
		if short > 0 {
			wait = max(wait, time.Duration(short/b.rate()*float64(time.Second)))
		}
	}
	if b.rpm > 0 {
		cut := now.Add(-time.Minute)
		var live []time.Time
		for _, t := range b.sends {
			if t.After(cut) {
				live = append(live, t)
			}
		}
		if n := len(live); n >= b.rpm {
			wait = max(wait, live[n-b.rpm].Add(time.Minute).Sub(now))
		}
	}
	return wait, nil
}

// DailyBlocked returns a *DailyBudgetError if model's daily budget is spent.
func (l *Limiter) DailyBlocked(model string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.budgetLocked(model)
	if l.now().Before(b.dailyUntil) {
		return &DailyBudgetError{Model: model, Kind: b.dailyKind, Until: b.dailyUntil}
	}
	return nil
}

// Release returns a grant that never reached the provider.
func (l *Limiter) Release(g *Grant) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refundLocked(l.budgetLocked(g.Model), g)
}

// Snapshot reports a model's current view, for traces and tests.
type Snapshot struct {
	TokLimit   int
	Level      float64
	RPM        int
	BlockedFor time.Duration
	DailyFor   time.Duration
	Ratio      float64

	Outstanding float64 // tokens booked for calls (and holds) not yet observed

	DayLimit int     // the daily token budget, once a TPD 429 has stated it
	DayUsed  float64 // modelled tokens used today, now
}

func (l *Limiter) Snapshot(model string) Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.budgetLocked(model)
	now := l.now()
	b.refill(now)
	s := Snapshot{TokLimit: b.tokLimit, Level: b.level, RPM: b.rpm,
		BlockedFor: max(0, b.blockedUntil.Sub(now)), DailyFor: max(0, b.dailyUntil.Sub(now)), Ratio: b.ratio,
		Outstanding: b.outstanding}
	if b.dayLimit > 0 {
		b.dayRefill(now)
		s.DayLimit, s.DayUsed = b.dayLimit, b.dayUsed
	}
	return s
}

func ewma(prev, v float64) float64 {
	if prev == 0 {
		return v
	}
	return 0.7*prev + 0.3*v
}

// IsLimitError reports whether err came from a rate limit, not a failure.
func IsLimitError(err error) bool {
	var d *DailyBudgetError
	var w *LimitWaitError
	return errors.As(err, &d) || errors.As(err, &w)
}
