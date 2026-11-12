package relay

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAnswerPath(t *testing.T) {
	h := newHarness(t, happy, nil)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Reply != goodDraft || r.Decision != "answer" || r.Rounds != 1 {
		t.Fatalf("status %s decision %s rounds %d reply %q (error %s)", r.Status, r.Decision, r.Rounds, r.Reply, r.Error)
	}
	for _, s := range []string{StepUnderstand, StepDecide, StepDraft, StepVerify} {
		if n := h.llm.count(s); n != 1 {
			t.Errorf("%s called %d times", s, n)
		}
	}
	if want := []Citation{{ID: "1706.03762v7#0025", PaperID: "1706.03762v7", Page: 7, PageEnd: 7}}; !slices.Equal(r.Citations, want) {
		t.Errorf("citations %+v", r.Citations)
	}
	kinds := map[string]bool{}
	for _, s := range r.Spans {
		kinds[s.Kind] = true
	}
	for _, k := range []string{KindQueue, KindLimiter, KindModel, KindTool, KindLocal} {
		if !kinds[k] {
			t.Errorf("no %s span", k)
		}
	}
	// Nothing is released before verify ends: the first token the person
	// sees comes after the verify call, and the whole reply goes at once.
	v := h.spans(r, KindModel, StepVerify)[0]
	if r.FirstTokenMS+0.002 < v.StartMS+v.DurMS || r.TotalMS-r.FirstTokenMS > 1 {
		t.Errorf("first token %.3f ms, verify ends %.3f ms, total %.3f ms", r.FirstTokenMS, v.StartMS+v.DurMS, r.TotalMS)
	}
	d := h.spans(r, KindModel, StepDraft)[0]
	if d.Attrs["content_deltas"] == nil || d.Attrs["first_content_ms"] == nil {
		t.Errorf("the draft span lacks its streamed deltas: %v", d.Attrs)
	}
	if r.TokensIn <= 0 || r.TokensOut <= 0 || r.Calls != 4 || r.Retries != 0 {
		t.Errorf("tokens %d/%d calls %d retries %d", r.TokensIn, r.TokensOut, r.Calls, r.Retries)
	}
	rows := readResults(t, h.dir)
	if !slices.Equal(rows[0], ResultsHeader) || len(rows) != 2 {
		t.Fatalf("results.csv: %v", rows)
	}
	row := rows[1]
	if row[1] != "eval-test" || row[2] != "stand-in" || row[6] != "ok" || row[10] != "s512-ts-k5" || row[11] != "" || row[12] != "Q01" {
		t.Errorf("results row %v", row)
	}
	// The draft's first token comes before verify; the person's after it.
	// first_content_ms is rounded to 0.01 ms, and the draft's first content
	// lands microseconds before verify starts, so allow that rounding.
	if r.DraftFirstTokenMS == nil || *r.DraftFirstTokenMS > v.StartMS+0.01 || row[13] == "" {
		t.Errorf("draft_first_token_ms %v (verify starts %.3f), column %q", r.DraftFirstTokenMS, v.StartMS, row[13])
	}
	// tokens_in and tokens_out split by model: understand and verify on 20b,
	// decide and draft on 120b; the split sums to the totals.
	col := func(name string) int { n, _ := strconv.Atoi(row[slices.Index(ResultsHeader, name)]); return n }
	if col("tokens_in_120b")+col("tokens_in_20b") != r.TokensIn || col("tokens_out_120b")+col("tokens_out_20b") != r.TokensOut ||
		col("tokens_in_120b") == 0 || col("tokens_in_20b") == 0 {
		t.Errorf("token split %d+%d in, %d+%d out; totals %d, %d", col("tokens_in_120b"), col("tokens_in_20b"),
			col("tokens_out_120b"), col("tokens_out_20b"), r.TokensIn, r.TokensOut)
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z07:00", row[3]); err != nil {
		t.Errorf("start_time %q: %v", row[3], err)
	}
}

