package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"the-relay/internal/awake"
	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

const fakeKey = "gsk_cmd_test_key_0123456789"

var idRe = regexp.MustCompile(`\[(\d{4}\.\d{4,5}v\d+#\d+)\]`)

// echoLLM answers every step plausibly from the prompt it gets: decide cites
// the first passage, the draft cites it without numbers, verify passes.
func echoLLM(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+fakeKey {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	var body struct {
		Messages []groq.Message `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sys, user := body.Messages[0].Content, body.Messages[len(body.Messages)-1].Content
	prompt := (len(sys) + len(user)) * 77 / 400 // the probe's ratio: real tokens are about 0.77 x chars/4
	first := ""
	if m := idRe.FindStringSubmatch(user); m != nil {
		first = m[1]
	}
	var content string
	switch {
	case strings.HasPrefix(sys, "You are the understand step"):
		content = `{"paper": null, "parts": ["the question"], "search_terms": []}`
	case strings.HasPrefix(sys, "You are the decide step"):
		content = fmt.Sprintf(`{"decision": "answer", "claims": [{"part": "the question", "claim": "see the passage", "chunk_ids": [%q]}]}`, first)
	case strings.HasPrefix(sys, "You are the draft step"):
		content = "The passage covers this [" + first + "]."
	default:
		content = `{"verdict": "pass", "problems": []}`
	}
	b, _ := json.Marshal(content)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("x-ratelimit-limit-tokens", "8000")
	w.Header().Set("x-ratelimit-remaining-tokens", "7900")
	fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", b)
	fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":40}}\n\n", prompt)
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestRunEndToEndWithTheRealTool(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("no python")
	}
	if _, err := os.Stat(filepath.Join(root, "data", "index", "s512-o64", "chunks.jsonl")); err != nil {
		t.Skip("no index")
	}
	srv := httptest.NewServer(http.HandlerFunc(echoLLM))
	defer srv.Close()
	// The config's paths are relative to the repo root.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })

	cfg, err := relay.LoadConfig("config/relay.json")
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	cfg.OutDir, cfg.Cache.Mode = out, "off"
	b, _ := json.Marshal(cfg)
	cfgPath := filepath.Join(out, "relay.json")
	if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(cfg.KeyEnv, fakeKey)

	// The real API is refused without -allow-real, before any call.
	var log bytes.Buffer
	base := options{config: cfgPath, questions: "eval/questions.csv", ledger: filepath.Join(out, "none"), stopOnDaily: true}
	o := base
	o.ids, o.scenario = "Q01", "eval-x"
	err = run(context.Background(), &log, o)
	if err == nil || !strings.Contains(err.Error(), "-allow-real") {
		t.Fatalf("real base_url without -allow-real: %v", err)
	}
	if strings.Contains(log.String(), fakeKey) {
		t.Fatal("the key was printed")
	}

	log.Reset()
	out2 := filepath.Join(out, "elsewhere") // -out overrides out_dir
	o = base
	o.ids, o.scenario, o.baseURL, o.out, o.cache, o.interval = "Q18,Q19", "eval-smoke", srv.URL, out2, "off", 50*time.Millisecond
	o.settings = "s512-ts-k5,s256-ts-k5"
	err = run(context.Background(), &log, o)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	f, err := os.Open(filepath.Join(out2, "results.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	// Two questions under two settings, interleaved per question. Rows are
	// written as requests finish; arrival order is the request id's sequence.
	if len(rows) != 5 {
		t.Fatalf("results.csv rows: %v\n%s", rows, log.String())
	}
	slices.SortFunc(rows[1:], func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	for i, want := range [][2]string{{"Q18", "s512-ts-k5"}, {"Q18", "s256-ts-k5"}, {"Q19", "s512-ts-k5"}, {"Q19", "s256-ts-k5"}} {
		row := rows[i+1]
		if row[12] != want[0] || row[10] != want[1] || row[2] != "stand-in" || row[6] != "ok" || row[8] == "0" || row[9] != "160" || row[13] == "" {
			t.Errorf("row %d = %v, want %v\n%s", i+1, row, want, log.String())
		}
	}
	if !strings.Contains(log.String(), "Q18") || !strings.Contains(log.String(), "2410.00037v1#") {
		t.Errorf("Q18 should cite a Moshi chunk:\n%s", log.String())
	}
	if !strings.Contains(log.String(), "Projected use") || !strings.Contains(log.String(), "openai/gpt-oss-120b") {
		t.Errorf("no projection before the run:\n%s", log.String())
	}
	if testing.Verbose() {
		tr, _ := os.ReadFile(filepath.Join(out2, "traces.jsonl"))
		t.Logf("%s\nfirst request's trace:\n%s", log.String(), strings.SplitAfterN(string(tr), "\"kind\":\"request\"", 2)[0])
	}

	// -resume sends nothing when every triple is already recorded.
	log.Reset()
	o.resume = true
	if err := run(context.Background(), &log, o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "4 of 4 requests already in results.csv; 0 to send") {
		t.Errorf("resume:\n%s", log.String())
	}
}

func TestLateSendsAreFlagged(t *testing.T) {
	rs := []*relay.Result{{RequestID: "a", SendLagMS: 0.3}, nil, {RequestID: "b", SendLagMS: 6633}, {RequestID: "c", SendLagMS: 1000}}
	late := lateSends(rs, time.Second)
	if len(late) != 1 || late[0].RequestID != "b" {
		t.Fatalf("late %v", late)
	}
}

func TestKeepAwake(t *testing.T) {
	release, err := awake.KeepAwake()
	if err != nil {
		t.Fatal(err)
	}
	release()
}

// use24h counts real calls inside the window from probe logs and traces,
// and skips cache hits.
func TestUse24h(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	probe := filepath.Join(dir, "probe.jsonl")
	old, recent := now.Add(-30*time.Hour), now.Add(-time.Hour)
	lines := fmt.Sprintf(`{"model":"big","send_time":%q,"status":200,"usage":{"prompt_tokens":100,"completion_tokens":10}}
{"model":"big","send_time":%q,"status":200,"usage":{"prompt_tokens":5000,"completion_tokens":50}}
`, recent.Format(time.RFC3339Nano), old.Format(time.RFC3339Nano))
	if err := os.WriteFile(probe, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	runs := filepath.Join(dir, "runs", "a")
	_ = os.MkdirAll(runs, 0o755)
	tr := fmt.Sprintf(`{"request_id":"r1","kind":"model","step":"decide","start_ms":10,"attrs":{"model":"big","prompt_tokens":200,"completion_tokens":20}}
{"request_id":"r1","kind":"model","step":"verify","start_ms":20,"attrs":{"model":"small","prompt_tokens":300,"completion_tokens":30,"cache_hit":true}}
{"request_id":"r1","kind":"request","step":"request","attrs":{"arrival":%q,"source":"real"}}
{"request_id":"s1","kind":"model","step":"decide","start_ms":10,"attrs":{"model":"big","prompt_tokens":9000,"completion_tokens":90}}
{"request_id":"s1","kind":"request","step":"request","attrs":{"arrival":%q,"source":"stand-in"}}
`, recent.Format(time.RFC3339Nano), recent.Format(time.RFC3339Nano))
	if err := os.WriteFile(filepath.Join(runs, "traces.jsonl"), []byte(tr), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := use24h([]string{probe, filepath.Join(dir, "runs"), filepath.Join(dir, "missing")}, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got["big"] == nil || *got["big"] != (usage{calls: 2, tokens: 330}) || got["small"] != nil {
		t.Fatalf("got big %+v small %+v", got["big"], got["small"])
	}
}

func TestLoadQuestionsRejectsUnknownIDs(t *testing.T) {
	if _, err := loadQuestions(filepath.Join("..", "..", "eval", "questions.csv"), "Q01,Q99"); err == nil || !strings.Contains(err.Error(), "Q99") {
		t.Fatalf("err %v", err)
	}
	qs, err := loadQuestions(filepath.Join("..", "..", "eval", "questions.csv"), "")
	if err != nil || len(qs) != 20 {
		t.Fatalf("%d questions, err %v", len(qs), err)
	}
}
