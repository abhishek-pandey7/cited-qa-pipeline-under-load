// Package standin is a stand-in for Groq's OpenAI-compatible chat
// completions endpoint: it streams SSE the way Groq does, replays recorded
// replies, times them with a model calibrated from real calls, applies
// Groq's limits, and can be made slow, overloaded or faulty.
package standin

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Config is config/standin.json. Every parameter has a note in Notes naming
// where it came from.
type Config struct {
	Models map[string]*ModelConfig `json:"models"`

	// LimitsEnabled turns all limits off (for the concurrency sweep).
	LimitsEnabled bool `json:"limits_enabled"`
	// LimitScale multiplies the per-minute limits (RPM and TPM, and their
	// refill) only: 0.5 is the brief's "per-minute limit halved". The daily
	// budgets (RPD, TPD) are left as they are.
	LimitScale float64 `json:"limit_scale"`
	// DailySpent is the fraction of each daily budget (RPD, TPD) already
	// used when the stand-in starts: 1 is "daily budget exhausted".
	DailySpent float64 `json:"daily_spent"`
	// DailyLimitsOff turns RPD and TPD off: never checked or charged, so a
	// load run measures the per-minute limits alone.
	DailyLimitsOff bool `json:"daily_limits_off"`

	// PromptTokensFit estimates real prompt tokens from chars/4
	// (groq.EstimateTokens) when no recording says how many there are.
	PromptTokensFit Linear1 `json:"prompt_tokens_fit"`
	// RetryAfter413S is the retry-after a 413 carries. Groq sent one, though
	// a retry can never succeed.
	RetryAfter413S int `json:"retry_after_413_s"`

	Faults Faults `json:"faults"`

	ReplayTraces  []string `json:"replay_traces"`   // real traces to replay by (question, setting, step, round, attempt)
	ReplayDir     string   `json:"replay_dir"`      // recorded replies by CacheKey (data/cache/real), the fallback
	MissLengthsIn []string `json:"miss_lengths_in"` // real calls whose output lengths a miss borrows
	Seed          int64    `json:"seed"`            // 0: seeded from the clock
	// TimeScale multiplies every simulated duration; tests use it to run
	// fast. Limits refill in real time whatever it is.
	TimeScale float64 `json:"time_scale"`

	Notes map[string]string `json:"notes,omitempty"`
}

// ModelConfig is one model's limits, timing and load model.
type ModelConfig struct {
	Limits Limits `json:"limits"`
	Timing Timing `json:"timing"`
	Load   Load   `json:"load"`
}

// Limits are per model, as the probe measured them.
type Limits struct {
	RPM int `json:"rpm"`
	TPM int `json:"tpm"`
	RPD int `json:"rpd"`
	TPD int `json:"tpd"`
}

// Timing is the calibrated latency model. All times are milliseconds
// measured by the client from send, as the real traces record them.
type Timing struct {
	QueueMS           Quantiles `json:"queue_ms"`               // Groq's x_groq queue_time
	HeadersAfterMS    float64   `json:"headers_after_queue_ms"` // response headers this long after the queue
	FirstReasoning    Linear1   `json:"first_reasoning_after_queue_ms"`
	FirstContent      Linear2   `json:"first_content_after_queue_ms"`
	FirstContentResid Quantiles `json:"first_content_residual_ms"`
	ContentTokensPerS Quantiles `json:"content_tokens_per_s"`
}

// Load is the stand-in's own load model. Real data can't calibrate it: our
// load never moved Groq's queue time.
type Load struct {
	Slots            int     `json:"slots"`                     // generation slots; more requests wait FIFO
	SlowdownPerExtra float64 `json:"slowdown_per_extra_stream"` // decode time x (1 + s x (active streams - 1))
}

// Faults all default to off.
type Faults struct {
	DelayRate       float64 `json:"delay_rate"` // share of requests delayed before any work
	DelayMS         int     `json:"delay_ms"`
	ErrorRate       float64 `json:"error_rate"`   // share answered with ErrorStatus and Groq's error body
	ErrorStatus     int     `json:"error_status"` // 500 or 503
	DropRate        float64 `json:"drop_rate"`    // share whose connection is dropped mid-stream
	DropAfterChunks int     `json:"drop_after_chunks"`
	SlowRate        float64 `json:"slow_rate"` // share that succeed slowly: long gaps between chunks
	SlowGapMS       int     `json:"slow_gap_ms"`
}

