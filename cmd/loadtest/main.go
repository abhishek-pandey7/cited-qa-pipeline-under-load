// Command loadtest runs the load scenarios in config/load.json, each against
// its own in-process stand-in, open-loop, at the configured setting. It never
// calls Groq.
//
//	go run ./cmd/loadtest -plan                       # capacity and every scenario's plan; no requests
//	go run ./cmd/loadtest -smoke 10                   # the first 10 arrivals of each, in data/runs/load/smoke/<name>/
//	go run ./cmd/loadtest                             # every scenario in full, in data/runs/load/<name>/
//	go run ./cmd/loadtest -scenarios steady,burst     # some of them
//	go run ./cmd/loadtest -daily-need s512-ts-k5      # config daily_need, measured from the real eval runs
//
// Scenarios run in parallel; each has its own stand-in (own limits, slots and
// counters) and its own out dir.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"

	"the-relay/internal/awake"
	"the-relay/internal/loadtest"
	"the-relay/internal/relay"
	"the-relay/internal/standin"
)

func main() {
	var (
		cfgPath   = flag.String("config", "config/load.json", "load scenarios")
		relayCfg  = flag.String("relay-config", "config/relay.json", "pipeline config (base_url and out_dir are replaced)")
		standCfg  = flag.String("standin-config", "config/standin.json", "stand-in config (limits and faults per scenario)")
		questions = flag.String("questions", "eval/questions.csv", "questions, cycled")
		names     = flag.String("scenarios", "", "comma-separated scenario names (default: all)")
		plan      = flag.Bool("plan", false, "print capacity and plans, then exit")
		smoke     = flag.Int("smoke", 0, "run only the first N arrivals of each scenario")
		outRoot   = flag.String("out", "data/runs/load", "out root: <root>/<name>, or <root>/smoke/<name> with -smoke")
		need      = flag.String("daily-need", "", "print config daily_need at these settings (comma-separated), measured from the real eval runs in -need-traces, then exit")
		needFrom  = flag.String("need-traces", "data/runs", "run directory with the real eval's traces.jsonl and answers.jsonl")
	)
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *need != "" {
		if err := printDailyNeed(ctx, os.Stdout, *relayCfg, *needFrom, *need); err != nil {
			fmt.Fprintln(os.Stderr, "loadtest:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(ctx, os.Stdout, *cfgPath, *relayCfg, *standCfg, *questions, *names, *outRoot, *plan, *smoke); err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}
}

// printDailyNeed measures daily_need at each setting (loadtest.MeasureDailyNeed).
func printDailyNeed(ctx context.Context, out io.Writer, relayCfg, dir, settings string) error {
	cfg, err := relay.LoadConfig(relayCfg)
	if err != nil {
		return err
	}
	for _, name := range strings.Split(settings, ",") {
		s, err := relay.ParseSetting(strings.TrimSpace(name), cfg.Retrieval.IndexRoot)
		if err != nil {
			return err
		}
		retr := &relay.ToolRetriever{Command: cfg.Retrieval.Command, Setting: s}
		d, err := loadtest.MeasureDailyNeed(ctx, filepath.Join(dir, "traces.jsonl"), filepath.Join(dir, "answers.jsonl"), s.Name, cfg.Models, retr)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, d)
		fmt.Fprintf(out, "  ratios %v, mean completions %v\n", rounded(d.Ratio, 3), rounded(d.OutMean, 0))
	}
	return nil
}

func rounded(m map[string]float64, digits int) map[string]float64 {
	p := math.Pow(10, float64(digits))
	out := map[string]float64{}
	for k, v := range m {
		out[k] = math.Round(v*p) / p
	}
	return out
}

func run(ctx context.Context, out io.Writer, cfgPath, relayCfg, standCfg, questions, names, outRoot string, planOnly bool, smoke int) error {
	f, err := loadtest.Load(cfgPath)
	if err != nil {
		return err
	}
	scfg, err := standin.LoadConfig(standCfg)
	if err != nil {
		return err
	}
	limits := map[string]standin.Limits{}
	for m, mc := range scfg.Models {
		limits[m] = mc.Limits
	}
	c, err := loadtest.MeasureCapacity(f.CapacityFrom, f.Setting, limits)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Capacity at %s: %.2f requests/min, bound by %s (mean over %d real requests).\n", f.Setting, c.PerMin, c.Bound, c.Requests)
	for m, t := range c.TokensPerRequest {
		fmt.Fprintf(out, "  %s: %.0f tokens and %.2f calls a request\n", m, t, c.CallsPerRequest[m])
	}
	want := map[string]bool{}
	for _, n := range strings.Split(names, ",") {
		if n = strings.TrimSpace(n); n != "" {
			want[n] = true
		}
	}
	tpd := limits[f.TPMModel].TPD
	var plans []loadtest.Plan
	label := "Plans"
	if smoke > 0 {
		label = fmt.Sprintf("Smoke plans (the first %d arrivals of each)", smoke)
	}
	fmt.Fprintf(out, "\n%s, all at %s, stand-in only, open-loop:\n", label, f.Setting)
	for _, s := range f.Scenarios {
		if len(want) > 0 && !want[s.Name] {
			continue
		}
		dir := filepath.Join(outRoot, s.Name)
		if smoke > 0 {
			dir = filepath.Join(outRoot, "smoke", s.Name)
		}
		p := loadtest.MakePlan(s, c, f.TPMModel, tpd, smoke).WithRun(dir, f.Setting)
		plans = append(plans, p)
		fmt.Fprintf(out, "  %s\n", p)
	}
	if len(plans) == 0 {
		return fmt.Errorf("no scenario matches %q", names)
	}
	if planOnly {
		return nil
	}
	if release, err := awake.KeepAwake(); err == nil {
		defer release()
	}
	env := loadtest.Env{RelayConfig: relayCfg, StandinConfig: standCfg, Questions: questions, Key: "standin-local"}

	// One memory line a minute, to the console and memory.log beside the runs:
	// if the run is killed again, the log shows whether it was this process.
	logDir := outRoot
	if smoke > 0 {
		logDir = filepath.Join(outRoot, "smoke")
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(logDir, "memory.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	env.Mem = loadtest.NewMemWatch(io.MultiWriter(out, lf))
	mctx, stopMem := context.WithCancel(ctx)
	defer stopMem()
	go env.Mem.Run(mctx)

	fmt.Fprintf(out, "\nRunning %d scenario(s) in parallel...\n\n", len(plans))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	for _, p := range plans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var b strings.Builder
			_, err := loadtest.Run(ctx, &b, env, p)
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprint(out, b.String())
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p.Scenario.Name, err))
				fmt.Fprintf(out, "%s: %v\n", p.Scenario.Name, err)
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 {
		return fmt.Errorf("%d scenario(s) failed", len(errs))
	}
	return nil
}
