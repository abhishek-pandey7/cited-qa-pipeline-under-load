// Package relay is the question-answering pipeline: understand, retrieve,
// decide, draft and check, over the three papers in data/index.
package relay

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Steps that call a model, in pipeline order.
const (
	StepUnderstand = "understand"
	StepDecide     = "decide"
	StepDraft      = "draft"
	StepVerify     = "verify"
	StepMemory     = "memory" // retrieval off: one call, no passages
)

// SettingNone turns retrieval off: the memory step answers alone.
const SettingNone = "none"

// Config is everything a run can change. The stand-in differs from a real
// run only in BaseURL.
type Config struct {
	BaseURL          string                `json:"base_url"`
	KeyEnv           string                `json:"key_env"`
	Models           Models                `json:"models"`
	RetrievalSetting string                `json:"retrieval_setting"` // e.g. s512-ts-k5
	Retrieval        RetrievalConfig       `json:"retrieval"`
	DeadlineMS       int                   `json:"deadline_ms"` // one per request, from arrival
	Timeouts         TimeoutConfig         `json:"timeouts"`
	Steps            map[string]StepConfig `json:"steps"`
	MaxConcurrent    int                   `json:"max_concurrent"` // requests worked on at once; the rest queue
	MaxAttempts      int                   `json:"max_attempts"`   // per model call, including the first
	CheckRounds      int                   `json:"check_rounds"`   // draft+check rounds before a refusal
	// VerifyContext is what the verify call checks the draft against:
	// "cited" (only the chunks the draft cites) or "retrieved" (all of them).
	VerifyContext string `json:"verify_context"`
	// OnVerifyUnavailable decides what happens when the verify call can't
	// run (limit, timeout, error): "refuse" or "send_unverified".
	OnVerifyUnavailable string      `json:"on_verify_unavailable"`
	Cache               CacheConfig `json:"cache"`
	OutDir              string      `json:"out_dir"`
	// DailyTokens is each model's tokens-per-day budget from the account's
	// limits page (no header reports it). Only the pre-run projection uses it.
	DailyTokens map[string]int `json:"daily_tokens,omitempty"`
	// DailyNeed is the tokens a whole request is booked for on each model at
	// each retrieval setting (model -> setting -> tokens): the p90 over the
	// real eval requests, measured by `go run ./cmd/loadtest -daily-need`.
	// Once a daily 429 has said how much of a model's day is used, a request
	// is refused before understand until this fits, and the budget reply
	// names the time it will (docs/policy.md).
	DailyNeed map[string]map[string]int `json:"daily_need,omitempty"`
	// Degrade is the limit policy (docs/policy.md). Empty: no budget check
	// before decide, and a wait past the deadline fails in the limiter.
	Degrade Degrade           `json:"degrade"`
	Notes   map[string]string `json:"notes,omitempty"`
}

type Models struct {
	Understand string `json:"understand"`
	Decide     string `json:"decide"`
	Draft      string `json:"draft"`
	Verify     string `json:"verify"`
	Memory     string `json:"memory"`
}

// For returns the model a step uses.
func (m Models) For(step string) string {
	switch step {
	case StepUnderstand:
		return m.Understand
	case StepDecide:
		return m.Decide
	case StepDraft:
		return m.Draft
	case StepVerify:
		return m.Verify
	case StepMemory:
		return m.Memory
	}
	return ""
}

type RetrievalConfig struct {
	Command     []string `json:"command"` // the tool; --index, --fields, --k and "-" (query on stdin) are appended
	IndexRoot   string   `json:"index_root"`
	TimeoutMS   int      `json:"timeout_ms"`
	MaxAttempts int      `json:"max_attempts"`
}

type TimeoutConfig struct {
	FirstTokenMS     int     `json:"first_token_ms"`
	StallMS          int     `json:"stall_ms"`
	DecodeTokensPerS float64 `json:"decode_tokens_per_s"` // sets each call's total timeout
}

type StepConfig struct {
	MaxCompletionTokens int    `json:"max_completion_tokens"`
	ReasoningEffort     string `json:"reasoning_effort"`
}

type CacheConfig struct {
	Mode string `json:"mode"` // readwrite, write or off
	Dir  string `json:"dir"`
}

// Degrade: before decide, if the call's wait on the decide model's budget
// plus ReserveMS doesn't fit the deadline, a request at From retries with
// To's smaller context (degraded), and if that doesn't fit either, any
// request is refused at once instead of waiting out its deadline.
type Degrade struct {
	From      string `json:"from"`
	To        string `json:"to"`
	ReserveMS int    `json:"reserve_ms"`
}

func (d Degrade) On() bool { return d.ReserveMS > 0 }

// Setting is a parsed retrieval setting such as s512-ts-k5: 512-token
// pieces, the title+section index fields, the top 5 pieces.
type Setting struct {
	Name     string
	Size     int
	Fields   string // text or title_section
	K        int
	IndexDir string
}

var settingRe = regexp.MustCompile(`^s(\d+)-(tx|ts)-k(\d+)$`)

