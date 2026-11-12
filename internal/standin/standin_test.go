package standin

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

const (
	big   = "openai/gpt-oss-120b"
	small = "openai/gpt-oss-20b"
	key   = "gsk_standin_test_key_0123456789"
)

// fixedTiming makes every sample its median, so timing is predictable.
func fixedTiming() Timing {
	return Timing{
		QueueMS: Quantiles{100, 100}, HeadersAfterMS: 20,
		FirstReasoning:    Linear1{Intercept: 50},
		FirstContent:      Linear2{Intercept: 200, PerPromptToken: 0.1, PerReasonToken: 1},
		FirstContentResid: Quantiles{0, 0}, ContentTokensPerS: Quantiles{500, 500},
	}
}

func testConfig() *Config {
	m := func() *ModelConfig {
		return &ModelConfig{Limits: Limits{RPM: 30, TPM: 8000, RPD: 1000, TPD: 200000}, Timing: fixedTiming(), Load: Load{Slots: 8, SlowdownPerExtra: 0.05}}
	}
	c := &Config{Models: map[string]*ModelConfig{big: m(), small: m()}, LimitsEnabled: true, LimitScale: 1,
		PromptTokensFit: Linear1{Slope: 1}, RetryAfter413S: 12, TimeScale: 0.2, Seed: 1,
		Faults: Faults{ErrorStatus: 503, DropAfterChunks: 3, SlowGapMS: 300}}
	if err := c.Validate(); err != nil {
		panic(err)
	}
	return c
}

func start(t *testing.T, cfg *Config, replay Replay) (*Server, string) {
	t.Helper()
	srv := New(cfg, replay, nil)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return srv, hs.URL + "/openai/v1"
}

func request(model, system, user string) groq.Request {
	return groq.Request{Model: model, Messages: []groq.Message{{Role: "system", Content: system}, {Role: "user", Content: user}},
		MaxCompletionTokens: 256, ReasoningEffort: "low", IncludeUsage: true}
}

// recorded is a replay entry as the pipeline's cache stores one.
func recorded(content, reasoning string, prompt, completion, reasoningTokens int) *groq.Record {
	u := fmt.Sprintf(`{"queue_time":0.3,"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,"completion_tokens_details":{"reasoning_tokens":%d}}`,
		prompt, completion, prompt+completion, reasoningTokens)
	return &groq.Record{Status: 200, FinishReason: "stop", Content: content, Reasoning: reasoning, Usage: json.RawMessage(u)}
}

func stream(t *testing.T, url string, req groq.Request) *groq.Record {
	t.Helper()
	return groq.NewClient(url, key).Stream(context.Background(), req)
}

