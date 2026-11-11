package standin

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sort"
	"strings"

	"the-relay/internal/groq"
)

// Dist is p50, p90 and max of a sample (nearest rank).
type Dist struct {
	N             int
	P50, P90, Max float64
}

func dist(v []float64) Dist {
	if len(v) == 0 {
		return Dist{}
	}
	s := slices.Clone(v)
	slices.Sort(s)
	nr := func(p float64) float64 { return s[max(1, int(math.Ceil(p/100*float64(len(s)))))-1] }
	return Dist{N: len(s), P50: nr(50), P90: nr(90), Max: s[len(s)-1]}
}

func (d Dist) String() string {
	if d.N == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f / %.0f / %.0f", d.P50, d.P90, d.Max)
}

// traceInfo is what the comparison needs from one traces.jsonl scenario.
type traceInfo struct {
	steps        map[string][2][]float64 // first content and end, ms from send, per step
	byRequest    map[string][]stepCall   // the same calls by "question|setting"
	clean        map[string]bool         // "question|setting" of requests with no replay miss
	hits, misses int
}

type stepCall struct {
	step    string
	fc, end float64
}

// stepsFor is per-step first content and end over the calls of the requests
// in keep: the like-for-like set when both sides use the same keep.
func (ti traceInfo) stepsFor(keep map[string]bool) map[string][2][]float64 {
	out := map[string][2][]float64{}
	for k, calls := range ti.byRequest {
		if !keep[k] {
			continue
		}
		for _, c := range calls {
			v := out[c.step]
			v[0], v[1] = append(v[0], c.fc), append(v[1], c.end)
			out[c.step] = v
		}
	}
	return out
}

// readTrace reads the successful model calls per step of one scenario. With
// hitsOnly, a stand-in call that missed the recording is left out: its
// minimal reply has different token counts from the real call.
func readTrace(path, scenario string, hitsOnly bool) (traceInfo, error) {
	ti := traceInfo{steps: map[string][2][]float64{}, byRequest: map[string][]stepCall{}, clean: map[string]bool{}}
	f, err := os.Open(path)
	if err != nil {
		return ti, err
	}
	defer f.Close()
	type span struct {
		RequestID string         `json:"request_id"`
		Kind      string         `json:"kind"`
		Step      string         `json:"step"`
		Attrs     map[string]any `json:"attrs"`
	}
	pending := map[string][]span{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var s span
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return ti, err
		}
		if s.Kind != "request" {
			if s.Kind == "model" {
				pending[s.RequestID] = append(pending[s.RequestID], s)
			}
			continue
		}
		spans := pending[s.RequestID]
		delete(pending, s.RequestID)
		if s.Attrs["scenario"] != scenario {
			continue
		}
		missed := false
		for _, m := range spans {
			replay := ""
			if h, ok := m.Attrs["headers"].(map[string]any); ok {
				replay, _ = h["x-standin-replay"].(string)
			}
			switch replay {
			case "hit":
				ti.hits++
			case "miss":
				ti.misses++
				missed = true
			}
			fc, ok1 := m.Attrs["first_content_ms"].(float64)
			end, ok2 := m.Attrs["end_ms"].(float64)
			if !ok1 || !ok2 || m.Attrs["status"] != float64(200) || m.Attrs["cache_hit"] == true || (hitsOnly && replay != "hit") {
				continue
			}
			v := ti.steps[m.Step]
			v[0], v[1] = append(v[0], fc), append(v[1], end)
			ti.steps[m.Step] = v
			k := fmt.Sprint(s.Attrs["question_id"]) + "|" + fmt.Sprint(s.Attrs["setting"])
			ti.byRequest[k] = append(ti.byRequest[k], stepCall{m.Step, fc, end})
		}
		if !missed {
			ti.clean[fmt.Sprint(s.Attrs["question_id"])+"|"+fmt.Sprint(s.Attrs["setting"])] = true
		}
	}
	return ti, sc.Err()
}

