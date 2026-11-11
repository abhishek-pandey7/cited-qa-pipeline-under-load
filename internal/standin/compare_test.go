package standin

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Compare puts real and stand-in numbers side by side, counts replay
// misses, and restricts the "fully replayed" view to requests with none.
func TestCompareReport(t *testing.T) {
	dir := t.TempDir()
	span := func(req, step, replay string, fc, end float64) string {
		h := ""
		if replay != "" {
			h = `,"headers":{"x-standin-replay":"` + replay + `"}`
		}
		return `{"request_id":"` + req + `","kind":"model","step":"` + step + `","attrs":{"status":200,"first_content_ms":` +
			ftoa(fc) + `,"end_ms":` + ftoa(end) + h + `}}` + "\n"
	}
	reqLine := func(req, q, setting string) string {
		return `{"request_id":"` + req + `","kind":"request","step":"request","attrs":{"scenario":"eval-steady","question_id":"` + q + `","setting":"` + setting + `"}}` + "\n"
	}
	realTr := span("r1", "decide", "", 400, 500) + reqLine("r1", "Q01", "s512-ts-k5") +
		span("r2", "decide", "", 600, 700) + reqLine("r2", "Q02", "s512-ts-k5")
	simTr := span("s1", "decide", "hit", 410, 520) + reqLine("s1", "Q01", "s512-ts-k5") +
		span("s2", "decide", "miss", 50, 60) + reqLine("s2", "Q02", "s512-ts-k5")
	header := "request_id,scenario,source,start_time,first_token_ms,total_ms,status,retries,tokens_in,tokens_out,retrieval_setting,answer_grade,question_id,draft_first_token_ms\n"
	row := func(id, q string, ms string) string {
		return id + ",eval-steady,x,t," + ms + "," + ms + ",ok,0,1,1,s512-ts-k5,correct," + q + ",\n"
	}
	p := ComparePaths{
		RealTraces: writeFile(t, dir, "real.jsonl", realTr), StandinTraces: writeFile(t, dir, "sim.jsonl", simTr),
		RealResults:    writeFile(t, dir, "real.csv", header+row("r1", "Q01", "1000")+row("r2", "Q02", "3000")),
		StandinResults: writeFile(t, dir, "sim.csv", header+row("s1", "Q01", "1100")+row("s2", "Q02", "200")),
		RealExcluded:   filepath.Join(dir, "none.csv"), Scenario: "eval-steady",
	}
	var b strings.Builder
	if err := Compare(&b, p); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"Stand-in replay: 1 calls hit a recording, 1 missed; 1 requests replayed with no miss.",
		"| decide | 1 / 1 | 400 / 400 / 400 | 410 / 410 / 410 | 500 / 500 / 500 | 520 / 520 / 520 |", // only Q01 replayed fully, so only Q01 on both sides
		"| all | 2 / 2 | 1000 / 3000 / 3000 | 200 / 1100 / 1100 |",
		"| fully replayed (same calls as real) | 1 / 1 | 1000 / 1000 / 1000 | 1100 / 1100 / 1100 |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