func TestStreamsLikeGroq(t *testing.T) {
	req := request(big, "You are the draft step of a test.", "Question: what?")
	content, reasoning := "The schedule uses warmup_steps = 4000 [1706.03762v7#0026].", "Copy the number from the passage."
	// Time scale 1: at 0.2 the 20 content chunks come 0.4 ms apart, and
	// Windows timers can deliver them in one read (first content == end).
	cfg := testConfig()
	cfg.TimeScale = 1
	_, url := start(t, cfg, Replay{relay.CacheKey(req): recorded(content, reasoning, 500, 30, 10)})
	rec := stream(t, url, req)
	if rec.Status != 200 || rec.TransportError != "" || rec.FinishReason != "stop" {
		t.Fatalf("status %d finish %q error %q", rec.Status, rec.FinishReason, rec.TransportError)
	}
	if rec.Content != content || rec.Reasoning != reasoning {
		t.Fatalf("replayed content %q reasoning %q", rec.Content, rec.Reasoning)
	}
	// Role chunk, 10 reasoning tokens, 20 content tokens, then the final
	// chunk with x_groq usage and the usage chunk: Groq's "o r... c... u u".
	if want := "o" + strings.Repeat("r", 10) + strings.Repeat("c", 20) + "uu"; rec.ChunkKinds != want {
		t.Fatalf("chunk kinds %q, want %q", rec.ChunkKinds, want)
	}
	if !(*rec.FirstReasoningMS < *rec.FirstContentMS && *rec.FirstContentMS < rec.EndMS) {
		t.Fatalf("first reasoning %.1f, first content %.1f, end %.1f", *rec.FirstReasoningMS, *rec.FirstContentMS, rec.EndMS)
	}
	u, ok := rec.ParsedUsage()
	r, _ := u.ReasoningTokens()
	if !ok || u.PromptTokens != 500 || u.CompletionTokens != 30 || r != 10 || u.QueueTime < 0.09 {
		t.Fatalf("usage %+v", u)
	}
	var xg struct {
		ID    string          `json:"id"`
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(rec.XGroq, &xg) != nil || !strings.HasPrefix(xg.ID, "req_") || len(xg.Usage) == 0 {
		t.Fatalf("x_groq %s", rec.XGroq)
	}
	for _, h := range []string{"x-ratelimit-limit-requests", "x-ratelimit-remaining-requests", "x-ratelimit-reset-requests",
		"x-ratelimit-limit-tokens", "x-ratelimit-remaining-tokens", "x-ratelimit-reset-tokens", "x-request-id"} {
		if rec.Headers.Get(h) == "" {
			t.Errorf("no %s header", h)
		}
	}
	if rec.Headers.Get("x-standin-replay") != "hit" {
		t.Fatalf("x-standin-replay %q", rec.Headers.Get("x-standin-replay"))
	}
}

func TestMissGivesAMinimalReplyPerStep(t *testing.T) {
	srv, url := start(t, testConfig(), Replay{})
	rec := stream(t, url, request(big, "You are the decide step of an assistant.", "Question: how fast?\n\nParts:\n- speed"))
	var d struct{ Decision string }
	if rec.Headers.Get("x-standin-replay") != "miss" || json.Unmarshal([]byte(rec.Content), &d) != nil || d.Decision != "refuse" {
		t.Fatalf("decide miss: replay %q content %q", rec.Headers.Get("x-standin-replay"), rec.Content)
	}
	rec = stream(t, url, request(small, "You are the understand step of an assistant.", "Question: how fast is it?"))
	var u struct{ Parts []string }
	if json.Unmarshal([]byte(rec.Content), &u) != nil || len(u.Parts) != 1 || u.Parts[0] != "how fast is it?" {
		t.Fatalf("understand miss: %q", rec.Content)
	}
	if srv.Stats.Misses.Load() != 2 || srv.Stats.Hits.Load() != 0 {
		t.Fatalf("misses %d hits %d", srv.Stats.Misses.Load(), srv.Stats.Hits.Load())
	}
}

func TestTimingFollowsTheModel(t *testing.T) {
	cfg := testConfig()
	cfg.TimeScale = 1 // real time, so scheduler jitter isn't magnified
	req := request(big, "You are the draft step.", "Question: q")
	// prompt 500, reasoning 10, content 100 tokens:
	// first content = queue 100 + (200 + 0.1 x 500 + 1 x 10) = 360 ms; end = 360 + 100 / 500 per s = 560 ms.
	_, url := start(t, cfg, Replay{relay.CacheKey(req): recorded(strings.Repeat("x ", 100), "think", 500, 110, 10)})
	rec := stream(t, url, req)
	fc, end := *rec.FirstContentMS/cfg.TimeScale, rec.EndMS/cfg.TimeScale
	if math.Abs(fc-360) > 100 || math.Abs(end-560) > 120 {
		t.Fatalf("first content %.0f ms (want 360), end %.0f ms (want 560), in model time", fc, end)
	}
}

func TestGapGrowsWithOutputLength(t *testing.T) {
	cfg := testConfig()
	cfg.TimeScale = 1 // at 0.2, a Windows timer delay counts five times over
	short, long := request(big, "You are the draft step.", "Question: short"), request(big, "You are the draft step.", "Question: long")
	_, url := start(t, cfg, Replay{
		relay.CacheKey(short): recorded(strings.Repeat("a ", 20), "", 300, 20, 0),
		relay.CacheKey(long):  recorded(strings.Repeat("b ", 400), "", 300, 400, 0),
	})
	gap := func(req groq.Request) float64 {
		r := stream(t, url, req)
		return (r.EndMS - *r.FirstContentMS) / cfg.TimeScale
	}
	gs, gl := gap(short), gap(long)
	// 19 and 399 gaps at 500 tokens/s: 38 ms and 798 ms. Check the growth,
	// not an upper bound a slow timer can break.
	if gl < 650 || gl < 10*gs {
		t.Fatalf("gap %.0f ms for 20 tokens, %.0f ms for 400: want at least 650 ms and 10x", gs, gl)
	}
}

func TestSlotsQueueFIFOAndDecodeSlows(t *testing.T) {
	cfg := testConfig()
	cfg.TimeScale = 1 // real time: 50 ms arrivals stay well apart on Windows timers
	cfg.Models[big].Load = Load{Slots: 1, SlowdownPerExtra: 0}
	req := request(big, "You are the draft step.", "Question: q")
	_, url := start(t, cfg, Replay{relay.CacheKey(req): recorded(strings.Repeat("y ", 100), "", 300, 100, 0)})
	var wg sync.WaitGroup
	queues := make([]float64, 3)
	for i := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 50 * time.Millisecond)
			u, _ := stream(t, url, req).ParsedUsage()
			queues[i] = u.QueueTime * 1000
		}()
	}
	wg.Wait()
	// One slot: each waits for the ones before it. Service is about 450 ms;
	// arrivals are 50 ms apart. Sorted, so a late wake-up can't reorder them.
	q := slices.Clone(queues)
	slices.Sort(q)
	if !(q[0] < 200 && q[1] > q[0]+250 && q[2] > q[1]+250) {
		t.Fatalf("queue times %v ms: want each about one service time after the one before", queues)
	}

	// Decode slows as streams overlap: 100% per extra stream. Real time, as
	// above: at the default 0.2 a decode lasts about 150 ms, and on a busy
	// machine (go test ./... runs packages in parallel) the four streams'
	// starts spread enough that they barely overlap.
	cfg = testConfig()
	cfg.TimeScale = 1
	cfg.Models[big].Load = Load{Slots: 8, SlowdownPerExtra: 1}
	_, url = start(t, cfg, Replay{relay.CacheKey(req): recorded(strings.Repeat("y ", 200), "", 300, 200, 0)})
	decode := func(n int) float64 {
		var mu sync.Mutex
		var sum float64
		var wg sync.WaitGroup
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := stream(t, url, req)
				mu.Lock()
				sum += r.EndMS - *r.FirstContentMS
				mu.Unlock()
			}()
		}
		wg.Wait()
		return sum / float64(n)
	}
	one, four := decode(1), decode(4)
	if four < 2.5*one {
		t.Fatalf("decode %.0f ms alone, %.0f ms with 4 at once: should slow about 4x", one, four)
	}
}

