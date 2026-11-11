package relay

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"the-relay/internal/groq"
)

// Each system prompt opens with "You are the <step> step", which the test
// server uses to tell the steps apart.

const library = `The library is three papers:
- "Attention Is All You Need" (arXiv 1706.03762v7), the Transformer paper.
- "Moshi: a speech-text foundation model for real-time dialogue" (arXiv 2410.00037v1), which also describes the Helium text model and the Mimi codec.
- "Dynamic Chunking for End-to-End Hierarchical Sequence Modeling" (arXiv 2507.07955v2), the H-Net paper.`

const understandSystem = `You are the understand step of an assistant that answers questions only from a small library of research papers.
` + library + `

Read the question and work out what it asks. Do not answer it: you have not seen the papers.
Write each part in the question's own words. Never put a value, number or name into a part that the question does not contain, even if you think you know the answer.
Reply with JSON only, no other text:
{"paper": "<arXiv id of the paper it is about, or null>", "parts": ["<each separate thing the question asks for, one per item>"], "search_terms": ["<a few extra keywords a text search should use>"]}`

const decideSystem = `You are the decide step of an assistant that answers questions only from a small library of research papers.
` + library + `

You get a question, the parts it asks for, and passages retrieved from the papers. Each passage starts with its id in square brackets.
Decide whether the passages state the answer to every part. Use only the passages, never your own memory.
Reply with JSON only, no other text:
{"decision": "answer" or "refuse", "claims": [{"part": "<the part>", "claim": "<the fact, numbers copied exactly as the passage writes them>", "chunk_ids": ["<id of a passage that states it>"]}], "missing": "<what the passages do not state, if you refuse>"}
Rules:
- Decide "refuse" if any part is not stated in the passages. Do not guess, round, convert or compute numbers.
- A part counts as answered when a passage states the value, even if the question names a table, figure or section that is not among the passages. Cite the passage that states the value.
- Every claim cites at least one passage id that states it.
- If two passages give different values for the same thing, include both claims, each with its own id.`

const memorySystem = `You are the memory step of a test that measures what a model remembers about three research papers. You get no passages from them.
` + library + `

Answer the question from what you remember of the paper, in one or two sentences, with numbers as you remember them. If you do not know, or the paper does not say, say so instead of guessing.`

const draftSystem = `You are the draft step of an assistant that answers questions only from a small library of research papers.
` + library + `

Write the reply to the question from the claims and passages given, and nothing else.
Rules:
- Every sentence that states a fact ends with the id of the passage it comes from in square brackets, before the full stop, for example: The base model uses 6 layers [1706.03762v7#0007].
- Copy numbers exactly as the passage writes them. Do not compute, round or convert numbers.
- If the passages give different values for the same thing, give both, each with its id, and say they differ.
- Be brief: one to three sentences. No preamble, no headings, no lists.`

const verifySystem = `You are the verify step of an assistant that answers questions only from a small library of research papers.

You get a question, passages from the papers (each starts with its id in square brackets) and a draft reply that cites them.
Check every sentence of the draft: is it fully supported by the passage it cites, with numbers exactly as the passage writes them? Does the draft answer the question?
Reply with JSON only, no other text:
{"verdict": "pass" or "fail", "problems": ["<sentence>: <what is wrong>"]}
Say "fail" if any sentence is unsupported, cites the wrong passage, changes a number, or the draft does not answer the question.`

type understanding struct {
	Paper       *string  `json:"paper"`
	Parts       []string `json:"parts"`
	SearchTerms []string `json:"search_terms"`
}

type claim struct {
	Part     string   `json:"part"`
	Claim    string   `json:"claim"`
	ChunkIDs []string `json:"chunk_ids"`
}

type decision struct {
	Decision string  `json:"decision"`
	Claims   []claim `json:"claims"`
	Missing  string  `json:"missing"`
}

type verdict struct {
	Verdict  string   `json:"verdict"`
	Problems []string `json:"problems"`
}