// Linear1 is y = intercept + slope x.
type Linear1 struct {
	Intercept float64 `json:"intercept"`
	Slope     float64 `json:"slope"`
}

func (l Linear1) At(x float64) float64 { return l.Intercept + l.Slope*x }

// Linear2 is y = intercept + a x1 + b x2 (x1 prompt tokens, x2 reasoning tokens).
type Linear2 struct {
	Intercept      float64 `json:"intercept"`
	PerPromptToken float64 `json:"per_prompt_token"`
	PerReasonToken float64 `json:"per_reasoning_token"`
}

func (l Linear2) At(prompt, reasoning float64) float64 {
	return l.Intercept + l.PerPromptToken*prompt + l.PerReasonToken*reasoning
}

// Quantiles is an empirical distribution kept as 21 points, p0, p5 ... p100,
// sampled by inverse CDF with linear interpolation between them.
type Quantiles []float64

func (q Quantiles) Sample(u float64) float64 {
	if len(q) == 0 {
		return 0
	}
	if len(q) == 1 {
		return q[0]
	}
	x := u * float64(len(q)-1)
	i := int(x)
	if i >= len(q)-1 {
		return q[len(q)-1]
	}
	f := x - float64(i)
	return q[i] + f*(q[i+1]-q[i])
}

func (q Quantiles) Median() float64 { return q.Sample(0.5) }

// LoadConfig reads and checks a config.
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) Validate() error {
	var errs []string
	bad := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if len(c.Models) == 0 {
		bad("no models")
	}
	for name, m := range c.Models {
		if m == nil {
			bad("models.%s is empty", name)
			continue
		}
		l := m.Limits
		if l.RPM <= 0 || l.TPM <= 0 || l.RPD <= 0 || l.TPD <= 0 {
			bad("models.%s.limits: every limit must be positive", name)
		}
		t := m.Timing
		for field, q := range map[string]Quantiles{"queue_ms": t.QueueMS, "first_content_residual_ms": t.FirstContentResid, "content_tokens_per_s": t.ContentTokensPerS} {
			if len(q) < 2 {
				bad("models.%s.timing.%s needs quantiles", name, field)
			}
		}
		if len(t.ContentTokensPerS) > 0 && t.ContentTokensPerS[0] <= 0 {
			bad("models.%s.timing.content_tokens_per_s must be positive", name)
		}
		if m.Load.Slots < 1 || m.Load.SlowdownPerExtra < 0 {
			bad("models.%s.load: slots >= 1 and slowdown >= 0", name)
		}
	}
	if c.LimitScale <= 0 {
		bad("limit_scale must be positive")
	}
	if c.DailySpent < 0 || c.DailySpent > 1 {
		bad("daily_spent must be between 0 and 1")
	}
	if c.TimeScale <= 0 {
		bad("time_scale must be positive")
	}
	f := c.Faults
	for name, r := range map[string]float64{"delay_rate": f.DelayRate, "error_rate": f.ErrorRate, "drop_rate": f.DropRate, "slow_rate": f.SlowRate} {
		if r < 0 || r > 1 {
			bad("faults.%s must be between 0 and 1", name)
		}
	}
	if f.ErrorRate > 0 && f.ErrorStatus != 500 && f.ErrorStatus != 503 {
		bad("faults.error_status must be 500 or 503")
	}
	if f.DropRate > 0 && f.DropAfterChunks < 1 {
		bad("faults.drop_after_chunks must be at least 1")
	}
	if f.SlowRate > 0 && (f.SlowGapMS <= 0 || f.SlowGapMS >= 1500) {
		bad("faults.slow_gap_ms must be between 1 and 1499, under the pipeline's 1.5 s stall timeout, so the call succeeds slowly")
	}
	if len(errs) > 0 {
		return fmt.Errorf("standin config: %s", strings.Join(errs, "; "))
	}
	return nil
}
