// Command relay runs the question-answering pipeline over eval/questions.csv.
//
//	go run ./cmd/relay -derive-timeouts data/probe/probe.jsonl   # how the timeouts were set; no calls
//	go run ./cmd/relay -scenario eval-steady -settings s256-ts-k5,s512-ts-k3,s512-ts-k5 -interval 30s -dry-run
//	go run ./cmd/relay -scenario eval-steady -settings ... -interval 30s -cache write -allow-real
//	go run ./cmd/relay -scenario eval-noretrieval -setting none -ids Q01,Q06 -interval 30s -allow-real
//
// With several settings, each question is asked under every setting before
// the next question (Q01 under all of them, then Q02...), one arrival every
// -interval. Every plan prints the tokens it is projected to use per model
// against the last 24 hours of real use, before any call.
//
// A daily-limit 429 stops the run (-stop-on-daily, on by default): no more
// arrivals, requests in flight finish, and those the daily limit cut short
// are not recorded. -resume then skips (scenario, question, setting) triples
// already in results.csv.
//
// Calls to Groq itself (base_url on api.groq.com) are refused unless
// -allow-real is given. The stand-in only changes base_url (or -base-url).
// The key is read from the environment variable the config names and is
// never printed or logged.
package main

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"the-relay/internal/awake"
	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

type options struct {
	config, questions, ids, scenario string
	setting, settings                string
	baseURL, out, cache, derive      string
	ledger                           string
	interval                         time.Duration
	allowReal, dryRun, resume        bool
	stopOnDaily, retries             bool
}