// ParseSetting resolves a setting name against the index directories under
// root (data/index/s512-o64 for s512).
func ParseSetting(name, root string) (Setting, error) {
	if name == SettingNone {
		return Setting{Name: SettingNone}, nil
	}
	m := settingRe.FindStringSubmatch(name)
	if m == nil {
		return Setting{}, fmt.Errorf("retrieval setting %q: want s<size>-<tx|ts>-k<k>, e.g. s512-ts-k5", name)
	}
	size, _ := strconv.Atoi(m[1])
	k, _ := strconv.Atoi(m[3])
	fields := map[string]string{"tx": "text", "ts": "title_section"}[m[2]]
	dirs, _ := filepath.Glob(filepath.Join(root, fmt.Sprintf("s%d-o*", size)))
	var found []string
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, "chunks.jsonl")); err == nil {
			found = append(found, d)
		}
	}
	if len(found) != 1 {
		return Setting{}, fmt.Errorf("retrieval setting %q: want one index s%d-o*/chunks.jsonl under %s, found %d", name, size, root, len(found))
	}
	if k < 1 {
		return Setting{}, fmt.Errorf("retrieval setting %q: k must be at least 1", name)
	}
	return Setting{Name: name, Size: size, Fields: fields, K: k, IndexDir: found[0]}, nil
}

// Source is "real" for Groq's own host and "stand-in" for anything else.
func (c *Config) Source() string {
	u, err := url.Parse(c.BaseURL)
	if err == nil && strings.EqualFold(u.Hostname(), "api.groq.com") {
		return "real"
	}
	return "stand-in"
}

// CallTimeouts returns a step's first-token, stall and total timeouts. The
// total lets the step's whole token allowance stream at the configured
// decode speed after a first token that arrives at the last moment.
func (c *Config) CallTimeouts(step string) (first, stall, total time.Duration) {
	first = time.Duration(c.Timeouts.FirstTokenMS) * time.Millisecond
	stall = time.Duration(c.Timeouts.StallMS) * time.Millisecond
	decode := float64(c.Steps[step].MaxCompletionTokens) / c.Timeouts.DecodeTokensPerS
	total = first + time.Duration(decode*float64(time.Second))
	return first, stall, total.Round(time.Millisecond)
}

func (c *Config) Deadline() time.Duration { return time.Duration(c.DeadlineMS) * time.Millisecond }

func (c *Config) ToolTimeout() time.Duration {
	return time.Duration(c.Retrieval.TimeoutMS) * time.Millisecond
}

// LoadConfig reads a JSON config and checks it.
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

// Validate fills the key variable's default and rejects a config that can't run.
func (c *Config) Validate() error {
	if c.KeyEnv == "" {
		c.KeyEnv = "GROQ_API_KEY"
	}
	var errs []string
	bad := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if _, err := url.ParseRequestURI(c.BaseURL); err != nil {
		bad("base_url %q is not a URL", c.BaseURL)
	}
	for _, s := range []string{StepUnderstand, StepDecide, StepDraft, StepVerify, StepMemory} {
		if m := c.Models.For(s); m == "" {
			bad("models.%s is empty", s)
		} else if !slices.ContainsFunc(ModelColumns, func(mc struct{ Model, Suffix string }) bool { return mc.Model == m }) {
			bad("models.%s %q has no token columns in results.csv (ModelColumns in outputs.go)", s, m)
		}
		if c.Steps[s].MaxCompletionTokens <= 0 {
			bad("steps.%s.max_completion_tokens must be set", s)
		}
	}
	if !settingRe.MatchString(c.RetrievalSetting) && c.RetrievalSetting != SettingNone {
		bad("retrieval_setting %q: want s<size>-<tx|ts>-k<k>, or none", c.RetrievalSetting)
	}
	if len(c.Retrieval.Command) == 0 {
		bad("retrieval.command is empty")
	}
	if c.Retrieval.TimeoutMS <= 0 || c.Retrieval.MaxAttempts < 1 {
		bad("retrieval.timeout_ms and retrieval.max_attempts must be positive")
	}
	if c.DeadlineMS <= 0 || c.Timeouts.FirstTokenMS <= 0 || c.Timeouts.StallMS <= 0 || c.Timeouts.DecodeTokensPerS <= 0 {
		bad("deadline_ms and every timeouts field must be positive")
	}
	if c.MaxConcurrent < 1 || c.MaxAttempts < 1 || c.CheckRounds < 1 {
		bad("max_concurrent, max_attempts and check_rounds must be at least 1")
	}
	switch c.VerifyContext {
	case "cited", "retrieved":
	default:
		bad("verify_context must be cited or retrieved")
	}
	switch c.OnVerifyUnavailable {
	case "refuse", "send_unverified":
	default:
		bad("on_verify_unavailable must be refuse or send_unverified")
	}
	switch c.Cache.Mode {
	case "readwrite", "write", "off":
	default:
		bad("cache.mode must be readwrite, write or off")
	}
	if c.Cache.Mode != "off" && c.Cache.Dir == "" {
		bad("cache.dir is empty")
	}
	if c.OutDir == "" {
		bad("out_dir is empty")
	}
	if d := c.Degrade; d.ReserveMS < 0 || (d.From != "") != (d.To != "") || (d.From != "" && !settingRe.MatchString(d.From)) || (d.To != "" && !settingRe.MatchString(d.To)) {
		bad("degrade: from and to are both retrieval settings or both empty, and reserve_ms is not negative")
	}
	if len(errs) > 0 {
		return fmt.Errorf("config: %s", strings.Join(errs, "; "))
	}
	return nil
}
