// Command relay runs the question-answering pipeline over eval/questions.csv.
//
//	go run ./cmd/relay -derive-timeouts data/probe/probe.jsonl   # how the timeouts were set; no calls
//	go run ./cmd/relay -dry-run                                  # resolved config and plan; no calls
//	go run ./cmd/relay -scenario eval-s512-ts-k5 -ids Q01,Q13    # run against config's base_url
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
	"slices"
	"strings"
	"time"

	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

func main() {
	var (
		configPath = flag.String("config", "config/relay.json", "pipeline config")
		questions  = flag.String("questions", "eval/questions.csv", "questions CSV (question_id, question)")
		ids        = flag.String("ids", "", "comma-separated question ids to run (default: all)")
		scenario   = flag.String("scenario", "", "scenario name for results.csv; eval* rows are graded later")
		setting    = flag.String("setting", "", "override retrieval_setting, e.g. s256-ts-k10")
		baseURL    = flag.String("base-url", "", "override base_url (point it at the stand-in)")
		outDir     = flag.String("out", "", "override out_dir (results.csv, traces.jsonl, answers.jsonl)")
		interval   = flag.Duration("interval", 0, "open-loop gap between arrivals (0: all at once)")
		allowReal  = flag.Bool("allow-real", false, "allow calls to the real Groq API")
		dryRun     = flag.Bool("dry-run", false, "print the resolved config and plan; no calls")
		derive     = flag.String("derive-timeouts", "", "print the timeouts a probe.jsonl supports, then exit")
	)
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Stdout, *configPath, *questions, *ids, *scenario, *setting, *baseURL, *outDir, *derive, *interval, *allowReal, *dryRun); err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, out io.Writer, configPath, questionsPath, ids, scenario, settingName, baseURL, outDir, derive string,
	interval time.Duration, allowReal, dryRun bool) error {
	cfg, err := relay.LoadConfig(configPath)
	if err != nil {
		return err
	}
	if derive != "" {
		recs, err := readRecords(derive)
		if err != nil {
			return err
		}
		d, err := relay.DeriveTimeouts(recs)
		if err != nil {
			return err
		}
		d.Report(out, derive, cfg)
		return nil
	}
	if baseURL != "" {
		cfg.BaseURL = baseURL
	}
	if settingName != "" {
		cfg.RetrievalSetting = settingName
	}
	if outDir != "" {
		cfg.OutDir = outDir
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	setting, err := relay.ParseSetting(cfg.RetrievalSetting, cfg.Retrieval.IndexRoot)
	if err != nil {
		return err
	}
	qs, err := loadQuestions(questionsPath, ids)
	if err != nil {
		return err
	}
	if scenario == "" {
		return errors.New("-scenario is required (e.g. eval-" + setting.Name + ", or steady for a load test)")
	}
	source := cfg.Source()
	tool := &relay.ToolRetriever{Command: cfg.Retrieval.Command, Setting: setting}
	fmt.Fprintf(out, "Scenario %s, source %s (%s), setting %s (%s, fields %s, k=%d), %d question(s), interval %v, max %d at once.\n",
		scenario, source, cfg.BaseURL, setting.Name, setting.IndexDir, setting.Fields, setting.K, len(qs), interval, cfg.MaxConcurrent)
	fmt.Fprintf(out, "Tool: %s (query on stdin)\n", strings.Join(append([]string{cfg.Retrieval.Command[0]}, tool.Args()...), " "))
	for _, s := range []string{relay.StepUnderstand, relay.StepDecide, relay.StepDraft, relay.StepVerify} {
		f, st, t := cfg.CallTimeouts(s)
		fmt.Fprintf(out, "  %-10s %-22s max_completion_tokens %4d, effort %-6s timeouts first %v, stall %v, total %v\n",
			s, cfg.Models.For(s), cfg.Steps[s].MaxCompletionTokens, cfg.Steps[s].ReasoningEffort, f, st, t)
	}
	fmt.Fprintf(out, "Deadline %v per request; tool timeout %v x %d attempts; cache %s; outputs in %s\n",
		cfg.Deadline(), cfg.ToolTimeout(), cfg.Retrieval.MaxAttempts, cfg.Cache.Mode, cfg.OutDir)
	if dryRun {
		return nil
	}
	if source == "real" && !allowReal {
		return errors.New("base_url is the real Groq API; refusing to call it without -allow-real")
	}
	key := os.Getenv(cfg.KeyEnv)
	if source == "real" && key == "" {
		return fmt.Errorf("%s is not set; it is read from the environment and never printed", cfg.KeyEnv)
	}

	client := groq.NewClient(cfg.BaseURL, key)
	client.DailyLimitLog, client.Warn = cfg.OutDir+"/daily_limit_429.jsonl", os.Stderr
	p := relay.NewPipeline(cfg, setting, client, tool)
	outs, err := relay.OpenOutputs(cfg.OutDir)
	if err != nil {
		return err
	}
	results, runErr := (&relay.Batch{Pipeline: p, Out: outs, Scenario: scenario, Interval: interval}).Run(ctx, qs)
	err = errors.Join(runErr, outs.Close())
	for _, r := range results {
		if r == nil {
			continue
		}
		fmt.Fprintf(out, "%s %s %-12s first %7.0f ms total %7.0f ms retries %d tokens %d/%d calls %d cache %d | %s\n",
			r.RequestID, r.QuestionID, r.Status, r.FirstTokenMS, r.TotalMS, r.Retries, r.TokensIn, r.TokensOut, r.Calls, r.CacheHits, clip(r.Reply, 90))
	}
	return err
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
	var want []string
	for _, id := range strings.Split(ids, ",") {
		if id = strings.TrimSpace(id); id != "" {
			want = append(want, id)
		}
	}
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