// requestTimes reads first_token_ms and total_ms of one scenario's rows in
// results.csv, leaving out rows excluded.csv drops ("row") or keeps out of
// timing ("latency"), and rows whose "question|setting" pair is in drop.
// With keep, only those pairs.
func requestTimes(results, excluded, scenario string, keep, drop map[string]bool) (first, total []float64, err error) {
	skip := map[string]bool{}
	if ex, err := readCSV(excluded); err == nil {
		for _, r := range ex {
			skip[r["request_id"]] = true
		}
	}
	rows, err := readCSV(results)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		pair := r["question_id"] + "|" + r["retrieval_setting"]
		if r["scenario"] != scenario || skip[r["request_id"]] || drop[pair] || (keep != nil && !keep[pair]) {
			continue
		}
		var a, b float64
		if _, err := fmt.Sscan(r["first_token_ms"], &a); err != nil {
			continue
		}
		if _, err := fmt.Sscan(r["total_ms"], &b); err != nil {
			continue
		}
		first, total = append(first, a), append(total, b)
	}
	return first, total, nil
}

func readCSV(path string) ([]map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var out []map[string]string
	for _, r := range rows[1:] {
		m := map[string]string{}
		for i, h := range rows[0] {
			if i < len(r) {
				m[h] = r[i]
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// probeCall is one probe latency call: first content, end, and output size.
type probeCall struct {
	FirstContent, End, Content float64
}

func probeTimes(path, test string) (map[string][]probeCall, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string][]probeCall{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var r groq.Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, err
		}
		u, ok := r.ParsedUsage()
		if r.Test != test || r.Status != 200 || r.FirstContentMS == nil || !ok {
			continue
		}
		rt, _ := u.ReasoningTokens()
		out[r.Model] = append(out[r.Model], probeCall{*r.FirstContentMS, r.EndMS, float64(u.CompletionTokens - rt)})
	}
	return out, sc.Err()
}

// ComparePaths are the files the calibration check compares.
type ComparePaths struct {
	RealTraces, RealResults, RealExcluded string
	StandinTraces, StandinResults         string
	Scenario                              string
	RealProbe, StandinProbe               string
}

// Compare writes the real and stand-in numbers side by side: per step and
// per request for the eval schedule, and per model for the probe's latency
// test, with the gap between first content and end by output length.
func Compare(w io.Writer, p ComparePaths) error {
	real, err := readTrace(p.RealTraces, p.Scenario, false)
	if err != nil {
		return err
	}
	sim, err := readTrace(p.StandinTraces, p.Scenario, true)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Stand-in replay: %d calls hit a recording, %d missed; %d requests replayed with no miss.\n\n", sim.hits, sim.misses, len(sim.clean))
	fmt.Fprintf(w, "Per step (model calls, ms from send; p50 / p90 / max), like for like: only calls of the requests that replayed fully, on both sides.\n\n")
	fmt.Fprintln(w, "| Step | n real / stand-in | First content, real | First content, stand-in | Total, real | Total, stand-in |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|")
	realSteps, simSteps := real.stepsFor(sim.clean), sim.stepsFor(sim.clean)
	for _, st := range []string{"understand", "decide", "draft", "verify"} {
		r, s := realSteps[st], simSteps[st]
		fmt.Fprintf(w, "| %s | %d / %d | %s | %s | %s | %s |\n", st, len(r[0]), len(s[0]), dist(r[0]), dist(s[0]), dist(r[1]), dist(s[1]))
	}
	// The stand-in's twin of a real request kept out of timing ("latency" in
	// excluded.csv) is left out too, so both sides time the same requests.
	// A dropped real row ("row") was rerun, so its twin stays.
	twins := map[string]bool{}
	var twinNames []string
	if ex, err := readCSV(p.RealExcluded); err == nil {
		for _, r := range ex {
			if r["scope"] == "latency" && r["scenario"] == p.Scenario {
				twins[r["question_id"]+"|"+r["retrieval_setting"]] = true
				twinNames = append(twinNames, fmt.Sprintf("%s at %s", r["question_id"], r["retrieval_setting"]))
			}
		}
	}
	fmt.Fprintf(w, "\nPer request (ms from arrival; p50 / p90 / max). first_token_ms is the release of the checked reply, so it equals total_ms.")
	if len(twinNames) > 0 {
		fmt.Fprintf(w, " Both sides leave out the request kept out of timing in excluded.csv (%s).", strings.Join(twinNames, ", "))
	}
	fmt.Fprintf(w, "\n\n")
	fmt.Fprintln(w, "| Requests | n real / stand-in | First token, real | First token, stand-in | Total, real | Total, stand-in |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|")
	for _, view := range []struct {
		name string
		keep map[string]bool
	}{{"all", nil}, {"fully replayed (same calls as real)", sim.clean}} {
		rf, rt, err := requestTimes(p.RealResults, p.RealExcluded, p.Scenario, view.keep, nil)
		if err != nil {
			return err
		}
		sf, st, err := requestTimes(p.StandinResults, "", p.Scenario, view.keep, twins)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "| %s | %d / %d | %s | %s | %s | %s |\n", view.name, len(rf), len(sf), dist(rf), dist(sf), dist(rt), dist(st))
	}

	if p.RealProbe == "" || p.StandinProbe == "" {
		return nil
	}
	rp, err := probeTimes(p.RealProbe, "t1")
	if err != nil {
		return err
	}
	sp, err := probeTimes(p.StandinProbe, "t1")
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "\nProbe latency test t1 (ms from send; p50 / p90 / max):\n\n")
	fmt.Fprintln(w, "| Model | n real / stand-in | First content, real | First content, stand-in | Total, real | Total, stand-in |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|")
	var models []string
	for m := range rp {
		models = append(models, m)
	}
	sort.Strings(models)
	for _, m := range models {
		pick := func(cs []probeCall, f func(probeCall) float64) []float64 {
			var v []float64
			for _, c := range cs {
				v = append(v, f(c))
			}
			return v
		}
		fc := func(c probeCall) float64 { return c.FirstContent }
		end := func(c probeCall) float64 { return c.End }
		fmt.Fprintf(w, "| %s | %d / %d | %s | %s | %s | %s |\n", m, len(rp[m]), len(sp[m]),
			dist(pick(rp[m], fc)), dist(pick(sp[m], fc)), dist(pick(rp[m], end)), dist(pick(sp[m], end)))
	}
	fmt.Fprintf(w, "\nStreaming: first content comes before the end, and the gap (end - first content) grows with output length.\n")
	fmt.Fprintln(w, "Median gap in ms by content tokens, all t1 calls of both models (n in brackets):")
	fmt.Fprintln(w, "\n| Content tokens | Gap, real | Gap, stand-in |")
	fmt.Fprintln(w, "|---|---|---|")
	bins := [][2]float64{{0, 50}, {50, 150}, {150, 400}, {400, math.Inf(1)}}
	gaps := func(all map[string][]probeCall, lo, hi float64) []float64 {
		var v []float64
		for _, cs := range all {
			for _, c := range cs {
				if c.Content >= lo && c.Content < hi {
					v = append(v, c.End-c.FirstContent)
				}
			}
		}
		return v
	}
	for _, b := range bins {
		label := fmt.Sprintf("%.0f-%.0f", b[0], b[1])
		if math.IsInf(b[1], 1) {
			label = fmt.Sprintf("%.0f+", b[0])
		}
		cell := func(d Dist) string {
			if d.N == 0 {
				return "none sampled (0)"
			}
			return fmt.Sprintf("%.0f (%d)", d.P50, d.N)
		}
		g, h := dist(gaps(rp, b[0], b[1])), dist(gaps(sp, b[0], b[1]))
		fmt.Fprintf(w, "| %s | %s | %s |\n", label, cell(g), cell(h))
	}
	return nil
}
