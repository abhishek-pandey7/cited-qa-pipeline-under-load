package relay

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

	"the-relay/internal/groq"
)

// How each timeout follows from the probe. The probe ran at low load, with
// 29 calls on 120b and 59 on 20b, so the slowest call seen is also the p99.
const (
	firstTokenFactor = 3   // first-token timeout = 3 x the slowest first token seen
	stallFactor      = 10  // stall timeout = 10 x the longest gap after a first token
	decodeDivisor    = 2.0 // total timeout assumes half the slowest decode speed seen
	roundTo          = 500 // ms; timeouts are rounded up to this
)

// ModelTimings summarises one model's successful streamed calls.
type ModelTimings struct {
	Model                        string
	Calls                        int
	FirstTokenP50, FirstTokenMax float64 // ms, send -> first reasoning or content delta
	QueueTimeMax                 float64 // ms, Groq's own queue_time, part of the first token
	Gaps                         int     // inter-chunk gaps after the first token
	GapP99, GapP999, GapMax      float64 // ms
	DecodeCalls                  int     // calls with >= 50 completion tokens
	DecodeSlowest, DecodeP50     float64 // completion tokens per second after the first token
}

// Derived is the timeout config the probe supports, with its inputs.
type Derived struct {
	Models                              []ModelTimings
	FirstTokenMS, StallMS               int
	DecodeTokensPerS                    float64
	firstWorst, gapWorst, decodeSlowest float64
}

// DeriveTimeouts computes first-token, stall and decode settings from probe
// records. Only HTTP 200 calls that streamed without a transport error count.
func DeriveTimeouts(recs []*groq.Record) (Derived, error) {
	byModel := map[string][]*groq.Record{}
	var order []string
	for _, r := range recs {
		if r.Status != 200 || r.TransportError != "" {
			continue
		}
		if _, ok := byModel[r.Model]; !ok {
			order = append(order, r.Model)
		}
		byModel[r.Model] = append(byModel[r.Model], r)
	}
	if len(order) == 0 {
		return Derived{}, fmt.Errorf("no successful streamed calls to derive timeouts from")
	}
	slices.Sort(order)
	var d Derived
	d.decodeSlowest = math.Inf(1)
	for _, m := range order {
		mt := timings(m, byModel[m])
		d.Models = append(d.Models, mt)
		d.firstWorst = max(d.firstWorst, mt.FirstTokenMax)
		d.gapWorst = max(d.gapWorst, mt.GapMax)
		if mt.DecodeCalls > 0 {
			d.decodeSlowest = min(d.decodeSlowest, mt.DecodeSlowest)
		}
	}
	if math.IsInf(d.decodeSlowest, 1) {
		return Derived{}, fmt.Errorf("no call produced 50+ completion tokens, so decode speed is unknown")
	}
	d.FirstTokenMS = roundUp(firstTokenFactor * d.firstWorst)
	d.StallMS = roundUp(stallFactor * d.gapWorst)
	d.DecodeTokensPerS = math.Floor(d.decodeSlowest / decodeDivisor)
	return d, nil
}

func timings(model string, recs []*groq.Record) ModelTimings {
	mt := ModelTimings{Model: model, Calls: len(recs)}
	var first, gaps, decode, queue []float64
	for _, r := range recs {
		ft, ok := firstToken(r)
		if !ok {
			continue
		}
		first = append(first, ft)
		if u, ok := r.ParsedUsage(); ok {
			queue = append(queue, u.QueueTime*1000)
			if dt := (r.EndMS - ft) / 1000; u.CompletionTokens >= 50 && dt > 0 {
				decode = append(decode, float64(u.CompletionTokens)/dt)
			}
		}
		started := false
		for i, k := range r.ChunkKinds {
			if !started {
				started = k == 'r' || k == 'c' || k == 'b'
				continue
			}
			if i < len(r.ChunkMS) {
				gaps = append(gaps, r.ChunkMS[i]-r.ChunkMS[i-1])
			}
		}
	}
	mt.FirstTokenP50, mt.FirstTokenMax = nearestRank(first, 50), nearestRank(first, 100)
	mt.QueueTimeMax = nearestRank(queue, 100)
	mt.Gaps = len(gaps)
	mt.GapP99, mt.GapP999, mt.GapMax = nearestRank(gaps, 99), nearestRank(gaps, 99.9), nearestRank(gaps, 100)
	mt.DecodeCalls = len(decode)
	if len(decode) > 0 {
		mt.DecodeSlowest, mt.DecodeP50 = nearestRank(decode, 0), nearestRank(decode, 50)
	}
	return mt
}

