package relay

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"

	"the-relay/internal/groq"
)

// clock is a fake clock whose sleeps advance time instantly.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }
func (c *clock) sleep(ctx context.Context, d time.Duration) error {
	c.t = c.t.Add(d)
	return ctx.Err()
}

func newTestLimiter() (*Limiter, *clock) {
	c := &clock{t: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)}
	return NewLimiter(c.now, c.sleep), c
}

func rec(status int, hdr map[string]string, body string) *groq.Record {
	h := http.Header{}
	for k, v := range hdr {
		h.Set(k, v)
	}
	r := &groq.Record{Status: status, Headers: h, ErrorBody: body}
	r.LimitKind = groq.LimitKind(body)
	r.DailyLimit = groq.IsDailyKind(r.LimitKind)
	return r
}

func TestUnknownModelIsNotPaced(t *testing.T) {
	l, _ := newTestLimiter()
	g, err := l.Acquire(context.Background(), "m", StepDraft, 100_000, 1000)
	if err != nil || g.Waited != 0 {
		t.Fatalf("waited %v, err %v", g.Waited, err)
	}
}

func TestTokenPacingFollowsHeaders(t *testing.T) {
	l, c := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDecide, 1000, 100)
	// 8,000 a minute (133.3 a second); the provider says 2,000 are left.
	l.Observe(g, rec(200, map[string]string{"x-ratelimit-limit-tokens": "8000", "x-ratelimit-remaining-tokens": "2000"}, ""))
	if s := l.Snapshot("m"); s.TokLimit != 8000 || s.Level != 2000 {
		t.Fatalf("snapshot %+v", s)
	}
	// The next call needs 5,000 tokens: 3,000 short at 133.3 a second is 22.5 s.
	start := c.t
	g, err := l.Acquire(context.Background(), "m", StepDraft, 5000, 0)
	if err != nil || g.Reason != "tpm" {
		t.Fatalf("grant %+v err %v", g, err)
	}
	if w := c.t.Sub(start).Seconds(); math.Abs(w-22.5) > 0.01 {
		t.Fatalf("waited %.3f s, want 22.5", w)
	}
}

func TestQueuedCallsWaitInTurn(t *testing.T) {
	l, _ := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDecide, 10, 0)
	l.Observe(g, rec(200, map[string]string{"x-ratelimit-limit-tokens": "6000", "x-ratelimit-remaining-tokens": "0"}, ""))
	// 100 tokens a second. Reserve two 500-token calls without sleeping: the
	// second must wait behind the first (5 s, then 10 s).
	l.sleep = func(context.Context, time.Duration) error { return nil }
	g1, _ := l.Acquire(context.Background(), "m", StepDraft, 500, 0)
	g2, _ := l.Acquire(context.Background(), "m", StepDraft, 500, 0)
	if math.Abs(g1.Waited.Seconds()-5) > 0.01 || math.Abs(g2.Waited.Seconds()-10) > 0.01 {
		t.Fatalf("waits %v and %v, want 5s and 10s", g1.Waited, g2.Waited)
	}
}

func TestWaitPastDeadlineIsRefusedAndRefunded(t *testing.T) {
	l, c := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDecide, 10, 0)
	l.Observe(g, rec(200, map[string]string{"x-ratelimit-limit-tokens": "6000", "x-ratelimit-remaining-tokens": "0"}, ""))
	ctx, cancel := context.WithDeadline(context.Background(), c.t.Add(3*time.Second))
	defer cancel()
	_, err := l.Acquire(ctx, "m", StepDraft, 500, 0) // needs 5 s
	var lw *LimitWaitError
	if !errors.As(err, &lw) || lw.Reason != "tpm" {
		t.Fatalf("err %v", err)
	}
	if s := l.Snapshot("m"); s.Level != 0 {
		t.Fatalf("the refused call kept its reservation: level %.1f", s.Level)
	}
}

