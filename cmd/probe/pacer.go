package main

import (
	"net/http"
	"sync"
	"time"

	"the-relay/internal/groq"
)

// pacer keeps sequential calls under each model's per-minute token budget
// using the x-ratelimit-*-tokens headers. It only computes delays; the runner
// sleeps. It assumes the budget refills evenly over a minute. If that is
// wrong the call gets a 429, which is logged like any other result.
type pacer struct {
	mu         sync.Mutex
	buckets    map[string]*bucket
	alias      map[string]string
	defaultTPM int
	margin     float64
	now        func() time.Time
}

type bucket struct {
	limit     int
	remaining int
	observed  time.Time
	seen      bool
	lastEnd   time.Time
	notBefore time.Time // from retry-after
}

func newPacer(defaultTPM int, now func() time.Time) *pacer {
	return &pacer{buckets: map[string]*bucket{}, alias: map[string]string{}, defaultTPM: defaultTPM, margin: 0.1, now: now}
}

func (p *pacer) bucketLocked(model string) *bucket {
	key := model
	if a, ok := p.alias[model]; ok {
		key = a
	}
	b, ok := p.buckets[key]
	if !ok {
		b = &bucket{limit: p.defaultTPM}
		p.buckets[key] = b
	}
	return b
}

// share makes model b use model a's budget (Test 0 found them shared).
func (p *pacer) share(a, b string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.alias[b] = a
}

func (p *pacer) limit(model string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bucketLocked(model).limit
}

func (p *pacer) observe(model string, rec *groq.Record) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.bucketLocked(model)
	now := p.now()
	b.lastEnd = now
	if l, ok := groq.HeaderInt(rec.Headers, "x-ratelimit-limit-tokens"); ok && l > 0 {
		b.limit = l
	}
	if r, ok := groq.HeaderInt(rec.Headers, "x-ratelimit-remaining-tokens"); ok {
		// A streamed response's headers arrive before generation, so its
		// output isn't counted in them yet. Subtract it to stay on the safe side.
		if u, ok := rec.ParsedUsage(); ok {
			r -= u.CompletionTokens
		}
		b.remaining, b.observed, b.seen = r, now, true
	}
	if rec.Status == http.StatusTooManyRequests || rec.Status == http.StatusRequestEntityTooLarge {
		if d, ok := groq.HeaderDuration(rec.Headers, "retry-after"); ok {
			if t := now.Add(d); t.After(b.notBefore) {
				b.notBefore = t
			}
		}
	}
}

// delay returns how long to wait before a call that may use need tokens.
func (p *pacer) delay(model string, need int) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.bucketLocked(model)
	now := p.now()
	var wait time.Duration
	if b.notBefore.After(now) {
		wait = b.notBefore.Sub(now)
	}
	if b.seen && b.limit > 0 {
		rate := float64(b.limit) / 60 // tokens per second
		avail := min(float64(b.remaining)+rate*now.Sub(b.observed).Seconds(), float64(b.limit))
		want := min(float64(need)*(1+p.margin), float64(b.limit))
		if avail < want {
			if w := time.Duration((want - avail) / rate * float64(time.Second)); w > wait {
				wait = w
			}
		}
	}
	return wait
}

// idleDelay returns how long until model has been idle for idle, so its
// per-minute budget is full again.
func (p *pacer) idleDelay(model string, idle time.Duration) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.idleDelayLocked(p.bucketLocked(model), idle)
}

// idleDelayAll waits for every model, for tests that need a clean minute
// whatever the models share.
func (p *pacer) idleDelayAll(idle time.Duration) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	var wait time.Duration
	for _, b := range p.buckets {
		wait = max(wait, p.idleDelayLocked(b, idle))
	}
	return wait
}

func (p *pacer) idleDelayLocked(b *bucket, idle time.Duration) time.Duration {
	now := p.now()
	var wait time.Duration
	if !b.lastEnd.IsZero() {
		if t := b.lastEnd.Add(idle); t.After(now) {
			wait = t.Sub(now)
		}
	}
	if b.notBefore.After(now.Add(wait)) {
		wait = b.notBefore.Sub(now)
	}
	return wait
}
