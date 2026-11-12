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
// question_id; draft_first_token_ms (the first draft's first content token,
// blank when there was no live draft), which shows what checking costs;
// degraded (true when the limit policy answered with its smaller setting);
// and tokens_in and tokens_out split by model (ModelColumns), which are
// priced differently. The split columns sum to tokens_in and tokens_out.
var ResultsHeader = []string{"request_id", "scenario", "source", "start_time", "first_token_ms", "total_ms",
	"status", "retries", "tokens_in", "tokens_out", "retrieval_setting", "answer_grade", "question_id", "draft_first_token_ms", "degraded",
	"tokens_in_120b", "tokens_out_120b", "tokens_in_20b", "tokens_out_20b"}

// ModelColumns are the models with token columns of their own in
// results.csv (tokens_in_<suffix>, tokens_out_<suffix>). Config.Validate
// refuses any other model, so the split always sums to the totals.
var ModelColumns = []struct{ Model, Suffix string }{{"openai/gpt-oss-120b", "120b"}, {"openai/gpt-oss-20b", "20b"}}

// added are the columns appended after the brief's, with the value an older
// row gets when its file is migrated to the current header (blank: not
// recorded; cmd/backfill fills the token split from the run's traces).
var added = map[string]string{"question_id": "", "draft_first_token_ms": "", "degraded": "false",
	"tokens_in_120b": "", "tokens_out_120b": "", "tokens_in_20b": "", "tokens_out_20b": ""}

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
	if err := migrateResults(filepath.Join(dir, "results.csv")); err != nil {
		return nil, err
	}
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
		"tokens_in": r.TokensIn, "tokens_out": r.TokensOut, "model_tokens": r.ModelTokens, "calls": r.Calls, "cache_hits": r.CacheHits,
		"decision": r.Decision, "rounds": r.Rounds, "parts_dropped": r.PartsDropped, "untracked_ms": r.UntrackedMS,
		"send_lag_ms": r.SendLagMS, "replay_hits": r.ReplayHits, "replay_misses": r.ReplayMisses,
		"degraded": r.Degraded, "intended_setting": r.IntendedSetting,
		"given_up": r.GivenUp, "cut_tokens_est": r.CutTokensEst,
		"error": r.Error,
	}}
	if err := enc.Encode(summary); err != nil {
		return err
	}
	ans, err := json.Marshal(map[string]any{
		"request_id": r.RequestID, "question_id": r.QuestionID, "scenario": r.Scenario, "source": r.Source,
		"setting": r.Setting, "status": r.Status, "question": r.Question, "reply": r.Reply,
		"citations": r.Citations, "decision": r.Decision, "rounds": r.Rounds, "problems": r.Problems,
		"retrieved": r.Retrieved, "parts": r.Parts, "parts_dropped": r.PartsDropped, "unverified": r.Unverified,
		"notes": r.Notes, "error": r.Error,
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
		strconv.Itoa(r.TokensIn), strconv.Itoa(r.TokensOut), r.Setting, grade, r.QuestionID, "", strconv.FormatBool(r.Degraded)}
	for _, mc := range ModelColumns {
		t := r.ModelTokens[mc.Model]
		row = append(row, strconv.Itoa(t[0]), strconv.Itoa(t[1]))
	}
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

// migrateResults rewrites an existing results.csv whose header is an older,
// shorter version of ResultsHeader, giving every old row the default for
// each column added since. Any other header is an error, never overwritten.
func migrateResults(path string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := csv.NewReader(f).ReadAll()
	f.Close()
	if err != nil || len(rows) == 0 || len(rows[0]) == len(ResultsHeader) && strings.Join(rows[0], ",") == strings.Join(ResultsHeader, ",") {
		return err
	}
	old := rows[0]
	if len(old) >= len(ResultsHeader) || strings.Join(old, ",") != strings.Join(ResultsHeader[:len(old)], ",") {
		return fmt.Errorf("%s: header %v is not an older form of %v; not touching it", path, old, ResultsHeader)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "results.*.tmp")
	if err != nil {
		return err
	}
	w := csv.NewWriter(tmp)
	_ = w.Write(ResultsHeader)
	for _, r := range rows[1:] {
		for _, col := range ResultsHeader[len(old):] {
			r = append(r, added[col])
		}
		_ = w.Write(r)
	}
	w.Flush()
	if err := errors.Join(w.Error(), tmp.Close()); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return os.Rename(tmp.Name(), path)
}

func (o *Outputs) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.csv.Flush()
	return errors.Join(o.csv.Error(), o.results.Close(), o.traces.Close(), o.answers.Close())
}

