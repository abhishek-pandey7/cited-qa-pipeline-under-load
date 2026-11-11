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
	dailyUntil   time.Time
	dailyKind    string

	ratio   float64            // real prompt tokens per chars/4 estimate; 0 = not seen yet
	outMean map[string]float64 // completion tokens per step, learned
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
}

// DailyBudgetError: the model's daily budget is spent until Until.
type DailyBudgetError struct {
	Model, Kind string
	Until       time.Time
}

func (e *DailyBudgetError) Error() string {
	return fmt.Sprintf("%s daily budget (%s) spent until %s", e.Model, e.Kind, e.Until.UTC().Format(time.RFC3339))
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
		b = &budget{outMean: map[string]float64{}}
		l.models[model] = b
	}
	return b
}

func (b *budget) rate() float64 { return float64(b.tokLimit) / 60 }

func (b *budget) refill(now time.Time) {
	if b.tokLimit <= 0 {
		return
	}
	if !b.levelAt.IsZero() && now.After(b.levelAt) {
		b.level = min(b.level+b.rate()*now.Sub(b.levelAt).Seconds(), float64(b.tokLimit))
	}
	b.levelAt = now
}

// need estimates a call's tokens: its prompt at the learned real/estimate
// ratio (1 until a usage report arrives, which overestimates), plus the
// step's learned completion size (max_completion_tokens until seen).
func (b *budget) need(step string, promptEst, maxOut int) int {
	ratio := b.ratio
	if ratio == 0 {
		ratio = 1
	}
	out, ok := b.outMean[step]
	if !ok {
		out = float64(maxOut)
	}
	return int(math.Ceil(ratio*float64(promptEst) + out))
}

// Acquire waits until the model's budgets admit a call, or fails at once if
// the daily budget is spent or the wait would pass ctx's deadline.
func (l *Limiter) Acquire(ctx context.Context, model, step string, promptEst, maxOut int) (*Grant, error) {
	l.mu.Lock()
	b := l.budgetLocked(model)
	now := l.now()
	if now.Before(b.dailyUntil) {
		l.mu.Unlock()
		return nil, &DailyBudgetError{Model: model, Kind: b.dailyKind, Until: b.dailyUntil}
	}
	g := &Grant{Model: model, Step: step, promptEst: promptEst, Need: b.need(step, promptEst, maxOut)}
	var wait time.Duration
	if d := b.blockedUntil.Sub(now); d > wait {
		wait, g.Reason = d, "retry-after"
	}
	if b.tokLimit > 0 {
		b.refill(now)
		// A call bigger than the whole bucket waits for a full bucket, not
		// forever; the provider then decides (a 413 if it can never fit).
		g.take = float64(min(g.Need, b.tokLimit))
		b.level -= g.take
		b.outstanding += g.take
		if b.level < 0 {
			if d := time.Duration(-b.level / b.rate() * float64(time.Second)); d > wait {
				wait, g.Reason = d, "tpm"
			}
		}
	}
	if b.rpm > 0 {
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
	}
	if dl, ok := ctx.Deadline(); ok && now.Add(wait).After(dl) {
		l.refundLocked(b, g)
		l.mu.Unlock()
		return nil, &LimitWaitError{Model: model, Reason: g.Reason, Wait: wait}
	}
	l.mu.Unlock()

	if wait > 0 {
		if err := l.sleep(ctx, wait); err != nil {
			l.mu.Lock()
			l.refundLocked(b, g)
			l.mu.Unlock()
			return nil, err
		}
	}
	g.Waited = wait
	return g, nil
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
	tryAgainRe    = regexp.MustCompile(`(?i)try again in\s+([0-9hms.]+?)\.?(?:\s|"|$)`)
)

// Observe updates the model's budgets from a call's response.
func (l *Limiter) Observe(g *Grant, rec *groq.Record) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.budgetLocked(g.Model)
	now := l.now()
	h := rec.Headers
	usage, hasUsage := rec.ParsedUsage()

	// Settle this call's reservation against what it really used.
	took := g.take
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
	if hasUsage {
		if g.promptEst > 0 && usage.PromptTokens > 0 {
			b.ratio = ewma(b.ratio, float64(usage.PromptTokens)/float64(g.promptEst))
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
}

func (l *Limiter) Snapshot(model string) Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.budgetLocked(model)
	now := l.now()
	b.refill(now)
	return Snapshot{TokLimit: b.tokLimit, Level: b.level, RPM: b.rpm,
		BlockedFor: max(0, b.blockedUntil.Sub(now)), DailyFor: max(0, b.dailyUntil.Sub(now)), Ratio: b.ratio}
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
