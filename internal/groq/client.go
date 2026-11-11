// Package groq is a small streaming client for Groq's OpenAI-compatible chat
// API. Every call produces a Record with raw timings, response headers, usage
// and error bodies.
//
// The API key lives only in an unexported field and in the outgoing
// Authorization header. Records never include request headers, and error
// strings are scrubbed of the key before they are stored.
package groq

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is Groq's OpenAI-compatible endpoint.
const DefaultBaseURL = "https://api.groq.com/openai/v1"

// Message is one chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request describes one streamed chat completion.
type Request struct {
	Model               string
	Messages            []Message
	MaxCompletionTokens int    // 0: not sent
	ReasoningEffort     string // "": not sent, so the model's default applies
	IncludeUsage        bool   // send stream_options.include_usage

	// Timeouts enforced while streaming; zero disables each. FirstToken runs
	// from send until the first reasoning or content delta, Stall between
	// chunks after that, Total from send to the end of the stream. A timeout
	// cancels the call and is named in Record.TimedOut. Never sent.
	FirstTokenTimeout time.Duration
	StallTimeout      time.Duration
	TotalTimeout      time.Duration
	// KeepDeltas stores every reasoning and content delta with its time in
	// Record.Deltas, so a streamed reply can be replayed later. Never sent.
	KeepDeltas bool
	// Header holds extra request headers. The pipeline sets one only for the
	// stand-in (its replay key); a call to Groq carries none.
	Header map[string]string

	// Copied into the Record for bookkeeping. Never sent.
	Test   string
	Label  string
	CallNo int
}

// EstimateTokens is a rough chars/4 count, used for pacing and budget checks
// before a call. The real count arrives in the usage object.
func EstimateTokens(msgs []Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content)
	}
	return n/4 + 8*len(msgs)
}

// Record is one JSONL line: everything observed about one call. Times ending
// in MS are milliseconds after SendTime.
type Record struct {
	Test   string `json:"test"`
	Label  string `json:"label"`
	CallNo int    `json:"call_no"`
	Model  string `json:"model"`

	PromptChars         int    `json:"prompt_chars"`
	PromptTokensEst     int    `json:"prompt_tokens_est"`
	PromptTokens        *int   `json:"prompt_tokens"` // from usage; null if none arrived
	PromptSHA256        string `json:"prompt_sha256"`
	MaxCompletionTokens int    `json:"max_completion_tokens"`
	ReasoningEffort     string `json:"reasoning_effort"`

	SendTime         time.Time `json:"send_time"`
	ConnReused       *bool     `json:"conn_reused"`
	ConnectMS        *float64  `json:"connect_ms"`
	TLSMS            *float64  `json:"tls_ms"`
	HeadersMS        *float64  `json:"headers_ms"`
	FirstReasoningMS *float64  `json:"first_reasoning_ms"`
	FirstContentMS   *float64  `json:"first_content_ms"`
	ChunkMS          []float64 `json:"chunk_ms"`
	// ChunkKinds has one letter per ChunkMS entry: r reasoning, c content,
	// b both, u usage, e error event, o other (e.g. role only), ? unparseable.
	ChunkKinds string    `json:"chunk_kinds"`
	EndMS      float64   `json:"end_ms"`
	EndTime    time.Time `json:"end_time"`

	Status  int         `json:"status"`
	Headers http.Header `json:"headers"`

	Usage        json.RawMessage `json:"usage"`
	XGroq        json.RawMessage `json:"x_groq"`
	FinishReason string          `json:"finish_reason"`
	Content      string          `json:"content"`
	Reasoning    string          `json:"reasoning"`

	ErrorBody      string          `json:"error_body"`   // full body of a non-200 response
	StreamError    json.RawMessage `json:"stream_error"` // error event inside a 200 stream
	TransportError string          `json:"transport_error"`
	LimitKind      string          `json:"limit_kind"` // RPM, RPD, TPM, TPD... read from the error message
	DailyLimit     bool            `json:"daily_limit"`

	// TimedOut names the timeout that ended the call: first_token, stall,
	// total, or deadline (the caller's context). Empty if none fired.
	TimedOut string  `json:"timed_out,omitempty"`
	Deltas   []Delta `json:"deltas,omitempty"` // only with Request.KeepDeltas
}

