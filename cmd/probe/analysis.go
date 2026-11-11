package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"the-relay/internal/groq"
)

const (
	hRemReq   = "x-ratelimit-remaining-requests"
	hRemTok   = "x-ratelimit-remaining-tokens"
	hLimReq   = "x-ratelimit-limit-requests"
	hLimTok   = "x-ratelimit-limit-tokens"
	hResetReq = "x-ratelimit-reset-requests"
	hRetry    = "retry-after"
)

// section is one block of the summary. unsure collects items for the
// "check by hand" list.
type section struct {
	title  string
	lines  []string
	table  [][]string
	unsure []string
}

func (s *section) add(format string, a ...any) { s.lines = append(s.lines, fmt.Sprintf(format, a...)) }

func (s *section) doubt(format string, a ...any) {
	m := fmt.Sprintf(format, a...)
	s.lines = append(s.lines, "Inconclusive: "+m)
	s.unsure = append(s.unsure, s.title+": "+m)
}

func (s *section) check(format string, a ...any) {
	s.unsure = append(s.unsure, s.title+": "+fmt.Sprintf(format, a...))
}

func short(model string) string {
	if i := strings.LastIndex(model, "/"); i >= 0 {
		return model[i+1:]
	}
	return model
}

func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func hdr(rec *groq.Record, key string) (int, bool) {
	if rec == nil {
		return 0, false
	}
	return groq.HeaderInt(rec.Headers, key)
}

func tokLimit(rec *groq.Record, fallback int) int {
	if v, ok := hdr(rec, hLimTok); ok && v > 0 {
		return v
	}
	return fallback
}

func realPrompt(rec *groq.Record) int {
	if rec.PromptTokens != nil {
		return *rec.PromptTokens
	}
	return rec.PromptTokensEst
}

func totalTokens(rec *groq.Record) int {
	if u, ok := rec.ParsedUsage(); ok {
		return u.TotalTokens
	}
	return 0
}

func latest(recs []*groq.Record, test, label string) *groq.Record {
	var best *groq.Record
	for _, r := range recs {
		if r.Test == test && r.Label == label && (best == nil || r.CallNo > best.CallNo) {
			best = r
		}
	}
	return best
}

func latestAfter(recs []*groq.Record, test, label string, after int) *groq.Record {
	if r := latest(recs, test, label); r != nil && r.CallNo > after {
		return r
	}
	return nil
}

