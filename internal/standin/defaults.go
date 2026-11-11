package standin

import (
	"fmt"
	"sort"
	"strings"
)

// The real calls the timing is fitted on.
var (
	CalibrationTraces = []string{"data/runs/traces.jsonl"}
	CalibrationProbes = []string{"data/probe/probe.jsonl"}
)

// Default load model: not calibrated (see the note).
const (
	defaultSlots    = 8
	defaultSlowdown = 0.05
)

// DefaultConfig builds config/standin.json from real calls: timing and the
// prompt-token fit are fitted on obs; limits, counting and the rest come
// from the probe, each with a note saying so.
func DefaultConfig(obs []Obs) *Config {
	fits := Calibrate(obs)
	promptFit, promptN := PromptFit(obs)
	pool := NewLengthPool(obs)
	c := &Config{
		Models: map[string]*ModelConfig{}, LimitsEnabled: true, LimitScale: 1, DailySpent: 0,
		PromptTokensFit: promptFit, RetryAfter413S: 12,
		Faults:       Faults{ErrorStatus: 503, DropAfterChunks: 5, SlowGapMS: 1200},
		ReplayTraces: CalibrationTraces, ReplayDir: "data/cache/real", MissLengthsIn: CalibrationProbes, Seed: 0, TimeScale: 1,
		Notes: map[string]string{
			"limits": "Per model, from the probe (data/probe/probe.jsonl): rpm 30 from the t45 429s (\"(RPM): Limit 30\", #79, #84, #86); " +
				"tpm 8000 from x-ratelimit-limit-tokens and the #91 413 (\"Limit 8000\"); rpd 1000 from x-ratelimit-limit-requests; " +
				"tpd 200000 from the account's limits page (docs/budget.md): no header reports it and it was never hit.",
			"limits.refill": "Every limit is a bucket that refills continuously. Measured for three: x-ratelimit-reset-tokens = (8000 - remaining)/133.3 per s " +
				"(#85: 5341 left, \"19.942s\"); x-ratelimit-reset-requests = requests used x 86.4 s (#92: 999 left, \"1m26.4s\"; #79: 947 left, \"1h16m19.2s\"); " +
				"a burst of 30 got \"try again in 2s\" (one request at 30/min). ASSUMPTION: tokens per day refills the same way (200000 over 24 h); no header shows it.",
			"limits.counting": "A request asks for its prompt tokens only: #91's 413 said \"Requested 9556\", the prompt alone (max_completion_tokens 64 not in it), " +
				"and Test 2 found the output is not reserved up front. The prompt is charged on admission and the output when the stream ends. " +
				"Rejected requests are charged nothing: #91's 413 left 8000 tokens and 1000 requests, and #79's 429 left remaining-requests at 947, as the 200 before it had. " +
				"Prompt tokens are the recording's usage.prompt_tokens on a replay hit, else prompt_tokens_fit.",
			"limits.responses": "429 and 413 bodies copy the saved real ones word for word (#79 RPM 429, #91 413) with org id org_standin. " +
				"The RPM 429 carries only the x-ratelimit-*-requests headers and retry-after, as #79 did. TPM, RPD and TPD 429s were never seen: " +
				"they use the same wording pattern and carry all six headers (assumed). When several budgets are short, daily ones are reported first (Groq's order is unknown).",
			"limit_scale":       "Multiplies the per-minute limits (RPM and TPM) and their refill only; 0.5 is the brief's per-minute-limit-halved scenario. RPD and TPD are left as they are. 1 = as measured.",
			"daily_spent":       "Fraction of RPD and TPD already used at start; 1 is the daily-budget-exhausted scenario. 0 = fresh.",
			"daily_limits_off":  "true turns RPD and TPD off (never checked or charged; their headers stay full), so a load run measures the per-minute limits alone. false = as measured.",
			"limits_enabled":    "false only for the concurrency sweep, so it shows the load model alone.",
			"retry_after_413_s": "#91's 413 carried retry-after: 12 (one observation), although a retry can never succeed.",
			"prompt_tokens_fit": fmt.Sprintf("Least squares of usage.prompt_tokens on chars/4 (groq.EstimateTokens) over %d real calls (data/runs/traces.jsonl, data/probe/probe.jsonl): "+
				"real = %.1f + %.4f x chars/4. The probe's Test 3 fit on 28 calls was 55 + 0.7662 x.", promptN, promptFit.Intercept, promptFit.Slope),
			"faults": "All off by default. Nothing like them was seen in the real calls (no 5xx, no dropped stream, no stall), so their rates are scenario knobs, not measurements. " +
				"error_status 500/503 use Groq's error envelope with HTTP-status wording (no real 5xx body was saved). slow_gap_ms stays under the pipeline's 1500 ms stall timeout, " +
				"so a slow call succeeds slowly instead of failing.",
			"replay_traces": "Replay first by the key the pipeline sends in X-Standin-Replay-Key (question, setting, step, round, attempt), built from the model spans " +
				"of real requests in these traces; then the same call's first attempt (a retry is the same request, and the real runs had none). This keeps settings apart: " +
				"understand's request is identical under all three, but Groq answered each differently, and replaying by CacheKey alone left only 27 of 60 requests " +
				"on their real path. The traces keep content for every step but reasoning text only for decide and verify; the others stream filler of the recorded length.",
			"replay_dir": "Recorded real replies (the pipeline's cache, data/cache/real), keyed by relay.CacheKey: the fallback when no replay key matches. " +
				"Only content, reasoning and token counts are replayed; timing always comes from the model.",
			"miss_lengths_in": "A miss on a request that isn't a pipeline step (the probe's latency calls) borrows a real (reasoning, content) token count from the probe's t1 calls " +
				"of the same model and effort: " + poolSummary(pool) + ". A pipeline-step miss gets a minimal reply (decide refuses) with 40 reasoning tokens.",
			"time_scale": "Multiplies every simulated delay (tests use 0.2); limits refill in real time.",
			"seed":       "0 seeds from the clock; set it to repeat a run's samples.",
		},
	}
	var models []string
	for m := range fits {
		models = append(models, m)
	}
	sort.Strings(models)
	for _, m := range models {
		f := fits[m]
		c.Models[m] = &ModelConfig{
			Limits: Limits{RPM: 30, TPM: 8000, RPD: 1000, TPD: 200000},
			Timing: f.Timing,
			Load:   Load{Slots: defaultSlots, SlowdownPerExtra: defaultSlowdown},
		}
		for k, v := range f.Notes(m) {
			c.Notes[k] = v
		}
		c.Notes["models."+m+".load"] = fmt.Sprintf("NOT CALIBRATED: %d generation slots, FIFO, and each extra stream decoding at once adds %.0f%% to every decode gap. "+
			"Real data can't calibrate this: our load never moved Groq's queue time (20b queue_time p50 315 ms one at a time in t1, 285 ms with 10 in flight, "+
			"156 ms with 5; 315 ms over the eval run). The concurrency sweep (go run ./cmd/standin -sweep) shows what these values do.", defaultSlots, 100*defaultSlowdown)
	}
	return c
}

func poolSummary(p LengthPool) string {
	var parts []string
	for k, v := range p {
		if strings.HasSuffix(k, "|") {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s n=%d", strings.TrimSuffix(strings.Replace(k, "|", " effort ", 1), " effort "), len(v)))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// MergeCalibration replaces the fitted parts of an existing config (timing,
// prompt fit and their notes), keeping every hand-set knob.
func MergeCalibration(existing, fitted *Config) *Config {
	for m, mc := range fitted.Models {
		if old, ok := existing.Models[m]; ok {
			old.Timing = mc.Timing
		} else {
			existing.Models[m] = mc
		}
	}
	existing.PromptTokensFit = fitted.PromptTokensFit
	if existing.ReplayTraces == nil {
		existing.ReplayTraces = fitted.ReplayTraces
	}
	if existing.Notes == nil {
		existing.Notes = map[string]string{}
	}
	for k, v := range fitted.Notes {
		if strings.Contains(k, ".timing.") || k == "prompt_tokens_fit" || k == "miss_lengths_in" || k == "replay_traces" || k == "replay_dir" {
			existing.Notes[k] = v
		}
	}
	return existing
}