func firstToken(r *groq.Record) (float64, bool) {
	switch {
	case r.FirstReasoningMS != nil && r.FirstContentMS != nil:
		return min(*r.FirstReasoningMS, *r.FirstContentMS), true
	case r.FirstReasoningMS != nil:
		return *r.FirstReasoningMS, true
	case r.FirstContentMS != nil:
		return *r.FirstContentMS, true
	}
	return 0, false
}

// nearestRank is the nearest-rank percentile; p = 0 gives the minimum.
func nearestRank(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	k := int(math.Ceil(p / 100 * float64(len(s))))
	return s[min(max(k, 1), len(s))-1]
}

func roundUp(ms float64) int { return int(math.Ceil(ms/roundTo)) * roundTo }

// Report prints the inputs and the arithmetic, plus each step's total
// timeout under cfg.
func (d Derived) Report(w io.Writer, source string, cfg *Config) {
	fmt.Fprintf(w, "Timeouts from %s (successful streamed calls only; all at low load)\n\n", source)
	fmt.Fprintf(w, "%-22s %6s %22s %16s %26s %24s\n", "model", "calls", "first token p50/max ms", "queue_time max", "gap after 1st p99/99.9/max", "decode slowest/p50 tok/s")
	for _, m := range d.Models {
		fmt.Fprintf(w, "%-22s %6d %22s %16s %26s %24s\n", m.Model, m.Calls,
			fmt.Sprintf("%.0f / %.0f", m.FirstTokenP50, m.FirstTokenMax), fmt.Sprintf("%.0f ms", m.QueueTimeMax),
			fmt.Sprintf("%.1f / %.1f / %.1f (n=%d)", m.GapP99, m.GapP999, m.GapMax, m.Gaps),
			fmt.Sprintf("%.0f / %.0f (n=%d)", m.DecodeSlowest, m.DecodeP50, m.DecodeCalls))
	}
	fmt.Fprintf(w, "\nfirst_token_ms      = %d x %.0f ms (slowest first token) = %.0f, rounded up to %d ms -> %d\n",
		firstTokenFactor, d.firstWorst, firstTokenFactor*d.firstWorst, roundTo, d.FirstTokenMS)
	fmt.Fprintf(w, "stall_ms            = %d x %.1f ms (longest gap after a first token) = %.0f, rounded up -> %d\n",
		stallFactor, d.gapWorst, stallFactor*d.gapWorst, d.StallMS)
	fmt.Fprintf(w, "decode_tokens_per_s = %.0f tok/s (slowest decode) / %.0f -> %.0f\n", d.decodeSlowest, decodeDivisor, d.DecodeTokensPerS)
	if cfg == nil {
		return
	}
	fmt.Fprintln(w, "\nPer-call total timeout = first_token_ms + max_completion_tokens / decode_tokens_per_s, using the config's values:")
	for _, s := range []string{StepUnderstand, StepDecide, StepDraft, StepVerify, StepMemory} {
		_, _, total := cfg.CallTimeouts(s)
		fmt.Fprintf(w, "  %-10s %-22s max_completion_tokens %5d -> %6d ms\n", s, cfg.Models.For(s), cfg.Steps[s].MaxCompletionTokens, total.Milliseconds())
	}
	if cfg.Timeouts.FirstTokenMS != d.FirstTokenMS || cfg.Timeouts.StallMS != d.StallMS || cfg.Timeouts.DecodeTokensPerS != d.DecodeTokensPerS {
		fmt.Fprintf(w, "\nThe config differs: first_token_ms %d, stall_ms %d, decode_tokens_per_s %.0f.\n",
			cfg.Timeouts.FirstTokenMS, cfg.Timeouts.StallMS, cfg.Timeouts.DecodeTokensPerS)
	} else {
		fmt.Fprintln(w, "\nThe config matches these values.")
	}
	fmt.Fprintln(w, strings.Repeat("-", 40))
}
