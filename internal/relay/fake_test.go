package relay

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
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

const testKey = "gsk_relay_test_key_0123456789"

// fakeCall is one request the fake server received.
type fakeCall struct {
	Step, Model string
	StepN       int    // 1 for the first call to this step, 2 for the second...
	User        string // the last user message
	ReplayKey   string // the X-Standin-Replay-Key header, if any
}

// fakeReply is what the fake sends back. Status 0 or 200 streams Content.
type fakeReply struct {
	Status     int
	Header     map[string]string
	Body       string
	Content    string
	FirstDelay time.Duration // before the first token
	StallAfter int           // pause after this many content pieces...
	Stall      time.Duration // ...for this long
	Finish     string        // default "stop"
	DropAfter  int           // close the connection after this many content pieces (0: never)
}

// fakeLLM imitates Groq's streaming chat endpoint closely enough for the
// pipeline: it checks the key, tells the steps apart by their system
// prompt, streams reasoning then content in pieces, and reports usage and
// x-ratelimit-* headers.
type fakeLLM struct {
	t       *testing.T
	mu      sync.Mutex
	calls   []fakeCall
	headers map[string]string
	reply   func(c fakeCall) fakeReply
}

func (f *fakeLLM) count(step string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if step == "" || c.Step == step {
			n++
		}
	}
	return n
}

func (f *fakeLLM) lastUser(step string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Step == step {
			return f.calls[i].User
		}
	}
	return ""
}

