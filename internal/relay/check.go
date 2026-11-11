package relay

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	chunkIDRe = regexp.MustCompile(`\d{4}\.\d{4,5}v\d+#\d+`)
	// A bracket group holding at least one chunk id: [1706.03762v7#0033] or
	// [1706.03762v7#0033; 1706.03762v7#0030].
	citationRe = regexp.MustCompile(`\[[^\[\]]*\d{4}\.\d{4,5}v\d+#\d+[^\[\]]*\]`)
	numberRe   = regexp.MustCompile(`\d[\d,]*(?:\.\d+)?|\.\d+`)
	thousandRe = regexp.MustCompile(`^\d{1,3}(?:,\d{3})+(?:\.\d+)?$`)
	superMap   = strings.NewReplacer("⁰", "0", "¹", "1", "²", "2", "³", "3", "⁴", "4", "⁵", "5", "⁶", "6", "⁷", "7", "⁸", "8", "⁹", "9",
		"⁻", "-", "−", "-", "–", "-", "—", "-")
)

// Citations returns the chunk ids cited in text, in order, without repeats.
func Citations(text string) []string {
	var ids []string
	for _, g := range citationRe.FindAllString(text, -1) {
		for _, id := range chunkIDRe.FindAllString(g, -1) {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// Numbers returns the numbers in text, normalised so the same value
// written two ways compares equal: thousands separators dropped ("4,000" ->
// "4000"), trailing decimal zeros dropped ("2.7570" -> "2.757", "41.0" ->
// "41"), a bare ".85" written "0.85", superscripts read as digits.
func Numbers(text string) []string {
	text = superMap.Replace(text)
	var out []string
	for _, m := range numberRe.FindAllString(text, -1) {
		m = strings.TrimRight(m, ",")
		parts := []string{m}
		if strings.Contains(m, ",") && !thousandRe.MatchString(m) {
			parts = strings.Split(m, ",") // a list such as "1,2" is two numbers
		}
		for _, p := range parts {
			if p == "" {
				continue
			}
			if thousandRe.MatchString(p) {
				p = strings.ReplaceAll(p, ",", "")
			}
			if strings.HasPrefix(p, ".") {
				p = "0" + p
			}
			if strings.Contains(p, ".") {
				p = strings.TrimRight(strings.TrimRight(p, "0"), ".")
			}
			out = append(out, p)
		}
	}
	return out
}

type sentence struct {
	text string   // without citation groups
	ids  []string // cited in the sentence, including a group just after its full stop
}

// sentences splits a draft at ., ! or ? followed by a space (so "3.5" stays
// whole) and at line breaks. A citation group that opens a sentence belongs
// to the one before it ("... 4000. [id] Next ...").
func sentences(text string) []sentence {
	var raw []string
	var b strings.Builder
	rs := []rune(text)
	for i, r := range rs {
		b.WriteRune(r)
		end := r == '\n' || ((r == '.' || r == '!' || r == '?') && (i+1 == len(rs) || unicode.IsSpace(rs[i+1])))
		if end {
			raw = append(raw, b.String())
			b.Reset()
		}
	}
	raw = append(raw, b.String())
	var out []sentence
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		// Move leading citation groups to the previous sentence.
		for len(out) > 0 {
			loc := citationRe.FindStringIndex(s)
			if loc == nil || loc[0] != 0 {
				break
			}
			out[len(out)-1].ids = append(out[len(out)-1].ids, Citations(s[:loc[1]])...)
			s = strings.TrimSpace(s[loc[1]:])
		}
		if s == "" {
			continue
		}
		out = append(out, sentence{text: citationRe.ReplaceAllString(s, " "), ids: Citations(s)})
	}
	return out
}

// CheckDraft runs the free checks on a draft before the verify call:
//   - it cites at least one chunk, and every chunk it cites was retrieved;
//   - every number in it appears in a chunk cited in the same sentence.
//
// Numbers that also appear in the question are allowed, since restating the
// question ("Table 5", "33M parameters") invents nothing. Returns the
// problems found; none means the draft passed.
func CheckDraft(draft, question string, retrieved map[string]Chunk) []string {
	draft = strings.TrimSpace(draft)
	if draft == "" {
		return []string{"the draft is empty"}
	}
	var problems []string
	ids := Citations(draft)
	if len(ids) == 0 {
		problems = append(problems, "the draft cites no passage; every fact needs a [chunk-id] citation")
	}
	for _, id := range ids {
		if _, ok := retrieved[id]; !ok {
			problems = append(problems, fmt.Sprintf("[%s] is not one of the retrieved passages", id))
		}
	}
	allowed := map[string]bool{}
	for _, n := range Numbers(question) {
		allowed[n] = true
	}
	chunkNums := map[string]map[string]bool{}
	numsOf := func(id string) map[string]bool {
		if m, ok := chunkNums[id]; ok {
			return m
		}
		m := map[string]bool{}
		for _, n := range Numbers(retrieved[id].Text) {
			m[n] = true
		}
		chunkNums[id] = m
		return m
	}
	for _, s := range sentences(draft) {
		for _, n := range Numbers(s.text) {
			if allowed[n] {
				continue
			}
			var cited []string
			found := false
			for _, id := range s.ids {
				if _, ok := retrieved[id]; !ok {
					continue
				}
				cited = append(cited, id)
				if numsOf(id)[n] {
					found = true
				}
			}
			switch {
			case found:
			case len(cited) == 0:
				problems = append(problems, fmt.Sprintf("the number %s in %q has no citation to a retrieved passage", n, clip(s.text, 120)))
			default:
				problems = append(problems, fmt.Sprintf("the number %s in %q is not in the cited passage %s", n, clip(s.text, 120), strings.Join(cited, ", ")))
			}
		}
	}
	return slices.Compact(problems)
}

// GuardParts drops every part that holds a number the question doesn't.
// The understand step rephrases the question; it must not answer it, and
// a number it adds can only come from memory (Q01's parts were ["4000"]).
// Numbers compare as in CheckDraft: "4,000" = "4000", trailing zeros dropped.
func GuardParts(parts []string, question string) (kept, dropped []string) {
	inQuestion := map[string]bool{}
	for _, n := range Numbers(question) {
		inQuestion[n] = true
	}
	for _, p := range parts {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		ok := true
		for _, n := range Numbers(p) {
			if !inQuestion[n] {
				ok = false
				break
			}
		}
		if ok {
			kept = append(kept, p)
		} else {
			dropped = append(dropped, p)
		}
	}
	return kept, dropped
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