// Delta is one streamed piece of reasoning or content, MS after send.
type Delta struct {
	MS        float64 `json:"ms"`
	Reasoning string  `json:"r,omitempty"`
	Content   string  `json:"c,omitempty"`
}

// Usage is the part of the usage object this package reads. The raw object
// is kept in Record.Usage or Record.XGroq.
type Usage struct {
	PromptTokens        int     `json:"prompt_tokens"`
	CompletionTokens    int     `json:"completion_tokens"`
	TotalTokens         int     `json:"total_tokens"`
	QueueTime           float64 `json:"queue_time"`
	PromptTime          float64 `json:"prompt_time"`
	CompletionTime      float64 `json:"completion_time"`
	TotalTime           float64 `json:"total_time"`
	PromptTokensDetails *struct {
		CachedTokens *int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens *int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

// ReasoningTokens returns the reasoning count if the API reported one.
func (u *Usage) ReasoningTokens() (int, bool) {
	if u.CompletionTokensDetails == nil || u.CompletionTokensDetails.ReasoningTokens == nil {
		return 0, false
	}
	return *u.CompletionTokensDetails.ReasoningTokens, true
}

// CachedTokens returns the cached prompt count if the API reported one.
func (u *Usage) CachedTokens() (int, bool) {
	if u.PromptTokensDetails == nil || u.PromptTokensDetails.CachedTokens == nil {
		return 0, false
	}
	return *u.PromptTokensDetails.CachedTokens, true
}

func present(raw json.RawMessage) bool {
	s := bytes.TrimSpace(raw)
	return len(s) > 0 && !bytes.Equal(s, []byte("null"))
}

// ParsedUsage reads the usage object, falling back to x_groq.usage.
func (r *Record) ParsedUsage() (*Usage, bool) {
	raw := r.Usage
	if !present(raw) {
		var xg struct {
			Usage json.RawMessage `json:"usage"`
		}
		if !present(r.XGroq) || json.Unmarshal(r.XGroq, &xg) != nil || !present(xg.Usage) {
			return nil, false
		}
		raw = xg.Usage
	}
	var u Usage
	if err := json.Unmarshal(raw, &u); err != nil {
		return nil, false
	}
	return &u, true
}

// Client sends streamed chat completions and records them.
type Client struct {
	BaseURL       string
	HTTP          *http.Client
	DailyLimitLog string    // JSONL file that receives every daily-limit 429; "" disables
	Warn          io.Writer // where daily-limit notices are printed; nil disables

	apiKey string
	mu     sync.Mutex
}

// NewClient returns a client for baseURL ("" means DefaultBaseURL).
func NewClient(baseURL, apiKey string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP:    &http.Client{Transport: tr},
		apiKey:  apiKey,
	}
}

// String and GoString keep the key out of any accidental %v or %#v.
func (c *Client) String() string   { return "groq.Client(" + c.BaseURL + ")" }
func (c *Client) GoString() string { return c.String() }

func (c *Client) scrub(s string) string {
	if c.apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, c.apiKey, "[redacted]")
}

