// Command backfill fills results.csv's per-model token columns
// (tokens_in_120b, tokens_out_120b, tokens_in_20b, tokens_out_20b) for runs
// written before the pipeline recorded them, from each run's own
// traces.jsonl: every model span's prompt and completion tokens, by model.
// It makes no API calls.
//
//	go run ./cmd/backfill data/runs data/runs/load/steady ...
//
// A row's split must sum to its tokens_in and tokens_out, or nothing in that
// run is written. Rows that already have the split are checked, not changed.
// The other columns are left byte for byte as they were.
package main

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"the-relay/internal/relay"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: backfill <run dir>...")
		os.Exit(2)
	}
	failed := false
	for _, dir := range os.Args[1:] {
		n, err := backfill(dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", dir, err)
			failed = true
			continue
		}
		fmt.Printf("%s: %d rows filled\n", dir, n)
	}
	if failed {
		os.Exit(1)
	}
}

func backfill(dir string) (int, error) {
	// Bring the header up to date first (blank split columns).
	out, err := relay.OpenOutputs(dir)
	if err != nil {
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	split, err := traceTokens(filepath.Join(dir, "traces.jsonl"))
	if err != nil {
		return 0, err
	}
	path := filepath.Join(dir, "results.csv")
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	rows, err := csv.NewReader(f).ReadAll()
	f.Close()
	if err != nil {
		return 0, err
	}
	if !slices.Equal(rows[0], relay.ResultsHeader) {
		return 0, fmt.Errorf("header %v", rows[0])
	}
	col := func(name string) int { return slices.Index(relay.ResultsHeader, name) }
	inCol, outCol := col("tokens_in"), col("tokens_out")
	filled := 0
	var errs []error
	for _, r := range rows[1:] {
		id := r[col("request_id")]
		tin, _ := strconv.Atoi(r[inCol])
		tout, _ := strconv.Atoi(r[outCol])
		var sin, sout int
		var cells []string
		for _, mc := range relay.ModelColumns {
			t := split[id][mc.Model]
			sin, sout = sin+t[0], sout+t[1]
			cells = append(cells, strconv.Itoa(t[0]), strconv.Itoa(t[1]))
		}
		if sin != tin || sout != tout {
			errs = append(errs, fmt.Errorf("%s: traces give %d in / %d out, results.csv %d / %d", id, sin, sout, tin, tout))
			continue
		}
		first := col("tokens_in_" + relay.ModelColumns[0].Suffix)
		if r[first] != "" {
			if !slices.Equal(r[first:first+len(cells)], cells) {
				errs = append(errs, fmt.Errorf("%s: split %v already recorded, traces give %v", id, r[first:first+len(cells)], cells))
			}
			continue
		}
		copy(r[first:], cells)
		filled++
	}
	if len(errs) > 0 {
		return 0, errors.Join(errs...)
	}
	tmp, err := os.CreateTemp(dir, "results.*.tmp")
	if err != nil {
		return 0, err
	}
	w := csv.NewWriter(tmp)
	if err := w.WriteAll(rows); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return 0, err
	}
	return filled, os.Rename(tmp.Name(), path)
}

// traceTokens sums every model span's reported tokens by request and model,
// as the pipeline's count does (cache hits included).
func traceTokens(path string) (map[string]map[string][2]int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]map[string][2]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var s struct {
			RequestID string `json:"request_id"`
			Kind      string `json:"kind"`
			Attrs     struct {
				Model            string `json:"model"`
				PromptTokens     *int   `json:"prompt_tokens"`
				CompletionTokens *int   `json:"completion_tokens"`
			} `json:"attrs"`
		}
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return nil, err
		}
		if s.Kind != relay.KindModel || s.Attrs.PromptTokens == nil {
			continue
		}
		if out[s.RequestID] == nil {
			out[s.RequestID] = map[string][2]int{}
		}
		t := out[s.RequestID][s.Attrs.Model]
		t[0] += *s.Attrs.PromptTokens
		if s.Attrs.CompletionTokens != nil {
			t[1] += *s.Attrs.CompletionTokens
		}
		out[s.RequestID][s.Attrs.Model] = t
	}
	return out, sc.Err()
}