func TestRPMIsLearnedFromThe429Body(t *testing.T) {
	l, c := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDecide, 10, 0)
	l.Observe(g, rec(429, map[string]string{"retry-after": "2"}, rpmBody))
	s := l.Snapshot("m")
	if s.RPM != 30 || s.BlockedFor != 2*time.Second {
		t.Fatalf("snapshot %+v", s)
	}
	start := c.t
	if _, err := l.Acquire(context.Background(), "m", StepDecide, 10, 0); err != nil || c.t.Sub(start) != 2*time.Second {
		t.Fatalf("waited %v after retry-after 2, err %v", c.t.Sub(start), err)
	}
	// 30 a minute: the 31st call inside a minute waits for the first to age out.
	l.sleep = func(context.Context, time.Duration) error { return nil }
	var last *Grant
	for range 30 {
		last, _ = l.Acquire(context.Background(), "m", StepDecide, 10, 0)
	}
	if last.Reason != "rpm" || last.Waited < 59*time.Second {
		t.Fatalf("31st call in the minute: %+v", last)
	}
}

func Test413DoesNotBlock(t *testing.T) {
	l, _ := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDraft, 12000, 64)
	l.Observe(g, rec(413, map[string]string{"retry-after": "12", "x-ratelimit-limit-tokens": "8000", "x-ratelimit-remaining-tokens": "8000"}, tooLargeBody))
	if s := l.Snapshot("m"); s.BlockedFor != 0 || s.Level != 8000 {
		t.Fatalf("a 413 changed the budget: %+v", s)
	}
}

// tpdBody is a tokens-per-day 429 in Groq's wording, which the stand-in
// copies.
func tpdBody(used, requested int, retry string) string {
	return fmt.Sprintf(`{"error":{"message":"Rate limit reached for model `+"`openai/gpt-oss-120b`"+` in organization `+"`org_01abc`"+
		` service tier `+"`on_demand`"+` on tokens per day (TPD): Limit 200000, Used %d, Requested %d. Please try again in %s.",`+
		`"type":"tokens","code":"rate_limit_exceeded"}}`, used, requested, retry)
}

// A daily 429 whose body doesn't say how much is used (RPD, or wording not
// recognised) blocks every call on the model for its retry-after.
func TestDailyLimits(t *testing.T) {
	l, _ := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "a", StepVerify, 10, 0)
	l.Observe(g, rec(429, map[string]string{"retry-after": "600"}, `{"error":{"message":"Out of tokens per day for today. Please try again in 10m0s."}}`))
	var d *DailyBudgetError
	if _, err := l.Acquire(context.Background(), "a", StepVerify, 10, 0); !errors.As(err, &d) || d.Kind != "TPD" || d.Modelled {
		t.Fatalf("after a TPD 429 with no Used: %v", err)
	}
	if err := l.DailyFits("a", 3501); !errors.As(err, &d) || d.Modelled || d.Until.Sub(l.now()) != 10*time.Minute {
		t.Fatalf("DailyFits with no Used: %v, want the 10-minute retry-after", err)
	}
	if l.DailyBlocked("a") == nil || l.DailyBlocked("b") != nil {
		t.Fatal("DailyBlocked disagrees")
	}
	// remaining-requests 0 blocks until reset-requests.
	g, _ = l.Acquire(context.Background(), "b", StepDecide, 10, 0)
	l.Observe(g, rec(200, map[string]string{"x-ratelimit-remaining-requests": "0", "x-ratelimit-reset-requests": "2m30s"}, ""))
	if s := l.Snapshot("b"); s.DailyFor != 150*time.Second {
		t.Fatalf("snapshot %+v", s)
	}
}

