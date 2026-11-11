package standin

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

// SweepRow is one concurrency level of the sweep.
type SweepRow struct {
	Level, N                  int
	FirstContentP50, TotalP50 float64 // ms, client-measured from send
	QueueP50                  float64 // ms, the queue_time the stand-in reported
}

// Sweep shows the load model: at each level, that many requests are kept in
// flight (closed loop) until perLevel have finished, on one model, with
// limits and faults off. Every level starts a fresh stand-in with the same
// seed, so the levels differ only in load. The requests are decide-shaped
// (about 1,500 prompt tokens) with no recording, so each gets the same
// minimal reply.
func Sweep(ctx context.Context, cfg *Config, model string, levels []int, perLevel int) ([]SweepRow, error) {
	var rows []SweepRow
	for _, level := range levels {
		c := *cfg
		c.LimitsEnabled, c.Faults, c.Seed = false, Faults{}, 1
		srv := New(&c, Replay{}, nil)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		hs := &http.Server{Handler: srv.Handler()}
		go func() { _ = hs.Serve(ln) }()
		client := groq.NewClient("http://"+ln.Addr().String()+"/openai/v1", "sweep")
		msgs := []groq.Message{
			{Role: "system", Content: "You are the decide step of a sweep. " + strings.Repeat("Passage text for the sweep. ", 220)},
			{Role: "user", Content: "Question: how does load change the time to first token?"},
		}
		var mu sync.Mutex
		var first, total, queue []float64
		var left atomic.Int64
		left.Store(int64(perLevel))
		var wg sync.WaitGroup
		var callErr error
		for range level {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for left.Add(-1) >= 0 {
					rec := client.Stream(ctx, groq.Request{Model: model, Messages: msgs, MaxCompletionTokens: 1024, ReasoningEffort: "low", IncludeUsage: true})
					mu.Lock()
					if cl := relay.Classify(rec); cl != "" || rec.FirstContentMS == nil {
						callErr = fmt.Errorf("sweep call failed (%s): %s", cl, groq.ErrorMessage(rec))
					} else {
						first, total = append(first, *rec.FirstContentMS), append(total, rec.EndMS)
						if u, ok := rec.ParsedUsage(); ok {
							queue = append(queue, u.QueueTime*1000)
						}
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		_ = hs.Close()
		if callErr != nil {
			return nil, callErr
		}
		rows = append(rows, SweepRow{Level: level, N: len(first), FirstContentP50: quantiles(first).Median(),
			TotalP50: quantiles(total).Median(), QueueP50: quantiles(queue).Median()})
	}
	return rows, nil
}