func TestPerMinuteLimits(t *testing.T) {
	cfg := testConfig()
	cfg.Models[big].Limits.RPM = 3
	cfg.Models[big].Limits.TPM = 1000
	req := request(big, "You are the draft step.", "Question: q")
	_, url := start(t, cfg, Replay{relay.CacheKey(req): recorded("ok", "", 600, 30, 0)})

	r1 := stream(t, url, req)
	if r1.Status != 200 || r1.Headers.Get("x-ratelimit-remaining-tokens") != "400" {
		t.Fatalf("first: status %d remaining-tokens %q (want 1000 - 600 prompt)", r1.Status, r1.Headers.Get("x-ratelimit-remaining-tokens"))
	}
	// 600 more doesn't fit in what's left: a TPM 429 naming the prompt as "Requested".
	r2 := stream(t, url, req)
	// Used is 630 (600 prompt + 30 output) less what refilled since, at 1000 a minute.
	if r2.Status != 429 || r2.LimitKind != "TPM" || !regexp.MustCompile(`on tokens per minute \(TPM\): Limit 1000, Used 6[23]\d, Requested 600\.`).MatchString(r2.ErrorBody) {
		t.Fatalf("second: %d %s %s", r2.Status, r2.LimitKind, r2.ErrorBody)
	}
	// Requests per minute: a tiny prompt each, the 4th is refused.
	tiny := request(big, "You are the memory step.", "Question: q")
	var rec *groq.Record
	for range 3 {
		rec = stream(t, url, tiny)
	}
	if rec.Status != 429 || rec.LimitKind != "RPM" {
		t.Fatalf("after 4 requests at RPM 3: %d %s", rec.Status, rec.LimitKind)
	}
	want := "Rate limit reached for model `openai/gpt-oss-120b` in organization `org_standin` service tier `on_demand` on requests per minute (RPM): Limit 3, Used 3, Requested 1. Please try again in "
	if !strings.Contains(rec.ErrorBody, want) || !strings.HasSuffix(rec.ErrorBody, "\"type\":\"requests\",\"code\":\"rate_limit_exceeded\"}}\n") {
		t.Fatalf("RPM body %s", rec.ErrorBody)
	}
	// 3 a minute refills one request in 20 s; like the real one, no token headers.
	if rec.Headers.Get("retry-after") != "20" || rec.Headers.Get("x-ratelimit-limit-tokens") != "" || rec.Headers.Get("x-ratelimit-remaining-requests") == "" {
		t.Fatalf("RPM 429 headers %v", rec.Headers)
	}
}

