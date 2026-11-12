package main

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"the-relay/internal/relay"
)

const oldHeader = "request_id,scenario,source,start_time,first_token_ms,total_ms,status,retries,tokens_in,tokens_out,retrieval_setting,answer_grade,question_id,draft_first_token_ms\n"

const traces = `{"request_id":"r-001","kind":"model","step":"understand","attrs":{"model":"openai/gpt-oss-20b","prompt_tokens":300,"completion_tokens":40}}
{"request_id":"r-001","kind":"model","step":"decide","attrs":{"model":"openai/gpt-oss-120b","prompt_tokens":2000,"completion_tokens":150}}
{"request_id":"r-001","kind":"model","step":"draft","attrs":{"model":"openai/gpt-oss-120b","prompt_tokens":0,"status":429}}
{"request_id":"r-001","kind":"limiter","step":"decide","attrs":{"model":"openai/gpt-oss-120b","need_tokens":9999}}
{"request_id":"r-002","kind":"model","step":"understand","attrs":{"model":"openai/gpt-oss-20b","status":503}}
`

func write(t *testing.T, dir, results string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "results.csv"), []byte(oldHeader+results), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traces.jsonl"), []byte(traces), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An old results.csv gets the current header and the token split from its
// traces; the other columns stay as they were.
func TestBackfill(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "r-001,s,stand-in,2026-11-12T10:00:00.000Z,1.0,1.0,rate_limited,0,2300,190,s512-ts-k5,not_graded,Q01,\n"+
		"r-002,s,stand-in,2026-11-12T10:00:01.000Z,2.0,2.0,error,0,0,0,s512-ts-k5,not_graded,Q02,\n")
	n, err := backfill(dir)
	if err != nil || n != 2 {
		t.Fatalf("filled %d, err %v", n, err)
	}
	f, _ := os.Open(filepath.Join(dir, "results.csv"))
	rows, _ := csv.NewReader(f).ReadAll()
	f.Close()
	if !slices.Equal(rows[0], relay.ResultsHeader) {
		t.Fatalf("header %v", rows[0])
	}
	got := strings.Join(rows[1][len(rows[1])-4:], ",")
	if got != "2000,150,300,40" || strings.Join(rows[2][len(rows[2])-4:], ",") != "0,0,0,0" {
		t.Fatalf("split %s / %v", got, rows[2])
	}
	if rows[1][0] != "r-001" || rows[1][6] != "rate_limited" || rows[1][8] != "2300" || rows[1][14] != "false" {
		t.Fatalf("other columns changed: %v", rows[1])
	}
	// Run again: rows already split are checked, not changed.
	if n, err := backfill(dir); err != nil || n != 0 {
		t.Fatalf("second pass: %d, %v", n, err)
	}
}

// A row whose traces don't add up to its tokens fails the run and writes nothing.
func TestBackfillRefusesAMismatch(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "r-001,s,stand-in,2026-11-12T10:00:00.000Z,1.0,1.0,ok,0,2301,190,s512-ts-k5,not_graded,Q01,\n")
	if _, err := backfill(dir); err == nil || !strings.Contains(err.Error(), "r-001") {
		t.Fatalf("err %v", err)
	}
	f, _ := os.Open(filepath.Join(dir, "results.csv"))
	rows, _ := csv.NewReader(f).ReadAll()
	f.Close()
	if rows[1][len(rows[1])-1] != "" {
		t.Fatalf("a mismatched run was written: %v", rows[1])
	}
}