// The understand step must not answer: a part holding a number the question
// doesn't is dropped before decide sees it (Q01's smoke-run parts were ["4000"]).
func TestUnderstandPartsFromMemoryAreDropped(t *testing.T) {
	leaky := `{"paper": "1706.03762v7", "parts": ["4000", "number of warmup steps"], "search_terms": []}`
	h := newHarness(t, with(happy, StepUnderstand, 0, fakeReply{Content: leaky}), nil)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || !slices.Equal(r.Parts, []string{"number of warmup steps"}) || !slices.Equal(r.PartsDropped, []string{"4000"}) {
		t.Fatalf("status %s parts %q dropped %q", r.Status, r.Parts, r.PartsDropped)
	}
	if decide := h.llm.lastUser(StepDecide); strings.Contains(decide, "- 4000") || !strings.Contains(decide, "- number of warmup steps") {
		t.Fatalf("decide prompt parts:\n%s", decide)
	}

	// Every part dropped: the question itself is the only part.
	h2 := newHarness(t, with(happy, StepUnderstand, 0, fakeReply{Content: `{"paper": null, "parts": ["4000"], "search_terms": []}`}), nil)
	if r := h2.ask(testQuestion); !slices.Equal(r.Parts, []string{testQuestion}) {
		t.Fatalf("parts %q", r.Parts)
	}
}

// Both rules from the smoke run are in the prompts.
func TestPromptRules(t *testing.T) {
	if !strings.Contains(decideSystem, "even if the question names a table, figure or section that is not among the passages") {
		t.Error("decide prompt lacks the rule for a value stated outside the named table")
	}
	if !strings.Contains(understandSystem, "Never put a value, number or name into a part that the question does not contain") {
		t.Error("understand prompt lacks the no-answer rule")
	}
}

// Retrieval off (grading.md's memory runs): one 120b call with the question
// and no passages; no tool run, no checks.
func TestRetrievalOffIsOneCall(t *testing.T) {
	h := newHarness(t, happy, func(c *Config) { c.RetrievalSetting = SettingNone })
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Reply != "The schedule uses 4000 warmup steps." || r.Decision != "memory" {
		t.Fatalf("status %s decision %s reply %q (%s)", r.Status, r.Decision, r.Reply, r.Error)
	}
	if h.llm.count("") != 1 || h.llm.count(StepMemory) != 1 || h.retr.calls != 0 || len(h.spans(r, KindTool, "")) != 0 {
		t.Fatalf("%d calls (%d memory), %d tool runs", h.llm.count(""), h.llm.count(StepMemory), h.retr.calls)
	}
	m := h.spans(r, KindModel, StepMemory)
	if len(m) != 1 || m[0].Attrs["model"] != "openai/gpt-oss-120b" {
		t.Fatalf("memory span %+v", m)
	}
	if u := h.llm.lastUser(StepMemory); u != "Question: "+testQuestion {
		t.Fatalf("the memory call got more than the question: %q", u)
	}
	row := readResults(t, h.dir)[1]
	if row[10] != SettingNone || row[11] != "" || row[13] != "" {
		t.Fatalf("results row %v", row)
	}
}

// A gap between steps that no span covers shows up as an untracked span of
// its own, between the spans it separates.
func TestGapsBecomeUntrackedSpans(t *testing.T) {
	tr := &trace{id: "x", arrival: time.Now(), now: time.Now}
	tr.start(KindLocal, "a").end(nil)
	time.Sleep(3 * time.Millisecond) // work outside any span
	tr.start(KindLocal, "b").end(nil)
	if len(tr.spans) != 3 || tr.spans[1].Step != StepUntracked || tr.spans[1].DurMS < 3 {
		t.Fatalf("spans %+v", tr.spans)
	}
	for i := 1; i < len(tr.spans); i++ {
		if prev := tr.spans[i-1]; math.Abs(tr.spans[i].StartMS-(prev.StartMS+prev.DurMS)) > 0.002 {
			t.Fatalf("span %d starts at %.3f, previous ended at %.3f", i+1, tr.spans[i].StartMS, prev.StartMS+prev.DurMS)
		}
	}
}

