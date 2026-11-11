// Command probe measures Groq's free tier before the pipeline runs: whether
// models share budgets, latency spread, how the per-minute limiter counts
// tokens, what an oversized request returns, the per-minute request limit,
// requests in flight, and prompt caching. Every call is one raw JSONL line in
// probe.jsonl. Nothing is retried.
//
// The cap on calls (-cap) is counted on disk before each call is sent, so
// reruns can't exceed it. Tests already finished are skipped on a rerun. A
// ledger stops calls before either model reaches -token-cap tokens in a
// rolling 24 hours.
//
//	go run ./cmd/probe -dry-run   # print the plan; no calls
//	go run ./cmd/probe            # run every test not yet done (needs GROQ_API_KEY)
//	go run ./cmd/probe -summary   # summarise probe.jsonl; no calls
//	go run ./cmd/probe -scan      # list daily-limit 429s in probe.jsonl and daily_limit_429.jsonl
//
// Rerunning one test appends to probe.jsonl; earlier records stay. The Test 3
// rerun (the first attempt was under the limit) used:
//
//	go run ./cmd/probe -only t3 -redo -cap 94
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"the-relay/internal/groq"
)

type config struct {
	dir, keyEnv, baseURL string
	big, small           string
	only, filler         string
	capCalls, capTokens  int
	latencyN, burstExtra int
	tpm, t3Tokens        int
	idle, timeout        time.Duration

	redo, dryRun, summary, scan, noStreamOptions bool
}

func defaultConfig() config {
	return config{
		dir: filepath.Join("data", "probe"), keyEnv: "GROQ_API_KEY", baseURL: groq.DefaultBaseURL,
		big: "openai/gpt-oss-120b", small: "openai/gpt-oss-20b",
		capCalls: 60, capTokens: 150_000, burstExtra: 20, tpm: 8000, t3Tokens: 9500,
		idle: 61 * time.Second, timeout: 120 * time.Second,
	}
}

type deps struct {
	key    string
	now    func() time.Time
	sleep  func(time.Duration)
	out    io.Writer
	errOut io.Writer
}

func main() {
	cfg := defaultConfig()
	flag.StringVar(&cfg.dir, "dir", cfg.dir, "directory for probe.jsonl, probe_state.json and daily_limit_429.jsonl")
	flag.StringVar(&cfg.keyEnv, "key-env", cfg.keyEnv, "environment variable that holds the API key")
	flag.StringVar(&cfg.baseURL, "base-url", cfg.baseURL, "API base URL (point it at the stand-in to rehearse)")
	flag.StringVar(&cfg.big, "big", cfg.big, "model for understand/decide/draft")
	flag.StringVar(&cfg.small, "small", cfg.small, "candidate verify model")
	flag.StringVar(&cfg.only, "only", "", "comma-separated tests to run: "+strings.Join(testOrder, ","))
	flag.StringVar(&cfg.filler, "filler", "", "text file to build prompts from instead of the built-in sentences")
	flag.IntVar(&cfg.capCalls, "cap", cfg.capCalls, "hard cap on calls, persisted across runs")
	flag.IntVar(&cfg.capTokens, "token-cap", cfg.capTokens, "stop before either model reaches this many tokens in 24 h")
	flag.IntVar(&cfg.latencyN, "latency-n", 0, "latency calls per model (0: as many as fit under the cap, at most 20)")
	flag.IntVar(&cfg.burstExtra, "burst-extra", cfg.burstExtra, "most calls to add after the 15 in-flight calls while looking for a 429")
	flag.IntVar(&cfg.tpm, "tpm", cfg.tpm, "tokens-per-minute limit to assume until a header reports it")
	flag.IntVar(&cfg.t3Tokens, "t3-tokens", cfg.t3Tokens, "real prompt tokens Test 3 aims for; must be above the per-minute limit")
	flag.DurationVar(&cfg.idle, "idle", cfg.idle, "idle time that counts as a full per-minute budget")
	flag.DurationVar(&cfg.timeout, "timeout", cfg.timeout, "per-call timeout")
	flag.BoolVar(&cfg.redo, "redo", false, "rerun tests already marked done (still within the cap)")
	flag.BoolVar(&cfg.dryRun, "dry-run", false, "print the plan and exit; no calls")
	flag.BoolVar(&cfg.summary, "summary", false, "print the summary of probe.jsonl and exit; no calls")
	flag.BoolVar(&cfg.scan, "scan", false, "list daily-limit 429s in the given JSONL files (default: this tool's files)")
	flag.BoolVar(&cfg.noStreamOptions, "no-stream-options", false, "don't send stream_options.include_usage (if the API rejects it)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	d := deps{key: os.Getenv(cfg.keyEnv), now: time.Now, sleep: sleepCtx(ctx), out: os.Stdout, errOut: os.Stderr}
	if err := run(ctx, cfg, d, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		os.Exit(1)
	}
}

func sleepCtx(ctx context.Context) func(time.Duration) {
	return func(d time.Duration) {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
}

type outPaths struct{ log, state, daily string }

func pathsIn(dir string) outPaths {
	return outPaths{
		log:   filepath.Join(dir, "probe.jsonl"),
		state: filepath.Join(dir, "probe_state.json"),
		daily: filepath.Join(dir, "daily_limit_429.jsonl"),
	}
}

func run(ctx context.Context, cfg config, d deps, args []string) error {
	if err := os.MkdirAll(cfg.dir, 0o755); err != nil {
		return err
	}
	p := pathsIn(cfg.dir)
	if cfg.scan {
		if len(args) == 0 {
			args = []string{p.log, p.daily}
		}
		return scanDaily(d.out, args)
	}
	lines, err := countLines(p.log)
	if err != nil {
		return err
	}
	st, err := openStore(p.state, cfg.capCalls, cfg.capTokens, lines)
	if err != nil {
		return err
	}
	if cfg.summary {
		recs, err := readRecords(p.log)
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(d.out, "No probe.jsonl yet.")
			return nil
		}
		if err != nil {
			return err
		}
		printSummary(d.out, recs, st, cfg, d.key)
		return nil
	}
	if cfg.big == cfg.small {
		return errors.New("-big and -small must be different models")
	}

	tests, err := selectTests(cfg.only, cfg.redo, st)
	if err != nil {
		return err
	}
	n, total, err := planCalls(cfg, st.remaining(), tests)
	if err != nil {
		return err
	}
	printPlan(d.out, cfg, st, tests, n, total)
	if cfg.dryRun || len(tests) == 0 {
		return nil
	}
	if d.key == "" {
		return fmt.Errorf("%s is not set. Export it first; it is never printed or logged", cfg.keyEnv)
	}

	src := builtinSentences
	if cfg.filler != "" {
		if src, err = loadSentences(cfg.filler); err != nil {
			return err
		}
	}
	prior, err := readRecords(p.log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	logw, err := openJSONL(p.log)
	if err != nil {
		return err
	}
	defer logw.close()

	c := groq.NewClient(cfg.baseURL, d.key)
	c.DailyLimitLog, c.Warn = p.daily, d.errOut
	pc := newPacer(cfg.tpm, d.now)
	if _, shared := analyzeT0(prior); shared != nil && *shared {
		pc.share(cfg.big, cfg.small)
	}
	r := &runner{
		cfg: cfg, c: c, st: st, pc: pc, logw: logw, logPath: p.log, out: d.out, now: d.now, sleep: d.sleep,
		rng: rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0x5eed)), src: src,
		latencyN: n, includeUsage: !cfg.noStreamOptions,
	}

	var runErr error
	for _, id := range tests {
		fmt.Fprintf(d.out, "\n--- %s: %s\n", id, testTitles[id])
		if runErr = r.runTest(ctx, id); runErr != nil {
			fmt.Fprintf(d.out, "stopped in %s: %v\n", id, runErr)
			break
		}
		if runErr = st.markDone(id); runErr != nil {
			break
		}
	}
	recs, err := readRecords(p.log)
	if err != nil {
		return errors.Join(runErr, err)
	}
	printSummary(d.out, recs, st, cfg, d.key)
	return runErr
}