// A TPD 429 that says how much of the day is used: from then on the limiter
// models the tokens left, refilled at Limit/86,400 a second, and refuses a
// need until it fits. Used 199,345 of 200,000 leaves 655; a whole answer of
// 3,501 fits once 2,846 more have refilled: 1,229.5 s at 2.3148 a second.
// The 429's own retry-after (4m43s: when its 1,150 tokens would fit) blocks
// nothing, and calls already admitted aren't refused.
func TestDailyTokensAreModelledAfterATPD429(t *testing.T) {
	l, c := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDraft, 1000, 0)
	l.Observe(g, rec(429, map[string]string{"retry-after": "283"}, tpdBody(199345, 1150, "4m43s")))
	t0 := c.t
	if s := l.Snapshot("m"); s.DayLimit != 200000 || s.DayUsed != 199345 || s.DailyFor != 0 {
		t.Fatalf("snapshot after the 429: %+v", s)
	}
	fitsAt := t0.Add(time.Duration(math.Ceil(2846 / (200000.0 / 86400) * float64(time.Second))))
	var d *DailyBudgetError
	if err := l.DailyFits("m", 3501); !errors.As(err, &d) || !d.Modelled || d.Until.Sub(fitsAt).Abs() > time.Millisecond || math.Round(d.Left) != 655 {
		t.Fatalf("DailyFits(3501) = %v; want refused until %v (+%.1f s)", err, fitsAt, fitsAt.Sub(t0).Seconds())
	}
	if err := l.DailyFits("m", 600); err != nil {
		t.Fatalf("600 tokens fit in the 655 left: %v", err)
	}
	if err := l.DailyFits("m", 0); !errors.As(err, &d) || d.Until != t0.Add(283*time.Second) {
		t.Fatalf("a need of 0 (no mean configured) should wait for the retry-after: %v", err)
	}
	if _, err := l.Acquire(context.Background(), "m", StepDraft, 100, 0); err != nil {
		t.Fatalf("an admitted call was refused by the model: %v", err)
	}
	c.t = fitsAt.Add(-time.Second)
	if l.DailyFits("m", 3501) == nil {
		t.Fatal("fits a second early")
	}
	c.t = fitsAt
	if err := l.DailyFits("m", 3501); err != nil {
		t.Fatalf("at the time it said: %v", err)
	}
	// Usage counts against the day: 2,000 tokens used now push a whole answer
	// back by 2,000 / 2.3148 = 864 s.
	g, _ = l.Acquire(context.Background(), "m", StepDecide, 1000, 0)
	r := rec(200, nil, "")
	r.Usage = []byte(`{"prompt_tokens":1800,"completion_tokens":200}`)
	l.Observe(g, r)
	if err := l.DailyFits("m", 3501); !errors.As(err, &d) || (d.Until.Sub(c.t)-864*time.Second).Abs() > time.Second {
		t.Fatalf("after 2,000 tokens used: %v, want about 864 s", err)
	}
	// A gate set by a refusal before decide holds new requests to its time.
	l.GateDaily("m", c.t.Add(time.Hour))
	if err := l.DailyFits("m", 1); !errors.As(err, &d) || d.Until != c.t.Add(time.Hour) {
		t.Fatalf("gate: %v", err)
	}
}

func TestUsageTeachesTheTokenRatio(t *testing.T) {
	l, _ := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDecide, 1000, 0)
	r := rec(200, nil, "")
	r.Usage = []byte(`{"prompt_tokens":790,"completion_tokens":100}`)
	l.Observe(g, r)
	if s := l.Snapshot("m"); math.Abs(s.Ratio-0.79) > 1e-9 {
		t.Fatalf("ratio %.3f", s.Ratio)
	}
	g, _ = l.Acquire(context.Background(), "m", StepDecide, 1000, 5000)
	if g.Need != 890 { // 0.79 x 1000 + the 100 completion tokens seen for decide
		t.Fatalf("need %d, want 890", g.Need)
	}
}

// drained is a limiter that has heard 6,000 tokens a minute (100 a second)
// with none left, and whose sleeps return at once without moving the clock,
// so bookings stack up as they would for calls arriving together.
func drained(t *testing.T) (*Limiter, *clock) {
	t.Helper()
	l, c := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "m", StepDecide, 10, 0)
	l.Observe(g, rec(200, map[string]string{"x-ratelimit-limit-tokens": "6000", "x-ratelimit-remaining-tokens": "0"}, ""))
	l.sleep = func(context.Context, time.Duration) error { return nil }
	return l, c
}

func secs(d time.Duration) float64 { return d.Seconds() }

// Request A books decide (500) and holds draft (500); request B's decide
// arrives next. A's draft goes at its held turn (10 s), not behind B (20 s).
func TestHoldKeepsTheDraftsPlace(t *testing.T) {
	l, _ := drained(t)
	if w, _ := l.Wait("m", 500, 500); math.Abs(secs(w)-10) > 0.01 {
		t.Fatalf("Wait for both calls %v, want 10s", w)
	}
	ga, ha, err := l.AcquireHolding(context.Background(), "m", StepDecide, 500, 0, HoldSpec{Step: StepDraft, PromptEst: 500})
	if err != nil || ha == nil || math.Abs(secs(ga.Waited)-5) > 0.01 {
		t.Fatalf("decide waited %v, hold %v, err %v", ga.Waited, ha, err)
	}
	gb, _ := l.Acquire(context.Background(), "m", StepDecide, 500, 0)
	if math.Abs(secs(gb.Waited)-15) > 0.01 {
		t.Fatalf("B's decide waited %v, want 15s (behind A's decide and held draft)", gb.Waited)
	}
	gd, err := l.AcquireHeld(context.Background(), ha, 500, 0)
	if err != nil || math.Abs(secs(gd.Waited)-10) > 0.01 {
		t.Fatalf("A's draft waited %v (err %v), want its held turn at 10s", gd.Waited, err)
	}
	if s := l.Snapshot("m"); s.Outstanding != 1500 || s.Level != -1500 {
		t.Fatalf("outstanding %.0f level %.0f, want 1,500 booked", s.Outstanding, s.Level)
	}
}

