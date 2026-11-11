package loadtest

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"the-relay/internal/relay"
	"the-relay/internal/standin"
)

func TestUniformSchedule(t *testing.T) {
	s := Scenario{N: 5, RateXCapacity: 0.5}
	got := s.Schedule(2) // 1 a minute
	want := []time.Duration{0, time.Minute, 2 * time.Minute, 3 * time.Minute, 4 * time.Minute}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

func TestBurstSchedule(t *testing.T) {
	s := Scenario{N: 100, Burst: &Burst{BaseIntervalS: 60, AtMin: []float64{2, 17, 32, 47}, Size: 10, GapS: 2}}
	got := s.Schedule(2.29)
	if len(got) != 100 || !slices.IsSorted(got) {
		t.Fatalf("%d arrivals, sorted %v", len(got), slices.IsSorted(got))
	}
	inBurst := 0
	for _, o := range got {
		for _, at := range s.Burst.AtMin {
			if start := time.Duration(at * float64(time.Minute)); o >= start && o <= start+18*time.Second {
				inBurst++
				break
			}
		}
	}
	// 40 burst arrivals, plus base arrivals that land on a burst's minute.
	if inBurst < 40 || inBurst > 44 {
		t.Fatalf("%d arrivals inside bursts", inBurst)
	}
	// The smoke check (first 10) includes the first burst.
	p := MakePlan(s, Capacity{PerMin: 2.29, TokensPerRequest: map[string]float64{"m": 3500}}, "m", 200000, 10)
	if p.Requests != 10 || p.Offsets[9] > 2*time.Minute+20*time.Second || p.Offsets[1] != time.Minute {
		t.Fatalf("smoke offsets %v", p.Offsets)
	}
}

func TestDailyBudgetPlan(t *testing.T) {
	c := Capacity{PerMin: 2.29, TokensPerRequest: map[string]float64{"m": 3500}}
	s := Scenario{Name: "daily", N: 100, RateXCapacity: 0.7, DailyBudgetRequests: 50}
	if p := MakePlan(s, c, "m", 200000, 0); math.Abs(p.DailySpent-0.125) > 1e-9 {
		t.Fatalf("daily spent %.4f, want 0.125 (50 x 3,500 of 200,000 left)", p.DailySpent)
	}
	if p := MakePlan(s, c, "m", 200000, 10); p.Scenario.DailyBudgetRequests != 5 || math.Abs(p.DailySpent-0.9125) > 1e-9 {
		t.Fatalf("smoke: budget %d, spent %.4f", p.Scenario.DailyBudgetRequests, p.DailySpent)
	}
	// limit_scale halves the per-minute limits only: the daily budget stays
	// 200,000, so 20 requests' worth (70,000) left is 65% spent.
	s.LimitScale, s.DailyBudgetRequests = 0.5, 20
	if p := MakePlan(s, c, "m", 200000, 0); math.Abs(p.DailySpent-0.65) > 1e-9 || p.EffectiveCapMin != 2.29*0.5 {
		t.Fatalf("halved: spent %.4f capacity %.3f", p.DailySpent, p.EffectiveCapMin)
	}
}

func TestMeasureCapacity(t *testing.T) {
	trace := `{"request_id":"a","kind":"model","attrs":{"model":"big","prompt_tokens":2500,"completion_tokens":500}}
{"request_id":"a","kind":"model","attrs":{"model":"small","prompt_tokens":1000,"completion_tokens":100}}
{"request_id":"a","kind":"request","attrs":{"source":"real","setting":"s512-ts-k5","scenario":"eval-steady"}}
{"request_id":"b","kind":"model","attrs":{"model":"big","prompt_tokens":3500,"completion_tokens":500}}
{"request_id":"b","kind":"model","attrs":{"model":"small","prompt_tokens":1000,"completion_tokens":100}}
{"request_id":"b","kind":"request","attrs":{"source":"real","setting":"s512-ts-k5","scenario":"eval-steady"}}
{"request_id":"c","kind":"model","attrs":{"model":"big","prompt_tokens":99999,"completion_tokens":0}}
{"request_id":"c","kind":"request","attrs":{"source":"stand-in","setting":"s512-ts-k5","scenario":"eval-steady"}}
`
	p := filepath.Join(t.TempDir(), "traces.jsonl")
	if err := os.WriteFile(p, []byte(trace), 0o644); err != nil {
		t.Fatal(err)
	}
	limits := map[string]standin.Limits{"big": {RPM: 30, TPM: 8000}, "small": {RPM: 30, TPM: 8000}}
	c, err := MeasureCapacity([]string{p}, "s512-ts-k5", limits)
	if err != nil {
		t.Fatal(err)
	}
	if c.Requests != 2 || c.TokensPerRequest["big"] != 3500 || math.Abs(c.PerMin-8000.0/3500) > 1e-9 || !strings.Contains(c.Bound, "big tokens per minute") {
		t.Fatalf("%+v", c)
	}
}

func TestSummarize(t *testing.T) {
	rs := []*relay.Result{
		{Status: relay.StatusOK, TotalMS: 3000},
		{Status: relay.StatusOK, TotalMS: 5000, Degraded: true, Retries: 1},
		{Status: relay.StatusRateLimited, TotalMS: 400},
		{Status: relay.StatusRateLimited, TotalMS: 10, DailyLimited: true, Reply: "budget reply"},
		nil,
	}
	s := Summarize("x", rs, map[string]any{})
	if s.N != 4 || s.Degraded != 1 || s.Dropped != 1 || s.BudgetReplies != 1 || s.Retries != 1 || s.BudgetReply != "budget reply" || s.OKP50 != 3000 {
		t.Fatalf("%+v", s)
	}
}

// config/load.json loads, and every scenario has a plan with at least 100 requests.
func TestLoadConfig(t *testing.T) {
	f, err := Load(filepath.Join("..", "..", "config", "load.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := Capacity{PerMin: 2.29, TokensPerRequest: map[string]float64{f.TPMModel: 3501}}
	names := map[string]bool{}
	for _, s := range f.Scenarios {
		names[s.Name] = true
		if p := MakePlan(s, c, f.TPMModel, 200000, 0); p.Requests < 100 {
			t.Errorf("%s: %d requests", s.Name, p.Requests)
		}
	}
	// The daily limit is off where the brief's scenario is about the
	// per-minute limits, and on in daily, overload and the retry pair.
	for _, sc := range f.Scenarios {
		wantOff := sc.Name == "steady" || sc.Name == "burst" || sc.Name == "halved"
		if sc.dailyOn() == wantOff {
			t.Errorf("%s: daily limit on = %v", sc.Name, sc.dailyOn())
		}
		if sc.Name == "halved" && sc.Limits(0) != "per-minute limits x0.50, daily limit off" {
			t.Errorf("halved: %q", sc.Limits(0))
		}
	}
	if len(f.PatienceS) != 2 || f.PatienceS[0] != 5 || f.PatienceS[1] != 30 || f.Scenarios[0].patience != [2]float64{5, 30} {
		t.Errorf("patience %v, scenario's %v", f.PatienceS, f.Scenarios[0].patience)
	}
	for _, want := range []string{"steady", "burst", "overload", "halved", "daily", "overload-faults-retries", "overload-faults-noretries"} {
		if !names[want] {
			t.Errorf("no %s scenario", want)
		}
	}
}

// Patience is drawn uniformly in range, the same for the same seed and N,
// and a smoke check gets the full run's first draws.
func TestPatienceDraws(t *testing.T) {
	c := Capacity{PerMin: 2.29, TokensPerRequest: map[string]float64{"m": 3500}}
	a := Scenario{Name: "a", N: 100, RateXCapacity: 3, Seed: 16}.WithPatience(5, 30)
	b := Scenario{Name: "b", N: 100, RateXCapacity: 3, Seed: 16}.WithPatience(5, 30)
	pa, pb := MakePlan(a, c, "m", 200000, 0), MakePlan(b, c, "m", 200000, 0)
	if len(pa.Patience) != 100 || !slices.Equal(pa.Patience, pb.Patience) {
		t.Fatalf("same seed, different draws")
	}
	lo, hi := slices.Min(pa.Patience), slices.Max(pa.Patience)
	if lo < 5*time.Second || hi > 30*time.Second || hi-lo < 15*time.Second {
		t.Fatalf("draws from %v to %v", lo, hi)
	}
	if smoke := MakePlan(a, c, "m", 200000, 10); !slices.Equal(smoke.Patience, pa.Patience[:10]) {
		t.Fatal("the smoke check's draws aren't the full run's first 10")
	}
	if p := MakePlan(Scenario{Name: "x", N: 5, RateXCapacity: 1, Seed: 16}, c, "m", 200000, 0); p.Patience != nil {
		t.Fatal("no range, but patience drawn")
	}
}

// Given-up timeouts are counted apart from other timeouts, with their
// tokens; peak in flight counts overlapping requests.
func TestSummarizeGivenUpAndInFlight(t *testing.T) {
	t0 := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	rs := []*relay.Result{
		{Status: relay.StatusOK, TotalMS: 3000, Arrival: t0, TokensIn: 4000, TokensOut: 300},
		{Status: relay.StatusTimeout, GivenUp: true, TotalMS: 8000, Arrival: t0.Add(time.Second), TokensIn: 3000, TokensOut: 200, CutTokensEst: 2000},
		{Status: relay.StatusTimeout, TotalMS: 30000, Arrival: t0.Add(2 * time.Second)},
		{Status: relay.StatusOK, TotalMS: 1000, Arrival: t0.Add(40 * time.Second), TokensIn: 4000, TokensOut: 300},
	}
	s := Summarize("x", rs, map[string]any{"client_closed_tokens": int64(2100)})
	if s.GivenUp != 1 || s.Status["given_up"] != 1 || s.Status[relay.StatusTimeout] != 1 || s.GivenUpTokens != 3200 || s.GivenUpCutTokensEst != 2000 {
		t.Fatalf("%+v", s)
	}
	if s.PeakInFlight != 3 || s.StandinClientClosedTokens != 2100 || s.Pct("given_up") != 25 || s.TokensPerAnswer() != 5900 {
		t.Fatalf("peak %d, client closed %d, given up %.0f%%, tokens per answer %.0f", s.PeakInFlight, s.StandinClientClosedTokens, s.Pct("given_up"), s.TokensPerAnswer())
	}
	if js, err := json.Marshal(Summarize("empty", nil, map[string]any{}).ForJSON()); err != nil || len(js) < 10 {
		t.Fatalf("summary.json of an empty run: %v", err)
	}
}

// The memory watch logs lines and keeps a running scenario's peak.
func TestMemWatch(t *testing.T) {
	var buf strings.Builder
	var mu sync.Mutex
	m := NewMemWatch(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	m.Every, m.LogEvery = 10*time.Millisecond, 0
	ctx, cancel := context.WithCancel(context.Background())
	m.Begin("x")
	go m.Run(ctx)
	time.Sleep(60 * time.Millisecond)
	p := m.End("x")
	cancel()
	mu.Lock()
	log := buf.String()
	mu.Unlock()
	if p.Samples < 3 || p.HeapAllocMB <= 0 || p.SysMB < p.HeapAllocMB || !strings.Contains(log, "runner heap") || !strings.Contains(log, "running 1 [x]") {
		t.Fatalf("peak %+v, log %q", p, log)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