// lastN returns the n most recent records with this label, oldest first.
func lastN(recs []*groq.Record, test, label string, n int) []*groq.Record {
	var out []*groq.Record
	for _, r := range recs {
		if r.Test == test && r.Label == label {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CallNo < out[j].CallNo })
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

func median(xs []float64) (float64, bool) {
	if len(xs) == 0 {
		return 0, false
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2], true
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2, true
}

func med(xs []float64) string {
	if v, ok := median(xs); ok {
		return fmt.Sprintf("%.0f ms", v)
	}
	return "-"
}

func medN(xs []float64) string {
	if v, ok := median(xs); ok {
		return fmt.Sprintf("%.0f", v)
	}
	return "-"
}

func maxMS(xs []float64) string {
	if len(xs) == 0 {
		return "-"
	}
	m := xs[0]
	for _, x := range xs {
		m = max(m, x)
	}
	return fmt.Sprintf("%.0f ms", m)
}

func msOr(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f", *v)
}

func intOr(v *int) string {
	if v == nil {
		return "-"
	}
	return strconv.Itoa(*v)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// charged estimates the tokens still counted against the per-minute budget
// when a follow-up call arrived: limit minus what the follow-up's headers
// report, minus the follow-up's own input. It's accurate to within the
// refill during the gap, about 130 tokens per second at 8,000 TPM.
func charged(follow *groq.Record, limit int) (int, bool) {
	rem, ok := hdr(follow, hRemTok)
	if !ok {
		return 0, false
	}
	return limit - rem - follow.PromptTokensEst, true
}

func analyzeT0(recs []*groq.Record) (section, *bool) {
	s := section{title: "Test 0: shared budgets"}
	a, b := latest(recs, "t0", "big-tiny"), latest(recs, "t0", "small-tiny")
	c, d := latest(recs, "t0", "big-3k"), latest(recs, "t0", "small-after")
	if a == nil || b == nil || c == nil || d == nil {
		s.add("Not run, or incomplete.")
		return s, nil
	}
	ra, ok1 := hdr(a, hRemReq)
	rb, ok2 := hdr(b, hRemReq)
	rc, ok3 := hdr(c, hRemReq)
	rd, ok4 := hdr(d, hRemReq)
	if ok1 && ok2 && ok3 && ok4 {
		s.add("remaining-requests in call order: %s %d, %s %d, %s %d, %s %d.",
			short(a.Model), ra, short(b.Model), rb, short(c.Model), rc, short(d.Model), rd)
		switch {
		case rb == ra-1 && rc == rb-1 && rd == rc-1:
			s.add("Every call took one from the same counter: the two models share one daily request budget.")
		case rc == ra-1 && rd == rb-1:
			s.add("Each counter moved only on its own model's calls: separate daily request budgets.")
		default:
			s.doubt("remaining-requests moved in neither pattern; read the four t0 records by hand.")
		}
	} else {
		s.doubt("a t0 response had no remaining-requests header.")
	}

	var shared *bool
	if rem, ok := hdr(d, hRemTok); ok && d.Status == http.StatusOK {
		limit := tokLimit(d, 0)
		deficit := limit - rem
		big := realPrompt(c)
		s.add("remaining-tokens on %s right after a %d-token call on %s: %d of %d (%d below full).",
			short(d.Model), big, short(c.Model), rem, limit, deficit)
		switch {
		case deficit <= big/5:
			v := false
			shared = &v
			s.add("The big call didn't show up there: separate per-minute token budgets.")
		case deficit >= big/2:
			v := true
			shared = &v
			s.add("The big call's tokens showed up on the other model: one shared per-minute token budget.")
		default:
			s.doubt("the drop (%d) is between a fifth and half of the big call (%d).", deficit, big)
		}
	} else {
		s.doubt("the tiny call after the big one failed or had no remaining-tokens header.")
	}
	for _, r := range []*groq.Record{a, b} {
		lr, _ := hdr(r, hLimReq)
		lt, _ := hdr(r, hLimTok)
		s.add("%s reports limit-requests %d (requests per day) and limit-tokens %d (tokens per minute).", short(r.Model), lr, lt)
	}
	return s, shared
}

func reasoningCount(r *groq.Record) (int, bool) {
	if u, ok := r.ParsedUsage(); ok {
		if n, ok := u.ReasoningTokens(); ok {
			return n, true
		}
	}
	if r.Status == http.StatusOK {
		return len(r.Reasoning) / 4, false
	}
	return 0, false
}

func analyzeT1(recs []*groq.Record, models []string) section {
	s := section{title: "Test 1: latency spread"}
	var rows []*groq.Record
	for _, r := range recs {
		if r.Test == "t1" {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		s.add("Not run.")
		return s
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CallNo < rows[j].CallNo })
	s.table = append(s.table, []string{"call", "model", "prompt est>real", "effort", "HTTP",
		"1st reasoning ms", "1st content ms", "total ms", "out tok", "reasoning tok", "queue ms", "finish"})
	estimated, truncated := 0, 0
	var ratios []float64
	for _, r := range rows {
		out, reas, queue := "-", "-", "-"
		if u, ok := r.ParsedUsage(); ok {
			out = strconv.Itoa(u.CompletionTokens)
			queue = fmt.Sprintf("%.0f", u.QueueTime*1000)
			if r.PromptTokensEst > 0 {
				ratios = append(ratios, float64(u.PromptTokens)/float64(r.PromptTokensEst))
			}
		}
		if n, exact := reasoningCount(r); r.Status == http.StatusOK {
			reas = strconv.Itoa(n)
			if !exact {
				reas = "~" + reas
				estimated++
			}
		}
		if r.FinishReason == "length" {
			truncated++
		}
		s.table = append(s.table, []string{"#" + strconv.Itoa(r.CallNo), short(r.Model),
			fmt.Sprintf("%d>%s", r.PromptTokensEst, intOr(r.PromptTokens)), r.ReasoningEffort, strconv.Itoa(r.Status),
			msOr(r.FirstReasoningMS), msOr(r.FirstContentMS), fmt.Sprintf("%.0f", r.EndMS), out, reas, queue, orDash(r.FinishReason)})
	}
	for _, m := range models {
		var fc, tot []float64
		reasBy, fcBy := map[string][]float64{}, map[string][]float64{}
		n, ok := 0, 0
		for _, r := range rows {
			if r.Model != m {
				continue
			}
			n++
			if r.Status != http.StatusOK {
				continue
			}
			ok++
			tot = append(tot, r.EndMS)
			if r.FirstContentMS != nil {
				fc = append(fc, *r.FirstContentMS)
				fcBy[r.ReasoningEffort] = append(fcBy[r.ReasoningEffort], *r.FirstContentMS)
			}
			k, _ := reasoningCount(r)
			reasBy[r.ReasoningEffort] = append(reasBy[r.ReasoningEffort], float64(k))
		}
		if n == 0 {
			continue
		}
		s.add("%s: %d of %d OK. First content median %s, max %s. Total median %s, max %s.",
			short(m), ok, n, med(fc), maxMS(fc), med(tot), maxMS(tot))
		s.add("%s by effort: low = %s reasoning tokens, first content %s; medium = %s reasoning tokens, first content %s (medians).",
			short(m), medN(reasBy["low"]), med(fcBy["low"]), medN(reasBy["medium"]), med(fcBy["medium"]))
	}
	s.add("Only %d calls per model, spread over %d size/effort cells, so treat these medians as rough.",
		(len(rows)+len(models)-1)/len(models), len(latencyCells))
	if v, ok := median(ratios); ok {
		s.add("Real prompt tokens are %.0f%% of the chars/4 estimate (median).", v*100)
		if v < 0.8 || v > 1.2 {
			s.check("the chars/4 estimate is off by %.0f%%. Budget with usage.prompt_tokens, not the estimate.", (v-1)*100)
		}
	}
	if estimated > 0 {
		s.check("%d calls had no usage.completion_tokens_details.reasoning_tokens. Reasoning counts marked ~ are chars/4 of the streamed reasoning text. Check whether completion_tokens includes reasoning.", estimated)
	}
	if truncated > 0 {
		s.check("%d calls stopped at max_completion_tokens (finish_reason length). Reasoning used up the budget; size it per step.", truncated)
	}
	return s
}

func analyzeT2(recs []*groq.Record, fallbackTPM int) section {
	s := section{title: "Test 2: is max_completion_tokens charged up front?"}
	sm, lg := latest(recs, "t2", "small"), latest(recs, "t2", "large")
	sf, lf := latest(recs, "t2", "small-follow"), latest(recs, "t2", "large-follow")
	if sm == nil || lg == nil {
		s.add("Not run.")
		return s
	}
	limit := tokLimit(sm, fallbackTPM)
	diff := float64(lg.MaxCompletionTokens - sm.MaxCompletionTokens)
	remS, ok1 := hdr(sm, hRemTok)
	remL, ok2 := hdr(lg, hRemTok)
	if ok1 && ok2 {
		admS, admL := limit-remS, limit-remL
		s.add("Headers on the calls themselves, each sent into a full budget: max %d -> %d tokens counted, max %d -> %d counted. Prompts were %d and %d tokens.",
			sm.MaxCompletionTokens, admS, lg.MaxCompletionTokens, admL, realPrompt(sm), realPrompt(lg))
		switch {
		case admS < realPrompt(sm)/2:
			s.doubt("the call's own headers don't include its input yet, so they can't show an up-front charge. Use the follow-up numbers below.")
		case float64(admL-admS) >= 0.6*diff:
			s.add("Charged up front: max_completion_tokens is reserved when the call is admitted. Set it tight for each step.")
		case math.Abs(float64(admL-admS)) <= 0.15*diff:
			s.add("Not reserved up front: only the input is counted when the call is admitted.")
		default:
			s.doubt("the gap between the two (%d) is neither about 0 nor about %.0f.", admL-admS, diff)
		}
	} else {
		s.doubt("a t2 call had no remaining-tokens header.")
	}
	if sf != nil && lf != nil {
		pS, ok1 := charged(sf, limit)
		pL, ok2 := charged(lf, limit)
		if ok1 && ok2 {
			s.add("Seconds later (headers on a tiny follow-up): %d and %d tokens still counted. Actual usage was %d and %d.",
				pS, pL, totalTokens(sm), totalTokens(lg))
			switch {
			case float64(pL-pS) >= 0.6*diff:
				s.add("The unused part of the large reservation was still counted after the call ended.")
			case math.Abs(float64(pL-pS)) <= 0.15*diff:
				s.add("After the call ended, only actual usage was counted.")
			default:
				s.doubt("after the call, the gap (%d) is neither about 0 nor about %.0f.", pL-pS, diff)
			}
		}
	}
	return s
}

var requestedRe = regexp.MustCompile(`Requested (\d+)`)

// sentTokens is a request's size as the service counted it: usage.prompt_tokens
// when it ran, else the "Requested N" in a limit error, else chars/4.
func sentTokens(rec *groq.Record) (int, string) {
	if rec.PromptTokens != nil {
		return *rec.PromptTokens, "usage.prompt_tokens"
	}
	if m := requestedRe.FindStringSubmatch(groq.ErrorMessage(rec)); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil {
			return v, `"Requested" in the error`
		}
	}
	return rec.PromptTokensEst, "chars/4 estimate only"
}

// undersized reports an oversize attempt that the service ran and counted at
// or under the limit: nothing oversized was sent, so it proves nothing.
func undersized(ov *groq.Record, fallbackTPM int) (string, bool) {
	limit := tokLimit(ov, fallbackTPM)
	if ov.Status != http.StatusOK || ov.PromptTokens == nil || *ov.PromptTokens > limit {
		return "", false
	}
	return fmt.Sprintf("it was sized by chars/4 (%d) but counted as %d real tokens, under the %d limit, so nothing oversized was sent.",
		ov.PromptTokensEst, *ov.PromptTokens, limit), true
}

// followOf is the first t3 follow-up sent after ov.
func followOf(recs []*groq.Record, ov *groq.Record) *groq.Record {
	var f *groq.Record
	for _, r := range recs {
		if r.Test == "t3" && r.Label == "follow" && r.CallNo > ov.CallNo && (f == nil || r.CallNo < f.CallNo) {
			f = r
		}
	}
	return f
}

func analyzeT3(recs []*groq.Record, fallbackTPM int) section {
	s := section{title: "Test 3: one request larger than the per-minute token limit"}
	ovs := lastN(recs, "t3", "oversize", len(recs))
	if len(ovs) == 0 {
		s.add("Not run.")
		return s
	}
	ov := ovs[len(ovs)-1]
	for _, old := range ovs[:len(ovs)-1] {
		if why, bad := undersized(old, fallbackTPM); bad {
			pair := fmt.Sprintf("#%d", old.CallNo)
			if f := followOf(recs, old); f != nil && f.CallNo < ov.CallNo {
				pair += fmt.Sprintf("/#%d", f.CallNo)
			}
			s.add("Invalid attempt %s, kept in probe.jsonl but not used: %s", pair, why)
		}
	}
	limit := tokLimit(ov, fallbackTPM)
	size, src := sentTokens(ov)
	kind := ""
	if ov.LimitKind != "" {
		kind = " (" + ov.LimitKind + ")"
	}
	msg := ""
	if ov.Status != http.StatusOK {
		msg = ": " + truncate(groq.ErrorMessage(ov), 220)
	}
	s.add("#%d: a %d-token request (%s; chars/4 estimate %d) against a limit of %d returned HTTP %d%s%s",
		ov.CallNo, size, src, ov.PromptTokensEst, limit, ov.Status, kind, msg)
	if ra := ov.Headers.Get(hRetry); ra != "" {
		s.add("It still sent retry-after: %s, although retrying can never succeed.", ra)
	}
	verb := "rejected"
	if why, bad := undersized(ov, fallbackTPM); bad {
		s.doubt("#%d is invalid: %s Rerun with -only t3 -redo and a higher -t3-tokens.", ov.CallNo, why)
		verb = "accepted"
	} else if ov.Status == http.StatusOK {
		s.add("It was accepted: one request larger than the whole per-minute limit went through.")
		verb = "accepted"
	}
	if f := followOf(recs, ov); f != nil {
		if spent, ok := charged(f, limit); ok {
			rem, _ := hdr(f, hRemTok)
			s.add("The follow-up #%d saw %d of %d tokens remaining.", f.CallNo, rem, limit)
			switch {
			case spent <= size/5:
				s.add("The %s request did not spend tokens.", verb)
			case spent >= size/2:
				s.add("The %s request spent tokens (about %d).", verb, spent)
			default:
				s.doubt("about %d tokens were counted, between a fifth and half of the request.", spent)
			}
		}
	}
	return s
}

// burstRecords returns the latest t45 burst (both in-flight batches and the
// per-minute batches), in send order.
func burstRecords(recs []*groq.Record) []*groq.Record {
	first := lastN(recs, "t45", "inflight5", 5)
	if len(first) == 0 {
		return nil
	}
	start := first[0].CallNo
	var out []*groq.Record
	for _, r := range recs {
		if r.Test == "t45" && r.CallNo >= start && !strings.HasPrefix(r.Label, "retry-") {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SendTime.Before(out[j].SendTime) })
	return out
}

func analyzeT4(recs []*groq.Record) section {
	s := section{title: "Test 4: requests per minute"}
	burst := burstRecords(recs)
	if len(burst) == 0 {
		s.add("Not run.")
		return s
	}
	accepted := 0
	var first *groq.Record
	for _, r := range burst {
		if r.Status == http.StatusOK {
			accepted++
		}
		if r.Status == http.StatusTooManyRequests && (first == nil || r.EndTime.Before(first.EndTime)) {
			first = r
		}
	}
	span := burst[len(burst)-1].SendTime.Sub(burst[0].SendTime)
	s.add("Sent %d tiny requests to %s within %.1f s, starting from an idle minute: accepted %d.", len(burst), short(burst[0].Model), span.Seconds(), accepted)
	if first == nil {
		s.doubt("no 429 within %d requests. Either the limit is higher or it's counted differently. Rerun t45 with a larger -burst-extra.", len(burst))
		return s
	}
	s.add("First refusal (%s): HTTP %d, %s limit, retry-after %q. Message: %s",
		first.Label, first.Status, orDash(first.LimitKind), first.Headers.Get(hRetry), truncate(groq.ErrorMessage(first), 220))
	if first.LimitKind == "RPM" {
		s.add("So %d requests were accepted in the first minute from idle. If that's above the console's RPM, the budget refills continuously rather than resetting each minute.", accepted)
	} else {
		s.doubt("the first refusal was %s, not RPM, so %d accepted is not the per-minute request limit.", orDash(first.LimitKind), accepted)
	}
	half := latestAfter(recs, "t45", "retry-half", first.CallNo)
	at := latestAfter(recs, "t45", "retry-at", first.CallNo)
	if half != nil {
		s.add("At about half of retry-after (%.1f s after the 429): HTTP %d.", half.SendTime.Sub(first.EndTime).Seconds(), half.Status)
	}
	if at != nil {
		s.add("At retry-after (%.1f s after the 429): HTTP %d.", at.SendTime.Sub(first.EndTime).Seconds(), at.Status)
	}
	switch {
	case half != nil && half.Status == http.StatusOK:
		s.add("It works earlier than retry-after says.")
	case at != nil && at.Status == http.StatusOK && half != nil:
		s.add("It works at retry-after, not before.")
	case at != nil && at.Status == http.StatusOK:
		s.add("It works at retry-after.")
	case at != nil && half != nil:
		s.doubt("still refused at retry-after. The refused call at half of retry-after may itself have pushed the limit back. Check the second 429's retry-after against the first.")
	case at != nil:
		s.add("Still refused at retry-after.")
	default:
		s.check("the 429 had no retry-after header, so recovery timing wasn't tested.")
	}
	return s
}

func analyzeT5(recs []*groq.Record) section {
	s := section{title: "Test 5: requests in flight"}
	odd := false
	for _, b := range []struct {
		label string
		n     int
	}{{"inflight5", 5}, {"inflight10", 10}} {
		rs := lastN(recs, "t45", b.label, b.n)
		if len(rs) == 0 {
			s.add("Not run.")
			return s
		}
		ok := 0
		var refused []string
		var ends []float64
		for _, r := range rs {
			if r.Status == http.StatusOK {
				ok++
				ends = append(ends, r.EndMS)
				continue
			}
			refused = append(refused, fmt.Sprintf("HTTP %d %s", r.Status, orDash(r.LimitKind)))
			if r.LimitKind != "RPM" && r.LimitKind != "TPM" {
				odd = true
			}
		}
		line := fmt.Sprintf("%d at once: %d OK, median total %s", len(rs), ok, med(ends))
		if len(refused) > 0 {
			line += "; refused: " + strings.Join(refused, ", ")
		}
		s.add("%s.", line)
	}
	if lone := latest(recs, "t0", "small-tiny"); lone != nil && lone.Status == http.StatusOK {
		s.add("For comparison, a lone tiny call in Test 0 took %.0f ms.", lone.EndMS)
	}
	if odd {
		s.doubt("some parallel calls were refused for a reason other than a per-minute limit. Read their error bodies: this may be an in-flight limit.")
	} else {
		s.add("No refusals point to an in-flight limit at up to 10 concurrent requests.")
	}
	return s
}

func analyzeT6(recs []*groq.Record, fallbackTPM int) section {
	s := section{title: "Test 6: cached tokens"}
	p, rp, f := latest(recs, "t6", "prime"), latest(recs, "t6", "repeat"), latest(recs, "t6", "follow")
	if p == nil || rp == nil {
		s.add("Not run.")
		return s
	}
	up, okp := p.ParsedUsage()
	ur, okr := rp.ParsedUsage()
	if !okp || !okr {
		s.doubt("a cache-test call had no usage object.")
		return s
	}
	cp, hasP := up.CachedTokens()
	cr, hasR := ur.CachedTokens()
	cs := func(n int, ok bool) string {
		if !ok {
			return "no cached_tokens field"
		}
		return strconv.Itoa(n)
	}
	s.add("cached_tokens: first send %s, repeat %s (repeat prompt %d tokens).", cs(cp, hasP), cs(cr, hasR), ur.PromptTokens)
	s.add("prompt_time %.0f ms -> %.0f ms; first content %s -> %s ms.", up.PromptTime*1000, ur.PromptTime*1000, msOr(p.FirstContentMS), msOr(rp.FirstContentMS))
	s.check("prompt caching is automatic and can't be turned off. Repeated prefixes in the pipeline (system prompt, retrieved passages) will hit it, so start prompts with a unique tag whenever you measure uncached latency.")
	if !hasR || cr == 0 {
		s.doubt("the repeat reported no cache hit, so whether cached tokens count can't be judged. The prefix may be below the model's minimum, or the hit just didn't happen.")
		return s
	}
	if f == nil {
		return s
	}
	got, ok := charged(f, tokLimit(rp, fallbackTPM))
	if !ok {
		return s
	}
	full, uncached := ur.TotalTokens, ur.TotalTokens-cr
	s.add("Just after the repeat, about %d tokens were counted against the per-minute limit. Counting cached tokens would give about %d; not counting them, about %d.", got, full, uncached)
	if abs(got-uncached) < abs(got-full) {
		s.add("Cached tokens did not count toward the per-minute limit.")
	} else {
		s.add("Cached tokens counted toward the per-minute limit.")
	}
	return s
}

func resetClues(recs []*groq.Record, models []string) section {
	s := section{title: "Daily reset clues (x-ratelimit-reset-requests)"}
	for _, m := range models {
		var first, last *groq.Record
		for _, r := range recs {
			if r.Model != m || r.Headers.Get(hResetReq) == "" {
				continue
			}
			if first == nil || r.SendTime.Before(first.SendTime) {
				first = r
			}
			if last == nil || r.SendTime.After(last.SendTime) {
				last = r
			}
		}
		if first == nil {
			s.add("%s: no reset header seen.", short(m))
			continue
		}
		s.add("%s: %s at %s (remaining %s); %s at %s (remaining %s).", short(m),
			first.Headers.Get(hResetReq), first.SendTime.Local().Format("15:04:05"), first.Headers.Get(hRemReq),
			last.Headers.Get(hResetReq), last.SendTime.Local().Format("15:04:05"), last.Headers.Get(hRemReq))
	}
	s.add("Seconds to minutes: the daily request budget refills continuously. Near 24 h: a rolling window. Counting down to one clock time: a fixed reset. No header covers tokens per day, so assume it behaves the same until the ledger says otherwise.")
	return s
}

func staticChecks(recs []*groq.Record) []string {
	out := []string{
		"Compare the limit headers in Test 0 with the console's limits page.",
		"Copy one error body per limit type (Tests 3 and 4) into Table 1's 'What it returns when a limit is hit' row.",
		"Daily limits were not tested. Any daily-limit 429 from a later run is saved to daily_limit_429.jsonl; `probe -scan` lists them.",
	}
	var org, cookie bool
	okNoUsage, ok := 0, 0
	for _, r := range recs {
		org = org || strings.Contains(r.ErrorBody, "org_")
		cookie = cookie || r.Headers.Get("Set-Cookie") != ""
		if r.Status == http.StatusOK {
			ok++
			if _, has := r.ParsedUsage(); !has {
				okNoUsage++
			}
		}
	}
	if org {
		out = append(out, "Error bodies include your organization ID (org_...). Decide whether to redact it before submitting probe.jsonl.")
	}
	if cookie {
		out = append(out, "Responses carry Set-Cookie headers, logged verbatim. They aren't your key; strip them if you'd rather not publish them.")
	}
	if okNoUsage > 0 {
		out = append(out, fmt.Sprintf("%d of %d successful calls had no usage object. If it's all of them, the API ignored stream_options; open one record and look at its last chunk.", okNoUsage, ok))
	}
	return out
}

func printSection(w io.Writer, s section) {
	fmt.Fprintf(w, "\n%s\n", s.title)
	for _, l := range s.lines {
		fmt.Fprintf(w, "  - %s\n", l)
	}
	if len(s.table) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, row := range s.table {
			fmt.Fprintf(tw, "    %s\n", strings.Join(row, "\t"))
		}
		tw.Flush()
	}
}