// decide's and verify's reasoning is kept in the trace, the others' isn't.
func TestReasoningKeptForDecideAndVerify(t *testing.T) {
	h := newHarness(t, happy, nil)
	r := h.ask(testQuestion)
	for step, want := range map[string]bool{StepUnderstand: false, StepDecide: true, StepDraft: false, StepVerify: true} {
		m := h.spans(r, KindModel, step)[0]
		if got := m.Attrs["reasoning"] == "Checking the passages."; got != want {
			t.Errorf("%s span keeps reasoning: %v, want %v", step, got, want)
		}
	}
}

// A batch that hits a daily limit stops: nothing more is sent, and the
// requests the limit cut short are not recorded, so -resume sends them again.
// Requests already queued when the limit hits fail fast on the blocked
// model and are not recorded either.
func TestBatchStopsAtTheDailyLimit(t *testing.T) {
	daily := func(c fakeCall) fakeReply {
		if c.Step == StepDecide && strings.Contains(c.User, "DAILY") {
			return fakeReply{Status: 429, Body: dailyTPDBody, Header: map[string]string{"retry-after": "600"}}
		}
		return happy(c)
	}
	h := newHarness(t, daily, func(c *Config) { c.MaxConcurrent = 1 })
	other := h.p.ForSetting(Setting{Name: "s256-ts-k5", Size: 256, Fields: "title_section", K: 5}, h.retr)
	var jobs []Job
	for i, q := range []string{testQuestion, testQuestion, testQuestion + " DAILY", testQuestion, testQuestion, testQuestion} {
		p := h.p
		if i%2 == 1 {
			p = other
		}
		jobs = append(jobs, Job{Question: Question{ID: fmt.Sprintf("Q%02d", i+1), Text: q}, Pipeline: p, Scenario: "eval-steady"})
	}
	results, rep, err := (&Batch{Out: h.out, Interval: 250 * time.Millisecond, StopOnDaily: true}).RunJobs(context.Background(), jobs)
	if err != nil {
		t.Fatal(err)
	}
	// Q01 and Q02 finish before the limit; Q03 hits it; Q04 may already be
	// sent if Q03 was slow; Q05 and Q06 (500 ms or more later) are never sent.
	if rep.Recorded != 2 || rep.Unrecorded < 1 || rep.NotSent < 2 || rep.Sent+rep.NotSent != 6 || !strings.Contains(rep.StoppedBy, "daily_limit") {
		t.Fatalf("report %+v", rep)
	}
	for _, r := range results {
		if r != nil && r.QuestionID >= "Q03" && !r.DailyLimited {
			t.Fatalf("%s ran after the limit and was not marked: %s", r.QuestionID, r.Status)
		}
	}
	rows := readResults(t, h.dir)
	if len(rows) != 3 || rows[1][12] != "Q01" || rows[2][12] != "Q02" || rows[1][10] == rows[2][10] {
		t.Fatalf("recorded rows %v: want Q01 and Q02, under two settings", rows[1:])
	}
}

// The 5 ms limit on untracked time, checked on the median of repeated single
// requests on each path. Work that no span covers adds its time to every
// request; a runtime or OS pause lands in one request at random (with this
// package running alone, about one request in a hundred showed an 8 ms gap
// between the check and the next limiter span, code that takes microseconds).
// One sample can't tell the two apart; the median of several can.
func TestUntrackedTimeIsSmall(t *testing.T) {
	paths := map[string]func(fakeCall) fakeReply{
		"answer":  happy,
		"redraft": with(happy, StepDraft, 0, fakeReply{Content: "The schedule uses warmup_steps = 4096 [1706.03762v7#0025]."}),
		"refuse":  with(happy, StepDecide, 0, fakeReply{Content: decideRefuse}),
		"413":     with(happy, StepDraft, 0, fakeReply{Status: 413, Body: tooLargeBody}),
	}
	for name, reply := range paths {
		h := newHarness(t, reply, nil)
		var u []float64
		for range 7 {
			u = append(u, h.ask(testQuestion).UntrackedMS)
		}
		slices.Sort(u)
		t.Logf("%s: untracked ms %v", name, u)
		if med := u[len(u)/2]; med >= 5 {
			t.Errorf("%s: median untracked %.3f ms over %d requests (limit 5 ms)", name, med, len(u))
		}
	}
}