// Stream sends one request with stream=true and reads it to the end. It never
// retries. Failures are returned inside the Record, not as an error.
func (c *Client) Stream(ctx context.Context, req Request) *Record {
	rec := &Record{
		Test: req.Test, Label: req.Label, CallNo: req.CallNo, Model: req.Model,
		MaxCompletionTokens: req.MaxCompletionTokens, ReasoningEffort: req.ReasoningEffort,
		PromptTokensEst: EstimateTokens(req.Messages), ChunkMS: []float64{},
	}
	h := sha256.New()
	for _, m := range req.Messages {
		rec.PromptChars += len(m.Content)
		h.Write([]byte(m.Role))
		h.Write([]byte{0})
		h.Write([]byte(m.Content))
		h.Write([]byte{0})
	}
	rec.PromptSHA256 = hex.EncodeToString(h.Sum(nil))

	body := map[string]any{"model": req.Model, "messages": req.Messages, "stream": true}
	if req.MaxCompletionTokens > 0 {
		body["max_completion_tokens"] = req.MaxCompletionTokens
	}
	if req.ReasoningEffort != "" {
		body["reasoning_effort"] = req.ReasoningEffort
	}
	if req.IncludeUsage {
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	send := time.Now()
	rec.SendTime = send.UTC()
	payload, err := json.Marshal(body)
	if err != nil {
		rec.TransportError = "encode request: " + err.Error()
		c.finish(rec, send)
		return rec
	}

	tt := &traceTimes{}
	send = time.Now()
	wctx, wd := newWatchdog(ctx, req)
	defer wd.release()
	hreq, err := http.NewRequestWithContext(httptrace.WithClientTrace(wctx, tt.trace()),
		http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		rec.TransportError = "build request: " + c.scrub(err.Error())
		c.finish(rec, send)
		return rec
	}
	hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "text/event-stream")
	for k, v := range req.Header {
		if !strings.EqualFold(k, "Authorization") {
			hreq.Header.Set(k, v)
		}
	}

	rec.SendTime = send.UTC()
	resp, err := c.HTTP.Do(hreq)
	tt.copyTo(rec)
	if err != nil {
		rec.TransportError = c.scrub(err.Error())
		wd.result(rec, ctx, wctx)
		c.finish(rec, send)
		return rec
	}
	defer resp.Body.Close()
	hm := round2(msSince(send))
	rec.HeadersMS = &hm
	rec.Status = resp.StatusCode
	rec.Headers = resp.Header.Clone()

	if resp.StatusCode != http.StatusOK {
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		rec.ErrorBody = string(b)
		if rerr != nil {
			rec.TransportError = "read error body: " + c.scrub(rerr.Error())
		}
		rec.LimitKind = LimitKind(rec.ErrorBody)
	} else {
		c.readStream(resp.Body, rec, send, wd, req.KeepDeltas)
	}
	wd.result(rec, ctx, wctx)
	c.finish(rec, send)
	return rec
}

var (
	errFirstToken = errors.New("first-token timeout")
	errStall      = errors.New("stall timeout")
	errTotal      = errors.New("total timeout")
)

// watchdog cancels a call when one of its timeouts fires. The first-token
// timer runs from send; the stall timer starts at the first token and is
// re-armed by every chunk after it.
type watchdog struct {
	mu      sync.Mutex
	cancel  context.CancelCauseFunc
	first   *time.Timer
	stall   *time.Timer
	total   *time.Timer
	stallD  time.Duration
	started bool
	stopped bool
}

func newWatchdog(ctx context.Context, req Request) (context.Context, *watchdog) {
	wctx, cancel := context.WithCancelCause(ctx)
	w := &watchdog{cancel: cancel, stallD: req.StallTimeout}
	if req.TotalTimeout > 0 {
		w.total = time.AfterFunc(req.TotalTimeout, func() { cancel(errTotal) })
	}
	if req.FirstTokenTimeout > 0 {
		w.first = time.AfterFunc(req.FirstTokenTimeout, func() { cancel(errFirstToken) })
	}
	return wctx, w
}

// chunk is called for every SSE data line. token says whether it carried
// reasoning or content; before the first token only the first-token timer runs.
func (w *watchdog) chunk(token bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	if !w.started {
		if !token {
			return
		}
		w.started = true
		if w.first != nil {
			w.first.Stop()
		}
		if w.stallD > 0 {
			w.stall = time.AfterFunc(w.stallD, func() { w.cancel(errStall) })
		}
		return
	}
	if w.stall != nil {
		w.stall.Reset(w.stallD)
	}
}

func (w *watchdog) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = true
	for _, t := range []*time.Timer{w.first, w.stall, w.total} {
		if t != nil {
			t.Stop()
		}
	}
}

