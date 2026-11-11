package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// toolRuns counts retrieval tool processes running now, across pipelines.
var toolRuns atomic.Int64

// ToolRunsInFlight is how many retrieval tool processes are running: each
// is a separate process whose memory the Go runtime doesn't see.
func ToolRunsInFlight() int64 { return toolRuns.Load() }

// Chunk is one retrieved piece, as retrieval/bm25.py prints it.
type Chunk struct {
	Rank       int     `json:"rank"`
	Score      float64 `json:"score"`
	ID         string  `json:"id"`
	PaperID    string  `json:"paper_id"`
	PaperTitle string  `json:"paper_title"`
	Page       int     `json:"page"`
	PageEnd    int     `json:"page_end"`
	Section    string  `json:"section"`
	Type       string  `json:"type"`
	NTokens    int     `json:"n_tokens"`
	Text       string  `json:"text"`
}

// Retriever returns the top chunks for a query.
type Retriever interface {
	Retrieve(ctx context.Context, query string) ([]Chunk, error)
}

// ToolError is a failed tool run. Timeout is set when the run was killed
// for taking too long.
type ToolError struct {
	Timeout bool
	Msg     string
}

func (e *ToolError) Error() string {
	if e.Timeout {
		return "retrieval tool timed out: " + e.Msg
	}
	return "retrieval tool failed: " + e.Msg
}

// ToolRetriever runs the retrieval tool as a subprocess. The query goes on
// stdin ("-"), so no shell quoting is involved. The caller's context sets
// the timeout; the process is killed when it ends.
type ToolRetriever struct {
	Command []string // e.g. python -I retrieval/bm25.py
	Setting Setting
	Dir     string // working directory; "" = the current one
}

func (t *ToolRetriever) Args() []string {
	args := append([]string{}, t.Command[1:]...)
	return append(args, "--index", t.Setting.IndexDir, "--fields", t.Setting.Fields, "--k", strconv.Itoa(t.Setting.K), "-")
}

func (t *ToolRetriever) Retrieve(ctx context.Context, query string) ([]Chunk, error) {
	cmd := exec.CommandContext(ctx, t.Command[0], t.Args()...)
	cmd.Dir = t.Dir
	cmd.Stdin = strings.NewReader(query)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.WaitDelay = 500 * time.Millisecond // don't hang on pipes after a kill
	toolRuns.Add(1)
	err := cmd.Run()
	toolRuns.Add(-1)
	if ctx.Err() != nil {
		return nil, &ToolError{Timeout: errors.Is(ctx.Err(), context.DeadlineExceeded), Msg: ctx.Err().Error()}
	}
	if err != nil {
		return nil, &ToolError{Msg: fmt.Sprintf("%v: %s", err, tail(errOut.String(), 300))}
	}
	var res struct {
		Results []Chunk `json:"results"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return nil, &ToolError{Msg: "unreadable output: " + err.Error()}
	}
	return res.Results, nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}