// A request that starts after its scheduled arrival records the lag as a
// send_lag span, and its deadline still counts from the scheduled arrival.
func TestSendLagIsRecorded(t *testing.T) {
	h := newHarness(t, happy, nil)
	reqSeq++
	arrival := time.Now().Add(-1500 * time.Millisecond)
	r := h.p.Run(context.Background(), fmt.Sprintf("eval-test-%03d", reqSeq), "eval-test", Question{ID: "Q01", Text: testQuestion}, arrival)
	if err := h.out.Write(r); err != nil {
		t.Fatal(err)
	}
	lag := h.spans(r, KindQueue, "send_lag")
	if len(lag) != 1 || lag[0].StartMS != 0 || r.SendLagMS < 1500 || r.SendLagMS > 1600 || lag[0].DurMS != r.SendLagMS {
		t.Fatalf("send lag %.1f ms, spans %+v", r.SendLagMS, lag)
	}
	if r.Status != StatusOK || r.TotalMS < 1500 {
		t.Fatalf("status %s total %.0f ms", r.Status, r.TotalMS)
	}
	// An on-time request is never flagged by the run summary's 1 s warning.
	// (One sample can still catch a scheduler pause: 14.5 ms seen under load.)
	if r := h.ask(testQuestion); r.SendLagMS >= 1000 {
		t.Fatalf("on-time request lagged %.3f ms", r.SendLagMS)
	}
}

// The stand-in gets a replay key on every call; Groq never does.
func TestReplayKeyGoesOnlyToTheStandin(t *testing.T) {
	h := newHarness(t, with(happy, StepDecide, 1, fakeReply{Status: 429, Body: rpmBody, Header: map[string]string{"retry-after": "0.05"}}), nil)
	r := h.ask(testQuestion)
	idx := requestIndex(r.RequestID) // "eval-test-007" -> "007"
	h.llm.mu.Lock()
	keys := map[string]string{}
	for _, c := range h.llm.calls {
		keys[c.Step+"/"+fmt.Sprint(c.StepN)] = c.ReplayKey
	}
	h.llm.mu.Unlock()
	for call, want := range map[string]string{
		"understand/1": ReplayKey("Q01", "s512-ts-k5", StepUnderstand, 0, 1),
		"decide/1":     ReplayKey("Q01", "s512-ts-k5", StepDecide, 0, 1),
		"decide/2":     ReplayKey("Q01", "s512-ts-k5", StepDecide, 0, 2), // the retry after the 429
		"draft/1":      ReplayKey("Q01", "s512-ts-k5", StepDraft, 1, 1),
		"verify/1":     ReplayKey("Q01", "s512-ts-k5", StepVerify, 1, 1),
	} {
		if want = WithRequest(want, idx); keys[call] != want {
			t.Errorf("%s: replay key %q, want %q", call, keys[call], want)
		}
	}

	// The same pipeline told its base URL is Groq's sends no key. (Its client
	// still points at the fake server, so nothing leaves the machine.)
	h2 := newHarness(t, happy, nil)
	h2.cfg.BaseURL = "https://api.groq.com/openai/v1"
	p := NewPipeline(h2.cfg, h2.p.setting, h2.p.client, h2.retr)
	if p.source != "real" {
		t.Fatalf("source %q", p.source)
	}
	p.Run(context.Background(), "real-001", "eval-test", Question{ID: "Q01", Text: testQuestion}, time.Now())
	h2.llm.mu.Lock()
	defer h2.llm.mu.Unlock()
	for _, c := range h2.llm.calls {
		if c.ReplayKey != "" {
			t.Fatalf("a real-source call sent %q", c.ReplayKey)
		}
	}
	if len(h2.llm.calls) == 0 {
		t.Fatal("no calls")
	}
}

func TestRefusePathSkipsDraftAndVerify(t *testing.T) {
	h := newHarness(t, with(happy, StepDecide, 0, fakeReply{Content: decideRefuse}), nil)
	r := h.ask("What inference speed did the Transformer reach on one GPU?")
	if r.Status != StatusOK || r.Reply != replyNotInPapers || r.Decision != "refuse" {
		t.Fatalf("status %s decision %s reply %q", r.Status, r.Decision, r.Reply)
	}
	if h.llm.count(StepDraft)+h.llm.count(StepVerify) != 0 {
		t.Fatal("a refused question was drafted or verified")
	}
	if rows := readResults(t, h.dir); r.DraftFirstTokenMS != nil || rows[1][13] != "" {
		t.Fatalf("no draft, but draft_first_token_ms is %q", rows[1][13])
	}
}

