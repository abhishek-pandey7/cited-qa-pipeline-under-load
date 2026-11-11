// Package loadtest runs the pipeline against its own stand-in instance on an
// open-loop schedule: the load scenarios of the write-up's Table 2.
package loadtest

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"the-relay/internal/groq"
	"the-relay/internal/relay"
	"the-relay/internal/standin"
)

// File is config/load.json.
type File struct {
	Setting      string   `json:"setting"`       // every scenario runs at this setting
	CapacityFrom []string `json:"capacity_from"` // real traces: tokens per request at Setting
	TPMModel     string   `json:"tpm_model"`     // the model whose per-minute tokens bound capacity
	// PatienceS is [min, max]: each simulated person waits a time drawn
	// uniformly from it, then leaves. Unset: nobody leaves.
	PatienceS []float64         `json:"patience_s,omitempty"`
	Scenarios []Scenario        `json:"scenarios"`
	Notes     map[string]string `json:"notes,omitempty"`
}

// Scenario is one load shape.
type Scenario struct {
	Name string `json:"name"`
	N    int    `json:"n"` // requests
	// RateXCapacity spaces arrivals evenly at this multiple of capacity.
	RateXCapacity float64 `json:"rate_x_capacity,omitempty"`
	Burst         *Burst  `json:"burst,omitempty"`
	// LimitScale is the stand-in's limit_scale (0.5: limits halved).
	LimitScale float64 `json:"limit_scale,omitempty"`
	// DailyBudgetRequests: the stand-in starts with only this many average
	// requests' worth of daily budget left on the capacity model.
	DailyBudgetRequests int             `json:"daily_budget_requests,omitempty"`
	Faults              *standin.Faults `json:"faults,omitempty"`
	Retries             *bool           `json:"retries,omitempty"` // default true
	// DailyLimit false turns the stand-in's daily budgets (RPD, TPD) off, so
	// the run measures the per-minute limits alone. Default true.
	DailyLimit *bool `json:"daily_limit,omitempty"`
	Seed       int64 `json:"seed"`

	outDir, setting string     // set by WithRun
	patience        [2]float64 // seconds, from File.PatienceS; zero: nobody leaves
}

// Burst is a steady base plus bursts.
type Burst struct {
	BaseIntervalS float64   `json:"base_interval_s"`
	AtMin         []float64 `json:"at_min"`
	Size          int       `json:"size"`
	GapS          float64   `json:"gap_s"`
}

func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(f.PatienceS) > 0 && (len(f.PatienceS) != 2 || f.PatienceS[0] <= 0 || f.PatienceS[1] < f.PatienceS[0]) {
		return nil, fmt.Errorf("%s: patience_s must be [min, max] seconds with 0 < min <= max", path)
	}
	for i, s := range f.Scenarios {
		if s.N < 1 || (s.RateXCapacity <= 0) == (s.Burst == nil) {
			return nil, fmt.Errorf("%s: scenario %s needs n and exactly one of rate_x_capacity and burst", path, s.Name)
		}
		if s.DailyBudgetRequests > 0 && !s.dailyOn() {
			return nil, fmt.Errorf("%s: scenario %s sets a daily budget with the daily limit off", path, s.Name)
		}
		if len(f.PatienceS) == 2 {
			f.Scenarios[i].patience = [2]float64{f.PatienceS[0], f.PatienceS[1]}
		}
	}
	return &f, nil
}

func (s Scenario) dailyOn() bool { return s.DailyLimit == nil || *s.DailyLimit }

// Limits says which limits a scenario runs under, for plans and summaries.
func (s Scenario) Limits(dailySpent float64) string {
	var parts []string
	if s.LimitScale > 0 && s.LimitScale != 1 {
		parts = append(parts, fmt.Sprintf("per-minute limits x%.2f", s.LimitScale))
	}
	switch {
	case !s.dailyOn():
		parts = append(parts, "daily limit off")
	case dailySpent > 0:
		parts = append(parts, fmt.Sprintf("daily limit on, %.1f%% spent at start (%d requests' worth left)", 100*dailySpent, s.DailyBudgetRequests))
	default:
		parts = append(parts, "daily limit on")
	}
	return strings.Join(parts, ", ")
}