// result stops the timers and, if the call failed, names the timeout that
// caused it. A timer that fires after a clean finish is ignored.
func (w *watchdog) result(rec *Record, parent, wctx context.Context) {
	w.stop()
	if rec.TransportError == "" {
		return
	}
	switch cause := context.Cause(wctx); {
	case errors.Is(cause, errFirstToken):
		rec.TimedOut = "first_token"
	case errors.Is(cause, errStall):
		rec.TimedOut = "stall"
	case errors.Is(cause, errTotal):
		rec.TimedOut = "total"
	case errors.Is(parent.Err(), context.DeadlineExceeded):
		rec.TimedOut = "deadline"
	}
}

func (w *watchdog) release() {
	w.stop()
	w.cancel(context.Canceled)
}

type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage json.RawMessage `json:"usage"`
	XGroq json.RawMessage `json:"x_groq"`
	Error json.RawMessage `json:"error"`
}

func (c *Client) readStream(body io.Reader, rec *Record, send time.Time, wd *watchdog, keepDeltas bool) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	var content, reasoning, kinds strings.Builder
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(line[len("data:"):])
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		t := round2(msSince(send))
		var ch streamChunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			rec.ChunkMS = append(rec.ChunkMS, t)
			kinds.WriteByte('?')
			wd.chunk(false)
			continue
		}
		var hasR, hasC bool
		var dr, dc strings.Builder
		for _, choice := range ch.Choices {
			r := choice.Delta.Reasoning
			if r == "" {
				r = choice.Delta.ReasoningContent
			}
			if r != "" {
				reasoning.WriteString(r)
				dr.WriteString(r)
				hasR = true
			}
			if choice.Delta.Content != "" {
				content.WriteString(choice.Delta.Content)
				dc.WriteString(choice.Delta.Content)
				hasC = true
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				rec.FinishReason = *choice.FinishReason
			}
		}
		wd.chunk(hasR || hasC)
		if keepDeltas && (hasR || hasC) {
			rec.Deltas = append(rec.Deltas, Delta{MS: t, Reasoning: dr.String(), Content: dc.String()})
		}
		xgUsage := present(ch.XGroq) && bytes.Contains(ch.XGroq, []byte(`"usage"`))
		kind := byte('o')
		switch {
		case present(ch.Error):
			kind = 'e'
			rec.StreamError = append(json.RawMessage(nil), ch.Error...)
		case hasR && hasC:
			kind = 'b'
		case hasR:
			kind = 'r'
		case hasC:
			kind = 'c'
		case present(ch.Usage) || xgUsage:
			kind = 'u'
		}
		if hasR && rec.FirstReasoningMS == nil {
			v := t
			rec.FirstReasoningMS = &v
		}
		if hasC && rec.FirstContentMS == nil {
			v := t
			rec.FirstContentMS = &v
		}
		if present(ch.Usage) {
			rec.Usage = append(json.RawMessage(nil), ch.Usage...)
		}
		if present(ch.XGroq) && (!present(rec.XGroq) || xgUsage) {
			rec.XGroq = append(json.RawMessage(nil), ch.XGroq...)
		}
		rec.ChunkMS = append(rec.ChunkMS, t)
		kinds.WriteByte(kind)
	}
	if err := sc.Err(); err != nil {
		rec.TransportError = "read stream: " + c.scrub(err.Error())
	}
	rec.Content, rec.Reasoning, rec.ChunkKinds = content.String(), reasoning.String(), kinds.String()
}

func (c *Client) finish(rec *Record, send time.Time) {
	end := time.Now()
	rec.EndMS = round2(float64(end.Sub(send).Microseconds()) / 1000)
	rec.EndTime = end.UTC()
	if u, ok := rec.ParsedUsage(); ok {
		p := u.PromptTokens
		rec.PromptTokens = &p
	}
	if rec.LimitKind == "" && present(rec.StreamError) {
		rec.LimitKind = LimitKind(string(rec.StreamError))
	}
	rec.DailyLimit = IsDailyKind(rec.LimitKind)
	if rec.DailyLimit {
		c.logDaily(rec)
	}
}