// With verify_context retrieved, verify sees every retrieved passage, not
// only the cited ones: a draft citing only the passage with the wrong value
// (Q16's 41.0 in 6.1) must be checked against the one that disagrees (41.8).
func TestVerifyContext(t *testing.T) {
	for mode, wantOther := range map[string]bool{"retrieved": true, "cited": false} {
		h := newHarness(t, happy, func(c *Config) { c.VerifyContext = mode })
		if r := h.ask(testQuestion); r.Status != StatusOK {
			t.Fatalf("%s: status %s", mode, r.Status)
		}
		// goodDraft cites only #0025; #0001 was retrieved but not cited.
		if got := strings.Contains(h.llm.lastUser(StepVerify), "[1706.03762v7#0001]"); got != wantOther {
			t.Errorf("verify_context %s: verify saw the uncited passage = %v", mode, got)
		}
	}
}

func TestNumberNotInPassageGetsOneRedraft(t *testing.T) {
	bad := "The schedule uses warmup_steps = 4096 [1706.03762v7#0025]."
	h := newHarness(t, with(happy, StepDraft, 1, fakeReply{Content: bad}), nil)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Reply != goodDraft || r.Rounds != 2 {
		t.Fatalf("status %s rounds %d reply %q", r.Status, r.Rounds, r.Reply)
	}
	if h.llm.count(StepDraft) != 2 || h.llm.count(StepVerify) != 1 {
		t.Fatalf("draft %d verify %d: the failed draft must not reach verify", h.llm.count(StepDraft), h.llm.count(StepVerify))
	}
	redraft := h.llm.lastUser(StepDraft)
	if !strings.Contains(redraft, "4096") || !strings.Contains(redraft, "Previous draft") {
		t.Fatalf("the redraft prompt doesn't carry the failed check:\n%s", redraft)
	}
	check := h.spans(r, KindLocal, "check")
	if len(check) != 2 || check[0].Attrs["passed"] != false || check[1].Attrs["passed"] != true {
		t.Fatalf("check spans %+v", check)
	}
}

func TestLoopStopsAfterTwoRoundsWithARefusal(t *testing.T) {
	unretrieved := "The schedule uses warmup_steps = 4000 [1706.03762v7#0999]."
	h := newHarness(t, with(happy, StepDraft, 0, fakeReply{Content: unretrieved}), nil)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Reply != replyCannotVerify || r.Rounds != 2 {
		t.Fatalf("status %s rounds %d reply %q", r.Status, r.Rounds, r.Reply)
	}
	if h.llm.count(StepDraft) != 2 || h.llm.count(StepVerify) != 0 {
		t.Fatalf("draft %d verify %d", h.llm.count(StepDraft), h.llm.count(StepVerify))
	}
	if strings.Contains(r.Reply, "0999") {
		t.Fatal("the rejected draft reached the person")
	}
}

func TestVerifyFailureRedrafts(t *testing.T) {
	h := newHarness(t, with(happy, StepVerify, 1, fakeReply{Content: `{"verdict": "fail", "problems": ["the draft names the wrong schedule"]}`}), nil)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Reply != goodDraft || r.Rounds != 2 || h.llm.count(StepVerify) != 2 {
		t.Fatalf("status %s rounds %d verify calls %d", r.Status, r.Rounds, h.llm.count(StepVerify))
	}
	if !strings.Contains(h.llm.lastUser(StepDraft), "the draft names the wrong schedule") {
		t.Fatal("verify's problem was not passed to the redraft")
	}
}

