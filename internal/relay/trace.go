package relay

import (
	"time"
)

// Span kinds. A request's spans are contiguous: each starts where the one
// before it ended, from arrival to the end of the reply, so their durations
// add up to total_ms by construction.
const (
	KindQueue   = "queue"   // waiting for a worker slot
	KindLimiter = "limiter" // waiting for the model's rate limits
	KindBackoff = "backoff" // waiting before a retry
	KindModel   = "model"   // one model call (or a cache hit)
	KindTool    = "tool"    // one retrieval tool run
	KindLocal   = "local"   // work in this process: checks, cache I/O, the reply
	KindRequest = "request" // the summary line, one per request; not a span
)

// StepUntracked names a local span covering time between two recorded
// spans: prompt building, JSON parsing, or the goroutine waiting to be
// scheduled. It is a span of its own so the leftover is visible, not
// folded into a neighbour.
const StepUntracked = "untracked"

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
	id        string
	arrival   time.Time
	now       func() time.Time
	spans     []Span
	cursor    time.Time // where the last recorded span ended
	untracked time.Duration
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

// end closes the span now and records it. Any time since the previous
// span ended becomes an untracked span first. A gap under a microsecond
// can't be measured at the trace's precision, so the span absorbs it.
func (o *openSpan) end(attrs map[string]any) Span {
	end := o.t.now()
	t := o.t
	if t.cursor.IsZero() {
		t.cursor = t.arrival
	}
	start := o.start
	if gap := start.Sub(t.cursor); gap >= time.Microsecond {
		t.untracked += gap
		t.record(Span{RequestID: t.id, Kind: KindLocal, Step: StepUntracked}, t.cursor, start, nil)
	} else {
		start = t.cursor
	}
	if end.Before(start) {
		end = start
	}
	return t.record(o.s, start, end, attrs)
}

func (t *trace) record(s Span, start, end time.Time, attrs map[string]any) Span {
	s.Seq = len(t.spans) + 1
	s.StartMS = msBetween(t.arrival, start)
	s.DurMS = msBetween(start, end)
	if len(attrs) > 0 {
		s.Attrs = attrs
	}
	t.spans = append(t.spans, s)
	t.cursor = end
	return s
}

func msBetween(a, b time.Time) float64 { return float64(b.Sub(a).Microseconds()) / 1000 }
