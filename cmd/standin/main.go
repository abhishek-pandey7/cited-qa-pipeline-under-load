// Command standin serves a stand-in for Groq's chat completions endpoint.
// The pipeline runs against it by changing only base_url.
//
//	go run ./cmd/standin                                  # serve on 127.0.0.1:18090 (base_url http://127.0.0.1:18090/openai/v1)
//	go run ./cmd/standin -limit-scale 0.5                 # per-minute (and daily) limits halved
//	go run ./cmd/standin -daily-spent 1                   # start with the daily budgets spent
//	go run ./cmd/standin -calibrate                       # fit timing from the real calls and print it; no server
//	go run ./cmd/standin -calibrate -write                # ...and update config/standin.json (hand-set knobs kept)
//	go run ./cmd/standin -sweep                           # concurrency sweep: p50 time to first token at 1-16 in flight
//	go run ./cmd/standin -compare                         # real vs stand-in for the calibration run
//
// It replays recorded replies from data/cache/real by relay.CacheKey, times
// them with the calibrated model, applies Groq's limits and the configured
// faults. It never calls Groq and never logs an Authorization header.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"time"

	"the-relay/internal/standin"
)

func main() {
	var (
		configPath = flag.String("config", "config/standin.json", "stand-in config")
		addr       = flag.String("addr", "127.0.0.1:18090", "listen address")
		calibrate  = flag.Bool("calibrate", false, "fit timing from the real calls, print it, exit")
		write      = flag.Bool("write", false, "with -calibrate: write the fit into -config")
		sweep      = flag.Bool("sweep", false, "run the concurrency sweep and exit")
		perLevel   = flag.Int("sweep-n", 32, "requests per sweep level")
		levelsFlag = flag.String("sweep-levels", "1,2,4,8,16", "in-flight levels for -sweep")
		compare    = flag.Bool("compare", false, "print the real vs stand-in comparison and exit")
		calDir     = flag.String("calibration-dir", "data/runs/standin-calibration", "stand-in run to compare with the real one")
		limitScale = flag.Float64("limit-scale", 0, "override limit_scale (0.5: limits halved)")
		dailySpent = flag.Float64("daily-spent", -1, "override daily_spent (1: daily budgets spent)")
		seed       = flag.Int64("seed", 0, "override seed (0: keep the config's)")
	)
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := func() error {
		if *calibrate {
			return runCalibrate(os.Stdout, *configPath, *write)
		}
		cfg, err := standin.LoadConfig(*configPath)
		if err != nil {
			return err
		}
		if *limitScale > 0 {
			cfg.LimitScale = *limitScale
		}
		if *dailySpent >= 0 {
			cfg.DailySpent = *dailySpent
		}
		if *seed != 0 {
			cfg.Seed = *seed
		}
		if err := cfg.Validate(); err != nil {
			return err
		}
		switch {
		case *compare:
			return standin.Compare(os.Stdout, standin.ComparePaths{
				RealTraces: "data/runs/traces.jsonl", RealResults: "data/runs/results.csv", RealExcluded: "data/runs/excluded.csv",
				StandinTraces: *calDir + "/traces.jsonl", StandinResults: *calDir + "/results.csv", Scenario: "eval-steady",
				RealProbe: "data/probe/probe.jsonl", StandinProbe: *calDir + "/probe/probe.jsonl",
			})
		case *sweep:
			var levels []int
			for _, f := range strings.Split(*levelsFlag, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(f))
				if err != nil || n < 1 {
					return fmt.Errorf("-sweep-levels: %q is not a positive integer", f)
				}
				levels = append(levels, n)
			}
			return runSweep(ctx, os.Stdout, cfg, levels, *perLevel)
		}
		return serve(ctx, os.Stdout, cfg, *addr)
	}()
	if err != nil {
		fmt.Fprintln(os.Stderr, "standin:", err)
		os.Exit(1)
	}
}

func runCalibrate(out io.Writer, path string, write bool) error {
	obs, err := standin.ReadObs(standin.CalibrationTraces, standin.CalibrationProbes)
	if err != nil {
		return err
	}
	fitted := standin.DefaultConfig(obs)
	var keys []string
	for k := range fitted.Notes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(out, "Calibrated from %d real calls (%v, %v):\n", len(obs), standin.CalibrationTraces, standin.CalibrationProbes)
	for _, k := range keys {
		fmt.Fprintf(out, "  %s: %s\n", k, fitted.Notes[k])
	}
	if !write {
		return nil
	}
	cfg := fitted
	if existing, err := standin.LoadConfig(path); err == nil {
		cfg = standin.MergeCalibration(existing, fitted)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote %s.\n", path)
	return nil
}

func runSweep(ctx context.Context, out io.Writer, cfg *standin.Config, levels []int, n int) error {
	var models []string
	for m := range cfg.Models {
		models = append(models, m)
	}
	sort.Strings(models)
	fmt.Fprintf(out, "Concurrency sweep: closed loop, %d requests per level, limits and faults off, the same seed at every level.\n", n)
	fmt.Fprintln(out, "Decide-shaped requests (about 1,500 prompt tokens, minimal reply). Times are ms, client-measured from send.")
	for _, m := range models {
		rows, err := standin.Sweep(ctx, cfg, m, levels, n)
		if err != nil {
			return err
		}
		l := cfg.Models[m].Load
		fmt.Fprintf(out, "\n%s (%d slots, +%.0f%% decode time per extra stream)\n", m, l.Slots, 100*l.SlowdownPerExtra)
		fmt.Fprintf(out, "  %-9s %4s %22s %12s %16s\n", "in flight", "n", "p50 time to first token", "p50 total", "p50 queue_time")
		for _, r := range rows {
			fmt.Fprintf(out, "  %-9d %4d %22.0f %12.0f %16.0f\n", r.Level, r.N, r.FirstContentP50, r.TotalP50, r.QueueP50)
		}
	}
	return nil
}

func serve(ctx context.Context, out io.Writer, cfg *standin.Config, addr string) error {
	replay, err := standin.LoadReplay(cfg.ReplayDir)
	if err != nil {
		return err
	}
	obs, err := standin.ReadObs(nil, cfg.MissLengthsIn)
	if err != nil {
		return err
	}
	traces, err := standin.LoadTraceReplay(cfg.ReplayTraces)
	if err != nil {
		return err
	}
	srv := standin.New(cfg, replay, standin.NewLengthPool(obs)).WithTraces(traces)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	fmt.Fprintf(out, "Stand-in on http://%s/openai/v1 (%d recorded calls by replay key, %d by CacheKey; limits %v x%.2f, daily spent %.0f%%, time scale %.2f).\n",
		ln.Addr(), len(traces), len(replay), cfg.LimitsEnabled, cfg.LimitScale, 100*cfg.DailySpent, cfg.TimeScale)
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	b, _ := json.MarshalIndent(srv.Stats.Snapshot(), "", "  ")
	fmt.Fprintf(out, "Stand-in summary: %s\n", b)
	return nil
}