// Job is one request to send: a question under one pipeline (setting).
type Job struct {
	Question Question
	Pipeline *Pipeline
	Scenario string
	// Patience, when set, is how long the person waits from arrival before
	// leaving. Then the request is cancelled as a disconnect would cancel it,
	// with cause ErrGaveUp. The pipeline never sees it in advance.
	Patience time.Duration
}

// Batch sends jobs open-loop: job i arrives at start + i x Interval whether
// or not earlier ones have finished, so a slow system builds a queue instead
// of slowing the arrivals.
//
// With StopOnDaily, the first request ended by a daily limit stops the
// batch: no further arrivals are sent, requests in flight finish, and every
// request ended by the daily limit is left unrecorded, so a later -resume
// sends it again.
type Batch struct {
	Pipeline *Pipeline // for Run
	Out      *Outputs
	Scenario string // for Run
	Interval time.Duration
	// Offsets, when set, is each job's arrival after the start (one per
	// job), for schedules that aren't evenly spaced. Interval is then unused.
	Offsets     []time.Duration
	StopOnDaily bool
}

// BatchReport says how a batch ended.
type BatchReport struct {
	Sent, Recorded, Unrecorded int
	NotSent                    int    // jobs never sent because the batch stopped
	StoppedBy                  string // the daily limit that stopped it, or ""
}

// Run sends qs under the batch's own pipeline and scenario.
func (b *Batch) Run(ctx context.Context, qs []Question) ([]*Result, error) {
	jobs := make([]Job, len(qs))
	for i, q := range qs {
		jobs[i] = Job{Question: q, Pipeline: b.Pipeline, Scenario: b.Scenario}
	}
	res, _, err := b.RunJobs(ctx, jobs)
	return res, err
}

func (b *Batch) RunJobs(ctx context.Context, jobs []Job) ([]*Result, BatchReport, error) {
	stamp := time.Now().UTC().Format("20060102T150405")
	start := time.Now()
	results := make([]*Result, len(jobs))
	errs := make([]error, len(jobs))
	stop := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var rep BatchReport
	var wg sync.WaitGroup
	for i, j := range jobs {
		arrival := start.Add(time.Duration(i) * b.Interval)
		if b.Offsets != nil {
			arrival = start.Add(b.Offsets[i])
		}
		t := time.NewTimer(time.Until(arrival))
		select {
		case <-t.C:
		case <-ctx.Done():
		case <-stop:
		}
		t.Stop()
		if ctx.Err() != nil || isClosed(stop) {
			rep.NotSent = len(jobs) - i
			break
		}
		rep.Sent++
		id := fmt.Sprintf("%s-%s-%03d", j.Scenario, stamp, i+1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			jctx := ctx
			if j.Patience > 0 {
				c, cancel := context.WithCancelCause(ctx)
				leave := time.AfterFunc(time.Until(arrival.Add(j.Patience)), func() { cancel(ErrGaveUp) })
				defer func() { leave.Stop(); cancel(nil) }()
				jctx = c
			}
			r := j.Pipeline.Run(jctx, id, j.Scenario, j.Question, arrival)
			results[i] = r
			mu.Lock()
			defer mu.Unlock()
			if b.StopOnDaily && r.DailyLimited {
				rep.Unrecorded++
				if rep.StoppedBy == "" {
					rep.StoppedBy = r.Error
				}
				once.Do(func() { close(stop) })
				return
			}
			rep.Recorded++
			errs[i] = b.Out.Write(r)
		}()
	}
	wg.Wait()
	return results, rep, errors.Join(errs...)
}

func isClosed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
