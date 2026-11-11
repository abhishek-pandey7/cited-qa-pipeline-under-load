package standin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

// Replay maps relay.CacheKey to a recorded real reply.
type Replay map[string]*groq.Record

// LoadReplay reads every recorded reply under dir (data/cache/real).
func LoadReplay(dir string) (Replay, error) {
	r := Replay{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var rec groq.Record
		if err := json.Unmarshal(b, &rec); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if relay.Cacheable(&rec) {
			r[strings.TrimSuffix(d.Name(), ".json")] = &rec
		}
		return nil
	})
	if os.IsNotExist(err) {
		return r, nil
	}
	return r, err
}

// slots is a fixed number of generation slots with a FIFO queue.
type slots struct {
	mu      sync.Mutex
	n, busy int
	waiters []chan struct{}
}

func (s *slots) acquire(ctx context.Context) error {
	s.mu.Lock()
	if s.busy < s.n && len(s.waiters) == 0 {
		s.busy++
		s.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	s.waiters = append(s.waiters, ch)
	s.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		for i, w := range s.waiters {
			if w == ch {
				s.waiters = append(s.waiters[:i], s.waiters[i+1:]...)
				s.mu.Unlock()
				return ctx.Err()
			}
		}
		s.mu.Unlock()
		s.release() // granted as the caller gave up
		return ctx.Err()
	}
}

func (s *slots) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.waiters) > 0 {
		close(s.waiters[0]) // the slot passes straight to the next in line
		s.waiters = s.waiters[1:]
		return
	}
	s.busy--
}

func (s *slots) active() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

// Stats counts what the stand-in did.
type Stats struct {
	Requests, Hits, Misses, Streams, Completed atomic.Int64
	// Admitted requests the client closed before the end (a timeout, or a
	// person who gave up), and the tokens charged for them: the prompt on
	// admission and the whole completion, as for any admitted request.
	ClientClosed, ClientClosedTokens atomic.Int64
	mu                               sync.Mutex
	Status                           map[int]int64
	Limits                           map[string]int64
	Faults                           map[string]int64
	Replay                           map[string]int64 // by source: trace, trace-first-attempt, cache, none
}

func (s *Stats) bump(m map[string]int64, k string) {
	s.mu.Lock()
	m[k]++
	s.mu.Unlock()
}

func (s *Stats) status(code int) {
	s.mu.Lock()
	s.Status[code]++
	s.mu.Unlock()
}

// Snapshot is the stats as JSON-friendly values.
func (s *Stats) Snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := func(m map[string]int64) map[string]int64 {
		out := map[string]int64{}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	st := map[string]int64{}
	for k, v := range s.Status {
		st[fmt.Sprint(k)] = v
	}
	return map[string]any{"requests": s.Requests.Load(), "replay_hits": s.Hits.Load(), "replay_misses": s.Misses.Load(),
		"streams_started": s.Streams.Load(), "streams_completed": s.Completed.Load(), "status": st, "limits": cp(s.Limits), "faults": cp(s.Faults),
		"replay_by_source": cp(s.Replay), "client_closed": s.ClientClosed.Load(), "client_closed_tokens": s.ClientClosedTokens.Load()}
}

// Server is the stand-in.
type Server struct {
	cfg    *Config
	replay Replay
	traces TraceReplay
	pool   LengthPool
	limits map[string]*modelLimits
	slots  map[string]*slots
	Stats  *Stats

	mu   sync.Mutex
	rng  *mrand.Rand
	seed uint64
}

func New(cfg *Config, replay Replay, pool LengthPool) *Server {
	seed := uint64(cfg.Seed)
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	s := &Server{cfg: cfg, replay: replay, pool: pool, limits: map[string]*modelLimits{}, slots: map[string]*slots{},
		Stats: &Stats{Status: map[int]int64{}, Limits: map[string]int64{}, Faults: map[string]int64{}, Replay: map[string]int64{}},
		rng:   mrand.New(mrand.NewPCG(seed, 0x57a9d1)), seed: seed}
	now := time.Now()
	for name, m := range cfg.Models {
		s.limits[name] = newModelLimits(m.Limits, cfg.LimitScale, cfg.DailySpent, !cfg.DailyLimitsOff, now)
		s.slots[name] = &slots{n: m.Load.Slots}
	}
	return s
}

