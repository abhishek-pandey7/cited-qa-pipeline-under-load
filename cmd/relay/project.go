package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"the-relay/internal/relay"
)

// callShape is one model call's projected tokens: a fixed part, plus the
// retrieved context X when the call sees it. Measured on the two smoke runs
// (data/runs/smoke, data/runs/smoke-after: 5 real requests at s512-ts-k5):
//   - understand: 348-365 in, 73-203 out;
//   - decide: X + 624 to X + 745 in, 69-109 out;
//   - verify: X + 454 in, 65-72 out.
//
// draft uses docs/budget.md's 600 + X, an upper bound (the smoke draft saw
// only the passage its claim cited: 514 in at X = 1,114). memory has no
// measurement yet; its numbers are a guess.
type callShape struct {
	step        string
	fixedIn     int
	out         int
	seesContext bool
}

var answerShapes = []callShape{
	{relay.StepUnderstand, 360, 180, false},
	{relay.StepDecide, 750, 110, true},
	{relay.StepDraft, 600, 100, true},
	{relay.StepVerify, 500, 80, true},
}

var memoryShape = callShape{relay.StepMemory, 360, 300, false}

type usage struct{ calls, tokens int }

// printProjection prints, per model, the tokens and calls the jobs are
// projected to use against the last 24 hours of real use. X comes from
// running the retrieval tool for each job, so it is exact.
func printProjection(ctx context.Context, out io.Writer, cfg *relay.Config, jobs []relay.Job, tools map[string]*relay.ToolRetriever, ledger []string) error {
	proj := map[string]*usage{}
	add := func(model string, tokens int) {
		if proj[model] == nil {
			proj[model] = &usage{}
		}
		proj[model].calls++
		proj[model].tokens += tokens
	}
	xs := map[string][]int{}
	for _, j := range jobs {
		s := j.Pipeline.Setting()
		if s.Name == relay.SettingNone {
			add(cfg.Models.For(relay.StepMemory), memoryShape.fixedIn+memoryShape.out)
			continue
		}
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		chunks, err := tools[s.Name].Retrieve(tctx, j.Question.Text)
		cancel()
		if err != nil {
			return fmt.Errorf("projection: retrieving %s under %s: %w", j.Question.ID, s.Name, err)
		}
		x := 0
		for _, c := range chunks {
			x += c.NTokens
		}
		xs[s.Name] = append(xs[s.Name], x)
		for _, c := range answerShapes {
			t := c.fixedIn + c.out
			if c.seesContext {
				t += x
			}
			add(cfg.Models.For(c.step), t)
		}
	}
	used, err := use24h(ledger, time.Now().Add(-24*time.Hour))
	if err != nil {
		return err
	}

	fmt.Fprintln(out, "\nProjected use, an upper bound: every question answered in one round, draft seeing all passages.")
	fmt.Fprintln(out, "Each redraft would add a draft and a verify; each refusal saves both.")
	var names []string
	for n := range xs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		sum, hi := 0, 0
		for _, x := range xs[n] {
			sum += x
			hi = max(hi, x)
		}
		fmt.Fprintf(out, "  %s: retrieved context X mean %d, max %d tokens over %d questions\n", n, sum/len(xs[n]), hi, len(xs[n]))
	}
	models := map[string]bool{}
	for m := range proj {
		models[m] = true
	}
	for m := range used {
		models[m] = true
	}
	var ms []string
	for m := range models {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	fmt.Fprintf(out, "  %-22s %16s %18s %16s %14s %10s\n", "model", "last 24 h", "this run", "after", "daily budget", "headroom")
	for _, m := range ms {
		u, p := deref(used[m]), deref(proj[m])
		after := u.tokens + p.tokens
		budget, head := "unknown", ""
		if b := cfg.DailyTokens[m]; b > 0 {
			budget = fmt.Sprintf("%d", b)
			head = fmt.Sprintf("%d", b-after)
		}
		fmt.Fprintf(out, "  %-22s %7d (%4d calls) %8d (%4d calls) %16d %14s %10s\n", m, u.tokens, u.calls, p.tokens, p.calls, after, budget, head)
	}
	fmt.Fprintln(out, "  Daily budgets are from the account's limits page: no header reports tokens per day. Last 24 h is from", strings.Join(ledger, ", "))
	return nil
}

func deref(u *usage) usage {
	if u == nil {
		return usage{}
	}
	return *u
}

// use24h sums real calls and tokens per model since since: probe records
// from a .jsonl file, and model spans from every traces.jsonl under a
// directory. Only requests whose source is "real" count: stand-in runs and
// cache hits spent nothing.
func use24h(paths []string, since time.Time) (map[string]*usage, error) {
	got := map[string]*usage{}
	add := func(model string, tokens int) {
		if got[model] == nil {
			got[model] = &usage{}
		}
		got[model].calls++
		got[model].tokens += tokens
	}
	for _, p := range paths {
		st, err := os.Stat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			recs, err := readRecords(p)
			if err != nil {
				return nil, err
			}
			for _, r := range recs {
				if r.SendTime.Before(since) {
					continue
				}
				t := 0
				if u, ok := r.ParsedUsage(); ok {
					t = u.PromptTokens + u.CompletionTokens
				}
				add(r.Model, t)
			}
			continue
		}
		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() != "traces.jsonl" {
				return err
			}
			return traceUse(path, since, add)
		})
		if err != nil {
			return nil, err
		}
	}
	return got, nil
}

func traceUse(path string, since time.Time, add func(string, int)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	pending := map[string][]relay.Span{}
	for sc.Scan() {
		var s relay.Span
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if s.Kind != relay.KindRequest {
			if s.Kind == relay.KindModel {
				pending[s.RequestID] = append(pending[s.RequestID], s)
			}
			continue
		}
		if src, ok := s.Attrs["source"]; ok && src != "real" {
			delete(pending, s.RequestID)
			continue
		}
		arrival, err := time.Parse(time.RFC3339Nano, fmt.Sprint(s.Attrs["arrival"]))
		if err != nil {
			return fmt.Errorf("%s: %s: arrival: %w", path, s.RequestID, err)
		}
		for _, m := range pending[s.RequestID] {
			if m.Attrs["cache_hit"] == true || arrival.Add(time.Duration(m.StartMS*float64(time.Millisecond))).Before(since) {
				continue
			}
			pt, _ := m.Attrs["prompt_tokens"].(float64)
			ct, _ := m.Attrs["completion_tokens"].(float64)
			add(fmt.Sprint(m.Attrs["model"]), int(pt+ct))
		}
		delete(pending, s.RequestID)
	}
	return sc.Err()
}