// WithPatience sets the range a scenario's people wait, in seconds.
func (s Scenario) WithPatience(min, max float64) Scenario {
	s.patience = [2]float64{min, max}
	return s
}

// patienceDraws is each of the scenario's N people's patience, drawn
// uniformly from its range with its own generator seeded by the scenario's
// seed: scenarios with the same seed and N get the same draws.
func (s Scenario) patienceDraws() []time.Duration {
	if s.patience[1] <= 0 {
		return nil
	}
	r := rand.New(rand.NewPCG(uint64(s.Seed), 0x9a71e1ce))
	out := make([]time.Duration, s.N)
	for i := range out {
		out[i] = time.Duration((s.patience[0] + r.Float64()*(s.patience[1]-s.patience[0])) * float64(time.Second))
	}
	return out
}

// Capacity is how many requests a minute the limits allow at a setting.
type Capacity struct {
	PerMin           float64
	Bound            string // what sets it
	Requests         int    // real requests it was measured on
	TokensPerRequest map[string]float64
	CallsPerRequest  map[string]float64
}

// MeasureCapacity reads the real requests at setting (any eval scenario)
// and divides each model's per-minute limits by its mean use per request.
func MeasureCapacity(traces []string, setting string, limits map[string]standin.Limits) (Capacity, error) {
	tok, calls := map[string]float64{}, map[string]float64{}
	n := 0
	for _, p := range traces {
		f, err := os.Open(p)
		if err != nil {
			return Capacity{}, err
		}
		pending := map[string][]map[string]any{}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
		for sc.Scan() {
			var s struct {
				RequestID string         `json:"request_id"`
				Kind      string         `json:"kind"`
				Attrs     map[string]any `json:"attrs"`
			}
			if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
				f.Close()
				return Capacity{}, err
			}
			if s.Kind == "model" {
				pending[s.RequestID] = append(pending[s.RequestID], s.Attrs)
				continue
			}
			if s.Kind != "request" {
				continue
			}
			ms := pending[s.RequestID]
			delete(pending, s.RequestID)
			if s.Attrs["source"] != "real" || s.Attrs["setting"] != setting || !strings.HasPrefix(fmt.Sprint(s.Attrs["scenario"]), "eval") {
				continue
			}
			n++
			for _, a := range ms {
				m := fmt.Sprint(a["model"])
				pt, _ := a["prompt_tokens"].(float64)
				ct, _ := a["completion_tokens"].(float64)
				tok[m] += pt + ct
				calls[m]++
			}
		}
		f.Close()
		if err := sc.Err(); err != nil {
			return Capacity{}, err
		}
	}
	if n == 0 {
		return Capacity{}, fmt.Errorf("no real requests at %s in %v", setting, traces)
	}
	c := Capacity{PerMin: math.Inf(1), Requests: n, TokensPerRequest: map[string]float64{}, CallsPerRequest: map[string]float64{}}
	var models []string
	for m := range tok {
		models = append(models, m)
	}
	sort.Strings(models)
	for _, m := range models {
		t, k := tok[m]/float64(n), calls[m]/float64(n)
		c.TokensPerRequest[m], c.CallsPerRequest[m] = t, k
		l, ok := limits[m]
		if !ok {
			continue
		}
		if v := float64(l.TPM) / t; v < c.PerMin {
			c.PerMin, c.Bound = v, fmt.Sprintf("%s tokens per minute: %d / %.0f tokens a request", m, l.TPM, t)
		}
		if v := float64(l.RPM) / k; v < c.PerMin {
			c.PerMin, c.Bound = v, fmt.Sprintf("%s requests per minute: %d / %.2f calls a request", m, l.RPM, k)
		}
	}
	return c, nil
}