func Test413IsTooLargeAndChargesNothing(t *testing.T) {
	cfg := testConfig()
	req := request(small, "You are the draft step.", "Question: big")
	_, url := start(t, cfg, Replay{relay.CacheKey(req): recorded("ok", "", 9556, 10, 0)})
	rec := stream(t, url, req)
	want := "Request too large for model `openai/gpt-oss-20b` in organization `org_standin` service tier `on_demand` on tokens per minute (TPM): Limit 8000, Requested 9556, please reduce your message size and try again. Need more tokens? Upgrade to Dev Tier today at https://console.groq.com/settings/billing"
	if rec.Status != 413 || !strings.Contains(rec.ErrorBody, want) || rec.Headers.Get("retry-after") != "12" {
		t.Fatalf("413: %d retry-after %q body %s", rec.Status, rec.Headers.Get("retry-after"), rec.ErrorBody)
	}
	if rec.Headers.Get("x-ratelimit-remaining-tokens") != "8000" || rec.Headers.Get("x-ratelimit-remaining-requests") != "1000" {
		t.Fatalf("a 413 was charged: %v", rec.Headers)
	}
	if relay.Classify(rec) != "too_large" {
		t.Fatalf("the pipeline classes it %q", relay.Classify(rec))
	}
}

func TestDailyBudgetSpentAndLimitScale(t *testing.T) {
	cfg := testConfig()
	cfg.DailySpent = 1
	_, url := start(t, cfg, Replay{})
	rec := stream(t, url, request(big, "You are the memory step.", "Question: q"))
	if rec.Status != 429 || rec.LimitKind != "RPD" || !rec.DailyLimit ||
		!strings.Contains(rec.ErrorBody, "on requests per day (RPD): Limit 1000, Used 1000, Requested 1.") {
		t.Fatalf("daily spent: %d %s daily=%v %s", rec.Status, rec.LimitKind, rec.DailyLimit, rec.ErrorBody)
	}
	if relay.Classify(rec) != "daily_limit" {
		t.Fatalf("the pipeline classes it %q", relay.Classify(rec))
	}

	// Halved: tokens per minute halve; requests per day (the requests
	// headers) don't.
	cfg = testConfig()
	cfg.LimitScale = 0.5
	_, url = start(t, cfg, Replay{})
	rec = stream(t, url, request(big, "You are the memory step.", "Question: q"))
	if rec.Headers.Get("x-ratelimit-limit-tokens") != "4000" || rec.Headers.Get("x-ratelimit-limit-requests") != "1000" {
		t.Fatalf("halved limits: %v", rec.Headers)
	}
}

