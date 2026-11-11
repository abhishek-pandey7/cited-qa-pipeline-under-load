package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"the-relay/internal/groq"
)

const fakeKey = "gsk_fake_key_for_tests_0123456789"

func TestStoreCapSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := openStore(path, 3, 1_000_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.reserve("m", 2, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := st.reserve("m", 2, 10); !errors.Is(err, errCallCap) {
		t.Fatalf("reserving past the cap: %v", err)
	}
	st2, err := openStore(path, 3, 1_000_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if st2.calls() != 2 {
		t.Fatalf("counter after restart = %d, want 2", st2.calls())
	}
	if _, err := st2.reserve("m", 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.reserve("m", 1, 10); !errors.Is(err, errCallCap) {
		t.Fatalf("after restart: %v", err)
	}
	// The log's line count is a floor: a deleted state file can't reset the cap.
	os.Remove(path)
	st3, err := openStore(path, 3, 1_000_000, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st3.reserve("m", 1, 10); !errors.Is(err, errCallCap) {
		t.Fatalf("after deleting state: %v", err)
	}
}

func TestStoreTokenCap(t *testing.T) {
	st, err := openStore(filepath.Join(t.TempDir(), "s.json"), 100, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := st.reserve("a", 1, 600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.reserve("a", 1, 600); !errors.Is(err, errTokenCap) {
		t.Fatalf("in-flight tokens not counted: %v", err)
	}
	if err := st.charge(ts[0], 300, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.reserve("a", 1, 600); err != nil {
		t.Fatalf("300 used + 600 should fit under 1000: %v", err)
	}
	if _, err := st.reserve("b", 1, 900); err != nil {
		t.Fatalf("other model has its own cap: %v", err)
	}
}

func TestPlanFitsTheCap(t *testing.T) {
	cfg := defaultConfig()
	n, total, err := planCalls(cfg, 60, testOrder)
	if err != nil || n != 5 || total != 60 {
		t.Fatalf("fresh plan: n=%d total=%d err=%v", n, total, err)
	}
	cfg.latencyN = 20
	if _, _, err := planCalls(cfg, 60, testOrder); err == nil {
		t.Fatal("20 per model under a 60 cap should be refused")
	}
	if n, total, err := planCalls(cfg, 90, testOrder); err != nil || n != 20 || total != 90 {
		t.Fatalf("cap 90: n=%d total=%d err=%v", n, total, err)
	}
}

func TestPacerWaitsForRefill(t *testing.T) {
	now := time.Unix(0, 0)
	p := newPacer(8000, func() time.Time { return now })
	h := http.Header{}
	h.Set("x-ratelimit-limit-tokens", "8000")
	h.Set("x-ratelimit-remaining-tokens", "2000")
	p.observe("m", &groq.Record{Status: 200, Headers: h})
	// Need 4,400 (4,000 + 10% margin), have 2,000, refill 133.3/s: 18 s.
	if d := p.delay("m", 4000); math.Abs(d.Seconds()-18) > 0.01 {
		t.Fatalf("delay %v, want 18s", d)
	}
	if d := p.idleDelay("m", 61*time.Second); d != 61*time.Second {
		t.Fatalf("idle delay %v", d)
	}
	p.share("m", "n")
	if d := p.delay("n", 4000); math.Abs(d.Seconds()-18) > 0.01 {
		t.Fatalf("shared bucket not used: %v", d)
	}
}

// fakeClock is the runner's clock in the end-to-end test. Sleeping advances
// it instantly, so 61-second waits take no real time.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Sleep(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type use struct {
	at     time.Time
	tokens int
}

// fakeGroq imitates the parts of Groq the probe relies on. Each model has its
// own budgets: RPM 30 over a sliding minute, TPM 8,000 (input counted when a
// call is admitted, output when it ends; cached input never counted), RPD
// 1,000. A request larger than the TPM limit gets 413. A repeated
// "[cache-test" prefix reports 2,048 cached tokens.
type fakeGroq struct {
	clock *fakeClock
	mu    sync.Mutex
	reqs  map[string][]time.Time
	day   map[string]int
	toks  map[string][]use
	seen  map[string]bool
}

func (f *fakeGroq) windowLocked(model string, now time.Time) (reqs []time.Time, tokens int) {
	cut := now.Add(-time.Minute)
	for _, t := range f.reqs[model] {
		if t.After(cut) {
			reqs = append(reqs, t)
		}
	}
	f.reqs[model] = reqs
	for _, u := range f.toks[model] {
		if u.at.After(cut) {
			tokens += u.tokens
		}
	}
	return reqs, tokens
}

func (f *fakeGroq) headersLocked(w http.ResponseWriter, model string, tokens int) {
	h := w.Header()
	h.Set("x-ratelimit-limit-requests", "1000")
	h.Set("x-ratelimit-remaining-requests", fmt.Sprint(1000-f.day[model]))
	h.Set("x-ratelimit-reset-requests", "1m26.4s")
	h.Set("x-ratelimit-limit-tokens", "8000")
	h.Set("x-ratelimit-remaining-tokens", fmt.Sprint(max(0, 8000-tokens)))
	h.Set("x-ratelimit-reset-tokens", "7.5s")
}

func (f *fakeGroq) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+fakeKey {
		http.Error(w, `{"error":{"message":"Invalid API Key"}}`, http.StatusUnauthorized)
		return
	}
	var body struct {
		Model    string         `json:"model"`
		Messages []groq.Message `json:"messages"`
		Stream   bool           `json:"stream"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Stream || len(body.Messages) == 0 {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		return
	}
	chars := 0
	for _, m := range body.Messages {
		chars += len(m.Content)
	}
	prompt := chars/4 + 20
	now := f.clock.Now()

	f.mu.Lock()
	reqs, tokens := f.windowLocked(body.Model, now)
	if prompt > 8000 {
		f.headersLocked(w, body.Model, tokens)
		f.mu.Unlock()
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		fmt.Fprintf(w, `{"error":{"message":"Request too large for model %s in organization org_fake on tokens per minute (TPM): Limit 8000, Requested %d, please reduce your message size and try again.","type":"tokens","code":"rate_limit_exceeded"}}`, body.Model, prompt)
		return
	}
	if len(reqs) >= 30 {
		ra := int(math.Ceil(reqs[0].Add(time.Minute).Sub(now).Seconds()))
		f.headersLocked(w, body.Model, tokens)
		f.mu.Unlock()
		w.Header().Set("retry-after", fmt.Sprint(ra))
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprintf(w, `{"error":{"message":"Rate limit reached for model %s in organization org_fake on requests per minute (RPM): Limit 30, Used 30, Requested 1. Please try again in %ds.","type":"requests","code":"rate_limit_exceeded"}}`, body.Model, ra)
		return
	}
	cached := 0
	if first := body.Messages[0].Content; strings.HasPrefix(first, "[cache-test") {
		key := first + body.Messages[len(body.Messages)-1].Content[:200]
		if f.seen[key] {
			cached = 2048
		}
		f.seen[key] = true
	}
	f.reqs[body.Model] = append(f.reqs[body.Model], now)
	f.day[body.Model]++
	f.toks[body.Model] = append(f.toks[body.Model], use{now, prompt - cached})
	f.headersLocked(w, body.Model, tokens+prompt-cached)
	f.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl := w.(http.Flusher)
	usage := fmt.Sprintf(`{"queue_time":0.01,"prompt_tokens":%d,"prompt_time":0.02,"completion_tokens":30,"completion_time":0.05,"total_tokens":%d,"total_time":0.07,"completion_tokens_details":{"reasoning_tokens":12},"prompt_tokens_details":{"cached_tokens":%d}}`, prompt, prompt+30, cached)
	for _, c := range []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant","content":""}}],"x_groq":{"id":"req_x"}}`,
		`{"choices":[{"index":0,"delta":{"reasoning":"Thinking "}}]}`,
		`{"choices":[{"index":0,"delta":{"reasoning":"briefly."}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"OK"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":` + usage + `,"x_groq":{"id":"req_x","usage":` + usage + `}}`,
		`[DONE]`,
	} {
		fmt.Fprintf(w, "data: %s\n\n", c)
		fl.Flush()
	}
	f.mu.Lock()
	f.toks[body.Model] = append(f.toks[body.Model], use{f.clock.Now(), 30})
	f.mu.Unlock()
}

func TestProbeEndToEndAgainstFakeGroq(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)}
	fake := &fakeGroq{clock: clock, reqs: map[string][]time.Time{}, day: map[string]int{}, toks: map[string][]use{}, seen: map[string]bool{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	cfg := defaultConfig()
	cfg.dir, cfg.baseURL, cfg.timeout = t.TempDir(), srv.URL, 10*time.Second
	var out bytes.Buffer
	d := deps{key: fakeKey, now: clock.Now, sleep: clock.Sleep, out: &out, errOut: &out}
	if err := run(context.Background(), cfg, d, nil); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	summary := out.String()
	if testing.Verbose() {
		t.Log("\n" + summary)
	}

	recs, err := readRecords(filepath.Join(cfg.dir, "probe.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := openStore(filepath.Join(cfg.dir, "probe_state.json"), 60, 150_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 60 || st.calls() != 60 {
		t.Fatalf("%d records, counter %d; want 60 and 60\n%s", len(recs), st.calls(), summary)
	}
	for _, want := range []string{
		"separate daily request budgets",
		"separate per-minute token budgets",
		"Not reserved up front",
		"only actual usage was counted",
		"returned HTTP 413 (TPM)",
		"did not spend tokens",
		"accepted 30",
		"It works at retry-after, not before.",
		"No refusals point to an in-flight limit",
		"Cached tokens did not count toward the per-minute limit.",
		"Error bodies include your organization ID",
		"Key leak check: no file",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary is missing %q", want)
		}
	}
	if strings.Contains(summary, "Inconclusive") {
		t.Errorf("unexpected inconclusive finding:\n%s", summary)
	}
	for _, name := range []string{"probe.jsonl", "probe_state.json"} {
		b, _ := os.ReadFile(filepath.Join(cfg.dir, name))
		if bytes.Contains(b, []byte(fakeKey)) || bytes.Contains(b, []byte("Bearer")) {
			t.Fatalf("%s leaks the key", name)
		}
	}

	// Everything is done: a plain rerun makes no calls, and a forced rerun
	// is refused by the cap before any call.
	out.Reset()
	if err := run(context.Background(), cfg, d, nil); err != nil || !strings.Contains(out.String(), "Nothing to run") {
		t.Fatalf("rerun: %v\n%s", err, out.String())
	}
	cfg.redo, cfg.only = true, "t0"
	if err := run(context.Background(), cfg, d, nil); err == nil || !strings.Contains(err.Error(), "call cap") {
		t.Fatalf("forced rerun past the cap: %v", err)
	}
	if n, _ := countLines(filepath.Join(cfg.dir, "probe.jsonl")); n != 60 {
		t.Fatalf("calls were made past the cap: %d lines", n)
	}
}

func intp(v int) *int { return &v }

func TestEstimateForAimsAtRealTokens(t *testing.T) {
	// No history: the measured 0.79 ratio.
	if got, _ := estimateFor(9500, nil); got != 12026 {
		t.Fatalf("fallback estimate = %d, want 12026", got)
	}
	// History on the line real = 0.75*est + 50 must be inverted exactly.
	var hist []*groq.Record
	for _, est := range []int{3000, 4000, 9600} {
		hist = append(hist, &groq.Record{Status: 200, PromptTokensEst: est, PromptTokens: intp(est*3/4 + 50)})
	}
	// Small calls, failures and calls without usage are ignored.
	hist = append(hist,
		&groq.Record{Status: 200, PromptTokensEst: 700, PromptTokens: intp(650)},
		&groq.Record{Status: 413, PromptTokensEst: 12000},
		&groq.Record{Status: 200, PromptTokensEst: 5000})
	got, how := estimateFor(9500, hist)
	if got != 12600 || !strings.Contains(how, "fit over 3 earlier calls") {
		t.Fatalf("estimateFor = %d (%s), want 12600 from a fit over 3 calls", got, how)
	}
}

func TestT3SummaryMarksUndersizedAttempt(t *testing.T) {
	h := func(rem string) http.Header {
		x := http.Header{}
		x.Set("x-ratelimit-limit-tokens", "8000")
		x.Set("x-ratelimit-remaining-tokens", rem)
		return x
	}
	recs := []*groq.Record{
		// The first attempt as recorded: accepted at 7,436 real tokens.
		{Test: "t3", Label: "oversize", CallNo: 49, Status: 200, PromptTokensEst: 9620, PromptTokens: intp(7436), Headers: h("500")},
		{Test: "t3", Label: "follow", CallNo: 50, Status: 200, PromptTokensEst: 20, PromptTokens: intp(89), Headers: h("552")},
		// The rerun: rejected with 413.
		{Test: "t3", Label: "oversize", CallNo: 91, Status: 413, PromptTokensEst: 12326, Headers: h("8000"), LimitKind: "TPM",
			ErrorBody: `{"error":{"message":"Request too large for model openai/gpt-oss-20b on tokens per minute (TPM): Limit 8000, Requested 9512, please reduce your message size and try again."}}`},
		{Test: "t3", Label: "follow", CallNo: 92, Status: 200, PromptTokensEst: 20, PromptTokens: intp(89), Headers: h("7960")},
	}
	s := analyzeT3(recs, 8000)
	text := strings.Join(s.lines, "\n")
	for _, want := range []string{
		"Invalid attempt #49/#50, kept in probe.jsonl but not used",
		"counted as 7436 real tokens, under the 8000 limit",
		`#91: a 9512-token request ("Requested" in the error; chars/4 estimate 12326) against a limit of 8000 returned HTTP 413 (TPM)`,
		"The follow-up #92 saw 7960 of 8000 tokens remaining.",
		"The rejected request did not spend tokens.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("summary is missing %q\n%s", want, text)
		}
	}
	if len(s.unsure) != 0 {
		t.Errorf("a valid rerun should leave nothing to check by hand: %v", s.unsure)
	}

	// With only the first attempt, the summary must call it invalid, not a finding.
	s = analyzeT3(recs[:2], 8000)
	text = strings.Join(s.lines, "\n")
	if !strings.Contains(text, "#49 is invalid") || strings.Contains(text, "rejected request") {
		t.Errorf("first attempt alone:\n%s", text)
	}
}
