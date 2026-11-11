package standin

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Org is the organization id in every limit message; real ones carry the
// account's own.
const Org = "org_standin"

// bucket refills continuously at rate per second up to capacity. Every Groq
// limit behaves this way in the probe's headers:
//   - x-ratelimit-reset-tokens = (8,000 - remaining) / 133.3 per second (e.g. #85: 5,341 left, "19.942s");
//   - x-ratelimit-reset-requests = requests used x 86.4 s (#92: 999 left, "1m26.4s");
//   - a burst of 30 requests got "try again in 2s", one request's refill at 30 a minute.
//
// Tokens per day has no header, so its continuous refill is an assumption.
type bucket struct {
	capacity, level, rate float64
	at                    time.Time
}

func newBucket(capacity, perSecond float64, spent float64, now time.Time) *bucket {
	return &bucket{capacity: capacity, level: capacity * (1 - spent), rate: perSecond, at: now}
}

func (b *bucket) refill(now time.Time) {
	if now.After(b.at) {
		b.level = math.Min(b.capacity, b.level+b.rate*now.Sub(b.at).Seconds())
	}
	b.at = now
}

// wait is how long until the bucket holds n.
func (b *bucket) wait(n float64) time.Duration {
	if b.level >= n {
		return 0
	}
	return time.Duration((n - b.level) / b.rate * float64(time.Second))
}

// reset is how long until the bucket is full, the way Groq's reset headers count.
func (b *bucket) reset() time.Duration {
	return max(time.Millisecond, time.Duration((b.capacity-b.level)/b.rate*float64(time.Second)))
}

// modelLimits are one model's four budgets. Counting follows the probe:
//   - a request asks for its prompt tokens only (#91's 413 "Requested 9556" = the
//     prompt; max_completion_tokens 64 not in it), and the per-minute budget is
//     not reserved up front for the output (Test 2);
//   - the prompt is charged on admission, the output when the stream ends;
//   - a rejected request (413 or 429) is charged nothing (#91's 413 left 8,000
//     tokens and 1,000 requests; #79's 429 left remaining-requests at 947, as the
//     200 before it had).
type modelLimits struct {
	mu                 sync.Mutex
	rpm, tpm, rpd, tpd *bucket
	limits             Limits
	daily              bool // RPD and TPD apply
}

// newModelLimits builds a model's four budgets. scale multiplies only the
// per-minute ones (RPM and TPM, and their refill): the brief's "per-minute
// limit halved" leaves the daily budgets alone. With daily false, RPD and
// TPD are never checked or charged, so their headers stay full.
func newModelLimits(l Limits, scale, dailySpent float64, daily bool, now time.Time) *modelLimits {
	sc := func(v int) float64 { return math.Max(1, math.Round(float64(v)*scale)) }
	ml := &modelLimits{limits: Limits{RPM: int(sc(l.RPM)), TPM: int(sc(l.TPM)), RPD: l.RPD, TPD: l.TPD}, daily: daily}
	ml.rpm = newBucket(sc(l.RPM), sc(l.RPM)/60, 0, now)
	ml.tpm = newBucket(sc(l.TPM), sc(l.TPM)/60, 0, now)
	if !daily {
		dailySpent = 0
	}
	ml.rpd = newBucket(float64(l.RPD), float64(l.RPD)/86400, dailySpent, now)
	ml.tpd = newBucket(float64(l.TPD), float64(l.TPD)/86400, dailySpent, now)
	return ml
}

// Rejection is a 413 or 429 the way Groq sends it.
type Rejection struct {
	Status     int
	Kind       string // RPM, TPM, RPD, TPD, or TPM for a 413
	RetryAfter int    // seconds
	Header     http.Header
	Body       []byte
}

