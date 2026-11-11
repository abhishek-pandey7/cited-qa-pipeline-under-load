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
	"strings"
	"testing"
	"time"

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
	err = run(context.Background(), &log, cfgPath, "eval/questions.csv", "Q01", "eval-x", "", "", "", "", 0, false, false)
	if err == nil || !strings.Contains(err.Error(), "-allow-real") {
		t.Fatalf("real base_url without -allow-real: %v", err)
	}
	if strings.Contains(log.String(), fakeKey) {
		t.Fatal("the key was printed")
	}

	log.Reset()
	out2 := filepath.Join(out, "elsewhere") // -out overrides out_dir
	err = run(context.Background(), &log, cfgPath, "eval/questions.csv", "Q18,Q19", "eval-smoke", "", srv.URL, out2, "", 50*time.Millisecond, false, false)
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
	if len(rows) != 3 {
		t.Fatalf("results.csv rows: %v\n%s", rows, log.String())
	}
	for _, row := range rows[1:] {
		if row[2] != "stand-in" || row[6] != "ok" || row[10] != "s512-ts-k5" || row[8] == "0" || row[9] != "160" || row[13] == "" {
			t.Errorf("row %v\n%s", row, log.String())
		}
	}
	if !strings.Contains(log.String(), "Q18") || !strings.Contains(log.String(), "2410.00037v1#") {
		t.Errorf("Q18 should cite a Moshi chunk:\n%s", log.String())
	}
	if testing.Verbose() {
		tr, _ := os.ReadFile(filepath.Join(out2, "traces.jsonl"))
		t.Logf("%s\nfirst request's trace:\n%s", log.String(), strings.SplitAfterN(string(tr), "\"kind\":\"request\"", 2)[0])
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
