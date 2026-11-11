package relay

import (
	"time"
)

// Span kinds. Spans of one request are sequential and together cover it
// from arrival to the reply, so their durations add up to total_ms.
const (
	KindQueue   = "queue"   // waiting for a worker slot
	KindLimiter = "limiter" // waiting for the model's rate limits
	KindBackoff = "backoff" // waiting before a retry
	KindModel   = "model"   // one model call (or a cache hit)
	KindTool    = "tool"    // one retrieval tool run
	KindLocal   = "local"   // work in this process: checks, the reply
	KindRequest = "request" // the summary line, one per request; not a span
)

// Span is one line of traces.jsonl. StartMS and DurMS are milliseconds,
// with microsecond precision, measured from the request's arrival.
type Span struct {
	RequestID string         `json:"request_id"`
	Seq       int            `json:"seq"`
	Kind      string         `json:"kind"`
	Step      string         `json:"step"`
	Round     int            `json:"round,omitempty"`
	Attempt   int            `json:"attempt,omitempty"`
	StartMS   float64        `json:"start_ms"`
	DurMS     float64        `json:"dur_ms"`
	Attrs     map[string]any `json:"attrs,omitempty"`
}

type trace struct {
	id      string
	arrival time.Time
	now     func() time.Time
	spans   []Span
}

type openSpan struct {
	t     *trace
	s     Span
	start time.Time
}

func (t *trace) start(kind, step string) *openSpan { return t.startAt(kind, step, t.now()) }

func (t *trace) startAt(kind, step string, at time.Time) *openSpan {
	return &openSpan{t: t, start: at, s: Span{RequestID: t.id, Kind: kind, Step: step}}
}

// end closes the span now and records it.
func (o *openSpan) end(attrs map[string]any) Span {
	end := o.t.now()
	o.s.Seq = len(o.t.spans) + 1
	o.s.StartMS = msBetween(o.t.arrival, o.start)
	o.s.DurMS = msBetween(o.start, end)
	if len(attrs) > 0 {
		o.s.Attrs = attrs
	}
	o.t.spans = append(o.t.spans, o.s)
	return o.s
}

func msBetween(a, b time.Time) float64 { return float64(b.Sub(a).Microseconds()) / 1000 }
