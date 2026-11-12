package loadtest

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"the-relay/internal/relay"
)

type fixedRetriever []relay.Chunk

func (f fixedRetriever) Retrieve(context.Context, string) ([]relay.Chunk, error) { return f, nil }

// The need on the decide model is fitBudget's booking rebuilt from the
// question, parts and chunks: each prompt estimate at its step's measured
// ratio, plus the step's mean completion. The other model's need sums its
// recorded calls booked the same way. p90 is nearest-rank.
func TestMeasureDailyNeed(t *testing.T) {
	dir := t.TempDir()
	chunks := fixedRetriever{{ID: "p#1", PaperID: "p", PaperTitle: "Paper", Page: 1, PageEnd: 1, Section: "1", Type: "body", Text: strings.Repeat("word ", 400)}}
	dec, draft := relay.BookingPromptEstimates("Q?", []string{"part"}, chunks)
	traces := `{"request_id":"e-1","kind":"model","step":"understand","attempt":1,"attrs":{"model":"small","status":200,"prompt_tokens":120,"prompt_tokens_est":100,"completion_tokens":50}}
{"request_id":"e-1","kind":"model","step":"decide","attempt":1,"attrs":{"model":"big","status":200,"prompt_tokens":` + strconv.Itoa(dec) + `,"prompt_tokens_est":` + strconv.Itoa(dec) + `,"completion_tokens":100}}
{"request_id":"e-1","kind":"model","step":"draft","round":1,"attempt":1,"attrs":{"model":"big","status":200,"prompt_tokens":600,"prompt_tokens_est":500,"completion_tokens":40}}
{"request_id":"e-1","kind":"model","step":"verify","round":1,"attempt":1,"attrs":{"model":"small","status":200,"prompt_tokens":900,"prompt_tokens_est":900,"completion_tokens":30}}
{"request_id":"e-1","kind":"request","step":"request","attrs":{"source":"real","setting":"s512-ts-k5","scenario":"eval-steady"}}
{"request_id":"e-2","kind":"request","step":"request","attrs":{"source":"real","setting":"s512-ts-k5","scenario":"eval-steady"}}
{"request_id":"x-1","kind":"model","step":"decide","attempt":1,"attrs":{"model":"big","status":200,"prompt_tokens":9000,"prompt_tokens_est":10,"completion_tokens":900}}
{"request_id":"x-1","kind":"request","step":"request","attrs":{"source":"stand-in","setting":"s512-ts-k5","scenario":"eval-steady"}}
`
	answers := `{"request_id":"e-1","question":"Q?","parts":["part"],"retrieved":["p#1"]}
{"request_id":"e-2","question":"Q2?","parts":[],"retrieved":[]}
`
	tp, ap := filepath.Join(dir, "traces.jsonl"), filepath.Join(dir, "answers.jsonl")
	if err := os.WriteFile(tp, []byte(traces), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ap, []byte(answers), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := MeasureDailyNeed(context.Background(), tp, ap, "s512-ts-k5", relay.Models{Decide: "big", Draft: "big", Understand: "small", Verify: "small"}, chunks)
	if err != nil {
		t.Fatal(err)
	}
	// e-2 never reached decide; the stand-in row isn't real.
	if d.Requests != 1 || d.SameRetrieval != 1 || d.SameDecidePrompt != 1 {
		t.Fatalf("%+v", d)
	}
	wantBig := int(math.Ceil(1.0*float64(dec)+100)) + int(math.Ceil(1.2*float64(draft)+40))
	wantSmall := int(math.Ceil(1.2*100+50)) + int(math.Ceil(1.0*900+30))
	if d.P90["big"] != wantBig || d.P90["small"] != wantSmall {
		t.Fatalf("p90 big %d (want %d), small %d (want %d)", d.P90["big"], wantBig, d.P90["small"], wantSmall)
	}
}

// config/relay.json's daily_need must be what the real eval runs give:
// measured again here from data/runs with the real retrieval tool.
func TestDailyNeedMatchesTheConfig(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("no python")
	}
	cfg, err := relay.LoadConfig(filepath.Join(root, "config", "relay.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.DailyNeed) == 0 {
		t.Fatal("config has no daily_need")
	}
	settings := cfg.DailyNeed[cfg.Models.Decide]
	for name := range settings {
		s, err := relay.ParseSetting(name, filepath.Join(root, cfg.Retrieval.IndexRoot))
		if err != nil {
			t.Fatal(err)
		}
		s.IndexDir, _ = filepath.Rel(root, s.IndexDir)
		retr := &relay.ToolRetriever{Command: cfg.Retrieval.Command, Setting: s, Dir: root}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		d, err := MeasureDailyNeed(ctx, filepath.Join(root, "data", "runs", "traces.jsonl"), filepath.Join(root, "data", "runs", "answers.jsonl"), name, cfg.Models, retr)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		for m, perSetting := range cfg.DailyNeed {
			if perSetting[name] != d.P90[m] {
				t.Errorf("%s %s: config daily_need %d, measured %d", name, m, perSetting[name], d.P90[m])
			}
		}
	}
}
