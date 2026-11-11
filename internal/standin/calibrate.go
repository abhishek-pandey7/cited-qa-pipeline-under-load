package standin

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"

	"the-relay/internal/groq"
)

// Obs is one real, successful streamed call, as the client timed it.
type Obs struct {
	Source, Model, Effort, Test   string
	Prompt, Reasoning, Completion float64 // tokens, from usage
	PromptEst                     float64 // groq.EstimateTokens (chars/4) of the same prompt
	QueueMS                       float64 // x_groq queue_time
	HeadersMS, FirstReasoningMS   float64 // FirstReasoningMS < 0: no reasoning streamed
	FirstContentMS, EndMS         float64
}

// ReadObs reads real calls from traces.jsonl files (model spans of requests
// whose source is "real", not cache hits) and probe.jsonl files (records).
func ReadObs(traces, probes []string) ([]Obs, error) {
	var out []Obs
	for _, p := range traces {
		obs, err := traceObs(p)
		if err != nil {
			return nil, err
		}
		out = append(out, obs...)
	}
	for _, p := range probes {
		obs, err := probeObs(p)
		if err != nil {
			return nil, err
		}
		out = append(out, obs...)
	}
	return out, nil
}

func traceObs(path string) ([]Obs, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	type span struct {
		RequestID string         `json:"request_id"`
		Kind      string         `json:"kind"`
		Step      string         `json:"step"`
		Attrs     map[string]any `json:"attrs"`
	}
	pending := map[string][]span{}
	var out []Obs
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	num := func(a map[string]any, k string) (float64, bool) {
		v, ok := a[k].(float64)
		return v, ok
	}
	for sc.Scan() {
		var s span
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if s.Kind != "request" {
			if s.Kind == "model" {
				pending[s.RequestID] = append(pending[s.RequestID], s)
			}
			continue
		}
		spans := pending[s.RequestID]
		delete(pending, s.RequestID)
		if s.Attrs["source"] != "real" {
			continue
		}
		for _, m := range spans {
			a := m.Attrs
			if a["cache_hit"] == true || a["status"] != float64(200) || a["finish_reason"] != "stop" {
				continue
			}
			o := Obs{Source: path, Model: fmt.Sprint(a["model"]), Effort: fmt.Sprint(a["reasoning_effort"]), Test: m.Step, FirstReasoningMS: -1}
			var ok1, ok2, ok3, ok4, ok5, ok6 bool
			o.Prompt, ok1 = num(a, "prompt_tokens")
			o.Completion, ok2 = num(a, "completion_tokens")
			o.QueueMS, ok3 = num(a, "queue_time_ms")
			o.HeadersMS, ok4 = num(a, "headers_ms")
			o.FirstContentMS, ok5 = num(a, "first_content_ms")
			o.EndMS, ok6 = num(a, "end_ms")
			if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6) {
				continue
			}
			o.Reasoning, _ = num(a, "reasoning_tokens")
			o.PromptEst, _ = num(a, "prompt_tokens_est")
			if fr, ok := num(a, "first_reasoning_ms"); ok {
				o.FirstReasoningMS = fr
			}
			out = append(out, o)
		}
	}
	return out, sc.Err()
}

func probeObs(path string) ([]Obs, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Obs
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var r groq.Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		u, ok := r.ParsedUsage()
		if r.Status != 200 || r.TransportError != "" || r.FinishReason != "stop" || !ok || r.FirstContentMS == nil || r.HeadersMS == nil {
			continue
		}
		o := Obs{Source: path, Model: r.Model, Effort: r.ReasoningEffort, Test: r.Test,
			Prompt: float64(u.PromptTokens), Completion: float64(u.CompletionTokens), QueueMS: u.QueueTime * 1000,
			HeadersMS: *r.HeadersMS, FirstReasoningMS: -1, FirstContentMS: *r.FirstContentMS, EndMS: r.EndMS, PromptEst: float64(r.PromptTokensEst)}
		if n, ok := u.ReasoningTokens(); ok {
			o.Reasoning = float64(n)
		}
		if r.FirstReasoningMS != nil {
			o.FirstReasoningMS = *r.FirstReasoningMS
		}
		out = append(out, o)
	}
	return out, sc.Err()
}

// Fitted is one model's calibration with what it was fitted on.
type Fitted struct {
	Timing               Timing
	N, NReasoning, NRate int
	BySource             map[string]int
	FirstContentR2       float64
}

