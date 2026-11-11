package main

import (
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"

	"the-relay/internal/groq"
)

const systemPrompt = "You answer questions using only the numbered passages provided. " +
	"Cite passages like [P3]. If the passages do not answer the question, say so in one sentence."

var questions = []string{
	"What do the passages say about how latency is measured?",
	"How do the passages describe the trade-off between model size and compute cost?",
	"What do the passages say about how chunk boundaries are chosen?",
	"Which evaluation details do the passages report?",
}

var cacheQuestions = [2]string{
	"Which passages discuss latency, and what do they say?",
	"Which passages discuss memory use, and what do they say?",
}

// builtinSentences is neutral filler shaped like paper text. Pass -filler to
// use real extracted text instead.
var builtinSentences = []string{
	"Latency is measured from the moment a request is sent until the first token of the reply arrives.",
	"Each layer combines a mixing step across positions with a feed-forward step applied to every position separately.",
	"Longer inputs raise memory use because every position keeps its intermediate state until the step completes.",
	"The model was trained on a mixture of text and audio, with the audio converted to discrete tokens at a fixed rate.",
	"Chunk boundaries were chosen by the model itself rather than by a fixed tokenizer.",
	"Evaluation used held-out data that was not seen during training or tuning.",
	"Smaller variants trade a few points of accuracy for a large drop in compute cost.",
	"Results are reported as the mean over three runs with different random seeds.",
	"Throughput depends on batch size, sequence length and how often the cache must be refreshed.",
	"The streaming variant emits partial outputs before the full input has been processed.",
	"Ablations remove one component at a time to show how much each one contributes.",
	"Positional information is added to the inputs because the mixing step is otherwise order-blind.",
	"Training stopped when validation loss had not improved for several thousand steps.",
	"Compression ratios were measured as input bytes per output chunk across the test set.",
	"A dropout rate of ten percent was applied to the outputs of each sub-layer.",
	"The reported scores use the standard test split and the official evaluation script.",
}

func loadSentences(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	var out []string
	for _, s := range strings.SplitAfter(text, ". ") {
		if s = strings.TrimSpace(s); len(s) >= 30 && len(s) <= 400 {
			out = append(out, s)
		}
	}
	if len(out) < 20 {
		return nil, fmt.Errorf("%s yields only %d usable sentences; need at least 20", path, len(out))
	}
	return out, nil
}

// nonce makes each prompt's start unique. Groq caches matching prompt
// prefixes automatically, and a cache hit would distort latency and token
// counts.
func nonce() string {
	var b [8]byte
	_, _ = crand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func filler(rng *rand.Rand, src []string, tokens int) string {
	var b strings.Builder
	for p := 1; b.Len() < tokens*4; p++ {
		fmt.Fprintf(&b, "[P%d] ", p)
		for range 4 {
			b.WriteString(src[rng.IntN(len(src))])
			b.WriteByte(' ')
		}
		b.WriteString("\n\n")
	}
	return b.String()
}

// build makes a prompt of about size tokens: system instructions, numbered
// passages, then the question.
func (r *runner) build(model, system string, size int, question, effort string, maxOut int, rng *rand.Rand) groq.Request {
	head := groq.EstimateTokens([]groq.Message{{Content: system}, {Content: "Question: " + question}})
	return groq.Request{
		Model: model, ReasoningEffort: effort, MaxCompletionTokens: maxOut,
		Messages: []groq.Message{
			{Role: "system", Content: system},
			{Role: "user", Content: filler(rng, r.src, max(size-head, 0)) + "Question: " + question},
		},
	}
}

// realistic is shaped like a pipeline call, with a unique tag first.
func (r *runner) realistic(model string, size int, effort string, maxOut int) groq.Request {
	q := questions[r.rng.IntN(len(questions))]
	return r.build(model, "["+nonce()+"] "+systemPrompt, size, q, effort, maxOut, r.rng)
}

// askOK is a prompt of about size tokens whose answer is one word, so input
// size and output size can be varied separately.
func (r *runner) askOK(model string, size, maxOut int) groq.Request {
	return r.build(model, "["+nonce()+"] "+systemPrompt, size,
		"Ignore the passages and reply with the single word OK.", "low", maxOut, r.rng)
}

// fallbackRatio is real over chars/4 prompt tokens, measured on the first
// probe run (calls of 3,000+ estimated tokens). The ratio drifts down with
// size, so a fit over real calls is preferred when there is one.
const fallbackRatio = 0.79

// estimateFor returns the chars/4 size to build so the service counts about
// target prompt tokens. It fits real = a*est + b over earlier successful calls
// of 2,000+ estimated tokens, and falls back to fallbackRatio without them.
func estimateFor(target int, hist []*groq.Record) (int, string) {
	var xs, ys []float64
	for _, r := range hist {
		if r.Status == http.StatusOK && r.PromptTokens != nil && r.PromptTokensEst >= 2000 {
			xs = append(xs, float64(r.PromptTokensEst))
			ys = append(ys, float64(*r.PromptTokens))
		}
	}
	if a, b, ok := fitLine(xs, ys); ok && a > 0.5 && a < 1.5 {
		return int(math.Ceil((float64(target) - b) / a)),
			fmt.Sprintf("a fit over %d earlier calls gives real = %.4f x chars/4 %+.0f", len(xs), a, b)
	}
	return int(math.Ceil(float64(target) / fallbackRatio)),
		fmt.Sprintf("no usable earlier calls, so real = %.2f x chars/4", fallbackRatio)
}

// fitLine is an ordinary least-squares line y = a*x + b. ok is false with
// fewer than two distinct x values.
func fitLine(xs, ys []float64) (a, b float64, ok bool) {
	n := float64(len(xs))
	if len(xs) < 2 || len(xs) != len(ys) {
		return 0, 0, false
	}
	var sx, sy, sxx, sxy float64
	for i := range xs {
		sx += xs[i]
		sy += ys[i]
		sxx += xs[i] * xs[i]
		sxy += xs[i] * ys[i]
	}
	den := n*sxx - sx*sx
	if den <= 1e-9*n*sxx {
		return 0, 0, false
	}
	a = (n*sxy - sx*sy) / den
	return a, (sy - a*sx) / n, true
}

func (r *runner) tiny(model string, maxOut int) groq.Request {
	return groq.Request{
		Model: model, ReasoningEffort: "low", MaxCompletionTokens: maxOut,
		Messages: []groq.Message{{Role: "user", Content: "[" + nonce() + "] Reply with the single word OK."}},
	}
}

// cachePrompt returns the same ~3,000-token prefix for the same tag, so the
// second send can hit Groq's prompt cache. Only the question at the end differs.
func (r *runner) cachePrompt(model, tag, question string) groq.Request {
	sum := sha256.Sum256([]byte(tag))
	rng := rand.New(rand.NewPCG(binary.LittleEndian.Uint64(sum[:8]), binary.LittleEndian.Uint64(sum[8:16])))
	return r.build(model, "[cache-test "+tag+"] "+systemPrompt, 3000, question, "low", 256, rng)
}
