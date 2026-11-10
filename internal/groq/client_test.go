package groq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testKey = "gsk_test_secret_value_0123456789"

func sseServer(t *testing.T, sawAuth *string, chunks ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*sawAuth = r.Header.Get("Authorization")
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["stream"] != true {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Ratelimit-Remaining-Tokens", "7000")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			fl.Flush()
			time.Sleep(2 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestStreamRecordsReasoningContentAndUsage(t *testing.T) {
	var sawAuth string
	srv := sseServer(t, &sawAuth,
		`{"choices":[{"delta":{"role":"assistant","content":""}}],"x_groq":{"id":"req_1"}}`,
		`{"choices":[{"delta":{"reasoning":"Thinking"}}]}`,
		`{"choices":[{"delta":{"content":"OK"}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}],"x_groq":{"id":"req_1","usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"queue_time":0.02,"completion_tokens_details":{"reasoning_tokens":3}}}}`,
		"[DONE]",
	)
	c := NewClient(srv.URL, testKey)
	rec := c.Stream(context.Background(), Request{
		Model: "m", Messages: []Message{{Role: "user", Content: "hi"}},
		MaxCompletionTokens: 16, ReasoningEffort: "low", IncludeUsage: true, Label: "x", CallNo: 7,
	})

	if sawAuth != "Bearer "+testKey {
		t.Fatalf("server saw Authorization %q", sawAuth)
	}
	if rec.Status != 200 || rec.TransportError != "" {
		t.Fatalf("status %d, transport error %q", rec.Status, rec.TransportError)
	}
	if rec.FirstReasoningMS == nil || rec.FirstContentMS == nil || *rec.FirstReasoningMS > *rec.FirstContentMS {
		t.Fatalf("first reasoning %v, first content %v", rec.FirstReasoningMS, rec.FirstContentMS)
	}
	if rec.ChunkKinds != "orcu" || len(rec.ChunkMS) != 4 {
		t.Fatalf("chunk kinds %q with %d times", rec.ChunkKinds, len(rec.ChunkMS))
	}
	if rec.Content != "OK" || rec.Reasoning != "Thinking" || rec.FinishReason != "stop" {
		t.Fatalf("content %q reasoning %q finish %q", rec.Content, rec.Reasoning, rec.FinishReason)
	}
	u, ok := rec.ParsedUsage()
	if !ok || u.TotalTokens != 15 {
		t.Fatalf("usage %+v ok=%v", u, ok)
	}
	if n, ok := u.ReasoningTokens(); !ok || n != 3 {
		t.Fatalf("reasoning tokens %d ok=%v", n, ok)
	}
	if rec.PromptTokens == nil || *rec.PromptTokens != 10 {
		t.Fatalf("prompt tokens %v", rec.PromptTokens)
	}
	if rec.Headers.Get("x-ratelimit-remaining-tokens") != "7000" || rec.CallNo != 7 || rec.Label != "x" {
		t.Fatalf("headers or bookkeeping not kept: %v %d %q", rec.Headers, rec.CallNo, rec.Label)
	}
	b, _ := json.Marshal(rec)
	if bytes.Contains(b, []byte(testKey)) || bytes.Contains(b, []byte("Bearer")) {
		t.Fatal("record JSON contains the key or an Authorization header")
	}
	if s := fmt.Sprintf("%v %+v %#v %s", c, c, c, c); strings.Contains(s, testKey) {
		t.Fatal("formatting the client prints the key")
	}
}

func TestDailyLimit429IsLoggedInFull(t *testing.T) {
	body := `{"error":{"message":"Rate limit reached for model ` + "`m`" + ` in organization ` + "`org_x`" +
		` on tokens per day (TPD): Limit 200000, Used 199990, Requested 500. Please try again in 3m0s.","type":"tokens","code":"rate_limit_exceeded"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "180")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	daily := filepath.Join(t.TempDir(), "daily.jsonl")
	var warn bytes.Buffer
	c := NewClient(srv.URL, testKey)
	c.DailyLimitLog, c.Warn = daily, &warn
	rec := c.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})

	if rec.Status != 429 || rec.LimitKind != "TPD" || !rec.DailyLimit || rec.ErrorBody != body {
		t.Fatalf("status %d kind %q daily %v body %q", rec.Status, rec.LimitKind, rec.DailyLimit, rec.ErrorBody)
	}
	data, err := os.ReadFile(daily)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte("\n")) != 1 || !bytes.Contains(data, []byte("tokens per day")) || bytes.Contains(data, []byte(testKey)) {
		t.Fatalf("daily log: %s", data)
	}
	if !strings.Contains(warn.String(), "daily limit (TPD)") {
		t.Fatalf("warning: %q", warn.String())
	}
}

func TestPerMinute429IsNotDaily(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"Rate limit reached on requests per minute (RPM): Limit 30, Used 30, Requested 1."}}`))
	}))
	defer srv.Close()
	daily := filepath.Join(t.TempDir(), "daily.jsonl")
	c := NewClient(srv.URL, testKey)
	c.DailyLimitLog = daily
	rec := c.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
	if rec.LimitKind != "RPM" || rec.DailyLimit {
		t.Fatalf("kind %q daily %v", rec.LimitKind, rec.DailyLimit)
	}
	if _, err := os.Stat(daily); !os.IsNotExist(err) {
		t.Fatalf("daily log written for a per-minute 429: %v", err)
	}
}

func TestHeaderDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"2m59.56s": 2*time.Minute + 59560*time.Millisecond,
		"7.66s":    7660 * time.Millisecond,
		"2":        2 * time.Second,
		"0.5":      500 * time.Millisecond,
	} {
		h := http.Header{}
		h.Set("retry-after", in)
		if got, ok := HeaderDuration(h, "retry-after"); !ok || got != want {
			t.Errorf("%q: got %v ok=%v, want %v", in, got, ok, want)
		}
	}
	if _, ok := HeaderDuration(http.Header{}, "retry-after"); ok {
		t.Error("missing header parsed as a duration")
	}
}