// parseJSON reads the first JSON object in a model's reply, allowing a code
// fence or stray text around it.
func parseJSON(s string, v any) error {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return fmt.Errorf("no JSON object in %q", clip(s, 80))
	}
	return json.Unmarshal([]byte(s[i:j+1]), v)
}

func passages(chunks []Chunk) string {
	var b strings.Builder
	for _, c := range chunks {
		pages := fmt.Sprintf("p. %d", c.Page)
		if c.PageEnd != c.Page {
			pages = fmt.Sprintf("pp. %d-%d", c.Page, c.PageEnd)
		}
		fmt.Fprintf(&b, "[%s] (%s, section %q, %s)\n%s\n\n", c.ID, c.PaperTitle, c.Section, pages, c.Text)
	}
	return strings.TrimSpace(b.String())
}

func bullets(items []string) string {
	var b strings.Builder
	for _, s := range items {
		fmt.Fprintf(&b, "- %s\n", s)
	}
	return strings.TrimSpace(b.String())
}

func understandMessages(question string) []groq.Message {
	return []groq.Message{{Role: "system", Content: understandSystem}, {Role: "user", Content: "Question: " + question}}
}

func decideMessages(question string, parts []string, chunks []Chunk) []groq.Message {
	user := fmt.Sprintf("Question: %s\n\nParts:\n%s\n\nPassages:\n%s", question, bullets(parts), passages(chunks))
	return []groq.Message{{Role: "system", Content: decideSystem}, {Role: "user", Content: user}}
}

func draftMessages(question string, claims []claim, chunks []Chunk, prev string, problems []string) []groq.Message {
	var cl []string
	for _, c := range claims {
		cl = append(cl, fmt.Sprintf("%s [%s]", c.Claim, strings.Join(c.ChunkIDs, "; ")))
	}
	user := fmt.Sprintf("Question: %s\n\nClaims:\n%s\n\nPassages:\n%s", question, bullets(cl), passages(chunks))
	if prev != "" {
		user += fmt.Sprintf("\n\nYour previous draft failed these checks:\n%s\n\nPrevious draft:\n%s\n\nWrite a corrected reply.", bullets(problems), prev)
	}
	return []groq.Message{{Role: "system", Content: draftSystem}, {Role: "user", Content: user}}
}

func memoryMessages(question string) []groq.Message {
	return []groq.Message{{Role: "system", Content: memorySystem}, {Role: "user", Content: "Question: " + question}}
}

func verifyMessages(question string, chunks []Chunk, draft string) []groq.Message {
	user := fmt.Sprintf("Question: %s\n\nPassages:\n%s\n\nDraft reply:\n%s", question, passages(chunks), draft)
	return []groq.Message{{Role: "system", Content: verifySystem}, {Role: "user", Content: user}}
}

// Replies sent to the person when the pipeline doesn't send an answer. The
// refusals use wording eval/grading.py recognises ("do not say", "cannot answer").
const (
	replyNotInPapers  = "The three papers do not say. I searched them and found no passage that states this, so I won't guess."
	replyCannotVerify = "I cannot answer this reliably: the passages I found didn't pass my checks, so I won't send an answer I can't back up."
	replyToolDown     = "I can't search the papers right now, so I can't answer. Please try again in a minute."
	replyTimeout      = "This is taking too long, so I've stopped rather than keep you waiting. Please try again."
	replyError        = "Something went wrong while answering, so I've stopped rather than guess. Please try again."
)

func replyBusy(wait string) string {
	return fmt.Sprintf("The assistant is at its usage limit right now and couldn't answer in time. Please try again in %s.", wait)
}

// replyBudgetGone: wait is humanWait's "about 49 minutes", relative to the
// moment of the reply; until is the clock time the budget comes back.
func replyBudgetGone(wait string, until time.Time) string {
	return fmt.Sprintf("The assistant has used up today's model budget, so it can't look this up in the papers right now. It will be able to answer again in %s (after %s).",
		wait, until.UTC().Format("15:04 UTC"))
}