func TestRateLimitWaitsRetryAfterThenRetries(t *testing.T) {
	h := newHarness(t, with(happy, StepDecide, 1, fakeReply{Status: 429, Body: rpmBody, Header: map[string]string{"retry-after": "0.15"}}), nil)
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Retries != 1 || h.llm.count(StepDecide) != 2 {
		t.Fatalf("status %s retries %d decide calls %d (%s)", r.Status, r.Retries, h.llm.count(StepDecide), r.Error)
	}
	b := h.spans(r, KindBackoff, StepDecide)
	if len(b) != 1 || b[0].DurMS < 140 || b[0].Attrs["after"] != classRateLimited {
		t.Fatalf("backoff spans %+v", b)
	}
	// RPM is in no header; the limiter learned it from the 429 body.
	if s := h.p.Limiter().Snapshot("openai/gpt-oss-120b"); s.RPM != 30 {
		t.Fatalf("limiter RPM %d, want 30 from the 429 body", s.RPM)
	}
}

func Test413IsFinalWhateverRetryAfterSays(t *testing.T) {
	h := newHarness(t, with(happy, StepDraft, 0, fakeReply{Status: 413, Body: tooLargeBody, Header: map[string]string{"retry-after": "12"}}), nil)
	start := time.Now()
	r := h.ask(testQuestion)
	if r.Status != StatusError || r.Retries != 0 || h.llm.count(StepDraft) != 1 {
		t.Fatalf("status %s retries %d draft calls %d", r.Status, r.Retries, h.llm.count(StepDraft))
	}
	if len(h.spans(r, KindBackoff, "")) != 0 || time.Since(start) > 3*time.Second {
		t.Fatal("waited after a 413")
	}
	if s := h.p.Limiter().Snapshot("openai/gpt-oss-120b"); s.BlockedFor > 0 {
		t.Fatalf("a 413 blocked the model for %v", s.BlockedFor)
	}
	if !strings.Contains(r.Error, "too_large") || strings.Contains(r.Error, "org_01abc") {
		t.Fatalf("error %q", r.Error)
	}
}

func TestFirstTokenTimeoutIsRetried(t *testing.T) {
	h := newHarness(t, with(happy, StepDecide, 1, fakeReply{Content: decideAnswer, FirstDelay: 600 * time.Millisecond}),
		func(c *Config) { c.Timeouts.FirstTokenMS = 150 })
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Retries != 1 || h.llm.count(StepDecide) != 2 {
		t.Fatalf("status %s retries %d decide calls %d (%s)", r.Status, r.Retries, h.llm.count(StepDecide), r.Error)
	}
	m := h.spans(r, KindModel, StepDecide)
	if m[0].Attrs["timed_out"] != "first_token" || m[0].DurMS > 400 {
		t.Fatalf("first decide span %+v", m[0])
	}
}

func TestStallTimeoutIsFinal(t *testing.T) {
	h := newHarness(t, with(happy, StepDraft, 0, fakeReply{Content: goodDraft, StallAfter: 2, Stall: 800 * time.Millisecond}),
		func(c *Config) { c.Timeouts.StallMS = 150 })
	r := h.ask(testQuestion)
	if r.Status != StatusTimeout || r.Reply != replyTimeout || h.llm.count(StepDraft) != 1 || r.Retries != 0 {
		t.Fatalf("status %s draft calls %d retries %d reply %q", r.Status, h.llm.count(StepDraft), r.Retries, r.Reply)
	}
	if m := h.spans(r, KindModel, StepDraft); m[0].Attrs["timed_out"] != "stall" {
		t.Fatalf("draft span %+v", m[0].Attrs)
	}
}

func TestDailyLimitFailsFastAfterwards(t *testing.T) {
	h := newHarness(t, with(happy, StepVerify, 0, fakeReply{Status: 429, Body: dailyTPDBody, Header: map[string]string{"retry-after": "600"}}), nil)
	r := h.ask(testQuestion)
	if r.Status != StatusRateLimited || !strings.Contains(r.Reply, "today's model budget") || r.Retries != 0 {
		t.Fatalf("status %s retries %d reply %q", r.Status, r.Retries, r.Reply)
	}
	before := h.llm.count("")
	r2 := h.ask(testQuestion)
	if r2.Status != StatusRateLimited || h.llm.count("") != before || r2.TotalMS > 100 {
		t.Fatalf("second request: status %s, %d calls made, %.1f ms; it should fail fast with no calls",
			r2.Status, h.llm.count("")-before, r2.TotalMS)
	}
}

