package relay

import (
	"slices"
	"strings"
	"testing"
)

func TestNumbersNormalise(t *testing.T) {
	for in, want := range map[string][]string{
		"warmup_steps = 4,000 and 300,000 steps": {"4000", "300000"},
		"PPL 5.12, BLEU 25.40":                   {"5.12", "25.4"},
		"BLEU 41.0":                              {"41"},
		"a threshold (.85)":                      {"0.85"},
		"5 · 10−3 and N⁰ = 3":                    {"5", "10", "3", "0", "3"},
		"10 to 20%":                              {"10", "20"},
		"rows 1,2 and 3":                         {"1", "2", "3"},
	} {
		if got := Numbers(in); !slices.Equal(got, want) {
			t.Errorf("Numbers(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCitations(t *testing.T) {
	got := Citations("A [1706.03762v7#0033]. B [1706.03762v7#0030; 2410.00037v1#0014] and [spans: EN-DE] again [1706.03762v7#0033].")
	want := []string{"1706.03762v7#0033", "1706.03762v7#0030", "2410.00037v1#0014"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestCheckDraft(t *testing.T) {
	retrieved := map[string]Chunk{
		"1706.03762v7#0025": {ID: "1706.03762v7#0025", Text: "We used warmup_steps = 4000. The big models were trained for 300,000 steps (3.5 days)."},
		"1706.03762v7#0033": {ID: "1706.03762v7#0033", Text: "Table 3: ... big | 6 | 1024 | 4096 | 16 | 0.3 | 300K | 4.33 | 26.4 | 213"},
		"2507.07955v2#0051": {ID: "2507.07955v2#0051", Text: "with a learning rate of 5 · 10−3 for modules at the base-pair resolution"},
	}
	q := "In the H-Net paper's HG38 DNA results (Table 5), what final perplexity does the 33M model reach?"
	cases := []struct {
		name, draft string
		want        []string // substrings, one per expected problem; nil = passes
	}{
		{"number in the cited chunk", "It used warmup_steps = 4000 [1706.03762v7#0025].", nil},
		{"citation after the full stop", "It used warmup_steps = 4000. [1706.03762v7#0025]", nil},
		{"thousands separator", "It trained for 300000 steps [1706.03762v7#0025].", nil},
		{"two sentences, two chunks", "The big model has 213 million parameters [1706.03762v7#0033]. It trained for 3.5 days [1706.03762v7#0025].", nil},
		{"superscript exponent vs e-notation", "The learning rate is 5e-3 [2507.07955v2#0051].", nil},
		{"numbers from the question are allowed", "Table 5 does not cover a 33M model [1706.03762v7#0025].", nil},
		{"number from the wrong chunk", "The big model has 213 million parameters [1706.03762v7#0025].", []string{"number 213 in"}},
		{"invented number", "It used warmup_steps = 4096 [1706.03762v7#0025].", []string{"4096"}},
		{"citation only in the next sentence", "It used warmup_steps = 4000. It is cited later [1706.03762v7#0025].", []string{"number 4000 in \"It used warmup_steps = 4000.\" has no citation"}},
		{"uncited number", "It used 4000 warmup steps.", []string{"cites no passage", "4000"}},
		{"unretrieved chunk", "It used warmup_steps = 4000 [1706.03762v7#0999].", []string{"not one of the retrieved", "4000"}},
		{"empty", "  ", []string{"empty"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckDraft(tc.draft, q, retrieved)
			if len(got) != len(tc.want) {
				t.Fatalf("problems %q, want %d matching %q", got, len(tc.want), tc.want)
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("problem %d = %q, want it to mention %q", i, got[i], w)
				}
			}
		})
	}
}