// Schedule is each request's arrival after the start.
func (s Scenario) Schedule(capPerMin float64) []time.Duration {
	sec := func(v float64) time.Duration { return time.Duration(v * float64(time.Second)) }
	var out []time.Duration
	if s.Burst == nil {
		gap := 60 / (s.RateXCapacity * capPerMin)
		for i := range s.N {
			out = append(out, sec(float64(i)*gap))
		}
		return out
	}
	b := s.Burst
	for _, at := range b.AtMin {
		for j := range b.Size {
			out = append(out, sec(at*60+float64(j)*b.GapS))
		}
	}
	for i := 0; len(out) < s.N; i++ {
		out = append(out, sec(float64(i)*b.BaseIntervalS))
	}
	slices.Sort(out)
	return out[:s.N]
}

// Plan is what a scenario will do, before it runs.
type Plan struct {
	Scenario                       Scenario
	Requests                       int
	Offsets                        []time.Duration // each request's arrival after the start
	Patience                       []time.Duration // each person's patience from arrival; nil: nobody leaves
	Duration                       time.Duration
	OfferedPerMin, EffectiveCapMin float64
	DailySpent                     float64
	Expect                         string
}

// MakePlan works out a scenario's numbers. n > 0 runs only the first n
// arrivals of the full schedule (the smoke check); a daily scenario's budget
// then runs out halfway through those.
func MakePlan(s Scenario, c Capacity, tpmModel string, tpd int, n int) Plan {
	sched := s.Schedule(c.PerMin)
	patience := s.patienceDraws() // drawn for the full run, so a smoke check gets the same first draws
	if n > 0 && n < s.N {
		sched = sched[:n]
		if patience != nil {
			patience = patience[:n]
		}
		s.N = n
		if s.DailyBudgetRequests > 0 {
			s.DailyBudgetRequests = max(1, n/2)
		}
	}
	scale := s.LimitScale
	if scale == 0 {
		scale = 1
	}
	p := Plan{Scenario: s, Requests: s.N, Offsets: sched, Patience: patience, Duration: sched[len(sched)-1], EffectiveCapMin: c.PerMin * scale}
	if p.Duration > 0 {
		p.OfferedPerMin = float64(s.N-1) / p.Duration.Minutes()
	}
	if s.DailyBudgetRequests > 0 {
		// limit_scale scales the per-minute limits only, so the daily
		// budget is the measured one whatever the scale.
		left := float64(s.DailyBudgetRequests) * c.TokensPerRequest[tpmModel]
		p.DailySpent = math.Min(1, math.Max(0, 1-left/float64(tpd)))
	}
	ratio := p.OfferedPerMin / p.EffectiveCapMin
	switch {
	case s.DailyBudgetRequests > 0:
		p.Expect = fmt.Sprintf("about the first %d answered; then the daily 429, and every later request gets the budget reply with no model call", s.DailyBudgetRequests)
	case s.Burst != nil:
		peak := 60 / s.Burst.GapS
		p.Expect = fmt.Sprintf("base %.2fx capacity is answered; each burst of %d arrives at %.0f/min (%.0fx): the 8,000-token bucket takes about 2, refill about 1 more "+
			"within the deadline, some degrade to the fallback, the rest are dropped with a try-again reply", 60/s.Burst.BaseIntervalS/p.EffectiveCapMin, s.Burst.Size, peak, peak/p.EffectiveCapMin)
	case ratio < 0.9:
		p.Expect = fmt.Sprintf("%.2fx capacity: almost all answered at s512-ts-k5, short limiter waits when long requests cluster, no drops", ratio)
	default:
		p.Expect = fmt.Sprintf("%.1fx capacity: about %.0f%% can be served; the rest are degraded (the share that fits at s256-ts-k5) or dropped at once", ratio, 100/ratio)
	}
	if s.Faults != nil && (s.Faults.ErrorRate > 0 || s.Faults.DropRate > 0) {
		retries := s.Retries == nil || *s.Retries
		p.Expect += fmt.Sprintf("; faults: %.0f%% %ds, %.0f%% streams dropped after %d chunks, retries %v", 100*s.Faults.ErrorRate, s.Faults.ErrorStatus,
			100*s.Faults.DropRate, s.Faults.DropAfterChunks, retries)
	}
	return p
}