// Calibrate fits each model's timing from real calls:
//   - queue_ms: the empirical distribution of x_groq queue_time;
//   - headers_after_queue_ms: median of headers minus queue time;
//   - first_reasoning_after_queue_ms: least squares on prompt tokens, over
//     calls that streamed reasoning;
//   - first_content_after_queue_ms: least squares on prompt and reasoning
//     tokens, with the empirical distribution of its residuals;
//   - content_tokens_per_s: the empirical distribution of content tokens
//     over (end - first content), for calls with 20+ content tokens.
func Calibrate(obs []Obs) map[string]Fitted {
	byModel := map[string][]Obs{}
	for _, o := range obs {
		byModel[o.Model] = append(byModel[o.Model], o)
	}
	out := map[string]Fitted{}
	for m, calls := range byModel {
		f := Fitted{BySource: map[string]int{}, N: len(calls)}
		var queue, hdr, resid, rate []float64
		var frX, frY []float64
		var fcX [][2]float64
		var fcY []float64
		for _, o := range calls {
			f.BySource[o.Source]++
			queue = append(queue, o.QueueMS)
			hdr = append(hdr, o.HeadersMS-o.QueueMS)
			if o.FirstReasoningMS >= 0 {
				frX, frY = append(frX, o.Prompt), append(frY, o.FirstReasoningMS-o.QueueMS)
			}
			fcX = append(fcX, [2]float64{o.Prompt, o.Reasoning})
			fcY = append(fcY, o.FirstContentMS-o.QueueMS)
			if content := o.Completion - o.Reasoning; content >= 20 && o.EndMS-o.FirstContentMS > 5 {
				rate = append(rate, content/((o.EndMS-o.FirstContentMS)/1000))
			}
		}
		f.NReasoning, f.NRate = len(frY), len(rate)
		a0, a1 := fit1(frX, frY)
		b := fit2(fcX, fcY)
		var ss, sr, mean float64
		for _, y := range fcY {
			mean += y / float64(len(fcY))
		}
		for i, x := range fcX {
			r := fcY[i] - (b[0] + b[1]*x[0] + b[2]*x[1])
			resid = append(resid, r)
			sr += r * r
			ss += (fcY[i] - mean) * (fcY[i] - mean)
		}
		if ss > 0 {
			f.FirstContentR2 = 1 - sr/ss
		}
		f.Timing = Timing{
			QueueMS:           quantiles(queue),
			HeadersAfterMS:    round(median(hdr), 1),
			FirstReasoning:    Linear1{Intercept: round(a0, 1), Slope: round(a1, 5)},
			FirstContent:      Linear2{Intercept: round(b[0], 1), PerPromptToken: round(b[1], 5), PerReasonToken: round(b[2], 4)},
			FirstContentResid: quantiles(resid),
			ContentTokensPerS: quantiles(rate),
		}
		out[m] = f
	}
	return out
}

// Notes describes each fitted parameter: the files, the n and the numbers.
func (f Fitted) Notes(model string) map[string]string {
	var src []string
	for s, n := range f.BySource {
		src = append(src, fmt.Sprintf("%s %d", s, n))
	}
	sort.Strings(src)
	from := fmt.Sprintf("%d real calls on %s (%s)", f.N, model, strings.Join(src, ", "))
	t := f.Timing
	p := "models." + model + ".timing."
	q := func(v Quantiles, unit string) string {
		return fmt.Sprintf("p0 %.1f, p50 %.1f, p90 %.1f, p100 %.1f %s; 21 quantiles, sampled by inverse CDF", v[0], v.Sample(0.5), v.Sample(0.9), v[len(v)-1], unit)
	}
	return map[string]string{
		p + "queue_ms":                       "x_groq usage.queue_time of " + from + ": " + q(t.QueueMS, "ms"),
		p + "headers_after_queue_ms":         fmt.Sprintf("median of headers_ms minus queue time over %s: %.1f ms", from, t.HeadersAfterMS),
		p + "first_reasoning_after_queue_ms": fmt.Sprintf("least squares of first_reasoning_ms minus queue time on prompt tokens, %d of the calls (those that streamed reasoning): %.1f ms + %.5f ms per prompt token", f.NReasoning, t.FirstReasoning.Intercept, t.FirstReasoning.Slope),
		p + "first_content_after_queue_ms":   fmt.Sprintf("least squares of first_content_ms minus queue time on prompt and reasoning tokens over %s: %.1f ms + %.5f ms per prompt token + %.4f ms per reasoning token (about %.0f reasoning tokens/s); R^2 %.2f, the residuals below carry the rest of the spread", from, t.FirstContent.Intercept, t.FirstContent.PerPromptToken, t.FirstContent.PerReasonToken, 1000/t.FirstContent.PerReasonToken, f.FirstContentR2),
		p + "first_content_residual_ms":      "residuals of that fit, added to each request: " + q(t.FirstContentResid, "ms"),
		p + "content_tokens_per_s":           fmt.Sprintf("content tokens / (end_ms - first_content_ms) over the %d calls with 20+ content tokens: %s", f.NRate, q(t.ContentTokensPerS, "tok/s")),
	}
}