func TestQueueWaitCountsAgainstTheDeadline(t *testing.T) {
	h := newHarness(t, happy, func(c *Config) { c.MaxConcurrent, c.DeadlineMS = 1, 200 })
	h.p.sem <- struct{}{} // a request already holds the only worker slot
	r := h.ask(testQuestion)
	<-h.p.sem
	q := h.spans(r, KindQueue, "admit")
	if r.Status != StatusTimeout || len(q) != 1 || q[0].Attrs["gave_up"] != true || q[0].DurMS < 190 || h.llm.count("") != 0 {
		t.Fatalf("status %s queue %+v calls %d", r.Status, q, h.llm.count(""))
	}
}

func TestLimiterPacesFromHeaders(t *testing.T) {
	h := newHarness(t, happy, nil)
	// 60,000 tokens a minute is 1,000 a second, and every response says none are left.
	h.llm.headers = map[string]string{"x-ratelimit-limit-tokens": "60000", "x-ratelimit-remaining-tokens": "0"}
	r := h.ask(testQuestion)
	if r.Status != StatusOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	// decide is 120b's first call, so nothing is known yet; draft is its
	// second, after a response said the budget was empty.
	if first := h.spans(r, KindLimiter, StepDecide)[0]; first.DurMS > 5 {
		t.Fatalf("120b's first call was paced before any header arrived: %+v", first)
	}
	l := h.spans(r, KindLimiter, StepDraft)
	if len(l) != 1 || l[0].Attrs["reason"] != "tpm" || l[0].DurMS < 100 {
		t.Fatalf("draft limiter span %+v", l)
	}
}

func TestLimiterRefusesAWaitPastTheDeadline(t *testing.T) {
	h := newHarness(t, happy, func(c *Config) { c.DeadlineMS = 2000 })
	h.llm.headers = map[string]string{"x-ratelimit-limit-tokens": "600", "x-ratelimit-remaining-tokens": "0"} // 10 tokens a second
	r := h.ask(testQuestion)
	if r.Status != StatusRateLimited || !strings.Contains(r.Reply, "usage limit") || r.TotalMS > 1500 {
		t.Fatalf("status %s after %.0f ms: %q", r.Status, r.TotalMS, r.Reply)
	}
}

func TestCacheMeansARerunSpendsNothing(t *testing.T) {
	h := newHarness(t, happy, func(c *Config) { c.Cache.Mode = "readwrite" })
	r1 := h.ask(testQuestion)
	calls := h.llm.count("")
	r2 := h.ask(testQuestion)
	if r1.Status != StatusOK || r2.Status != StatusOK || r2.Reply != r1.Reply {
		t.Fatalf("statuses %s/%s", r1.Status, r2.Status)
	}
	if h.llm.count("") != calls || r2.CacheHits != 4 || r2.Calls != 0 {
		t.Fatalf("rerun made %d calls, %d cache hits", h.llm.count("")-calls, r2.CacheHits)
	}
	if r1.DraftFirstTokenMS == nil || r2.DraftFirstTokenMS != nil {
		t.Fatalf("draft first token %v then %v: a cached draft has no real timing", r1.DraftFirstTokenMS, r2.DraftFirstTokenMS)
	}
	if r2.TokensIn != r1.TokensIn || r2.TokensOut != r1.TokensOut {
		t.Fatalf("cached tokens %d/%d, first run %d/%d", r2.TokensIn, r2.TokensOut, r1.TokensIn, r1.TokensOut)
	}
	if _, err := os.Stat(filepath.Join(h.cfg.Cache.Dir, "stand-in")); err != nil {
		t.Fatalf("stand-in responses are not kept apart from real ones: %v", err)
	}
}

func TestErrorsAreNotCached(t *testing.T) {
	h := newHarness(t, with(happy, StepDraft, 1, fakeReply{Status: 413, Body: tooLargeBody}), func(c *Config) { c.Cache.Mode = "readwrite" })
	if r := h.ask(testQuestion); r.Status != StatusError {
		t.Fatalf("status %s", r.Status)
	}
	if r := h.ask(testQuestion); r.Status != StatusOK || h.llm.count(StepDraft) != 2 {
		t.Fatalf("second run: status %s, draft calls %d; the 413 must not be served from the cache", r.Status, h.llm.count(StepDraft))
	}
}