// logDaily appends the whole record to DailyLimitLog and prints a notice, so
// a daily-limit 429 hit during any later run is kept in full.
func (c *Client) logDaily(rec *Record) {
	if c.Warn != nil {
		fmt.Fprintf(c.Warn, "groq: daily limit (%s) hit on %s: %s\n", rec.LimitKind, rec.Model, ErrorMessage(rec))
	}
	if c.DailyLimitLog == "" {
		return
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := os.OpenFile(c.DailyLimitLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		if c.Warn != nil {
			fmt.Fprintf(c.Warn, "groq: could not write %s: %v\n", c.DailyLimitLog, err)
		}
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
	_ = f.Sync()
}

var limitKindRe = regexp.MustCompile(`\((RPM|RPD|TPM|TPD|ASH|ASD)\)`)

// LimitKind reads which limit an error message names, e.g. "TPM" from
// "... on tokens per minute (TPM): Limit 8000 ...". "DAY" means a per-day
// limit without a recognised abbreviation.
func LimitKind(body string) string {
	if m := limitKindRe.FindStringSubmatch(body); m != nil {
		return m[1]
	}
	l := strings.ToLower(body)
	switch {
	case strings.Contains(l, "tokens per day"):
		return "TPD"
	case strings.Contains(l, "requests per day"):
		return "RPD"
	case strings.Contains(l, "per day"):
		return "DAY"
	case strings.Contains(l, "tokens per minute"):
		return "TPM"
	case strings.Contains(l, "requests per minute"):
		return "RPM"
	}
	return ""
}

// IsDailyKind reports whether a LimitKind is a per-day limit.
func IsDailyKind(k string) bool { return k == "RPD" || k == "TPD" || k == "ASD" || k == "DAY" }

// ErrorMessage extracts error.message from an error body or stream error,
// falling back to the start of the raw text.
func ErrorMessage(rec *Record) string {
	src := rec.ErrorBody
	if src == "" && present(rec.StreamError) {
		src = string(rec.StreamError)
	}
	var e struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(src), &e) == nil {
		if e.Error != nil && e.Error.Message != "" {
			return e.Error.Message
		}
		if e.Message != "" {
			return e.Message
		}
	}
	if src == "" {
		return rec.TransportError
	}
	if len(src) > 300 {
		src = src[:300] + "..."
	}
	return src
}

// HeaderInt parses an integer header such as x-ratelimit-remaining-tokens.
func HeaderInt(h http.Header, key string) (int, bool) {
	v := strings.TrimSpace(h.Get(key))
	if v == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n, true
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return int(f), true
	}
	return 0, false
}

// HeaderDuration parses "7.66s", "2m59.56s", plain seconds ("2") or an HTTP
// date, as used by retry-after and the x-ratelimit-reset-* headers.
func HeaderDuration(h http.Header, key string) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get(key))
	if v == "" {
		return 0, false
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d, true
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Duration(f * float64(time.Second)), true
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t), true
	}
	return 0, false
}

type traceTimes struct {
	mu           sync.Mutex
	connectStart time.Time
	tlsStart     time.Time
	connectMS    *float64
	tlsMS        *float64
	reused       *bool
}

func (t *traceTimes) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		ConnectStart: func(string, string) {
			t.mu.Lock()
			if t.connectStart.IsZero() {
				t.connectStart = time.Now()
			}
			t.mu.Unlock()
		},
		ConnectDone: func(_, _ string, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if err == nil && t.connectMS == nil && !t.connectStart.IsZero() {
				v := round2(msSince(t.connectStart))
				t.connectMS = &v
			}
		},
		TLSHandshakeStart: func() {
			t.mu.Lock()
			t.tlsStart = time.Now()
			t.mu.Unlock()
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if err == nil && !t.tlsStart.IsZero() {
				v := round2(msSince(t.tlsStart))
				t.tlsMS = &v
			}
		},
		GotConn: func(i httptrace.GotConnInfo) {
			t.mu.Lock()
			r := i.Reused
			t.reused = &r
			t.mu.Unlock()
		},
	}
}

func (t *traceTimes) copyTo(rec *Record) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec.ConnReused, rec.ConnectMS, rec.TLSMS = t.reused, t.connectMS, t.tlsMS
}

func msSince(t time.Time) float64 { return float64(time.Since(t).Microseconds()) / 1000 }

func round2(v float64) float64 { return math.Round(v*100) / 100 }
