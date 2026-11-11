package standin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

// A traces.jsonl with one real request (Q01 at s512-ts-k5, four calls) and
// one stand-in request that must be ignored.
const sampleTraces = `{"request_id":"r1","kind":"model","step":"understand","attempt":1,"attrs":{"status":200,"finish_reason":"stop","content":"{\"paper\":\"1706.03762v7\",\"parts\":[\"number of warmup steps\"],\"search_terms\":[]}","prompt_tokens":350,"completion_tokens":80,"reasoning_tokens":30}}
{"request_id":"r1","kind":"model","step":"decide","attempt":1,"attrs":{"status":200,"finish_reason":"stop","content":"{\"decision\":\"answer\",\"claims\":[{\"part\":\"number of warmup steps\",\"claim\":\"We used warmup_steps = 4000.\",\"chunk_ids\":[\"1706.03762v7#0026\"]}]}","reasoning":"The passage says 4000.","prompt_tokens":1700,"completion_tokens":100,"reasoning_tokens":20}}
{"request_id":"r1","kind":"model","step":"draft","round":1,"attempt":1,"attrs":{"status":200,"finish_reason":"stop","content":"The schedule uses warmup_steps = 4000 [1706.03762v7#0026].","prompt_tokens":500,"completion_tokens":40,"reasoning_tokens":9}}
{"request_id":"r1","kind":"model","step":"verify","round":1,"attempt":1,"attrs":{"status":200,"finish_reason":"stop","content":"{\"verdict\":\"pass\",\"problems\":[]}","reasoning":"Supported.","prompt_tokens":1500,"completion_tokens":60,"reasoning_tokens":45}}
{"request_id":"r1","kind":"request","step":"request","attrs":{"source":"real","question_id":"Q01","setting":"s512-ts-k5","scenario":"eval-steady"}}
{"request_id":"s1","kind":"model","step":"decide","attempt":1,"attrs":{"status":200,"finish_reason":"stop","content":"stand-in content","prompt_tokens":1,"completion_tokens":1,"reasoning_tokens":0}}
{"request_id":"s1","kind":"request","step":"request","attrs":{"source":"stand-in","question_id":"Q02","setting":"s512-ts-k5","scenario":"eval-steady"}}
`

func sampleTraceReplay(t *testing.T) TraceReplay {
	t.Helper()
	p := filepath.Join(t.TempDir(), "traces.jsonl")
	if err := os.WriteFile(p, []byte(sampleTraces), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := LoadTraceReplay([]string{p, filepath.Join(t.TempDir(), "missing.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestTraceReplayIndex(t *testing.T) {
	tr := sampleTraceReplay(t)
	if len(tr) != 4 {
		t.Fatalf("%d keys, want the 4 real calls (the stand-in request is ignored)", len(tr))
	}
	d, ok := tr[relay.ReplayKey("Q01", "s512-ts-k5", "decide", 0, 1)]
	if !ok || d.prompt != 1700 || d.reasoningTokens != 20 || d.contentTokens != 80 || d.reasoning != "The passage says 4000." {
		t.Fatalf("decide entry %+v", d)
	}
}

func TestReplayLookupOrder(t *testing.T) {
	req := request(big, "You are the draft step.", "Question: q")
	srv, url := start(t, testConfig(), Replay{relay.CacheKey(req): recorded("from the cache", "", 300, 10, 0)})
	srv.WithTraces(sampleTraceReplay(t))
	call := func(key string) *groq.Record {
		r := req
		if key != "" {
			r.Header = map[string]string{relay.ReplayKeyHeader: key}
		}
		return stream(t, url, r)
	}
	for _, tc := range []struct {
		key, source, content string
	}{
		{relay.ReplayKey("Q01", "s512-ts-k5", "draft", 1, 1), "trace", "The schedule uses warmup_steps = 4000 [1706.03762v7#0026]."},
		{relay.ReplayKey("Q01", "s512-ts-k5", "draft", 1, 2), "trace-first-attempt", "The schedule uses warmup_steps = 4000 [1706.03762v7#0026]."},
		{relay.ReplayKey("Q01", "s256-ts-k5", "draft", 1, 1), "cache", "from the cache"},
		{"", "cache", "from the cache"},
	} {
		rec := call(tc.key)
		if rec.Headers.Get("x-standin-replay-source") != tc.source || rec.Content != tc.content || rec.Headers.Get("x-standin-replay") != "hit" {
			t.Errorf("key %q: source %q content %q", tc.key, rec.Headers.Get("x-standin-replay-source"), rec.Content)
		}
	}
	other := request(big, "You are the decide step.", "Question: unrecorded")
	if rec := stream(t, url, other); rec.Headers.Get("x-standin-replay") != "miss" || rec.Headers.Get("x-standin-replay-source") != "none" {
		t.Errorf("an unrecorded call: %v", rec.Headers)
	}
}

// The pipeline, pointed at the stand-in, replays a recorded request with no
// miss: the replay key keeps it on its real path.
func TestPipelineReplaysByKey(t *testing.T) {
	srv, url := start(t, testConfig(), Replay{})
	srv.WithTraces(sampleTraceReplay(t))
	cfg := pipelineConfig(t, url)
	p := relay.NewPipeline(cfg, relay.Setting{Name: "s512-ts-k5"}, groq.NewClient(url, key), retriever{})
	r := p.Run(context.Background(), "standin-002", "eval-standin", relay.Question{ID: "Q01", Text: "How many warmup steps?"}, time.Now())
	if r.Status != relay.StatusOK || r.Decision != "answer" || r.ReplayMisses != 0 || r.ReplayHits != 4 || !strings.Contains(r.Reply, "4000") {
		t.Fatalf("status %s decision %s hits %d misses %d reply %q (%s)", r.Status, r.Decision, r.ReplayHits, r.ReplayMisses, r.Reply, r.Error)
	}
}
