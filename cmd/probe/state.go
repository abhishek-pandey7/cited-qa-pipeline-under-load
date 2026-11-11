package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"the-relay/internal/groq"
)

var (
	errCallCap  = errors.New("call cap reached")
	errTokenCap = errors.New("token cap would be exceeded")
)

type ledgerEntry struct {
	Time   time.Time `json:"t"`
	Model  string    `json:"model"`
	Tokens int       `json:"tokens"`
	Est    bool      `json:"est,omitempty"` // no usage arrived; estimated from text
	Call   int       `json:"call"`
}

type persisted struct {
	Calls  int             `json:"calls"`
	Ledger []ledgerEntry   `json:"ledger"`
	Done   map[string]bool `json:"done"`
}

// store is the persisted call counter, token ledger and list of finished
// tests. A call is counted and saved to disk before it is sent, so a crash or
// Ctrl-C can never hand calls back.
type store struct {
	path      string
	capCalls  int
	capTokens int

	mu      sync.Mutex
	s       persisted
	pending map[string]int // projected tokens of calls in flight, by model
}

type ticket struct {
	callNo    int
	model     string
	projected int
}

// openStore loads the state file. logLines (the number of records already in
// probe.jsonl) is a floor for the counter, so deleting the state file alone
// does not reset the cap.
func openStore(path string, capCalls, capTokens, logLines int) (*store, error) {
	st := &store{path: path, capCalls: capCalls, capTokens: capTokens, pending: map[string]int{}}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &st.s); err != nil {
			return nil, fmt.Errorf("%s is unreadable (%v); refusing to reset the call counter", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	if st.s.Done == nil {
		st.s.Done = map[string]bool{}
	}
	if logLines > st.s.Calls {
		st.s.Calls = logLines
	}
	return st, nil
}

// reserve counts n calls to model, each projected to use projected tokens,
// and saves the counter before returning. All n are reserved or none.
func (st *store) reserve(model string, n, projected int) ([]ticket, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.s.Calls+n > st.capCalls {
		return nil, fmt.Errorf("%w: %d of %d calls used, %d more requested", errCallCap, st.s.Calls, st.capCalls, n)
	}
	used := st.used24hLocked(model) + st.pending[model]
	if used+n*projected > st.capTokens {
		return nil, fmt.Errorf("%w on %s: %d used or in flight in the last 24 h + %d projected > %d",
			errTokenCap, model, used, n*projected, st.capTokens)
	}
	first := st.s.Calls + 1
	st.s.Calls += n
	if err := st.saveLocked(); err != nil {
		st.s.Calls -= n
		return nil, err
	}
	st.pending[model] += n * projected
	ts := make([]ticket, n)
	for i := range ts {
		ts[i] = ticket{callNo: first + i, model: model, projected: projected}
	}
	return ts, nil
}

// charge records what a finished call actually used.
func (st *store) charge(t ticket, tokens int, est bool) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pending[t.model] -= t.projected
	st.s.Ledger = append(st.s.Ledger, ledgerEntry{Time: time.Now().UTC(), Model: t.model, Tokens: tokens, Est: est, Call: t.callNo})
	return st.saveLocked()
}

func (st *store) used24hLocked(model string) int {
	cutoff := time.Now().Add(-24 * time.Hour)
	n := 0
	for _, e := range st.s.Ledger {
		if e.Model == model && e.Time.After(cutoff) {
			n += e.Tokens
		}
	}
	return n
}

func (st *store) used24h(model string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.used24hLocked(model)
}

func (st *store) calls() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.Calls
}

func (st *store) remaining() int { return max(st.capCalls-st.calls(), 0) }

func (st *store) isDone(id string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.Done[id]
}

func (st *store) markDone(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Done[id] = true
	return st.saveLocked()
}

func (st *store) saveLocked() error {
	b, err := json.MarshalIndent(st.s, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// On Windows the rename fails with "Access is denied" while another
	// process (a virus scanner, the indexer) has the old file open for a
	// moment; one stand-in run stopped that way. Retry briefly. A save that
	// still fails stops the run, so the call cap stays safe.
	for i := 0; ; i++ {
		err := os.Rename(tmp, st.path)
		if err == nil || i == 9 {
			return err
		}
		time.Sleep(50 * time.Millisecond << min(i, 4))
	}
}

// jsonlWriter appends one JSON object per line and syncs after each.
type jsonlWriter struct {
	mu sync.Mutex
	f  *os.File
}

func openJSONL(path string) (*jsonlWriter, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &jsonlWriter{f: f}, nil
}

func (w *jsonlWriter) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.f.Write(append(b, '\n')); err != nil {
		return err
	}
	return w.f.Sync()
}

func (w *jsonlWriter) close() error { return w.f.Close() }

func readRecords(path string) ([]*groq.Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	var out []*groq.Record
	for line := 1; sc.Scan(); line++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var r groq.Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, line, err)
		}
		out = append(out, &r)
	}
	return out, sc.Err()
}

func countLines(path string) (int, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n := 0
	buf := make([]byte, 64<<10)
	for {
		k, err := f.Read(buf)
		n += bytes.Count(buf[:k], []byte{'\n'})
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
	}
}