func TestToolTimeoutIsRetriedOnce(t *testing.T) {
	h := newHarness(t, happy, func(c *Config) { c.Retrieval.TimeoutMS = 100 })
	h.retr.delay = 400 * time.Millisecond
	r := h.ask(testQuestion)
	tools := h.spans(r, KindTool, "retrieve")
	if r.Status != StatusTimeout || r.Reply != replyToolDown || r.Retries != 1 || len(tools) != 2 {
		t.Fatalf("status %s retries %d tool spans %d reply %q", r.Status, r.Retries, len(tools), r.Reply)
	}
	for _, s := range tools {
		if s.DurMS > 300 {
			t.Fatalf("a tool run outlived its timeout: %.0f ms", s.DurMS)
		}
	}
	if h.llm.count(StepDecide) != 0 {
		t.Fatal("decided without passages")
	}
}

func TestUnderstandFailureIsNotFatal(t *testing.T) {
	h := newHarness(t, with(happy, StepUnderstand, 0, fakeReply{Status: 500, Body: `{"error":{"message":"internal"}}`}),
		func(c *Config) { c.MaxAttempts = 1 })
	r := h.ask(testQuestion)
	if r.Status != StatusOK || r.Reply != goodDraft || len(r.Notes) == 0 {
		t.Fatalf("status %s notes %v", r.Status, r.Notes)
	}
}

// TestSpansAddUpToTotal runs a mixed open-loop batch with queueing, retries,
// a timeout and a refusal; the harness then checks that every request's
// spans add up to its total_ms within 5 ms.
func TestSpansAddUpToTotal(t *testing.T) {
	reply := func(c fakeCall) fakeReply {
		switch {
		case strings.Contains(c.User, "RETRY") && c.Step == StepDecide && c.StepN <= 2:
			return fakeReply{Status: 429, Body: rpmBody, Header: map[string]string{"retry-after": "0.05"}}
		case strings.Contains(c.User, "REFUSE") && c.Step == StepDecide:
			return fakeReply{Content: decideRefuse}
		case strings.Contains(c.User, "STALL") && c.Step == StepDraft:
			return fakeReply{Content: goodDraft, StallAfter: 1, Stall: 500 * time.Millisecond}
		}
		r := happy(c)
		r.FirstDelay = 20 * time.Millisecond
		return r
	}
	h := newHarness(t, reply, func(c *Config) { c.MaxConcurrent, c.Timeouts.StallMS = 2, 150 })
	h.retr.delay = 30 * time.Millisecond
	qs := []Question{{"Q01", testQuestion}, {"Q02", testQuestion + " RETRY"}, {"Q03", "REFUSE this"}, {"Q04", testQuestion + " STALL"},
		{"Q05", testQuestion}, {"Q06", testQuestion}}
	results, err := (&Batch{Pipeline: h.p, Out: h.out, Scenario: "eval-mixed", Interval: 10 * time.Millisecond}).Run(context.Background(), qs)
	if err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, r := range results {
		statuses[r.QuestionID] = r.Status
		sum := 0.0
		for _, s := range r.Spans {
			sum += s.DurMS
		}
		// Contiguous spans add up to the total by construction; whatever no
		// step accounts for is in untracked spans, reported by the harness.
		if math.Abs(sum-r.TotalMS) > 0.001*float64(len(r.Spans))+0.001 {
			t.Errorf("%s: spans %.3f ms, total %.3f ms", r.RequestID, sum, r.TotalMS)
		}
	}
	if statuses["Q02"] != StatusOK || statuses["Q03"] != StatusOK || statuses["Q04"] != StatusTimeout {
		t.Fatalf("statuses %v", statuses)
	}
	queued := false
	for _, r := range results {
		if q := h.spans(r, KindQueue, "admit"); q[0].DurMS > 5 {
			queued = true
		}
	}
	if !queued {
		t.Fatal("with 2 workers and 6 arrivals 10 ms apart, someone should have queued")
	}
}