func printSummary(w io.Writer, recs []*groq.Record, st *store, cfg config, key string) {
	models := []string{cfg.big, cfg.small}
	fmt.Fprintf(w, "\n==================== Probe summary ====================\n")
	fmt.Fprintf(w, "%d calls in probe.jsonl; %d of the %d-call cap used.\n", len(recs), st.calls(), cfg.capCalls)
	fmt.Fprintf(w, "Tokens in the last 24 h, as counted by this tool only: %s %d, %s %d (it stops before %d).\n",
		short(cfg.big), st.used24h(cfg.big), short(cfg.small), st.used24h(cfg.small), cfg.capTokens)
	t0, _ := analyzeT0(recs)
	secs := []section{t0, analyzeT1(recs, models), analyzeT2(recs, cfg.tpm), analyzeT3(recs, cfg.tpm),
		analyzeT4(recs), analyzeT5(recs), analyzeT6(recs, cfg.tpm), resetClues(recs, models)}
	var checks []string
	for _, s := range secs {
		printSection(w, s)
		checks = append(checks, s.unsure...)
	}
	checks = append(checks, staticChecks(recs)...)
	fmt.Fprintln(w, "\nCheck by hand:")
	for _, c := range checks {
		fmt.Fprintf(w, "  - %s\n", c)
	}
	if leaks := leakCheck(cfg.dir, key); len(leaks) > 0 {
		fmt.Fprintln(w, "\nKEY LEAK CHECK FAILED. Do not share these files until they are fixed:")
		for _, l := range leaks {
			fmt.Fprintf(w, "  - %s\n", l)
		}
	} else {
		fmt.Fprintf(w, "\nKey leak check: no file in %s contains the API key, \"gsk_\" or \"Bearer \".\n", cfg.dir)
	}
}