func quantiles(v []float64) Quantiles {
	s := slices.Clone(v)
	slices.Sort(s)
	out := make(Quantiles, 21)
	for i := range out {
		// Linear interpolation between order statistics (type 7).
		x := float64(i) / 20 * float64(len(s)-1)
		j := int(x)
		if j >= len(s)-1 {
			out[i] = round(s[len(s)-1], 1)
			continue
		}
		out[i] = round(s[j]+(x-float64(j))*(s[j+1]-s[j]), 1)
	}
	return out
}

func median(v []float64) float64 { return quantiles(v).Sample(0.5) }

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}

func fit1(x, y []float64) (a, b float64) {
	var sx, sy, sxx, sxy float64
	n := float64(len(x))
	for i := range x {
		sx, sy, sxx, sxy = sx+x[i], sy+y[i], sxx+x[i]*x[i], sxy+x[i]*y[i]
	}
	b = (n*sxy - sx*sy) / (n*sxx - sx*sx)
	return (sy - b*sx) / n, b
}

// fit2 solves least squares y = b0 + b1 x1 + b2 x2 by the normal equations.
func fit2(x [][2]float64, y []float64) [3]float64 {
	var a [3][4]float64
	for i, xi := range x {
		row := [3]float64{1, xi[0], xi[1]}
		for r := 0; r < 3; r++ {
			for c := 0; c < 3; c++ {
				a[r][c] += row[r] * row[c]
			}
			a[r][3] += row[r] * y[i]
		}
	}
	for c := 0; c < 3; c++ {
		p := c
		for r := c + 1; r < 3; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[p][c]) {
				p = r
			}
		}
		a[c], a[p] = a[p], a[c]
		for r := 0; r < 3; r++ {
			if r == c {
				continue
			}
			k := a[r][c] / a[c][c]
			for j := c; j < 4; j++ {
				a[r][j] -= k * a[c][j]
			}
		}
	}
	return [3]float64{a[0][3] / a[0][0], a[1][3] / a[1][1], a[2][3] / a[2][2]}
}

// LengthPool holds real (reasoning, content) token counts by model and
// reasoning effort. A miss on a request that isn't a pipeline step (the
// probe's latency test) borrows a pair from it, so its output is as long as
// a real reply to that kind of request.
type LengthPool map[string][][2]float64

func poolKey(model, effort string) string { return model + "|" + effort }

func NewLengthPool(obs []Obs) LengthPool {
	p := LengthPool{}
	for _, o := range obs {
		if o.Test != "t1" {
			continue // the probe's latency calls: prompts shaped like pipeline calls
		}
		pair := [2]float64{o.Reasoning, o.Completion - o.Reasoning}
		p[poolKey(o.Model, o.Effort)] = append(p[poolKey(o.Model, o.Effort)], pair)
		p[poolKey(o.Model, "")] = append(p[poolKey(o.Model, "")], pair)
	}
	return p
}

// PromptFit is real prompt tokens against chars/4 over every call that
// reports both: what a miss is charged and timed with.
func PromptFit(obs []Obs) (Linear1, int) {
	var x, y []float64
	for _, o := range obs {
		if o.PromptEst > 0 && o.Prompt > 0 {
			x, y = append(x, o.PromptEst), append(y, o.Prompt)
		}
	}
	a, b := fit1(x, y)
	return Linear1{Intercept: round(a, 1), Slope: round(b, 4)}, len(x)
}