// admit charges a request's prompt or rejects it, and returns the
// x-ratelimit-* headers of the response.
func (ml *modelLimits) admit(model string, prompt int, retryAfter413 int, now time.Time) (http.Header, *Rejection) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	for _, b := range []*bucket{ml.rpm, ml.tpm, ml.rpd, ml.tpd} {
		b.refill(now)
	}
	p := float64(prompt)
	if prompt > ml.limits.TPM {
		h := ml.headersLocked(true)
		h.Set("retry-after", strconv.Itoa(retryAfter413))
		msg := fmt.Sprintf("Request too large for model `%s` in organization `%s` service tier `on_demand` on tokens per minute (TPM): Limit %d, Requested %d, please reduce your message size and try again.%s",
			model, Org, ml.limits.TPM, prompt, upgrade)
		return nil, &Rejection{Status: http.StatusRequestEntityTooLarge, Kind: "TPM", RetryAfter: retryAfter413, Header: h, Body: errorBody(msg, "tokens", "rate_limit_exceeded")}
	}
	// Daily budgets first: when both kinds are spent, the one that lasts
	// longer is the one worth reporting (Groq's own order is unknown).
	type check struct {
		kind, name, unit string
		b                *bucket
		need             float64
		limit            int
		tokenHeaders     bool
	}
	for _, c := range []check{
		{"RPD", "requests per day", "requests", ml.rpd, 1, ml.limits.RPD, true},
		{"TPD", "tokens per day", "tokens", ml.tpd, p, ml.limits.TPD, true},
		{"RPM", "requests per minute", "requests", ml.rpm, 1, ml.limits.RPM, false},
		{"TPM", "tokens per minute", "tokens", ml.tpm, p, ml.limits.TPM, true},
	} {
		if c.b.level >= c.need || (!ml.daily && (c.kind == "RPD" || c.kind == "TPD")) {
			continue
		}
		w := c.b.wait(c.need)
		retry := int(math.Ceil(w.Seconds()))
		// The real RPM 429 carries only the request headers; the others are
		// never seen and are assumed to carry all six.
		h := ml.headersLocked(c.tokenHeaders)
		h.Set("retry-after", strconv.Itoa(retry))
		used := c.limit - int(math.Floor(math.Max(c.b.level, 0)))
		msg := fmt.Sprintf("Rate limit reached for model `%s` in organization `%s` service tier `on_demand` on %s (%s): Limit %d, Used %d, Requested %d. Please try again in %s.%s",
			model, Org, c.name, c.kind, c.limit, used, int(c.need), groqDuration(w), upgrade)
		return nil, &Rejection{Status: http.StatusTooManyRequests, Kind: c.kind, RetryAfter: retry, Header: h, Body: errorBody(msg, c.unit, "rate_limit_exceeded")}
	}
	ml.rpm.level--
	ml.tpm.level -= p
	if ml.daily {
		ml.rpd.level--
		ml.tpd.level -= p
	}
	return ml.headersLocked(true), nil
}

// finish charges the output once the stream ends.
func (ml *modelLimits) finish(completion int, now time.Time) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.tpm.refill(now)
	ml.tpm.level -= float64(completion)
	if ml.daily {
		ml.tpd.refill(now)
		ml.tpd.level -= float64(completion)
	}
}

func (ml *modelLimits) headersLocked(withTokens bool) http.Header {
	h := http.Header{}
	h.Set("x-ratelimit-limit-requests", strconv.Itoa(ml.limits.RPD))
	h.Set("x-ratelimit-remaining-requests", strconv.Itoa(int(math.Max(0, math.Floor(ml.rpd.level)))))
	h.Set("x-ratelimit-reset-requests", groqDuration(ml.rpd.reset()))
	if withTokens {
		h.Set("x-ratelimit-limit-tokens", strconv.Itoa(ml.limits.TPM))
		h.Set("x-ratelimit-remaining-tokens", strconv.Itoa(int(math.Max(0, math.Floor(ml.tpm.level)))))
		h.Set("x-ratelimit-reset-tokens", groqDuration(ml.tpm.reset()))
	}
	return h
}

const upgrade = " Need more tokens? Upgrade to Dev Tier today at https://console.groq.com/settings/billing"

// groqDuration formats like Groq's headers and messages: "907ms", "19.942s",
// "1m26.4s", "1h16m19.2s", rounded to the millisecond.
func groqDuration(d time.Duration) string {
	return max(d, time.Millisecond).Round(time.Millisecond).String()
}

// errorBody is Groq's error envelope, fields in Groq's order.
func errorBody(msg, typ, code string) []byte {
	type inner struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code,omitempty"`
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(struct {
		Error inner `json:"error"`
	}{inner{msg, typ, code}})
	return []byte(b.String()) // ends with a newline, as Groq's bodies do
}
