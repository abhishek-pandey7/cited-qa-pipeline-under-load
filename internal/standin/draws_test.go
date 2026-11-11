package standin

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"the-relay/internal/relay"
)

// The same call key (seed, request, step, round, attempt) gets the same
// faults and timing samples whatever the call order: in order one at a
// time, or reversed, concurrent, and mixed with calls that have no request
// index (which draw from the shared stream).
func TestCallDrawsDontDependOnOrder(t *testing.T) {
	cfg := testConfig()
	cfg.TimeScale, cfg.LimitsEnabled = 0.01, false
	cfg.Faults.ErrorRate, cfg.Faults.DropRate, cfg.Faults.DropAfterChunks = 0.3, 0.2, 1
	var keys []string
	for i := 1; i <= 15; i++ {
		for _, c := range []struct {
			step           string
			round, attempt int
		}{{"decide", 0, 1}, {"draft", 1, 1}, {"draft", 1, 2}} {
			keys = append(keys, relay.WithRequest(relay.ReplayKey("Q01", "s512-ts-k5", c.step, c.round, c.attempt), fmt.Sprintf("%03d", i)))
		}
	}
	run := func(order []string, concurrent bool) map[string]string {
		_, url := start(t, cfg, Replay{}) // a fresh server, same seed
		var mu sync.Mutex
		out := map[string]string{}
		call := func(key string) {
			req := request(big, "You are the draft step of a test.", "Question: what?")
			if key != "" {
				req.Header = map[string]string{relay.ReplayKeyHeader: key}
			}
			rec := stream(t, url, req)
			if key == "" {
				return
			}
			mu.Lock()
			out[key] = fmt.Sprintf("status %d dropped %v | %s", rec.Status, rec.TransportError != "", rec.Headers.Get("x-standin-draw"))
			mu.Unlock()
		}
		var wg sync.WaitGroup
		for _, k := range order {
			if !concurrent {
				call(k)
				continue
			}
			wg.Add(1)
			go func() { defer wg.Done(); call(k) }()
		}
		wg.Wait()
		return out
	}
	a := run(keys, false)
	mixed := slices.Clone(keys)
	slices.Reverse(mixed)
	for i := 0; i < len(mixed); i += 4 {
		mixed = slices.Insert(mixed, i, "") // unkeyed calls that use the shared stream
	}
	b := run(mixed, true)

	var errs, drops int
	for _, k := range keys {
		if a[k] != b[k] {
			t.Errorf("%s:\n  in order:   %s\n  reordered:  %s", k, a[k], b[k])
		}
		if !strings.Contains(a[k], "per_call=true") {
			t.Fatalf("%s drew from the shared stream: %s", k, a[k])
		}
		if strings.HasPrefix(a[k], "status 503") {
			errs++
		}
		if strings.Contains(a[k], "dropped true") {
			drops++
		}
	}
	// With 45 calls at 30% and 20%, both faults happen, and not everywhere.
	if errs == 0 || drops == 0 || errs+drops == len(keys) {
		t.Fatalf("%d 503s and %d drops in %d calls", errs, drops, len(keys))
	}
	// A retry is a different call: its own draws.
	if a[keys[1]] == a[keys[2]] {
		t.Fatalf("attempt 1 and 2 drew the same: %s", a[keys[1]])
	}
}

func TestSplitKey(t *testing.T) {
	h := relay.WithRequest(relay.ReplayKey("Q10", "s512-ts-k5", "draft", 1, 2), "010")
	lookup, ck, ok := splitKey(h)
	if !ok || lookup != relay.ReplayKey("Q10", "s512-ts-k5", "draft", 1, 2) || ck != (callKey{"010", "draft", "1", "2"}) {
		t.Fatalf("%q %+v %v", lookup, ck, ok)
	}
	if lookup, _, ok := splitKey(relay.ReplayKey("Q10", "s512-ts-k5", "draft", 1, 2)); ok || lookup != relay.ReplayKey("Q10", "s512-ts-k5", "draft", 1, 2) {
		t.Fatal("a key without a request index")
	}
}