// limit_scale is the brief's "per-minute limit halved": RPM and TPM and
// their refill scale, RPD and TPD and theirs don't.
func TestLimitScaleIsPerMinuteOnly(t *testing.T) {
	now := time.Now()
	ml := newModelLimits(Limits{RPM: 30, TPM: 8000, RPD: 1000, TPD: 200000}, 0.5, 0, true, now)
	if ml.limits != (Limits{RPM: 15, TPM: 4000, RPD: 1000, TPD: 200000}) {
		t.Fatalf("limits %+v", ml.limits)
	}
	for name, c := range map[string]struct {
		b              *bucket
		capacity, rate float64
	}{
		"rpm": {ml.rpm, 15, 15.0 / 60}, "tpm": {ml.tpm, 4000, 4000.0 / 60},
		"rpd": {ml.rpd, 1000, 1000.0 / 86400}, "tpd": {ml.tpd, 200000, 200000.0 / 86400},
	} {
		if c.b.capacity != c.capacity || math.Abs(c.b.rate-c.rate) > 1e-9 {
			t.Errorf("%s: capacity %.0f rate %.6f, want %.0f and %.6f", name, c.b.capacity, c.b.rate, c.capacity, c.rate)
		}
	}
}

// With daily limits off, a spent daily budget doesn't refuse, isn't
// charged, and its headers stay full; the per-minute limits still apply.
func TestDailyLimitsOff(t *testing.T) {
	cfg := testConfig()
	cfg.DailySpent, cfg.DailyLimitsOff = 1, true
	cfg.Models[big].Limits.RPM = 2
	_, url := start(t, cfg, Replay{})
	req := request(big, "You are the memory step.", "Question: q")
	for i := range 2 {
		rec := stream(t, url, req)
		if rec.Status != 200 || rec.Headers.Get("x-ratelimit-remaining-requests") != "1000" {
			t.Fatalf("call %d: %d, remaining-requests %q", i+1, rec.Status, rec.Headers.Get("x-ratelimit-remaining-requests"))
		}
	}
	if rec := stream(t, url, req); rec.Status != 429 || rec.LimitKind != "RPM" {
		t.Fatalf("third call in a minute at RPM 2: %d %s", rec.Status, rec.LimitKind)
	}
}

// A stand-in 429 and the saved real one (probe #79, org id redacted) go
// through the same pipeline code and must get the same decision.
func TestSame429DecisionAsTheRealOne(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "real_429_rpm.json"))
	if err != nil {
		t.Fatal(err)
	}
	var real groq.Record
	if err := json.Unmarshal(b, &real); err != nil {
		t.Fatal(err)
	}
	real.LimitKind, real.DailyLimit = groq.LimitKind(real.ErrorBody), groq.IsDailyKind(groq.LimitKind(real.ErrorBody))

	cfg := testConfig() // RPM 30, as measured
	_, url := start(t, cfg, Replay{})
	// 32 at once, as the probe's t45 burst was: 30 admitted, the rest refused.
	tiny := request(small, "You are the memory step.", "Question: q")
	recs := make([]*groq.Record, 32)
	var wg sync.WaitGroup
	for i := range recs {
		wg.Add(1)
		go func() { defer wg.Done(); recs[i] = stream(t, url, tiny) }()
	}
	wg.Wait()
	var sim *groq.Record
	for _, r := range recs {
		if r.Status == 429 {
			sim = r
		}
	}
	if sim == nil {
		t.Fatalf("no 429 among 32 requests at once at RPM 30")
	}

	type decision struct {
		Class      string
		Retry      bool
		Kind       string
		Daily      bool
		RPMLearned int
		BlockedFor time.Duration
	}
	decide := func(rec *groq.Record) decision {
		now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
		lim := relay.NewLimiter(func() time.Time { return now }, func(context.Context, time.Duration) error { return nil })
		g, err := lim.Acquire(context.Background(), rec.Model, relay.StepMemory, 10, 10)
		if err != nil {
			t.Fatal(err)
		}
		lim.Observe(g, rec)
		s := lim.Snapshot(rec.Model)
		cl := relay.Classify(rec)
		return decision{cl, relay.Retryable(cl), rec.LimitKind, rec.DailyLimit, s.RPM, s.BlockedFor}
	}
	r, s := decide(&real), decide(sim)
	if r != s {
		t.Fatalf("real 429 -> %+v\nstand-in 429 -> %+v", r, s)
	}
	if r.Class != "rate_limited" || !r.Retry || r.RPMLearned != 30 || r.BlockedFor != 2*time.Second {
		t.Fatalf("unexpected decision %+v", r)
	}
}