// Redeeming corrects the booking: a smaller estimate gives tokens back, a
// larger one waits for the extra.
func TestHoldIsCorrectedWhenRedeemed(t *testing.T) {
	l, _ := drained(t)
	_, h, _ := l.AcquireHolding(context.Background(), "m", StepDecide, 500, 0, HoldSpec{Step: StepDraft, PromptEst: 500})
	if g, _ := l.AcquireHeld(context.Background(), h, 300, 0); math.Abs(secs(g.Waited)-10) > 0.01 || l.Snapshot("m").Level != -800 {
		t.Fatalf("smaller: waited %v, level %.0f; want 10s and -800", g.Waited, l.Snapshot("m").Level)
	}
	l, _ = drained(t)
	_, h, _ = l.AcquireHolding(context.Background(), "m", StepDecide, 500, 0, HoldSpec{Step: StepDraft, PromptEst: 500})
	if g, _ := l.AcquireHeld(context.Background(), h, 700, 0); math.Abs(secs(g.Waited)-12) > 0.01 || l.Snapshot("m").Level != -1200 {
		t.Fatalf("larger: waited %v, level %.0f; want 12s and -1,200", g.Waited, l.Snapshot("m").Level)
	}
}

// An unused hold (decide refused, or the request failed) is returned.
func TestHoldIsReturned(t *testing.T) {
	l, _ := drained(t)
	_, h, _ := l.AcquireHolding(context.Background(), "m", StepDecide, 500, 0, HoldSpec{Step: StepDraft, PromptEst: 500})
	l.Release(h)
	if s := l.Snapshot("m"); s.Level != -500 || s.Outstanding != 500 {
		t.Fatalf("level %.0f outstanding %.0f, want only decide's 500 booked", s.Level, s.Outstanding)
	}
}

// Decide's own turn (5 s) fits an 8 s deadline, but the held draft's (10 s)
// doesn't: refused at once, and neither booking is kept.
func TestHoldPastTheDeadlineIsRefused(t *testing.T) {
	l, c := drained(t)
	ctx, cancel := context.WithDeadline(context.Background(), c.t.Add(8*time.Second))
	defer cancel()
	_, _, err := l.AcquireHolding(ctx, "m", StepDecide, 500, 0, HoldSpec{Step: StepDraft, PromptEst: 500})
	var lw *LimitWaitError
	if !errors.As(err, &lw) || math.Abs(secs(lw.Wait)-10) > 0.01 {
		t.Fatalf("err %v", err)
	}
	if s := l.Snapshot("m"); s.Level != 0 || s.Outstanding != 0 {
		t.Fatalf("level %.0f outstanding %.0f: the refused bookings were kept", s.Level, s.Outstanding)
	}
}

// Before the model's token limit is known there is nothing to hold.
func TestNoHoldWhileTheLimitIsUnknown(t *testing.T) {
	l, _ := newTestLimiter()
	g, h, err := l.AcquireHolding(context.Background(), "m", StepDecide, 500, 0, HoldSpec{Step: StepDraft, PromptEst: 500})
	if err != nil || g == nil || h != nil {
		t.Fatalf("grant %v hold %v err %v", g, h, err)
	}
}