// leakCheck searches every file in dir for the key and for strings that only
// a leaked key or Authorization header would contain. It never prints the key.
func leakCheck(dir, key string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{"could not read " + dir + ": " + err.Error()}
	}
	var hits []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if len(key) >= 8 && bytes.Contains(b, []byte(key)) {
			hits = append(hits, e.Name()+" contains the API key")
		}
		for _, n := range []string{"gsk_", "Bearer "} {
			if bytes.Contains(b, []byte(n)) {
				hits = append(hits, fmt.Sprintf("%s contains %q", e.Name(), n))
			}
		}
	}
	return hits
}

// scanDaily prints every daily-limit 429 found in the given JSONL files.
func scanDaily(w io.Writer, files []string) error {
	found := 0
	for _, f := range files {
		recs, err := readRecords(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, r := range recs {
			if !r.DailyLimit && !groq.IsDailyKind(groq.LimitKind(r.ErrorBody)) {
				continue
			}
			found++
			fmt.Fprintf(w, "%s  %s  call %d  %s  HTTP %d  %s  retry-after %q\n  %s\n",
				filepath.Base(f), r.EndTime.Local().Format(time.RFC3339), r.CallNo, r.Model, r.Status,
				orDash(r.LimitKind), r.Headers.Get(hRetry), r.ErrorBody)
		}
	}
	if found == 0 {
		fmt.Fprintln(w, "No daily-limit 429s found.")
	}
	return nil
}
