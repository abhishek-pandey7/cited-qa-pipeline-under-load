package relay

import (
	"context"
	"errors"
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

func TestDailyLimits(t *testing.T) {
	l, _ := newTestLimiter()
	g, _ := l.Acquire(context.Background(), "a", StepVerify, 10, 0)
	l.Observe(g, rec(429, map[string]string{"retry-after": "600"}, dailyTPDBody))
	var d *DailyBudgetError
	if _, err := l.Acquire(context.Background(), "a", StepVerify, 10, 0); !errors.As(err, &d) || d.Kind != "TPD" {
		t.Fatalf("after a TPD 429: %v", err)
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