func main() {
	var o options
	flag.StringVar(&o.config, "config", "config/relay.json", "pipeline config")
	flag.StringVar(&o.questions, "questions", "eval/questions.csv", "questions CSV (question_id, question)")
	flag.StringVar(&o.ids, "ids", "", "comma-separated question ids to run (default: all)")
	flag.StringVar(&o.scenario, "scenario", "", "scenario name for results.csv; eval* rows are graded later")
	flag.StringVar(&o.setting, "setting", "", "override retrieval_setting, e.g. s256-ts-k10, or none (retrieval off)")
	flag.StringVar(&o.settings, "settings", "", "comma-separated settings, interleaved per question (overrides -setting)")
	flag.StringVar(&o.baseURL, "base-url", "", "override base_url (point it at the stand-in)")
	flag.StringVar(&o.out, "out", "", "override out_dir (results.csv, traces.jsonl, answers.jsonl)")
	flag.StringVar(&o.cache, "cache", "", "override cache.mode: readwrite, write (never read: real timings) or off")
	flag.StringVar(&o.derive, "derive-timeouts", "", "print the timeouts a probe.jsonl supports, then exit")
	flag.StringVar(&o.ledger, "ledger", "data/probe/probe.jsonl,data/runs", "probe logs and run directories holding today's real use")
	flag.DurationVar(&o.interval, "interval", 0, "open-loop gap between arrivals (0: all at once)")
	flag.BoolVar(&o.allowReal, "allow-real", false, "allow calls to the real Groq API")
	flag.BoolVar(&o.dryRun, "dry-run", false, "print the plan and projection; no model calls")
	flag.BoolVar(&o.resume, "resume", false, "skip (scenario, question, setting) triples already in results.csv")
	flag.BoolVar(&o.stopOnDaily, "stop-on-daily", true, "stop at the first daily-limit 429 and don't record the requests it cut short")
	flag.BoolVar(&o.retries, "retries", true, "retry failed model calls and tool runs (docs/policy.md); false sends each once")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Stdout, o); err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, out io.Writer, o options) error {
	cfg, err := relay.LoadConfig(o.config)
	if err != nil {
		return err
	}
	if o.derive != "" {
		recs, err := readRecords(o.derive)
		if err != nil {
			return err
		}
		d, err := relay.DeriveTimeouts(recs)
		if err != nil {
			return err
		}
		d.Report(out, o.derive, cfg)
		return nil
	}
	if o.baseURL != "" {
		cfg.BaseURL = o.baseURL
	}
	if o.setting != "" {
		cfg.RetrievalSetting = o.setting
	}
	if o.out != "" {
		cfg.OutDir = o.out
	}
	if o.cache != "" {
		cfg.Cache.Mode = o.cache
	}
	if !o.retries {
		cfg.MaxAttempts, cfg.Retrieval.MaxAttempts = 1, 1
	}
	names := []string{cfg.RetrievalSetting}
	if o.settings != "" {
		names = splitList(o.settings)
		cfg.RetrievalSetting = names[0]
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	var settings []relay.Setting
	for _, n := range names {
		s, err := relay.ParseSetting(n, cfg.Retrieval.IndexRoot)
		if err != nil {
			return err
		}
		settings = append(settings, s)
	}
	qs, err := loadQuestions(o.questions, o.ids)
	if err != nil {
		return err
	}
	if o.scenario == "" {
		return errors.New("-scenario is required (e.g. eval-steady, or steady for a load test)")
	}

	// One pipeline per setting, sharing the client, limiter, workers and cache.
	source := cfg.Source()
	key := os.Getenv(cfg.KeyEnv)
	client := groq.NewClient(cfg.BaseURL, key)
	client.DailyLimitLog, client.Warn = filepath.Join(cfg.OutDir, "daily_limit_429.jsonl"), os.Stderr
	tools := map[string]*relay.ToolRetriever{}
	pipes := map[string]*relay.Pipeline{}
	var base *relay.Pipeline
	for _, s := range settings {
		tools[s.Name] = &relay.ToolRetriever{Command: cfg.Retrieval.Command, Setting: s}
		if base == nil {
			base = relay.NewPipeline(cfg, s, client, tools[s.Name])
			pipes[s.Name] = base
		} else {
			pipes[s.Name] = base.ForSetting(s, tools[s.Name])
		}
	}
	if d := cfg.Degrade; d.To != "" {
		fs, err := relay.ParseSetting(d.To, cfg.Retrieval.IndexRoot)
		if err != nil {
			return fmt.Errorf("degrade.to: %w", err)
		}
		fb := &relay.ToolRetriever{Command: cfg.Retrieval.Command, Setting: fs}
		for _, p := range pipes {
			p.WithFallback(fs, fb)
		}
	}
	var jobs []relay.Job
	for _, q := range qs {
		for _, s := range settings {
			jobs = append(jobs, relay.Job{Question: q, Pipeline: pipes[s.Name], Scenario: o.scenario})
		}
	}
	if o.resume {
		done, err := doneTriples(filepath.Join(cfg.OutDir, "results.csv"))
		if err != nil {
			return err
		}
		kept := jobs[:0]
		for _, j := range jobs {
			if !done[triple(j.Scenario, j.Question.ID, j.Pipeline.Setting().Name)] {
				kept = append(kept, j)
			}
		}
		fmt.Fprintf(out, "Resume: %d of %d requests already in results.csv; %d to send.\n", len(jobs)-len(kept), len(jobs), len(kept))
		jobs = kept
	}

	printPlan(out, cfg, o, source, settings, tools, len(jobs))
	if err := printProjection(ctx, out, cfg, jobs, tools, splitList(o.ledger)); err != nil {
		return err
	}
	if o.dryRun || len(jobs) == 0 {
		return nil
	}
	if source == "real" && !o.allowReal {
		return errors.New("base_url is the real Groq API; refusing to call it without -allow-real")
	}
	if source == "real" && key == "" {
		return fmt.Errorf("%s is not set; it is read from the environment and never printed", cfg.KeyEnv)
	}

	outs, err := relay.OpenOutputs(cfg.OutDir)
	if err != nil {
		return err
	}
	if release, err := awake.KeepAwake(); err != nil {
		fmt.Fprintf(out, "WARNING: could not keep the machine awake (%v); a sleep would show up as send lag.\n", err)
	} else {
		defer release()
		fmt.Fprintln(out, "Keeping the machine awake until the run ends.")
	}
	results, rep, runErr := (&relay.Batch{Out: outs, Interval: o.interval, StopOnDaily: o.stopOnDaily}).RunJobs(ctx, jobs)
	err = errors.Join(runErr, outs.Close())
	maxUntracked := 0.0
	for _, r := range results {
		if r == nil {
			continue
		}
		mark := ""
		if o.stopOnDaily && r.DailyLimited {
			mark = " [not recorded: daily limit]"
		}
		draft := "-"
		if r.DraftFirstTokenMS != nil {
			draft = fmt.Sprintf("%.0f", *r.DraftFirstTokenMS)
		}
		maxUntracked = max(maxUntracked, r.UntrackedMS)
		fmt.Fprintf(out, "%s %s %-10s %-12s first %6.0f ms (draft %s) total %6.0f ms untracked %.1f ms retries %d tokens %d/%d calls %d%s | %s\n",
			r.QuestionID, r.Setting, r.RequestID[len(r.RequestID)-3:], r.Status, r.FirstTokenMS, draft, r.TotalMS, r.UntrackedMS,
			r.Retries, r.TokensIn, r.TokensOut, r.Calls, mark, clip(r.Reply, 70))
	}
	fmt.Fprintf(out, "\nSent %d, recorded %d, not recorded %d, not sent %d. Most untracked time in one request: %.1f ms.\n",
		rep.Sent, rep.Recorded, rep.Unrecorded, rep.NotSent, maxUntracked)
	hits, misses := 0, 0
	for _, r := range results {
		if r != nil {
			hits, misses = hits+r.ReplayHits, misses+r.ReplayMisses
		}
	}
	if hits+misses > 0 {
		fmt.Fprintf(out, "Stand-in replay: %d hit(s), %d miss(es) (a miss gets a minimal reply; decide refuses).\n", hits, misses)
	}
	if late := lateSends(results, time.Second); len(late) > 0 {
		fmt.Fprintf(out, "WARNING: %d request(s) were sent more than 1 s after their scheduled arrival (a paused process or a sleeping machine?):\n", len(late))
		for _, r := range late {
			fmt.Fprintf(out, "  %s (%s, %s): sent %.0f ms late; its latency includes the lag\n", r.RequestID, r.QuestionID, r.Setting, r.SendLagMS)
		}
	}
	if rep.StoppedBy != "" {
		fmt.Fprintf(out, "Stopped at a daily limit: %s\nRerun the same command with -resume once the budget is back.\n", rep.StoppedBy)
	}
	return err
}

func printPlan(out io.Writer, cfg *relay.Config, o options, source string, settings []relay.Setting, tools map[string]*relay.ToolRetriever, n int) {
	fmt.Fprintf(out, "Scenario %s, source %s (%s), %d request(s), one every %v (about %v), max %d at once.\n",
		o.scenario, source, cfg.BaseURL, n, o.interval, (time.Duration(max(n-1, 0)) * o.interval).Round(time.Second), cfg.MaxConcurrent)
	memory := false
	for _, s := range settings {
		if s.Name == relay.SettingNone {
			memory = true
			fmt.Fprintln(out, "  setting none: retrieval off, one memory call per question, no passages, no checks")
			continue
		}
		fmt.Fprintf(out, "  setting %s: %s, fields %s, k=%d; tool %s (query on stdin)\n", s.Name, s.IndexDir, s.Fields, s.K,
			strings.Join(append([]string{cfg.Retrieval.Command[0]}, tools[s.Name].Args()...), " "))
	}
	steps := []string{relay.StepUnderstand, relay.StepDecide, relay.StepDraft, relay.StepVerify}
	if memory {
		steps = append(steps, relay.StepMemory)
	}
	for _, s := range steps {
		f, st, t := cfg.CallTimeouts(s)
		fmt.Fprintf(out, "  %-10s %-22s max_completion_tokens %4d, effort %-6s timeouts first %v, stall %v, total %v\n",
			s, cfg.Models.For(s), cfg.Steps[s].MaxCompletionTokens, cfg.Steps[s].ReasoningEffort, f, st, t)
	}
	fmt.Fprintf(out, "Deadline %v per request; tool timeout %v x %d attempts; model calls up to %d attempts; cache %s; stop at a daily 429: %v; outputs in %s\n",
		cfg.Deadline(), cfg.ToolTimeout(), cfg.Retrieval.MaxAttempts, cfg.MaxAttempts, cfg.Cache.Mode, o.stopOnDaily, cfg.OutDir)
	if d := cfg.Degrade; d.On() {
		fmt.Fprintf(out, "Limit policy: before decide, wait + %d ms reserve must fit the deadline; %s falls back to %s; otherwise refuse at once.\n", d.ReserveMS, d.From, d.To)
	}
}

// lateSends lists the requests sent more than limit after their scheduled arrival.
func lateSends(results []*relay.Result, limit time.Duration) []*relay.Result {
	var late []*relay.Result
	for _, r := range results {
		if r != nil && r.SendLagMS > float64(limit.Milliseconds()) {
			late = append(late, r)
		}
	}
	return late
}

func triple(scenario, qid, setting string) string { return scenario + "\x00" + qid + "\x00" + setting }

// doneTriples reads the (scenario, question, setting) triples results.csv
// already holds. Every recorded row is final, whatever its status.
func doneTriples(path string) (map[string]bool, error) {
	done := map[string]bool{}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return done, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(rows) == 0 {
		return done, nil
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	for _, need := range []string{"scenario", "question_id", "retrieval_setting"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("%s: no %s column", path, need)
		}
	}
	for _, r := range rows[1:] {
		done[triple(r[col["scenario"]], r[col["question_id"]], r[col["retrieval_setting"]])] = true
	}
	return done, nil
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

func loadQuestions(path, ids string) ([]relay.Question, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(rows) < 2 {
		return nil, fmt.Errorf("%s: no questions", path)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.TrimPrefix(h, string(rune(0xFEFF)))] = i
	}
	qi, ok1 := col["question_id"]
	ti, ok2 := col["question"]
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("%s: needs question_id and question columns", path)
	}
	want := splitList(ids)
	var qs []relay.Question
	for _, row := range rows[1:] {
		q := relay.Question{ID: row[qi], Text: row[ti]}
		if len(want) == 0 || slices.Contains(want, q.ID) {
			qs = append(qs, q)
		}
	}
	for _, id := range want {
		if !slices.ContainsFunc(qs, func(q relay.Question) bool { return q.ID == id }) {
			return nil, fmt.Errorf("question %s is not in %s", id, path)
		}
	}
	return qs, nil
}

func readRecords(path string) ([]*groq.Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	var recs []*groq.Record
	for sc.Scan() {
		if len(strings.TrimSpace(sc.Text())) == 0 {
			continue
		}
		var r groq.Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		recs = append(recs, &r)
	}
	return recs, sc.Err()
}