func (f *fakeLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+testKey {
		http.Error(w, `{"error":{"message":"Invalid API Key"}}`, http.StatusUnauthorized)
		return
	}
	var body struct {
		Model    string         `json:"model"`
		Messages []groq.Message `json:"messages"`
		Stream   bool           `json:"stream"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Stream || len(body.Messages) < 2 {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		return
	}
	step := ""
	for _, s := range []string{StepUnderstand, StepDecide, StepDraft, StepVerify, StepMemory} {
		if strings.HasPrefix(body.Messages[0].Content, "You are the "+s+" step") {
			step = s
		}
	}
	chars := 0
	for _, m := range body.Messages {
		chars += len(m.Content)
	}
	f.mu.Lock()
	c := fakeCall{Step: step, Model: body.Model, User: body.Messages[len(body.Messages)-1].Content, ReplayKey: r.Header.Get(ReplayKeyHeader)}
	for _, prev := range f.calls {
		if prev.Step == step {
			c.StepN++
		}
	}
	c.StepN++
	f.calls = append(f.calls, c)
	hdr := f.headers
	f.mu.Unlock()

	rep := f.reply(c)
	for k, v := range hdr {
		w.Header().Set(k, v)
	}
	for k, v := range rep.Header {
		w.Header().Set(k, v)
	}
	if rep.Status != 0 && rep.Status != http.StatusOK {
		w.WriteHeader(rep.Status)
		_, _ = w.Write([]byte(rep.Body))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl := w.(http.Flusher)
	send := func(s string) {
		fmt.Fprintf(w, "data: %s\n\n", s)
		fl.Flush()
	}
	wait := func(d time.Duration) bool {
		select {
		case <-time.After(d):
			return true
		case <-r.Context().Done():
			return false
		}
	}
	send(`{"choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`)
	if !wait(rep.FirstDelay) {
		return
	}
	send(`{"choices":[{"index":0,"delta":{"reasoning":"Checking the passages."}}]}`)
	pieces := split(rep.Content, 16)
	for i, p := range pieces {
		if rep.StallAfter > 0 && i == rep.StallAfter && !wait(rep.Stall) {
			return
		}
		if rep.DropAfter > 0 && i == rep.DropAfter {
			panic(http.ErrAbortHandler) // the connection closes mid-stream
		}
		b, _ := json.Marshal(p)
		send(`{"choices":[{"index":0,"delta":{"content":` + string(b) + `}}]}`)
	}
	finish := rep.Finish
	if finish == "" {
		finish = "stop"
	}
	prompt, completion := chars/4, len(rep.Content)/4+5
	usage := fmt.Sprintf(`{"queue_time":0.01,"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,"completion_tokens_details":{"reasoning_tokens":5}}`,
		prompt, completion, prompt+completion)
	send(`{"choices":[{"index":0,"delta":{},"finish_reason":"` + finish + `"}],"usage":` + usage + `}`)
	send("[DONE]")
}

func split(s string, n int) []string {
	var out []string
	for len(s) > n {
		out = append(out, s[:n])
		s = s[n:]
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

// ------------------------------------------------------------- happy script

var testChunks = []Chunk{
	{Rank: 1, ID: "1706.03762v7#0025", PaperID: "1706.03762v7", PaperTitle: "Attention Is All You Need", Page: 7, PageEnd: 7,
		Section: "5.3 Optimizer", Type: "body", Text: "We used warmup_steps = 4000. The big models were trained for 300,000 steps (3.5 days)."},
	{Rank: 2, ID: "1706.03762v7#0001", PaperID: "1706.03762v7", PaperTitle: "Attention Is All You Need", Page: 1, PageEnd: 1,
		Section: "Abstract", Type: "body", Text: "Our model achieves a BLEU score of 41.8 after training for 3.5 days on eight GPUs."},
}

const (
	goodDraft    = "The learning rate schedule uses warmup_steps = 4000 [1706.03762v7#0025]."
	testQuestion = "In 'Attention Is All You Need', how many warmup steps (warmup_steps) are used in the learning rate schedule?"
	understandOK = `{"paper": "1706.03762v7", "parts": ["number of warmup steps"], "search_terms": ["warmup_steps"]}`
	decideAnswer = `{"decision": "answer", "claims": [{"part": "number of warmup steps", "claim": "warmup_steps = 4000", "chunk_ids": ["1706.03762v7#0025"]}], "missing": ""}`
	decideRefuse = `{"decision": "refuse", "claims": [], "missing": "inference speed"}`
	verifyPass   = `{"verdict": "pass", "problems": []}`
	rpmBody      = `{"error":{"message":"Rate limit reached for model ` + "`openai/gpt-oss-120b`" + ` in organization ` + "`org_01abc`" + ` service tier ` + "`on_demand`" + ` on requests per minute (RPM): Limit 30, Used 30, Requested 1. Please try again in 2s.","type":"requests","code":"rate_limit_exceeded"}}`
	tooLargeBody = `{"error":{"message":"Request too large for model ` + "`openai/gpt-oss-120b`" + ` in organization ` + "`org_01abc`" + ` service tier ` + "`on_demand`" + ` on tokens per minute (TPM): Limit 8000, Requested 9556, please reduce your message size and try again.","type":"tokens","code":"rate_limit_exceeded"}}`
	dailyTPDBody = `{"error":{"message":"Rate limit reached for model ` + "`openai/gpt-oss-20b`" + ` in organization ` + "`org_01abc`" + ` service tier ` + "`on_demand`" + ` on tokens per day (TPD): Limit 200000, Used 199990, Requested 900. Please try again in 10m0s.","type":"tokens","code":"rate_limit_exceeded"}}`
)

func happy(c fakeCall) fakeReply {
	switch c.Step {
	case StepUnderstand:
		return fakeReply{Content: understandOK}
	case StepDecide:
		return fakeReply{Content: decideAnswer}
	case StepDraft:
		return fakeReply{Content: goodDraft}
	case StepVerify:
		return fakeReply{Content: verifyPass}
	case StepMemory:
		return fakeReply{Content: "The schedule uses 4000 warmup steps."}
	}
	return fakeReply{Status: 400, Body: `{"error":{"message":"unknown step"}}`}
}

// with overrides step's n-th call (n = 0: every call) and keeps the rest happy.
func with(base func(fakeCall) fakeReply, step string, n int, r fakeReply) func(fakeCall) fakeReply {
	return func(c fakeCall) fakeReply {
		if c.Step == step && (n == 0 || c.StepN == n) {
			return r
		}
		return base(c)
	}
}

type fakeRetriever struct {
	mu     sync.Mutex
	chunks []Chunk
	delay  time.Duration
	calls  int
}

func (f *fakeRetriever) Retrieve(ctx context.Context, query string) ([]Chunk, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	select {
	case <-time.After(f.delay):
		return f.chunks, nil
	case <-ctx.Done():
		return nil, &ToolError{Timeout: true, Msg: ctx.Err().Error()}
	}
}

// --------------------------------------------------------------- harness

type harness struct {
	t    *testing.T
	llm  *fakeLLM
	retr *fakeRetriever
	cfg  *Config
	p    *Pipeline
	out  *Outputs
	dir  string
}

func testConfig(baseURL, dir string) *Config {
	cfg := &Config{
		BaseURL: baseURL, KeyEnv: "RELAY_TEST_KEY",
		Models:           Models{Understand: "openai/gpt-oss-20b", Decide: "openai/gpt-oss-120b", Draft: "openai/gpt-oss-120b", Verify: "openai/gpt-oss-20b", Memory: "openai/gpt-oss-120b"},
		RetrievalSetting: "s512-ts-k5",
		Retrieval:        RetrievalConfig{Command: []string{"unused"}, IndexRoot: dir, TimeoutMS: 1000, MaxAttempts: 2},
		DeadlineMS:       10_000,
		Timeouts:         TimeoutConfig{FirstTokenMS: 2000, StallMS: 1000, DecodeTokensPerS: 1000},
		Steps: map[string]StepConfig{
			StepUnderstand: {MaxCompletionTokens: 64, ReasoningEffort: "low"}, StepDecide: {MaxCompletionTokens: 64, ReasoningEffort: "low"},
			StepDraft: {MaxCompletionTokens: 64, ReasoningEffort: "low"}, StepVerify: {MaxCompletionTokens: 64, ReasoningEffort: "low"},
			StepMemory: {MaxCompletionTokens: 64, ReasoningEffort: "low"},
		},
		MaxConcurrent: 4, MaxAttempts: 3, CheckRounds: 2, VerifyContext: "cited", OnVerifyUnavailable: "refuse",
		Cache: CacheConfig{Mode: "off", Dir: filepath.Join(dir, "cache")}, OutDir: filepath.Join(dir, "runs"),
	}
	if err := cfg.Validate(); err != nil {
		panic(err)
	}
	return cfg
}

// newHarness starts a fake server and a pipeline against it. edit may
// change the config first. At cleanup it checks every request in
// traces.jsonl: its spans must add up to its total_ms within 5 ms.
func newHarness(t *testing.T, reply func(fakeCall) fakeReply, edit func(*Config)) *harness {
	t.Helper()
	llm := &fakeLLM{t: t, reply: reply, headers: map[string]string{
		"x-ratelimit-limit-tokens": "6000000", "x-ratelimit-remaining-tokens": "6000000",
		"x-ratelimit-limit-requests": "1000", "x-ratelimit-remaining-requests": "999",
	}}
	srv := httptest.NewServer(llm)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cfg := testConfig(srv.URL, dir)
	if edit != nil {
		edit(cfg)
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	retr := &fakeRetriever{chunks: testChunks}
	setting := Setting{Name: cfg.RetrievalSetting, Size: 512, Fields: "title_section", K: 5}
	if cfg.RetrievalSetting == SettingNone {
		setting = Setting{Name: SettingNone}
	}
	p := NewPipeline(cfg, setting, groq.NewClient(srv.URL, testKey), retr)
	out, err := OpenOutputs(cfg.OutDir)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, llm: llm, retr: retr, cfg: cfg, p: p, out: out, dir: cfg.OutDir}
	t.Cleanup(func() {
		if err := out.Close(); err != nil {
			t.Error(err)
		}
		checkSpansAddUp(t, filepath.Join(cfg.OutDir, "traces.jsonl"))
		checkNoKey(t, cfg.OutDir)
	})
	return h
}

var reqSeq int

func (h *harness) ask(q string) *Result {
	h.t.Helper()
	reqSeq++
	res := h.p.Run(context.Background(), fmt.Sprintf("eval-test-%03d", reqSeq), "eval-test", Question{ID: "Q01", Text: q}, time.Now())
	if err := h.out.Write(res); err != nil {
		h.t.Fatal(err)
	}
	return res
}

func (h *harness) spans(r *Result, kind, step string) []Span {
	var out []Span
	for _, s := range r.Spans {
		if (kind == "" || s.Kind == kind) && (step == "" || s.Step == step) {
			out = append(out, s)
		}
	}
	return out
}

// checkSpansAddUp is the trace invariant, checked on traces.jsonl after
// every test: spans are contiguous (each starts where the one before ended,
// the first at arrival) and add up to the request line's total_ms. Untracked
// time is reported here; TestUntrackedTimeIsSmall holds it to 5 ms.
func checkSpansAddUp(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	spans := map[string][]Span{}
	totals := map[string]float64{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		var s Span
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			t.Fatalf("traces.jsonl: %v", err)
		}
		if s.Kind == KindRequest {
			totals[s.RequestID] = s.Attrs["total_ms"].(float64)
			continue
		}
		spans[s.RequestID] = append(spans[s.RequestID], s)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	for id, total := range totals {
		ss := spans[id]
		sum, untracked, at := 0.0, 0.0, 0.0
		for _, s := range ss {
			// Start and duration are each truncated to the microsecond.
			if math.Abs(s.StartMS-at) > 0.002 {
				t.Errorf("%s: span %d (%s %s) starts at %.3f ms, but the one before ended at %.3f", id, s.Seq, s.Kind, s.Step, s.StartMS, at)
			}
			at = s.StartMS + s.DurMS
			sum += s.DurMS
			if s.Step == StepUntracked {
				untracked += s.DurMS
			}
		}
		if d := math.Abs(sum - total); d > 0.001*float64(len(ss))+0.001 {
			t.Errorf("%s: spans add up to %.3f ms but total_ms is %.3f", id, sum, total)
		}
		t.Logf("%s: %.3f ms untracked of %.1f ms%s", id, untracked, total, untrackedWhere(ss))
	}
	for id := range spans {
		if _, ok := totals[id]; !ok {
			t.Errorf("%s has spans but no request line", id)
		}
	}
}

// untrackedWhere names the untracked spans of 0.5 ms or more by their neighbours.
func untrackedWhere(ss []Span) string {
	var where []string
	for i, s := range ss {
		if s.Step == StepUntracked && s.DurMS >= 0.5 && i > 0 && i+1 < len(ss) {
			where = append(where, fmt.Sprintf("%.3f ms after %s/%s, before %s/%s", s.DurMS, ss[i-1].Kind, ss[i-1].Step, ss[i+1].Kind, ss[i+1].Step))
		}
	}
	if len(where) == 0 {
		return ""
	}
	return " (" + strings.Join(where, "; ") + ")"
}

func checkNoKey(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), testKey) || strings.Contains(string(b), "Bearer") || strings.Contains(string(b), "org_01abc") {
			t.Errorf("%s contains the key, an Authorization header or the organization id", path)
		}
		return nil
	})
}

func readResults(t *testing.T, dir string) [][]string {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "results.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}
