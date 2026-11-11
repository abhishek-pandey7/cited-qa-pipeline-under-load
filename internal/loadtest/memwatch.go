package loadtest

import (
	"context"
	"fmt"
	"io"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"the-relay/internal/relay"
	"the-relay/internal/sysmem"
)

// MemSample is one reading of the runner's memory and the machine's.
type MemSample struct {
	At                       time.Time
	HeapAllocMB, SysMB       float64 // the runner's Go heap in use, and all it holds from the OS
	AvailPhysMB, TotalPhysMB float64 // the machine's; 0 when unknown
	LoadPct                  int
	HasPhys                  bool
	ToolRuns                 int64 // retrieval tool processes running: their memory isn't in the Go numbers
}

// ReadMem takes a reading now.
func ReadMem() MemSample {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s := MemSample{At: time.Now(), HeapAllocMB: mb(ms.HeapAlloc), SysMB: mb(ms.Sys), ToolRuns: relay.ToolRunsInFlight()}
	if total, avail, load, ok := sysmem.Physical(); ok {
		s.TotalPhysMB, s.AvailPhysMB, s.LoadPct, s.HasPhys = mb(total), mb(avail), load, true
	}
	return s
}

func mb(b uint64) float64 { return float64(b) / (1 << 20) }

// MemPeak is the most memory seen while a scenario ran. Scenarios run in
// one process, so the runner's numbers are for all scenarios running then.
type MemPeak struct {
	HeapAllocMB, SysMB float64
	MinAvailPhysMB     float64 // the machine's least free physical memory; -1 when unknown
	MaxToolRuns        int64
	Samples            int
}

func (p *MemPeak) add(s MemSample) {
	p.HeapAllocMB, p.SysMB = math.Max(p.HeapAllocMB, s.HeapAllocMB), math.Max(p.SysMB, s.SysMB)
	if s.HasPhys && (p.MinAvailPhysMB < 0 || s.AvailPhysMB < p.MinAvailPhysMB) {
		p.MinAvailPhysMB = s.AvailPhysMB
	}
	p.MaxToolRuns = max(p.MaxToolRuns, s.ToolRuns)
	p.Samples++
}

// MemWatch samples memory every Every, keeps each running scenario's peak,
// and writes one line every LogEvery.
type MemWatch struct {
	Every, LogEvery time.Duration
	out             io.Writer
	mu              sync.Mutex
	running         map[string]*MemPeak
	all             MemPeak
}

func NewMemWatch(out io.Writer) *MemWatch {
	return &MemWatch{Every: 5 * time.Second, LogEvery: time.Minute, out: out, running: map[string]*MemPeak{}, all: MemPeak{MinAvailPhysMB: -1}}
}

// Begin starts keeping a scenario's peak.
func (m *MemWatch) Begin(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := &MemPeak{MinAvailPhysMB: -1}
	p.add(ReadMem())
	m.running[name] = p
}

// End takes a last reading and returns the scenario's peak.
func (m *MemWatch) End(name string) MemPeak {
	s := ReadMem()
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.running[name]
	if p == nil {
		return MemPeak{MinAvailPhysMB: -1}
	}
	p.add(s)
	delete(m.running, name)
	return *p
}

// Run samples until ctx ends.
func (m *MemWatch) Run(ctx context.Context) {
	t := time.NewTicker(m.Every)
	defer t.Stop()
	last := time.Time{}
	for {
		s := ReadMem()
		m.mu.Lock()
		m.all.add(s)
		var names []string
		for n, p := range m.running {
			p.add(s)
			names = append(names, n)
		}
		m.mu.Unlock()
		if s.At.Sub(last) >= m.LogEvery {
			last = s.At
			sort.Strings(names)
			fmt.Fprintln(m.out, s.Line(names))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Line is one log line.
func (s MemSample) Line(running []string) string {
	phys := "system memory unknown"
	if s.HasPhys {
		phys = fmt.Sprintf("system free %.0f of %.0f MB (load %d%%)", s.AvailPhysMB, s.TotalPhysMB, s.LoadPct)
	}
	return fmt.Sprintf("memory %s: runner heap %.1f MB, sys %.1f MB; %s; retrieval processes %d; running %d [%s]",
		s.At.Format("15:04:05"), s.HeapAllocMB, s.SysMB, phys, s.ToolRuns, len(running), strings.Join(running, " "))
}