func TestFaults(t *testing.T) {
	req := request(big, "You are the draft step.", "Question: q")
	replay := Replay{relay.CacheKey(req): recorded(strings.Repeat("z ", 20), "think", 300, 30, 10)}

	cfg := testConfig()
	cfg.Faults.ErrorRate = 1
	_, url := start(t, cfg, replay)
	rec := stream(t, url, req)
	if rec.Status != 503 || !strings.Contains(rec.ErrorBody, `"message":"Service Unavailable"`) || relay.Classify(rec) != "server_error" || !relay.Retryable(relay.Classify(rec)) {
		t.Fatalf("error fault: %d %s class %s", rec.Status, rec.ErrorBody, relay.Classify(rec))
	}

	cfg = testConfig()
	cfg.Faults.DropRate = 1 // after 3 chunks
	_, url = start(t, cfg, replay)
	rec = stream(t, url, req)
	if rec.Status != 200 || rec.TransportError == "" || len(rec.ChunkKinds) != 4 || relay.Classify(rec) != "transport" {
		t.Fatalf("drop fault: status %d error %q kinds %q class %s", rec.Status, rec.TransportError, rec.ChunkKinds, relay.Classify(rec))
	}

	cfg = testConfig()
	cfg.Faults.SlowRate = 1 // 300 ms gaps, model time
	_, url = start(t, cfg, replay)
	rec = stream(t, url, req)
	if rec.Status != 200 || rec.TransportError != "" || rec.FinishReason != "stop" {
		t.Fatalf("slow fault should still succeed: %d %q", rec.Status, rec.TransportError)
	}
	if min := 30 * 300 * cfg.TimeScale; rec.EndMS < min {
		t.Fatalf("slow fault took %.0f ms; 30 gaps of 300 ms model time is at least %.0f", rec.EndMS, min)
	}

	cfg = testConfig()
	cfg.Faults.DelayRate, cfg.Faults.DelayMS = 1, 2000
	_, url = start(t, cfg, replay)
	rec = stream(t, url, req)
	if rec.Status != 200 || *rec.HeadersMS < 2000*cfg.TimeScale {
		t.Fatalf("delay fault: headers after %.0f ms", *rec.HeadersMS)
	}
}

func TestAuthIsRequired(t *testing.T) {
	_, url := start(t, testConfig(), Replay{})
	rec := groq.NewClient(url, "").Stream(context.Background(), request(big, "x", "y"))
	if rec.Status != 401 {
		t.Fatalf("no key: status %d", rec.Status)
	}
}

// The pipeline runs against the stand-in by changing only base_url.
func TestPipelineRunsAgainstTheStandin(t *testing.T) {
	_, url := start(t, testConfig(), Replay{})
	cfg := pipelineConfig(t, url)
	p := relay.NewPipeline(cfg, relay.Setting{Name: "s512-ts-k5"}, groq.NewClient(url, key), retriever{})
	r := p.Run(context.Background(), "standin-001", "eval-standin", relay.Question{ID: "Q01", Text: "How many warmup steps?"}, time.Now())
	// No recordings here, so decide's miss reply refuses.
	if r.Status != relay.StatusOK || r.Decision != "refuse" || r.ReplayMisses != 2 || r.Calls != 2 {
		t.Fatalf("status %s decision %s misses %d calls %d (%s)", r.Status, r.Decision, r.ReplayMisses, r.Calls, r.Error)
	}
}