// WithTraces adds replay by (question, setting, step, round, attempt), which
// is tried before CacheKey.
func (s *Server) WithTraces(t TraceReplay) *Server {
	s.traces = t
	return s
}

func (s *Server) rand() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rng.Float64()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /openai/v1/chat/completions", s.chat)
	mux.HandleFunc("POST /chat/completions", s.chat)
	mux.HandleFunc("GET /standin/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Stats.Snapshot())
	})
	return mux
}

type chatBody struct {
	Model               string         `json:"model"`
	Messages            []groq.Message `json:"messages"`
	Stream              bool           `json:"stream"`
	MaxCompletionTokens int            `json:"max_completion_tokens"`
	ReasoningEffort     string         `json:"reasoning_effort"`
	StreamOptions       *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

func writeError(w http.ResponseWriter, status int, h http.Header, body []byte) {
	for k, v := range h {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// sleep waits d x time_scale, or until the client goes away.
func (s *Server) sleep(ctx context.Context, d time.Duration) bool {
	d = time.Duration(float64(d) * s.cfg.TimeScale)
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func ms(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	s.Stats.Requests.Add(1)
	if a := r.Header.Get("Authorization"); !strings.HasPrefix(a, "Bearer ") || strings.TrimSpace(a[len("Bearer "):]) == "" {
		s.Stats.status(401)
		writeError(w, 401, nil, errorBody("Invalid API Key", "invalid_request_error", "invalid_api_key"))
		return
	}
	var body chatBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) == 0 {
		s.Stats.status(400)
		writeError(w, 400, nil, errorBody("could not parse the request body", "invalid_request_error", ""))
		return
	}
	mc, ok := s.cfg.Models[body.Model]
	if !ok {
		s.Stats.status(404)
		writeError(w, 404, nil, errorBody(fmt.Sprintf("The model `%s` does not exist or you do not have access to it.", body.Model), "invalid_request_error", "model_not_found"))
		return
	}
	if !body.Stream {
		s.Stats.status(400)
		writeError(w, 400, nil, errorBody("the stand-in only streams: set stream to true", "invalid_request_error", ""))
		return
	}

	// Content: replay the recorded reply for exactly this request, or a
	// minimal one. Only the words are replayed; timing comes from the model.
	req := groq.Request{Model: body.Model, Messages: body.Messages, MaxCompletionTokens: body.MaxCompletionTokens,
		ReasoningEffort: body.ReasoningEffort, IncludeUsage: body.StreamOptions != nil && body.StreamOptions.IncludeUsage}
	// Every random number this call can use, drawn up front: per call when
	// the key names the request, so runs and call orders don't shift them.
	lookup, ck, perCall := splitKey(r.Header.Get(relay.ReplayKeyHeader))
	d := s.drawsFor(ck, perCall)
	rep := s.reply(req, lookup, d.pool)
	replay := "miss"
	if rep.hit {
		replay = "hit"
		s.Stats.Hits.Add(1)
	} else {
		s.Stats.Misses.Add(1)
	}
	s.Stats.bump(s.Stats.Replay, rep.source)
	w.Header().Set("x-standin-replay", replay)
	w.Header().Set("x-standin-replay-source", rep.source)
	w.Header().Set("x-request-id", "req_"+newID())

	f := s.cfg.Faults
	ctx := r.Context()
	t := mc.Timing
	delay := f.DelayRate > 0 && d.delay < f.DelayRate
	fail := f.ErrorRate > 0 && d.err < f.ErrorRate
	drop := f.DropRate > 0 && d.drop < f.DropRate
	slow := f.SlowRate > 0 && d.slow < f.SlowRate
	queueDrawMS, residMS, rate := t.QueueMS.Sample(d.queue), t.FirstContentResid.Sample(d.resid), t.ContentTokensPerS.Sample(d.rate)
	w.Header().Set("x-standin-draw", fmt.Sprintf("per_call=%v; request=%s; step=%s; round=%s; attempt=%s; delay=%v; error=%v; drop=%v; slow=%v; queue_ms=%.3f; first_content_resid_ms=%.3f; tokens_per_s=%.3f",
		perCall, ck.request, ck.step, ck.round, ck.attempt, delay, fail, drop, slow, queueDrawMS, residMS, rate))
	if delay {
		s.Stats.bump(s.Stats.Faults, "delay")
		if !s.sleep(ctx, time.Duration(f.DelayMS)*time.Millisecond) {
			return
		}
	}
	if fail {
		s.Stats.bump(s.Stats.Faults, fmt.Sprintf("error_%d", f.ErrorStatus))
		s.Stats.status(f.ErrorStatus)
		writeError(w, f.ErrorStatus, nil, serverErrorBody(f.ErrorStatus))
		return
	}
	lim := s.limits[body.Model]
	var rlHeaders http.Header
	finished := false // the whole stream went out
	if s.cfg.LimitsEnabled {
		h, rej := lim.admit(body.Model, rep.prompt, s.cfg.RetryAfter413S, time.Now())
		if rej != nil {
			s.Stats.status(rej.Status)
			s.Stats.bump(s.Stats.Limits, fmt.Sprintf("%d %s", rej.Status, rej.Kind))
			writeError(w, rej.Status, rej.Header, rej.Body)
			return
		}
		rlHeaders = h
		defer func() { lim.finish(rep.completion(), time.Now()) }()
		defer func() {
			// Closed by the client before the end (not a dropped-stream
			// fault, which panics with the context still live): charged in
			// full all the same.
			if !finished && ctx.Err() != nil {
				s.Stats.ClientClosed.Add(1)
				s.Stats.ClientClosedTokens.Add(int64(rep.prompt + rep.completion()))
			}
		}()
	}
	if drop {
		s.Stats.bump(s.Stats.Faults, "drop")
	}
	if slow {
		s.Stats.bump(s.Stats.Faults, "slow")
	}

	// Queue: Groq's own queue time as measured, then a free generation slot.
	start := time.Now()
	if !s.sleep(ctx, ms(queueDrawMS)) {
		return
	}
	sl := s.slots[body.Model]
	if err := sl.acquire(ctx); err != nil {
		return
	}
	defer sl.release()
	queue := time.Since(start)
	if s.cfg.TimeScale > 0 {
		queue = time.Duration(float64(queue) / s.cfg.TimeScale) // report it in model time
	}

	// The timeline after the queue, in model milliseconds.
	hdr := t.HeadersAfterMS
	fc := math.Max(t.FirstContent.At(float64(rep.prompt), float64(rep.reasoningTokens))+residMS, hdr+1)
	fr := math.Min(math.Max(t.FirstReasoning.At(float64(rep.prompt)), hdr), fc-1)

	if !s.sleep(ctx, ms(hdr)) {
		return
	}
	for k, v := range rlHeaders {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	s.Stats.status(200)
	s.Stats.Streams.Add(1)
	fl, _ := w.(http.Flusher)
	cs := newChunker(body.Model)
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		if fl != nil {
			fl.Flush()
		}
	}
	send(cs.role())

	// Chunks go out against a schedule, so the stream keeps its rate even
	// when a sleep overshoots. Decode gaps (reasoning and content tokens)
	// stretch with the streams decoding at once on this model:
	// x (1 + slowdown x (active - 1)). Prefill doesn't.
	sched := time.Now()
	slowdown := func() float64 { return 1 + mc.Load.SlowdownPerExtra*float64(max(sl.active()-1, 0)) }
	sent := 0
	emit := func(gapMS float64, decode bool, v any) bool {
		switch {
		case slow:
			gapMS = float64(f.SlowGapMS)
		case decode:
			gapMS *= slowdown()
		}
		sched = sched.Add(time.Duration(gapMS * float64(time.Millisecond) * s.cfg.TimeScale))
		if d := time.Until(sched); d > 0 {
			tm := time.NewTimer(d)
			select {
			case <-tm.C:
			case <-ctx.Done():
				tm.Stop()
				return false
			}
		}
		if drop && sent >= f.DropAfterChunks {
			panic(http.ErrAbortHandler) // the connection closes mid-stream, as a dropped one does
		}
		send(v)
		sent++
		return true
	}
	// After the headers: reasoning tokens from fr, evenly up to fc; content
	// tokens from fc at the sampled decode rate.
	reasoning := split(rep.reasoning, rep.reasoningTokens, ".")
	content := split(rep.content, rep.contentTokens, "")
	step := 0.0
	if len(reasoning) > 0 {
		step = (fc - fr) / float64(len(reasoning))
	}
	for i, piece := range reasoning {
		gap, decode := step, true
		if i == 0 {
			gap, decode = fr-hdr, false
		}
		if !emit(gap, decode, cs.reasoning(piece)) {
			return
		}
	}
	for i, piece := range content {
		gap, decode := 1000/rate, true
		if i == 0 {
			if len(reasoning) > 0 {
				gap = step
			} else {
				gap, decode = fc-hdr, false
			}
		}
		if !emit(gap, decode, cs.content(piece)) {
			return
		}
	}
	queueMS := float64(queue) / float64(time.Millisecond)
	elapsed := float64(time.Since(start)) / float64(time.Millisecond) / s.cfg.TimeScale
	usage := map[string]any{
		"queue_time":                queueMS / 1000,
		"prompt_tokens":             rep.prompt,
		"prompt_time":               (fr - hdr) / 1000,
		"completion_tokens":         rep.completion(),
		"completion_time":           math.Max(elapsed-queueMS-fr, 0) / 1000,
		"total_tokens":              rep.prompt + rep.completion(),
		"total_time":                elapsed / 1000,
		"completion_tokens_details": map[string]any{"reasoning_tokens": rep.reasoningTokens},
	}
	send(cs.final(usage))
	if req.IncludeUsage {
		send(cs.usage(usage))
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
	finished = true
	s.Stats.Completed.Add(1)
}

// split cuts text into n pieces of about equal length, one per token. With
// no text for n tokens it uses fill, so no token goes out as an empty delta.
func split(text string, n int, fill string) []string {
	if n <= 0 {
		if text == "" {
			return nil
		}
		n = 1
	}
	if text == "" {
		text = strings.Repeat(fill, n)
	}
	rs := []rune(text)
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		a, b := i*len(rs)/n, (i+1)*len(rs)/n
		out = append(out, string(rs[a:b]))
	}
	return out
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// chunker builds chunks shaped like Groq's: an id, object, created, model and
// system_fingerprint on each; x_groq with the request id on the first and
// with usage on the last.
type chunker struct {
	id, req, model string
	created        int64
}

func newChunker(model string) *chunker {
	return &chunker{id: "chatcmpl-" + newID(), req: "req_" + newID(), model: model, created: time.Now().Unix()}
}

func (c *chunker) base(choices []any) map[string]any {
	return map[string]any{"id": c.id, "object": "chat.completion.chunk", "created": c.created, "model": c.model,
		"system_fingerprint": "fp_standin", "choices": choices}
}

func choice(delta map[string]any, finish any) map[string]any {
	return map[string]any{"index": 0, "delta": delta, "logprobs": nil, "finish_reason": finish}
}

func (c *chunker) role() map[string]any {
	m := c.base([]any{choice(map[string]any{"role": "assistant", "content": ""}, nil)})
	m["x_groq"] = map[string]any{"id": c.req}
	return m
}

func (c *chunker) reasoning(s string) map[string]any {
	return c.base([]any{choice(map[string]any{"reasoning": s}, nil)})
}

func (c *chunker) content(s string) map[string]any {
	return c.base([]any{choice(map[string]any{"content": s}, nil)})
}

func (c *chunker) final(usage map[string]any) map[string]any {
	m := c.base([]any{choice(map[string]any{}, "stop")})
	m["x_groq"] = map[string]any{"id": c.req, "usage": usage}
	return m
}

func (c *chunker) usage(usage map[string]any) map[string]any {
	m := c.base([]any{})
	m["usage"] = usage
	return m
}

// serverErrorBody is Groq's error envelope for a 5xx. No real 5xx was seen;
// the wording follows the HTTP status, the envelope Groq's 4xx bodies.
func serverErrorBody(status int) []byte {
	if status == 503 {
		return errorBody("Service Unavailable", "internal_server_error", "service_unavailable")
	}
	return errorBody("Internal Server Error", "internal_server_error", "internal_server_error")
}
