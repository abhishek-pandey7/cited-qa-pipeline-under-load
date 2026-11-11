package standin

import (
	"encoding/json"
	"math"
	"strings"

	"the-relay/internal/groq"
	"the-relay/internal/relay"
)

// replyPlan is what one response will say, and how many tokens of each kind.
type replyPlan struct {
	hit                            bool
	source                         string // trace, trace-first-attempt, cache, or none (a miss)
	step                           string
	content, reasoning             string
	prompt                         int
	reasoningTokens, contentTokens int
}

func (r replyPlan) completion() int { return r.reasoningTokens + r.contentTokens }

// missReasoningTokens is the reasoning a pipeline-step miss reports: about the
// median of real low-effort pipeline calls (31 on 120b, 55 on 20b), rounded.
const missReasoningTokens = 40

// reply finds the recorded real reply for this call: first by the replay
// key the pipeline sends (question, setting, step, round, attempt; without
// the request index), then by that call's first attempt, then by
// relay.CacheKey. Otherwise it builds a minimal one; poolDraw picks a
// borrowed output length for a call that isn't a pipeline step.
func (s *Server) reply(req groq.Request, key string, poolDraw float64) replyPlan {
	step := stepOf(req.Messages)
	if key != "" {
		if p, ok := s.traces[key]; ok {
			p.source = "trace"
			return p
		}
		if k1 := firstAttempt(key); k1 != key {
			if p, ok := s.traces[k1]; ok {
				p.source = "trace-first-attempt"
				return p
			}
		}
	}
	if rec, ok := s.replay[relay.CacheKey(req)]; ok {
		if u, ok := rec.ParsedUsage(); ok {
			r, _ := u.ReasoningTokens()
			return replyPlan{hit: true, source: "cache", step: step, content: rec.Content, reasoning: rec.Reasoning, prompt: u.PromptTokens,
				reasoningTokens: r, contentTokens: max(u.CompletionTokens-r, 0)}
		}
	}
	p := replyPlan{source: "none", step: step, prompt: s.estimatePrompt(req.Messages), reasoningTokens: missReasoningTokens}
	switch step {
	case relay.StepUnderstand:
		b, _ := json.Marshal(map[string]any{"paper": nil, "parts": []string{questionOf(req.Messages)}, "search_terms": []string{}})
		p.content = string(b)
	case relay.StepDecide:
		p.content = `{"decision": "refuse", "claims": [], "missing": "the stand-in has no recorded reply for this request"}`
	case relay.StepDraft:
		p.content = "The stand-in has no recorded draft for this request."
	case relay.StepVerify:
		p.content = `{"verdict": "fail", "problems": ["the stand-in has no recorded reply for this request"]}`
	case relay.StepMemory:
		p.content = "I don't know."
	default:
		// Not a pipeline step (the probe's latency calls): borrow a real
		// (reasoning, content) length for this model and effort.
		pool := s.pool[poolKey(req.Model, req.ReasoningEffort)]
		if len(pool) == 0 {
			pool = s.pool[poolKey(req.Model, "")]
		}
		r, c := float64(missReasoningTokens), 40.0
		if len(pool) > 0 {
			pair := pool[int(poolDraw*float64(len(pool)))%len(pool)]
			r, c = pair[0], pair[1]
		}
		p.reasoningTokens = int(r)
		p.content = strings.Repeat("stand-in ", int(c))
		p.contentTokens = int(c)
		return p
	}
	p.contentTokens = int(math.Ceil(float64(len(p.content)) / 4))
	return p
}

// estimatePrompt is real prompt tokens from chars/4, by the probe's fit.
func (s *Server) estimatePrompt(msgs []groq.Message) int {
	return int(math.Round(s.cfg.PromptTokensFit.At(float64(groq.EstimateTokens(msgs)))))
}

// stepOf reads the pipeline step from the system prompt, which opens with
// "You are the <step> step".
func stepOf(msgs []groq.Message) string {
	if len(msgs) == 0 {
		return ""
	}
	for _, st := range []string{relay.StepUnderstand, relay.StepDecide, relay.StepDraft, relay.StepVerify, relay.StepMemory} {
		if strings.HasPrefix(msgs[0].Content, "You are the "+st+" step") {
			return st
		}
	}
	return ""
}

func questionOf(msgs []groq.Message) string {
	u := msgs[len(msgs)-1].Content
	if i := strings.Index(u, "Question: "); i >= 0 {
		u = u[i+len("Question: "):]
	}
	if i := strings.Index(u, "\n"); i >= 0 {
		u = u[:i]
	}
	return strings.TrimSpace(u)
}