// pipelineConfig is the relay config for a run against the stand-in at url.
func pipelineConfig(t *testing.T, url string) *relay.Config {
	t.Helper()
	cfg := &relay.Config{
		BaseURL: url, KeyEnv: "STANDIN_TEST_KEY",
		Models:           relay.Models{Understand: small, Decide: big, Draft: big, Verify: small, Memory: big},
		RetrievalSetting: "s512-ts-k5",
		Retrieval:        relay.RetrievalConfig{Command: []string{"unused"}, IndexRoot: t.TempDir(), TimeoutMS: 1000, MaxAttempts: 1},
		DeadlineMS:       10000,
		Timeouts:         relay.TimeoutConfig{FirstTokenMS: 4000, StallMS: 1500, DecodeTokensPerS: 198},
		Steps: map[string]relay.StepConfig{
			relay.StepUnderstand: {MaxCompletionTokens: 512, ReasoningEffort: "low"}, relay.StepDecide: {MaxCompletionTokens: 1024, ReasoningEffort: "low"},
			relay.StepDraft: {MaxCompletionTokens: 1024, ReasoningEffort: "low"}, relay.StepVerify: {MaxCompletionTokens: 512, ReasoningEffort: "low"},
			relay.StepMemory: {MaxCompletionTokens: 1024, ReasoningEffort: "low"},
		},
		MaxConcurrent: 2, MaxAttempts: 3, CheckRounds: 2, VerifyContext: "retrieved", OnVerifyUnavailable: "refuse",
		Cache: relay.CacheConfig{Mode: "off", Dir: t.TempDir()}, OutDir: t.TempDir(),
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Source() != "stand-in" {
		t.Fatalf("source %q", cfg.Source())
	}
	return cfg
}

type retriever struct{}

func (retriever) Retrieve(context.Context, string) ([]relay.Chunk, error) {
	return []relay.Chunk{{ID: "1706.03762v7#0026", PaperID: "1706.03762v7", Page: 7, PageEnd: 7, Text: "We used warmup_steps = 4000."}}, nil
}

// config/standin.json holds the fit of the real calls it names.
func TestConfigMatchesTheCalibration(t *testing.T) {
	root := filepath.Join("..", "..")
	cfg, err := LoadConfig(filepath.Join(root, "config", "standin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var traces, probes []string
	for _, p := range CalibrationTraces {
		traces = append(traces, filepath.Join(root, p))
	}
	for _, p := range CalibrationProbes {
		probes = append(probes, filepath.Join(root, p))
	}
	obs, err := ReadObs(traces, probes)
	if err != nil {
		t.Skip(err)
	}
	fitted := DefaultConfig(obs)
	if cfg.PromptTokensFit != fitted.PromptTokensFit {
		t.Errorf("prompt_tokens_fit %+v, the real calls give %+v", cfg.PromptTokensFit, fitted.PromptTokensFit)
	}
	for m, f := range fitted.Models {
		got, _ := json.Marshal(cfg.Models[m].Timing)
		want, _ := json.Marshal(f.Timing)
		if string(got) != string(want) {
			t.Errorf("%s timing in the config differs from the fit; rerun go run ./cmd/standin -calibrate -write\n got %s\nwant %s", m, got, want)
		}
	}
	for _, k := range []string{"limits", "limits.refill", "limits.counting", "prompt_tokens_fit", "models." + big + ".load", "models." + big + ".timing.queue_ms"} {
		if cfg.Notes[k] == "" {
			t.Errorf("no note for %s", k)
		}
	}
}

func TestQuantilesSample(t *testing.T) {
	q := Quantiles{0, 10, 20}
	for u, want := range map[float64]float64{0: 0, 0.25: 5, 0.5: 10, 1: 20} {
		if got := q.Sample(u); got != want {
			t.Errorf("Sample(%v) = %v, want %v", u, got, want)
		}
	}
}

var _ = http.StatusOK

// A record written by the pipeline's cache and read back carries
// "stream_error": null; it must still be replayed.
func TestLoadReplayReadsCacheFiles(t *testing.T) {
	dir := t.TempDir()
	c := relay.NewCache(relay.CacheConfig{Mode: "readwrite", Dir: dir}, "real")
	req := request(big, "You are the draft step.", "Question: q")
	if err := c.Put(relay.CacheKey(req), recorded("ok", "", 10, 5, 0)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "real", relay.CacheKey(req)[:2], relay.CacheKey(req)+".json"))
	if !strings.Contains(string(b), `"stream_error":null`) {
		t.Fatalf("expected the cache file to hold a null stream_error: %s", b)
	}
	r, err := LoadReplay(filepath.Join(dir, "real"))
	if err != nil || len(r) != 1 || r[relay.CacheKey(req)] == nil {
		t.Fatalf("loaded %d records (%v)", len(r), err)
	}
}
