package loadtest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"

	"the-relay/internal/relay"
)

// DailyNeed is the tokens a whole request is booked for on each model at one
// setting: the p90 over the real eval requests, measured from their traces
// the way Capacity is. It is config/relay.json's daily_need: once a daily
// 429 has said how much of a day is used, a request is refused before
// understand until this fits, and the budget reply names that time
// (docs/policy.md).
//
// On the decide model it is what fitBudget books before decide: decide's
// call plus draft's with every passage (relay.BookingPromptEstimates), each
// prompt at the step's real/estimate ratio plus the step's mean completion,
// all measured over the same requests. The prompts are rebuilt: each
// question is retrieved again with the eval's setting (the tool is offline
// and deterministic) and given the eval's parts. On the other model it is
// the sum of the request's recorded calls on it (understand, verify), each
// booked the same way from its recorded prompt estimate.
type DailyNeed struct {
	Setting  string
	Requests int            // real eval requests at the setting that reached decide
	P90      map[string]int // by model
	Mean     map[string]float64
	Max      map[string]int
	Ratio    map[string]float64 // real prompt tokens per chars/4 estimate, by step
	OutMean  map[string]float64 // completion tokens of answered calls, by step

	SameRetrieval    int // requests whose retrieval today returns the eval's chunk ids, in order
	SameDecidePrompt int // requests whose rebuilt decide prompt estimate equals the recorded one
}

func (d DailyNeed) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d real eval requests reached decide.", d.Setting, d.Requests)
	var ms []string
	for m := range d.P90 {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	for _, m := range ms {
		fmt.Fprintf(&b, " %s p90 %d (mean %.0f, max %d).", m, d.P90[m], d.Mean[m], d.Max[m])
	}
	fmt.Fprintf(&b, " Retrieval unchanged for %d of %d, decide prompt estimate unchanged for %d of %d.",
		d.SameRetrieval, d.Requests, d.SameDecidePrompt, d.Requests)
	return b.String()
}

type needSpan struct {
	RequestID string         `json:"request_id"`
	Kind      string         `json:"kind"`
	Step      string         `json:"step"`
	Round     int            `json:"round"`
	Attempt   int            `json:"attempt"`
	Attrs     map[string]any `json:"attrs"`
}

func num(a map[string]any, k string) (float64, bool) {
	v, ok := a[k].(float64)
	return v, ok
}

// MeasureDailyNeed measures DailyNeed at setting from the real eval requests
// in traces and their records in answers, retrieving with retr.
func MeasureDailyNeed(ctx context.Context, traces, answers, setting string, models relay.Models, retr relay.Retriever) (DailyNeed, error) {
	f, err := os.Open(traces)
	if err != nil {
		return DailyNeed{}, err
	}
	defer f.Close()
	spans := map[string][]needSpan{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var s needSpan
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return DailyNeed{}, err
		}
		if s.Kind == "model" {
			spans[s.RequestID] = append(spans[s.RequestID], s)
			continue
		}
		if s.Kind == "request" && s.Attrs["source"] == "real" && s.Attrs["setting"] == setting &&
			strings.HasPrefix(fmt.Sprint(s.Attrs["scenario"]), "eval") {
			order = append(order, s.RequestID)
		}
	}
	if err := sc.Err(); err != nil {
		return DailyNeed{}, err
	}

	type rec struct {
		Question  string   `json:"question"`
		Parts     []string `json:"parts"`
		Retrieved []string `json:"retrieved"`
	}
	recs := map[string]rec{}
	af, err := os.Open(answers)
	if err != nil {
		return DailyNeed{}, err
	}
	defer af.Close()
	asc := bufio.NewScanner(af)
	asc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for asc.Scan() {
		var r struct {
			RequestID string `json:"request_id"`
			rec
		}
		if err := json.Unmarshal(asc.Bytes(), &r); err != nil {
			return DailyNeed{}, err
		}
		recs[r.RequestID] = r.rec
	}
	if err := asc.Err(); err != nil {
		return DailyNeed{}, err
	}

	// Ratios and completion sizes by step, over this setting's real calls.
	promptSum, estSum, outSum, outN := map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}
	for _, id := range order {
		for _, s := range spans[id] {
			pt, ok1 := num(s.Attrs, "prompt_tokens")
			pe, ok2 := num(s.Attrs, "prompt_tokens_est")
			if ok1 && ok2 && pt > 0 && pe > 0 {
				promptSum[s.Step] += pt
				estSum[s.Step] += pe
			}
			if ct, ok := num(s.Attrs, "completion_tokens"); ok && s.Attrs["status"] == float64(200) {
				outSum[s.Step] += ct
				outN[s.Step]++
			}
		}
	}
	d := DailyNeed{Setting: setting, P90: map[string]int{}, Mean: map[string]float64{}, Max: map[string]int{},
		Ratio: map[string]float64{}, OutMean: map[string]float64{}}
	for step := range estSum {
		d.Ratio[step] = promptSum[step] / estSum[step]
	}
	for step := range outN {
		d.OutMean[step] = outSum[step] / outN[step]
	}
	book := func(step string, est float64) int {
		return int(math.Ceil(d.Ratio[step]*est + d.OutMean[step]))
	}

	big := models.Decide
	needs := map[string][]int{}
	for _, id := range order {
		var decide *needSpan
		for i, s := range spans[id] {
			if s.Step == relay.StepDecide && s.Attempt <= 1 {
				decide = &spans[id][i]
				break
			}
		}
		if decide == nil {
			continue // never reached decide: books nothing on the decide model
		}
		r, ok := recs[id]
		if !ok {
			return DailyNeed{}, fmt.Errorf("%s: not in %s", id, answers)
		}
		chunks, err := retr.Retrieve(ctx, r.Question)
		if err != nil {
			return DailyNeed{}, fmt.Errorf("%s: retrieval: %w", id, err)
		}
		ids := make([]string, len(chunks))
		for i, c := range chunks {
			ids[i] = c.ID
		}
		if slices.Equal(ids, r.Retrieved) {
			d.SameRetrieval++
		}
		parts := r.Parts
		if len(parts) == 0 {
			parts = []string{r.Question}
		}
		decEst, draftEst := relay.BookingPromptEstimates(r.Question, parts, chunks)
		if pe, ok := num(decide.Attrs, "prompt_tokens_est"); ok && int(pe) == decEst {
			d.SameDecidePrompt++
		}
		need := map[string]int{big: book(relay.StepDecide, float64(decEst)) + book(relay.StepDraft, float64(draftEst))}
		for _, s := range spans[id] {
			m := fmt.Sprint(s.Attrs["model"])
			if m == big || s.Attempt > 1 {
				continue
			}
			if pe, ok := num(s.Attrs, "prompt_tokens_est"); ok {
				need[m] += book(s.Step, pe)
			}
		}
		for m, n := range need {
			needs[m] = append(needs[m], n)
		}
		d.Requests++
	}
	if d.Requests == 0 {
		return DailyNeed{}, fmt.Errorf("no real eval requests at %s reached decide in %s", setting, traces)
	}
	for m, ns := range needs {
		sort.Ints(ns)
		d.P90[m] = ns[max(1, int(math.Ceil(0.9*float64(len(ns)))))-1] // nearest rank
		d.Max[m] = ns[len(ns)-1]
		sum := 0
		for _, n := range ns {
			sum += n
		}
		d.Mean[m] = float64(sum) / float64(len(ns))
	}
	return d, nil
}
