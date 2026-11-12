package relay

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"the-relay/internal/groq"
)

// drain tells the limiter the decide model has 1,000 tokens a second and
// none left, as a response with those headers would.
func drain(t *testing.T, p *Pipeline) { prime(t, p, 0) }

// prime tells the limiter the decide model has 1,000 tokens a second and
// remaining left.
func prime(t *testing.T, p *Pipeline, remaining int) {
	t.Helper()
	m := p.cfg.Models.Decide
	g, err := p.lim.Acquire(context.Background(), m, StepDecide, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	h := http.Header{}
	h.Set("x-ratelimit-limit-tokens", "60000")
	h.Set("x-ratelimit-remaining-tokens", strconv.Itoa(remaining))
	p.lim.Observe(g, &groq.Record{Status: 200, Headers: h})
}

// bigChunks are a large retrieved context (about 2,000 tokens by chars/4)
// that still holds the answer.
var bigChunks = []Chunk{{Rank: 1, ID: "1706.03762v7#0025", PaperID: "1706.03762v7", PaperTitle: "Attention Is All You Need", Page: 7, PageEnd: 7,
	Section: "5.3 Optimizer", Type: "body", Text: "We used warmup_steps = 4000. " + strings.Repeat("Filler passage text. ", 400)}}

func policyHarness(t *testing.T, reserveMS int) *harness {
	h := newHarness(t, happy, func(c *Config) {
		c.Degrade = Degrade{From: "s512-ts-k5", To: "s256-ts-k5", ReserveMS: reserveMS}
	})
	h.retr.chunks = bigChunks
	h.p.WithFallback(Setting{Name: "s256-ts-k5", Size: 256, Fields: "title_section", K: 5}, &fakeRetriever{chunks: testChunks})
	return h
}

func TestPolicyFitsWithoutDegrading(t *testing.T) {
	h := policyHarness(t, 3500)
	r := h.ask(testQuestion)
	pol := h.spans(r, KindLocal, "policy")
	if r.Status != StatusOK || r.Degraded || r.Setting != "s512-ts-k5" || len(pol) != 1 || pol[0].Attrs["decision"] != "fits" {
		t.Fatalf("status %s degraded %v setting %s policy %+v", r.Status, r.Degraded, r.Setting, pol)
	}
}

// Deadline 10 s, reserve 8.5 s: about 1.5 s left for the decide call's
// wait. The big context needs about 2 s of refill at 1,000 tokens/s; the
// small one well under 1 s. So the request degrades.
func TestPolicyDegradesToTheSmallerSetting(t *testing.T) {
	h := policyHarness(t, 8500)
	drain(t, h.p)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || !r.Degraded || r.Setting != "s256-ts-k5" || r.IntendedSetting != "s512-ts-k5" || r.Reply != goodDraft {
		t.Fatalf("status %s degraded %v setting %s/%s reply %q (%s)", r.Status, r.Degraded, r.Setting, r.IntendedSetting, r.Reply, r.Error)
	}
	pol := h.spans(r, KindLocal, "policy")
	if len(pol) != 2 || pol[0].Attrs["decision"] != "does not fit" || pol[1].Attrs["decision"] != "fits" || pol[1].Attrs["setting"] != "s256-ts-k5" {
		t.Fatalf("policy spans %+v", pol)
	}
	if !strings.Contains(h.llm.lastUser(StepDecide), "[1706.03762v7#0025]") || strings.Contains(h.llm.lastUser(StepDecide), "Filler passage text") {
		t.Fatal("decide did not get the smaller context")
	}
	row := readResults(t, h.dir)[1]
	if row[10] != "s256-ts-k5" || row[14] != "true" {
		t.Fatalf("results row %v: want the fallback setting and degraded true", row)
	}
}

// Reserve 9.8 s: neither context fits, so the request is refused at once
// with a "try again" reply, without calling decide.
func TestPolicyDropsWhenNothingFits(t *testing.T) {
	h := policyHarness(t, 9800)
	drain(t, h.p)
	r := h.ask(testQuestion)
	if r.Status != StatusRateLimited || !strings.Contains(r.Reply, "Please try again in ") || r.Degraded {
		t.Fatalf("status %s degraded %v reply %q", r.Status, r.Degraded, r.Reply)
	}
	if h.llm.count(StepDecide) != 0 || r.TotalMS > 2000 {
		t.Fatalf("decide calls %d, %.0f ms: a dropped request must not wait or call decide", h.llm.count(StepDecide), r.TotalMS)
	}
}

// The policy checks decide and draft together, decide's acquire books
// draft's tokens behind its own, and the first draft redeems that hold.
func TestPolicyHoldsDraftsTokens(t *testing.T) {
	h := policyHarness(t, 3500)
	prime(t, h.p, 60000) // a known limit, so there is something to hold against
	r := h.ask(testQuestion)
	pol := h.spans(r, KindLocal, "policy")
	if r.Status != StatusOK || len(pol) != 1 || pol[0].Attrs["draft_tokens"] == nil || pol[0].Attrs["decide_tokens"] == nil {
		t.Fatalf("status %s policy %+v", r.Status, pol)
	}
	dec, dr := h.spans(r, KindLimiter, StepDecide), h.spans(r, KindLimiter, StepDraft)
	if len(dec) != 1 || dec[0].Attrs["hold_for"] != StepDraft || len(dr) != 1 || dr[0].Attrs["redeemed_hold"] != true {
		t.Fatalf("decide limiter %+v, draft limiter %+v", dec, dr)
	}
	if s := h.p.lim.Snapshot(h.p.cfg.Models.Decide); s.Outstanding != 0 {
		t.Fatalf("%.0f tokens still booked after the request", s.Outstanding)
	}
}

// When decide refuses, draft never runs, and its hold is returned.
func TestPolicyReturnsAnUnusedHold(t *testing.T) {
	h := newHarness(t, with(happy, StepDecide, 0, fakeReply{Content: decideRefuse}), func(c *Config) {
		c.Degrade = Degrade{From: "s512-ts-k5", To: "s256-ts-k5", ReserveMS: 3500}
	})
	prime(t, h.p, 60000)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Decision != "refuse" || h.llm.count(StepDraft) != 0 {
		t.Fatalf("status %s decision %s draft calls %d", r.Status, r.Decision, h.llm.count(StepDraft))
	}
	if dec := h.spans(r, KindLimiter, StepDecide); len(dec) != 1 || dec[0].Attrs["hold_for"] != StepDraft {
		t.Fatalf("decide limiter %+v", dec)
	}
	if s := h.p.lim.Snapshot(h.p.cfg.Models.Decide); s.Outstanding != 0 {
		t.Fatalf("%.0f tokens still booked: the unused hold was kept", s.Outstanding)
	}
}

func TestRetriesOffSendsEachCallOnce(t *testing.T) {
	h := newHarness(t, with(happy, StepDecide, 1, fakeReply{Status: 429, Body: rpmBody, Header: map[string]string{"retry-after": "0.05"}}),
		func(c *Config) { c.MaxAttempts, c.Retrieval.MaxAttempts = 1, 1 })
	r := h.ask(testQuestion)
	if r.Status != StatusRateLimited || r.Retries != 0 || h.llm.count(StepDecide) != 1 {
		t.Fatalf("status %s retries %d decide calls %d", r.Status, r.Retries, h.llm.count(StepDecide))
	}
}

// An older results.csv gets the new columns, with defaults, before rows are appended.
func TestResultsMigration(t *testing.T) {
	dir := t.TempDir()
	old := ResultsHeader[:slices.Index(ResultsHeader, "degraded")] // before degraded and the token split
	f, _ := os.Create(filepath.Join(dir, "results.csv"))
	w := csv.NewWriter(f)
	_ = w.Write(old)
	_ = w.Write(make([]string, len(old)))
	w.Flush()
	f.Close()
	out, err := OpenOutputs(dir)
	if err != nil {
		t.Fatal(err)
	}
	out.Close()
	rows := readResults(t, dir)
	if !slices.Equal(rows[0], ResultsHeader) || rows[1][len(old)] != "false" || rows[1][len(ResultsHeader)-1] != "" {
		t.Fatalf("migrated %v", rows)
	}
	// A header that isn't an older form is left alone and refused.
	_ = os.WriteFile(filepath.Join(dir, "results.csv"), []byte("a,b\n1,2\n"), 0o644)
	if _, err := OpenOutputs(dir); err == nil {
		t.Fatal("a foreign results.csv was accepted")
	}
}

var _ = time.Second

// retryHarness: a primed limiter (known limit), so bookings are real.
func retryHarness(t *testing.T, script func(fakeCall) fakeReply, edit func(*Config)) *harness {
	h := newHarness(t, script, edit)
	prime(t, h.p, 60000)
	return h
}

// A 429 and a 503 charged nothing: the retry's limiter span reuses the
// booking, and nothing is left booked after the request.
func TestFreeFailuresRetryOnTheirBooking(t *testing.T) {
	for name, fail := range map[string]fakeReply{
		"429": {Status: 429, Body: rpmBody, Header: map[string]string{"retry-after": "0.05"}},
		"503": {Status: 503, Body: `{"error":{"message":"Service Unavailable","type":"internal_server_error"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			h := retryHarness(t, with(happy, StepDecide, 1, fail), nil)
			r := h.ask(testQuestion)
			lim := h.spans(r, KindLimiter, StepDecide)
			back := h.spans(r, KindBackoff, StepDecide)
			if r.Status != StatusOK || r.Retries != 1 || len(lim) != 2 || lim[1].Attrs["kept_booking"] != true || len(back) != 1 || back[0].Attrs["kept_booking"] != true {
				t.Fatalf("status %s retries %d limiter %+v backoff %+v", r.Status, r.Retries, lim, back)
			}
			if s := h.p.lim.Snapshot(h.p.cfg.Models.Decide); s.Outstanding != 0 {
				t.Fatalf("%.0f tokens still booked", s.Outstanding)
			}
		})
	}
}

// A stream that dropped after it started was charged: the retry books again.
func TestDroppedStreamRetryBooksAgain(t *testing.T) {
	h := retryHarness(t, with(happy, StepDraft, 1, fakeReply{Content: goodDraft, DropAfter: 2}), nil)
	r := h.ask(testQuestion)
	lim := h.spans(r, KindLimiter, StepDraft)
	if r.Status != StatusOK || r.Retries != 1 || len(lim) != 2 || lim[1].Attrs["kept_booking"] != nil {
		t.Fatalf("status %s retries %d draft limiter %+v (%s)", r.Status, r.Retries, lim, r.Error)
	}
	if back := h.spans(r, KindBackoff, StepDraft); len(back) != 1 || back[0].Attrs["kept_booking"] != false {
		t.Fatalf("backoff %+v", back)
	}
}

// With retries off, a kept booking is returned at once.
func TestUnretriedFreeFailureReturnsItsBooking(t *testing.T) {
	h := retryHarness(t, with(happy, StepDecide, 1, fakeReply{Status: 503, Body: `{"error":{"message":"Service Unavailable"}}`}),
		func(c *Config) { c.MaxAttempts = 1 })
	r := h.ask(testQuestion)
	s := h.p.lim.Snapshot(h.p.cfg.Models.Decide)
	if r.Status == StatusOK || s.Outstanding != 0 || s.Level < 60000 { // the fake's headers raise the limit, so it may refill past 60,000
		t.Fatalf("status %s; outstanding %.0f level %.0f: the 503's booking should be back", r.Status, s.Outstanding, s.Level)
	}
}

// The 3pm reply gives the wait from now and the clock time.
func TestBudgetReplyText(t *testing.T) {
	now := time.Date(2026, 11, 11, 13, 35, 0, 0, time.UTC)
	status, reply := statusFor(&DailyBudgetError{Model: "m", Kind: "TPD", Until: now.Add(49 * time.Minute)}, now)
	want := "The assistant has used up today's model budget, so it can't look this up in the papers right now. It will be able to answer again in about 49 minutes (after 14:24 UTC)."
	if status != StatusRateLimited || reply != want {
		t.Fatalf("%s %q", status, reply)
	}
	for d, w := range map[time.Duration]string{time.Second: "a few seconds", 12 * time.Second: "about 12 seconds", 70 * time.Second: "about 70 seconds",
		100 * time.Second: "about 2 minutes", 61 * time.Minute: "about 61 minutes", 3*time.Hour + 10*time.Minute: "about 3 hours"} {
		if got := humanWait(d); got != w {
			t.Errorf("humanWait(%v) = %q, want %q", d, got, w)
		}
	}
}

// giveUp runs one job whose person leaves after patience.
func giveUp(t *testing.T, h *harness, patience time.Duration) *Result {
	t.Helper()
	jobs := []Job{{Question: Question{ID: "Q01", Text: testQuestion}, Pipeline: h.p, Scenario: "eval-test", Patience: patience}}
	rs, _, err := (&Batch{Out: h.out}).RunJobs(context.Background(), jobs)
	if err != nil {
		t.Fatal(err)
	}
	return rs[0]
}

// The person leaves while decide waits in the limiter: the request ends
// then, as a timeout marked given up, and its booking and draft's hold are
// returned. Nothing was sent to 120b.
func TestGivingUpWhileWaitingReturnsTheBookings(t *testing.T) {
	h := newHarness(t, happy, func(c *Config) {
		c.Degrade = Degrade{From: "s512-ts-k5", To: "s256-ts-k5", ReserveMS: 500}
		c.DeadlineMS = 20000
	})
	drain(t, h.p) // 1,000 tokens a second, none left: decide and draft wait about 5 s
	r := giveUp(t, h, 400*time.Millisecond)
	s := h.p.lim.Snapshot(h.p.cfg.Models.Decide)
	if r.Status != StatusTimeout || !r.GivenUp || r.TotalMS > 1500 || h.llm.count(StepDecide) != 0 || s.Outstanding != 0 {
		t.Fatalf("status %s given up %v after %.0f ms, decide calls %d, %.0f tokens still booked (%s)",
			r.Status, r.GivenUp, r.TotalMS, h.llm.count(StepDecide), s.Outstanding, r.Error)
	}
	if !strings.Contains(r.Error, "gave up") || h.spans(r, KindLimiter, StepDecide)[0].Attrs["refused"] != true {
		t.Fatalf("error %q, decide limiter %+v", r.Error, h.spans(r, KindLimiter, StepDecide))
	}
	row := readResults(t, h.dir)[1]
	if row[6] != StatusTimeout {
		t.Fatalf("results row %v", row)
	}
}

// The person leaves while decide streams: the stream is cut, it stays
// charged (the booking is spent, not returned), and the trace says so.
func TestGivingUpMidStreamKeepsTheTokensSpent(t *testing.T) {
	h := newHarness(t, with(happy, StepDecide, 0, fakeReply{Content: decideAnswer, FirstDelay: 3 * time.Second}), nil)
	prime(t, h.p, 60000)
	before := h.p.lim.Snapshot(h.p.cfg.Models.Decide).Level
	r := giveUp(t, h, 600*time.Millisecond)
	s := h.p.lim.Snapshot(h.p.cfg.Models.Decide)
	if r.Status != StatusTimeout || !r.GivenUp || r.TotalMS > 2000 || r.CutTokensEst == 0 || s.Outstanding != 0 {
		t.Fatalf("status %s given up %v after %.0f ms, cut %d, outstanding %.0f (%s)", r.Status, r.GivenUp, r.TotalMS, r.CutTokensEst, s.Outstanding, r.Error)
	}
	if s.Level > before-float64(r.CutTokensEst)+1000 { // refill over the test is about 1,000 a second
		t.Fatalf("level %.0f from %.0f: the cut call's tokens were returned", s.Level, before)
	}
	m := h.spans(r, KindModel, StepDecide)
	if len(m) != 1 || m[0].Attrs["cut_by_give_up"] != true || len(h.spans(r, KindBackoff, "")) != 0 {
		t.Fatalf("decide spans %+v, backoffs %d: the cut call must be marked and not retried", m, len(h.spans(r, KindBackoff, "")))
	}
}

// dayClock is wall time plus an offset the test moves, given to the limiter
// and the pipeline both, so a test can jump 20 minutes between requests.
type dayClock struct {
	mu  sync.Mutex
	off time.Duration
}

func (c *dayClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.off)
}

func (c *dayClock) skip(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.off += d
}

// dailyHarness: the limit policy on, a daily need configured, and the
// first draft call refused by a daily 429 that says 199,345 of 200,000
// tokens are used.
func dailyHarness(t *testing.T, chunks []Chunk) (*harness, *dayClock) {
	var hit atomic.Bool
	script := func(c fakeCall) fakeReply {
		if c.Step == StepDraft && !hit.Swap(true) {
			return fakeReply{Status: 429, Body: tpdBody(199345, 1150, "4m43s"), Header: map[string]string{"retry-after": "283"}}
		}
		return happy(c)
	}
	h := newHarness(t, script, func(c *Config) {
		c.Degrade = Degrade{From: "s512-ts-k5", To: "s256-ts-k5", ReserveMS: 3500}
		c.DailyNeed = map[string]map[string]int{c.Models.Decide: {"s512-ts-k5": 3501}, c.Models.Verify: {"s512-ts-k5": 2395}}
	})
	h.retr.chunks = chunks
	h.p.WithFallback(Setting{Name: "s256-ts-k5", Size: 256, Fields: "title_section", K: 5}, &fakeRetriever{chunks: testChunks})
	clk := &dayClock{}
	h.p.lim.now, h.p.now = clk.now, clk.now
	return h, clk
}

// askNow is ask with the arrival on the harness's clock.
func (h *harness) askNow(q string) *Result {
	h.t.Helper()
	reqSeq++
	res := h.p.Run(context.Background(), fmt.Sprintf("eval-test-%03d", reqSeq), "eval-test", Question{ID: "Q01", Text: q}, h.p.now())
	if err := h.out.Write(res); err != nil {
		h.t.Fatal(err)
	}
	return res
}

var untilRe = regexp.MustCompile(`spent until (\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)`)

func budgetUntil(t *testing.T, r *Result) string {
	t.Helper()
	m := untilRe.FindStringSubmatch(r.Error)
	if r.Status != StatusRateLimited || m == nil || !strings.Contains(r.Reply, "today's model budget") {
		t.Fatalf("%s: status %s, error %q, reply %q: want the budget reply", r.RequestID, r.Status, r.Error, r.Reply)
	}
	return m[1]
}

// After a daily 429 with Used 199,345 (655 of 200,000 left), requests are
// refused with no model call until the configured daily need (3,501 here)
// fits: 2,846 more tokens at 200,000/86,400 a second is 1,229.5 s. Every reply until then names that time, the 429's own included
// (its retry-after, 4m43s, is only when its 1,150 tokens would fit).
func TestDailyRefusesUntilAWholeAnswerFits(t *testing.T) {
	h, clk := dailyHarness(t, testChunks)
	big := h.cfg.Models.Decide
	r1 := h.askNow(testQuestion)
	at429 := h.p.now()
	var d *DailyBudgetError
	if !errors.As(h.p.lim.DailyFits(big, 3501), &d) || !d.Modelled {
		t.Fatal("no modelled daily budget after the 429")
	}
	if gap := d.Until.Sub(at429).Seconds(); gap < 1229 || gap > 1229.5 {
		t.Fatalf("a whole answer fits %.2f s after the 429, want 1,229.5 s", gap)
	}
	clock := "(after " + d.Until.UTC().Format("15:04 UTC") + ")"
	if r1.Status != StatusRateLimited || !r1.DailyLimited || !strings.Contains(r1.Reply, "about 20 minutes "+clock) {
		t.Fatalf("the 429's own reply %q (%s): want about 20 minutes %s", r1.Reply, r1.Error, clock)
	}
	calls := h.llm.count("")
	for _, skip := range []time.Duration{0, d.Until.Sub(at429) - 2*time.Second} {
		clk.skip(skip)
		r := h.askNow(testQuestion)
		if budgetUntil(t, r) != d.Until.UTC().Format(time.RFC3339) || !strings.Contains(r.Reply, clock) || h.llm.count("") != calls {
			t.Fatalf("%s: reply %q, %d calls made; want refused before any call, %s", r.RequestID, r.Reply, h.llm.count("")-calls, clock)
		}
	}
	clk.skip(3 * time.Second)
	if r := h.askNow(testQuestion); r.Status != StatusOK || h.llm.count(StepDecide) == 0 {
		t.Fatalf("once a whole answer fits: status %s (%s)", r.Status, r.Error)
	}
	// That answer's tokens count against the day: the next request waits again.
	if r := h.askNow(testQuestion); r.Status != StatusRateLimited {
		t.Fatalf("right after an answer used the refill: status %s", r.Status)
	}
}

// The check before decide uses decide's and draft's estimate. With a long
// context that is more than the configured need, so a request let through
// by the need spends its understand call but not decide's tokens: it is refused before
// decide, and the requests after it are refused before understand with the
// same time.
func TestDailyCheckBeforeDecideGatesTheRequestsAfter(t *testing.T) {
	h, clk := dailyHarness(t, bigChunks)
	big := h.cfg.Models.Decide
	h.askNow(testQuestion)
	var d *DailyBudgetError
	if !errors.As(h.p.lim.DailyFits(big, 3501), &d) {
		t.Fatal("no daily refusal after the 429")
	}
	clk.skip(d.Until.Sub(h.p.now()) + time.Second)
	und, dec := h.llm.count(StepUnderstand), h.llm.count(StepDecide)
	r2 := h.askNow(testQuestion)
	until2 := budgetUntil(t, r2)
	pol := h.spans(r2, KindLocal, "policy")
	if h.llm.count(StepUnderstand) != und+1 || h.llm.count(StepDecide) != dec || len(pol) != 1 || pol[0].Attrs["decision"] != "daily budget spent" {
		t.Fatalf("understand calls +%d, decide calls +%d, policy %+v: want refused before decide",
			h.llm.count(StepUnderstand)-und, h.llm.count(StepDecide)-dec, pol)
	}
	if until2 <= d.Until.UTC().Format(time.RFC3339) {
		t.Fatalf("refused before decide until %s, not after the need's %s", until2, d.Until.UTC().Format(time.RFC3339))
	}
	calls := h.llm.count("")
	r3 := h.askNow(testQuestion)
	if budgetUntil(t, r3) != until2 || h.llm.count("") != calls {
		t.Fatalf("next request: until %s, %d calls; want %s and none", budgetUntil(t, r3), h.llm.count("")-calls, until2)
	}
}
