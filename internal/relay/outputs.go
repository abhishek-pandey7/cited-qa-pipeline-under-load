package relay

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ResultsHeader is the brief's columns in the brief's order, then
// question_id and draft_first_token_ms (the first draft's first content
// token, blank when there was no live draft), which shows what checking costs.
var ResultsHeader = []string{"request_id", "scenario", "source", "start_time", "first_token_ms", "total_ms",
	"status", "retries", "tokens_in", "tokens_out", "retrieval_setting", "answer_grade", "question_id", "draft_first_token_ms"}

// IsEval mirrors eval/grading.py: scenarios named eval* are graded; every
// other scenario is a load test, graded not_graded.
func IsEval(scenario string) bool { return strings.HasPrefix(strings.ToLower(scenario), "eval") }

// Outputs appends to results.csv, traces.jsonl and answers.jsonl in one
// directory. Every request is written whole, under one lock, as it finishes.
type Outputs struct {
	mu                       sync.Mutex
	results, traces, answers *os.File
	csv                      *csv.Writer
}

func OpenOutputs(dir string) (*Outputs, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	open := func(name string) (*os.File, bool, error) {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, false, err
		}
		st, err := f.Stat()
		return f, err == nil && st.Size() == 0, err
	}
	o := &Outputs{}
	var isNew bool
	var err error
	if o.results, isNew, err = open("results.csv"); err != nil {
		return nil, err
	}
	o.csv = csv.NewWriter(o.results)
	if isNew {
		if err := o.csv.Write(ResultsHeader); err != nil {
			return nil, err
		}
		o.csv.Flush()
	}
	if o.traces, _, err = open("traces.jsonl"); err != nil {
		return nil, errors.Join(err, o.results.Close())
	}
	if o.answers, _, err = open("answers.jsonl"); err != nil {
		return nil, errors.Join(err, o.results.Close(), o.traces.Close())
	}
	return o, nil
}

// Write records one finished request: its spans and a summary line in
// traces.jsonl, its reply in answers.jsonl, one row in results.csv.
func (o *Outputs) Write(r *Result) error {
	var tb strings.Builder
	enc := json.NewEncoder(&tb)
	for _, s := range r.Spans {
		if err := enc.Encode(s); err != nil {
			return err
		}
	}
	summary := Span{RequestID: r.RequestID, Seq: len(r.Spans) + 1, Kind: KindRequest, Step: "request", DurMS: r.TotalMS, Attrs: map[string]any{
		"question_id": r.QuestionID, "scenario": r.Scenario, "source": r.Source, "setting": r.Setting,
		"arrival": r.Arrival.UTC().Format(time.RFC3339Nano), "status": r.Status,
		"first_token_ms": r.FirstTokenMS, "draft_first_token_ms": r.DraftFirstTokenMS, "total_ms": r.TotalMS, "retries": r.Retries,
		"tokens_in": r.TokensIn, "tokens_out": r.TokensOut, "calls": r.Calls, "cache_hits": r.CacheHits,
		"decision": r.Decision, "rounds": r.Rounds, "error": r.Error,
	}}
	if err := enc.Encode(summary); err != nil {
		return err
	}
	ans, err := json.Marshal(map[string]any{
		"request_id": r.RequestID, "question_id": r.QuestionID, "scenario": r.Scenario, "source": r.Source,
		"setting": r.Setting, "status": r.Status, "question": r.Question, "reply": r.Reply,
		"citations": r.Citations, "decision": r.Decision, "rounds": r.Rounds, "problems": r.Problems,
		"retrieved": r.Retrieved, "parts": r.Parts, "unverified": r.Unverified, "notes": r.Notes, "error": r.Error,
	})
	if err != nil {
		return err
	}
	grade := "not_graded"
	if IsEval(r.Scenario) {
		grade = "" // filled by the offline grading pass over answers.jsonl
	}
	row := []string{r.RequestID, r.Scenario, r.Source, r.Arrival.UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		ms1(r.FirstTokenMS), ms1(r.TotalMS), r.Status, strconv.Itoa(r.Retries),
		strconv.Itoa(r.TokensIn), strconv.Itoa(r.TokensOut), r.Setting, grade, r.QuestionID, ""}
	if r.DraftFirstTokenMS != nil {
		row[13] = ms1(*r.DraftFirstTokenMS)
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if _, err := o.traces.WriteString(tb.String()); err != nil {
		return err
	}
	if _, err := o.answers.Write(append(ans, '\n')); err != nil {
		return err
	}
	if err := o.csv.Write(row); err != nil {
		return err
	}
	o.csv.Flush()
	return o.csv.Error()
}

func ms1(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

func (o *Outputs) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.csv.Flush()
	return errors.Join(o.csv.Error(), o.results.Close(), o.traces.Close(), o.answers.Close())
}

// Batch sends questions open-loop: question i arrives at start + i x
// Interval whether or not earlier ones have finished, so a slow system
// builds a queue instead of slowing the arrivals.
type Batch struct {
	Pipeline *Pipeline
	Out      *Outputs
	Scenario string
	Interval time.Duration
}

func (b *Batch) Run(ctx context.Context, qs []Question) ([]*Result, error) {
	stamp := time.Now().UTC().Format("20060102T150405")
	start := time.Now()
	results := make([]*Result, len(qs))
	errs := make([]error, len(qs))
	var wg sync.WaitGroup
	for i, q := range qs {
		arrival := start.Add(time.Duration(i) * b.Interval)
		if err := SleepCtx(ctx, time.Until(arrival)); err != nil {
			break
		}
		id := fmt.Sprintf("%s-%s-%03d", b.Scenario, stamp, i+1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = b.Pipeline.Run(ctx, id, b.Scenario, q, arrival)
			errs[i] = b.Out.Write(results[i])
		}()
	}
	wg.Wait()
	return results, errors.Join(errs...)
}