func selectTests(only string, redo bool, st *store) ([]string, error) {
	want := map[string]bool{}
	for _, id := range strings.Split(only, ",") {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		if _, ok := testTitles[id]; !ok {
			return nil, fmt.Errorf("unknown test %q (tests: %s)", id, strings.Join(testOrder, ", "))
		}
		want[id] = true
	}
	var out []string
	for _, id := range testOrder {
		if len(want) > 0 && !want[id] {
			continue
		}
		if st.isDone(id) && !redo {
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

// planCalls returns the latency calls per model and the most calls the
// selected tests can make, and refuses a plan that can't fit under the cap.
func planCalls(cfg config, remaining int, tests []string) (latencyN, total int, err error) {
	others := 0
	for _, id := range tests {
		others += fixedCalls(id, cfg.burstExtra)
	}
	if slices.Contains(tests, "t1") {
		latencyN = cfg.latencyN
		if latencyN <= 0 {
			latencyN = min(20, (remaining-others)/2)
		}
		if latencyN < 1 {
			return 0, 0, fmt.Errorf("call cap: only %d calls remain and the other tests need %d, leaving none for latency", remaining, others)
		}
	}
	total = others + 2*latencyN
	if total > remaining {
		return 0, 0, fmt.Errorf("call cap: the plan needs up to %d calls but only %d of %d remain. Raise -cap or narrow with -only", total, remaining, cfg.capCalls)
	}
	return latencyN, total, nil
}

func printPlan(w io.Writer, cfg config, st *store, tests []string, n, total int) {
	if len(tests) == 0 {
		fmt.Fprintln(w, "Nothing to run: every selected test is already done. Use -redo to repeat one.")
		return
	}
	var parts []string
	for _, id := range tests {
		c := fixedCalls(id, cfg.burstExtra)
		if id == "t1" {
			c = 2 * n
		}
		parts = append(parts, fmt.Sprintf("%s %d", id, c))
	}
	fmt.Fprintf(w, "Plan (most calls each test can make): %s = %d. Cap %d: %d used, %d remain.\n",
		strings.Join(parts, ", "), total, cfg.capCalls, st.calls(), st.remaining())
	if slices.Contains(tests, "t1") && n < 20 {
		fmt.Fprintf(w, "Latency runs %d calls per model, not 20, because the other tests need %d of the calls left. For 20 per model use -cap %d -latency-n 20.\n",
			n, total-2*n, st.calls()+total-2*n+40)
	}
	fmt.Fprintf(w, "Token stop: before %d tokens in 24 h on either model (ledger so far: %s %d, %s %d).\n",
		cfg.capTokens, short(cfg.big), st.used24h(cfg.big), short(cfg.small), st.used24h(cfg.small))
}
