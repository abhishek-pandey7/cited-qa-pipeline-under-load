package standin

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"regexp"

	"the-relay/internal/relay"
)

// TraceReplay maps relay.ReplayKey (question, setting, step, round, attempt)
// to the real call that answered it, from the model spans in traces.jsonl.
// Unlike CacheKey, it keeps the three settings apart: understand's request is
// the same under every setting, but Groq answered each one differently.
type TraceReplay map[string]replyPlan

// LoadTraceReplay reads every successful model call of every real request
// in the given traces.jsonl files. A later request with the same key
// replaces an earlier one.
func LoadTraceReplay(paths []string) (TraceReplay, error) {
	out := TraceReplay{}
	for _, p := range paths {
		if err := loadTraceReplay(p, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func loadTraceReplay(path string, out TraceReplay) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	type span struct {
		RequestID string         `json:"request_id"`
		Kind      string         `json:"kind"`
		Step      string         `json:"step"`
		Round     int            `json:"round"`
		Attempt   int            `json:"attempt"`
		Attrs     map[string]any `json:"attrs"`
	}
	pending := map[string][]span{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var s span
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if s.Kind != "request" {
			if s.Kind == "model" {
				pending[s.RequestID] = append(pending[s.RequestID], s)
			}
			continue
		}
		spans := pending[s.RequestID]
		delete(pending, s.RequestID)
		if s.Attrs["source"] != "real" {
			continue
		}
		q, setting := fmt.Sprint(s.Attrs["question_id"]), fmt.Sprint(s.Attrs["setting"])
		for _, m := range spans {
			a := m.Attrs
			if a["cache_hit"] == true || a["status"] != float64(200) || a["finish_reason"] != "stop" {
				continue
			}
			prompt, _ := a["prompt_tokens"].(float64)
			completion, _ := a["completion_tokens"].(float64)
			reasoning, _ := a["reasoning_tokens"].(float64)
			content, _ := a["content"].(string)
			text, _ := a["reasoning"].(string) // kept for decide and verify only; the others stream filler of the same length
			attempt := max(m.Attempt, 1)
			out[relay.ReplayKey(q, setting, m.Step, m.Round, attempt)] = replyPlan{
				hit: true, step: m.Step, content: content, reasoning: text, prompt: int(prompt),
				reasoningTokens: int(reasoning), contentTokens: max(int(completion-reasoning), 0),
			}
		}
	}
	return sc.Err()
}

var attemptRe = regexp.MustCompile(`attempt=\d+`)

// firstAttempt is the same call's first attempt: a retry sends the same
// request again, and the real runs had no retries to record.
func firstAttempt(key string) string { return attemptRe.ReplaceAllString(key, "attempt=1") }