// A per-minute 429 (or a 503 before any stream) charged nothing: the retry
// reuses A's booking where it was and waits only for retry-after, not behind
// B, which booked after A.
func TestRetryReusesAFreeBooking(t *testing.T) {
	ctx := context.Background()
	l, _ := drained(t)
	ga, _ := l.Acquire(ctx, "m", StepDecide, 500, 0) // turn at 5 s
	gb, _ := l.Acquire(ctx, "m", StepDecide, 500, 0) // turn at 10 s
	if math.Abs(secs(gb.Waited)-10) > 0.01 {
		t.Fatalf("B waited %v", gb.Waited)
	}
	l.ObserveKeep(ga, rec(429, map[string]string{"retry-after": "1"}, "on tokens per minute (TPM): Limit 6000"))
	g, err := l.Reuse(ctx, ga)
	if err != nil || math.Abs(secs(g.Waited)-1) > 0.01 || g.Reason != "retry-after" {
		t.Fatalf("retry waited %v (%s), err %v; want retry-after's 1s", g.Waited, g.Reason, err)
	}
	if s := l.Snapshot("m"); s.Level != -1000 || s.Outstanding != 1000 {
		t.Fatalf("level %.0f outstanding %.0f: want A's and B's 500 each, still booked once", s.Level, s.Outstanding)
	}

	// A 503: no retry-after, so the retry goes at once (the backoff is the
	// pipeline's), still on the same booking.
	l, _ = drained(t)
	ga, _ = l.Acquire(ctx, "m", StepDecide, 500, 0)
	_, _ = l.Acquire(ctx, "m", StepDecide, 500, 0)
	l.ObserveKeep(ga, rec(503, nil, `{"error":{"message":"Service Unavailable"}}`))
	if g, _ := l.Reuse(ctx, ga); g.Waited != 0 || l.Snapshot("m").Level != -1000 {
		t.Fatalf("503 retry waited %v, level %.0f", g.Waited, l.Snapshot("m").Level)
	}

	// No retry: the kept booking is returned.
	l, _ = drained(t)
	ga, _ = l.Acquire(ctx, "m", StepDecide, 500, 0)
	l.ObserveKeep(ga, rec(503, nil, ""))
	l.Release(ga)
	if s := l.Snapshot("m"); s.Level != 0 || s.Outstanding != 0 {
		t.Fatalf("level %.0f outstanding %.0f after release", s.Level, s.Outstanding)
	}
}

// A stream that dropped after it started was charged: its booking is
// settled as spent, and the retry books again like a new call, behind B.
func TestRetryAfterADroppedStreamBooksAgain(t *testing.T) {
	ctx := context.Background()
	l, _ := drained(t)
	ga, _ := l.Acquire(ctx, "m", StepDecide, 500, 0)
	_, _ = l.Acquire(ctx, "m", StepDecide, 500, 0)
	l.Observe(ga, &groq.Record{Status: 200, TransportError: "unexpected EOF"})
	g, err := l.Acquire(ctx, "m", StepDecide, 500, 0)
	if err != nil || math.Abs(secs(g.Waited)-15) > 0.01 {
		t.Fatalf("retry waited %v, err %v; want 15s, behind B", g.Waited, err)
	}
	if s := l.Snapshot("m"); s.Level != -1500 {
		t.Fatalf("level %.0f: want A's spent 500, B's 500 and the retry's 500", s.Level)
	}
}

// The ratio is learned per step: decide's usage doesn't change draft's
// estimate once draft has its own.
func TestPromptRatioIsPerStep(t *testing.T) {
	l, _ := newTestLimiter()
	usage := func(p int) *groq.Record {
		r := rec(200, map[string]string{"x-ratelimit-limit-tokens": "600000", "x-ratelimit-remaining-tokens": "600000"}, "")
		r.Usage = []byte(fmt.Sprintf(`{"prompt_tokens":%d,"completion_tokens":0}`, p))
		return r
	}
	g, _ := l.Acquire(context.Background(), "m", StepDecide, 1000, 0)
	l.Observe(g, usage(800)) // decide: 0.8
	// Draft not seen yet: the model's ratio (0.8).
	if n := l.Need("m", StepDraft, 1000, 0); n != 800 {
		t.Fatalf("draft need before its own usage %d, want 800", n)
	}
	g, _ = l.Acquire(context.Background(), "m", StepDraft, 1000, 0)
	l.Observe(g, usage(1300)) // draft: 1.3
	if d, dr := l.Need("m", StepDecide, 1000, 0), l.Need("m", StepDraft, 1000, 0); d != 800 || dr != 1300 {
		t.Fatalf("decide need %d, draft need %d; want 800 and 1,300", d, dr)
	}
}