func (p Plan) String() string {
	extra := ", " + p.Scenario.Limits(p.DailySpent)
	if pt := p.Scenario.patience; pt[1] > 0 {
		extra += fmt.Sprintf(", patience %.0f-%.0f s", pt[0], pt[1])
	}
	return fmt.Sprintf("%-26s %4d requests over %6.1f min, offered %.2f/min against capacity %.2f/min%s\n    expect: %s",
		p.Scenario.Name, p.Requests, p.Duration.Minutes(), p.OfferedPerMin, p.EffectiveCapMin, extra, p.Expect)
}

// Env is everything a run needs from the repo.
type Env struct {
	RelayConfig, StandinConfig, Questions string
	Key                                   string    // sent to the stand-in only
	Mem                                   *MemWatch // optional: each scenario's peak memory
}

// Run executes one scenario's plan against a fresh stand-in, writing to dir.
func Run(ctx context.Context, w io.Writer, env Env, p Plan) (*Summary, error) {
	s := p.Scenario
	dir := s.outDir
	if dir == "" {
		return nil, errors.New("no out dir")
	}
	if _, err := os.Stat(filepath.Join(dir, "results.csv")); err == nil {
		return nil, fmt.Errorf("%s already has results.csv; move it aside to rerun", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	scfg, err := standin.LoadConfig(env.StandinConfig)
	if err != nil {
		return nil, err
	}
	if s.LimitScale > 0 {
		scfg.LimitScale = s.LimitScale
	}
	scfg.DailySpent = p.DailySpent
	scfg.DailyLimitsOff = !s.dailyOn()
	if s.Faults != nil {
		scfg.Faults = *s.Faults
	}
	scfg.Seed = s.Seed
	if err := scfg.Validate(); err != nil {
		return nil, err
	}
	replay, err := standin.LoadReplay(scfg.ReplayDir)
	if err != nil {
		return nil, err
	}
	traces, err := standin.LoadTraceReplay(scfg.ReplayTraces)
	if err != nil {
		return nil, err
	}
	obs, err := standin.ReadObs(nil, scfg.MissLengthsIn)
	if err != nil {
		return nil, err
	}
	srv := standin.New(scfg, replay, standin.NewLengthPool(obs)).WithTraces(traces)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = hs.Serve(ln) }()
	defer hs.Close()
	url := "http://" + ln.Addr().String() + "/openai/v1"

	rcfg, err := relay.LoadConfig(env.RelayConfig)
	if err != nil {
		return nil, err
	}
	rcfg.BaseURL, rcfg.OutDir, rcfg.Cache.Mode = url, dir, "off"
	if s.Retries != nil && !*s.Retries {
		rcfg.MaxAttempts, rcfg.Retrieval.MaxAttempts = 1, 1
	}
	if err := rcfg.Validate(); err != nil {
		return nil, err
	}
	setting, err := relay.ParseSetting(s.setting, rcfg.Retrieval.IndexRoot)
	if err != nil {
		return nil, err
	}
	pipe := relay.NewPipeline(rcfg, setting, groq.NewClient(url, env.Key), &relay.ToolRetriever{Command: rcfg.Retrieval.Command, Setting: setting})
	if d := rcfg.Degrade; d.To != "" {
		fs, err := relay.ParseSetting(d.To, rcfg.Retrieval.IndexRoot)
		if err != nil {
			return nil, err
		}
		pipe.WithFallback(fs, &relay.ToolRetriever{Command: rcfg.Retrieval.Command, Setting: fs})
	}
	qs, err := loadQuestions(env.Questions)
	if err != nil {
		return nil, err
	}
	jobs := make([]relay.Job, p.Requests)
	for i := range jobs {
		jobs[i] = relay.Job{Question: qs[i%len(qs)], Pipeline: pipe, Scenario: s.Name}
		if p.Patience != nil {
			jobs[i].Patience = p.Patience[i]
		}
	}
	outs, err := relay.OpenOutputs(dir)
	if err != nil {
		return nil, err
	}
	if env.Mem != nil {
		env.Mem.Begin(s.Name)
	}
	results, _, runErr := (&relay.Batch{Out: outs, Offsets: p.Offsets, StopOnDaily: false}).RunJobs(ctx, jobs)
	err = errors.Join(runErr, outs.Close())
	stats, _ := json.MarshalIndent(srv.Stats.Snapshot(), "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "standin-stats.json"), append(stats, '\n'), 0o644)
	sum := Summarize(s.Name, results, srv.Stats.Snapshot())
	sum.PlannedMin, sum.OfferedPerMin, sum.CapacityPerMin = p.Duration.Minutes(), p.OfferedPerMin, p.EffectiveCapMin
	sum.Limits = s.Limits(p.DailySpent)
	if env.Mem != nil {
		sum.Mem = env.Mem.End(s.Name)
	}
	_ = os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(sum.String()+"\n"), 0o644)
	js, _ := json.MarshalIndent(sum.ForJSON(), "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "summary.json"), append(js, '\n'), 0o644)
	fmt.Fprintln(w, sum.String())
	return sum, err
}

// WithRun sets the out dir and the setting the run uses.
func (p Plan) WithRun(dir, setting string) Plan {
	p.Scenario.outDir, p.Scenario.setting = dir, setting
	return p
}

func readCSV(r io.Reader) ([]map[string]string, error) {
	rows, err := csv.NewReader(r).ReadAll()
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var out []map[string]string
	for _, row := range rows[1:] {
		m := map[string]string{}
		for i, h := range rows[0] {
			if i < len(row) {
				m[strings.TrimPrefix(h, string(rune(0xFEFF)))] = row[i]
			}
		}
		out = append(out, m)
	}
	return out, nil
}

func loadQuestions(path string) ([]relay.Question, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := readCSV(f)
	if err != nil {
		return nil, err
	}
	var qs []relay.Question
	for _, r := range rows {
		qs = append(qs, relay.Question{ID: r["question_id"], Text: r["question"]})
	}
	if len(qs) == 0 {
		return nil, fmt.Errorf("%s: no questions", path)
	}
	return qs, nil
}

// Summary is one run's outcome counts and latencies.
type Summary struct {
	Name string
	N    int
	// Status counts results.csv's status, except that a timeout whose person
	// gave up is counted as "given_up", so the outcomes add up to N.
	Status                          map[string]int
	Degraded, Retries, ReplayMisses int
	BudgetReplies, Dropped          int
	GivenUp                         int
	TotalP50, TotalP95, TotalP99    float64
	OKP50, OKP95                    float64
	MaxSendLagMS, MaxUntrackedMS    float64
	PeakInFlight                    int     // most requests arrived and not yet finished at once
	RanMin                          float64 // first arrival to last finish
	Tokens                          int     // tokens_in + tokens_out, all requests
	// Tokens spent on requests whose person left: as reported (usage of
	// calls that finished), plus the bookings of calls cut off mid-stream.
	GivenUpTokens, GivenUpCutTokensEst int
	// From the plan, set by Run.
	PlannedMin, OfferedPerMin, CapacityPerMin float64
	Limits                                    string         // e.g. "per-minute limits x0.50, daily limit off"
	Mem                                       MemPeak        // set by Run when it has a MemWatch
	Standin                                   map[string]any `json:"-"`
	StandinClientClosedTokens                 int64
	BudgetReply                               string
}

func Summarize(name string, results []*relay.Result, standinStats map[string]any) *Summary {
	s := &Summary{Name: name, Status: map[string]int{}, Standin: standinStats}
	if v, ok := standinStats["client_closed_tokens"].(int64); ok {
		s.StandinClientClosedTokens = v
	}
	var all, ok []float64
	type edge struct {
		at    time.Time
		delta int
	}
	var edges []edge
	for _, r := range results {
		if r == nil {
			continue
		}
		s.N++
		st := r.Status
		if r.GivenUp {
			st = "given_up"
			s.GivenUp++
			s.GivenUpTokens += r.TokensIn + r.TokensOut
			s.GivenUpCutTokensEst += r.CutTokensEst
		}
		s.Status[st]++
		s.Retries += r.Retries
		s.ReplayMisses += r.ReplayMisses
		s.Tokens += r.TokensIn + r.TokensOut
		if r.Degraded {
			s.Degraded++
		}
		if r.DailyLimited {
			s.BudgetReplies++
			s.BudgetReply = r.Reply
		} else if r.Status == relay.StatusRateLimited {
			s.Dropped++
		}
		all = append(all, r.TotalMS)
		if r.Status == relay.StatusOK && !r.GivenUp {
			ok = append(ok, r.TotalMS)
		}
		s.MaxSendLagMS = math.Max(s.MaxSendLagMS, r.SendLagMS)
		s.MaxUntrackedMS = math.Max(s.MaxUntrackedMS, r.UntrackedMS)
		end := r.Arrival.Add(time.Duration(r.TotalMS * float64(time.Millisecond)))
		edges = append(edges, edge{r.Arrival, 1}, edge{end, -1})
	}
	// Peak in flight: sweep arrivals and finishes; a finish at the same
	// instant as an arrival counts first.
	sort.Slice(edges, func(i, j int) bool {
		if !edges[i].at.Equal(edges[j].at) {
			return edges[i].at.Before(edges[j].at)
		}
		return edges[i].delta < edges[j].delta
	})
	cur := 0
	for _, e := range edges {
		cur += e.delta
		s.PeakInFlight = max(s.PeakInFlight, cur)
	}
	if len(edges) > 0 {
		s.RanMin = edges[len(edges)-1].at.Sub(edges[0].at).Minutes()
	}
	s.TotalP50, s.TotalP95, s.TotalP99 = nearestRank(all, 50), nearestRank(all, 95), nearestRank(all, 99)
	s.OKP50, s.OKP95 = nearestRank(ok, 50), nearestRank(ok, 95)
	return s
}

// Pct is the share of the run with status st, in percent.
func (s *Summary) Pct(st string) float64 {
	if s.N == 0 {
		return 0
	}
	return 100 * float64(s.Status[st]) / float64(s.N)
}

// TokensPerAnswer is all tokens spent divided by the answers that reached
// someone (status ok): what each delivered answer cost, waste included.
func (s *Summary) TokensPerAnswer() float64 {
	if s.Status[relay.StatusOK] == 0 {
		return math.NaN()
	}
	return float64(s.Tokens) / float64(s.Status[relay.StatusOK])
}

func nearestRank(v []float64, p float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	s := slices.Clone(v)
	slices.Sort(s)
	return s[max(1, int(math.Ceil(p/100*float64(len(s)))))-1]
}

func (s *Summary) String() string {
	var b strings.Builder
	var keys []string
	for k := range s.Status {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var st []string
	for _, k := range keys {
		st = append(st, fmt.Sprintf("%s %d", k, s.Status[k]))
	}
	lim := ""
	if s.Limits != "" {
		lim = " (" + s.Limits + ")"
	}
	fmt.Fprintf(&b, "%s%s: %d requests: %s; degraded %d, dropped %d, budget replies %d, given up %d, retries %d, replay misses %d\n",
		s.Name, lim, s.N, strings.Join(st, ", "), s.Degraded, s.Dropped, s.BudgetReplies, s.GivenUp, s.Retries, s.ReplayMisses)
	fmt.Fprintf(&b, "    total_ms p50 %.0f p95 %.0f p99 %.0f (ok only: p50 %.0f p95 %.0f); peak in flight %d; ran %.1f min; max send lag %.1f ms, max untracked %.1f ms\n",
		s.TotalP50, s.TotalP95, s.TotalP99, s.OKP50, s.OKP95, s.PeakInFlight, s.RanMin, s.MaxSendLagMS, s.MaxUntrackedMS)
	fmt.Fprintf(&b, "    tokens %d (%.0f per request, %.0f per ok answer); on requests whose person left: %d reported + about %d cut mid-call; stand-in charged %d on streams the client closed",
		s.Tokens, float64(s.Tokens)/math.Max(1, float64(s.N)), s.TokensPerAnswer(), s.GivenUpTokens, s.GivenUpCutTokensEst, s.StandinClientClosedTokens)
	if s.Mem.Samples > 0 {
		phys := "unknown"
		if s.Mem.MinAvailPhysMB >= 0 {
			phys = fmt.Sprintf("%.0f MB", s.Mem.MinAvailPhysMB)
		}
		fmt.Fprintf(&b, "\n    memory while it ran (runner, all scenarios running then): peak heap %.1f MB, sys %.1f MB; least free system memory %s; up to %d retrieval processes",
			s.Mem.HeapAllocMB, s.Mem.SysMB, phys, s.Mem.MaxToolRuns)
	}
	if l, ok := s.Standin["limits"].(map[string]int64); ok && len(l) > 0 {
		fmt.Fprintf(&b, "\n    stand-in rejections: %v", l)
	}
	if f, ok := s.Standin["faults"].(map[string]int64); ok && len(f) > 0 {
		fmt.Fprintf(&b, "\n    stand-in faults: %v", f)
	}
	if s.BudgetReply != "" {
		fmt.Fprintf(&b, "\n    budget reply: %q", s.BudgetReply)
	}
	return b.String()
}

// ForJSON is the summary with derived numbers added and NaN (no values to
// take a percentile of) written as -1, which JSON can hold.
func (s *Summary) ForJSON() map[string]any {
	fin := func(v float64) float64 {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return -1
		}
		return math.Round(v*100) / 100
	}
	pct := map[string]float64{}
	for k := range s.Status {
		pct[k] = fin(s.Pct(k))
	}
	return map[string]any{
		"name": s.Name, "requests": s.N, "status": s.Status, "status_pct": pct,
		"planned_min": fin(s.PlannedMin), "ran_min": fin(s.RanMin), "offered_per_min": fin(s.OfferedPerMin), "capacity_per_min": fin(s.CapacityPerMin),
		"total_p50_ms": fin(s.TotalP50), "total_p95_ms": fin(s.TotalP95), "total_p99_ms": fin(s.TotalP99),
		"ok_p50_ms": fin(s.OKP50), "ok_p95_ms": fin(s.OKP95),
		"degraded": s.Degraded, "dropped": s.Dropped, "budget_replies": s.BudgetReplies, "given_up": s.GivenUp,
		"retries": s.Retries, "retries_per_request": fin(float64(s.Retries) / math.Max(1, float64(s.N))),
		"peak_in_flight": s.PeakInFlight, "tokens": s.Tokens,
		"tokens_per_request": fin(float64(s.Tokens) / math.Max(1, float64(s.N))), "tokens_per_ok_answer": fin(s.TokensPerAnswer()),
		"given_up_tokens_reported": s.GivenUpTokens, "given_up_tokens_cut_est": s.GivenUpCutTokensEst,
		"standin_client_closed_tokens": s.StandinClientClosedTokens,
		"replay_misses":                s.ReplayMisses, "max_send_lag_ms": fin(s.MaxSendLagMS), "max_untracked_ms": fin(s.MaxUntrackedMS),
		"budget_reply": s.BudgetReply, "limits": s.Limits,
		"peak_heap_mb": fin(s.Mem.HeapAllocMB), "peak_sys_mb": fin(s.Mem.SysMB), "min_free_system_mb": fin(s.Mem.MinAvailPhysMB),
		"max_retrieval_processes": s.Mem.MaxToolRuns,
	}
}
