package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"the-relay/internal/groq"
)

// TestHelperTool is not a test: the tool tests run the test binary itself
// as the retrieval tool, so no Python is needed. RELAY_HELPER picks what it does.
func TestHelperTool(t *testing.T) {
	switch os.Getenv("RELAY_HELPER") {
	case "":
		return
	case "echo":
		q, _ := io.ReadAll(os.Stdin)
		args := strings.Join(os.Args, " ")
		out, _ := json.Marshal(map[string]any{"results": []Chunk{{Rank: 1, ID: "1706.03762v7#0025", PaperID: "1706.03762v7",
			Page: 7, PageEnd: 7, Section: string(q), Text: args}}})
		fmt.Print(string(out))
	case "sleep":
		time.Sleep(10 * time.Second)
	case "crash":
		fmt.Fprint(os.Stderr, "Traceback: boom")
		os.Exit(3)
	}
	os.Exit(0)
}

func helperTool(t *testing.T, mode string) *ToolRetriever {
	t.Setenv("RELAY_HELPER", mode)
	return &ToolRetriever{Command: []string{os.Args[0], "-test.run=^TestHelperTool$", "--"},
		Setting: Setting{Name: "s512-ts-k5", Fields: "title_section", K: 5, IndexDir: "data/index/s512-o64"}}
}

func TestToolGetsQueryOnStdinAndSettingAsArgs(t *testing.T) {
	q := `What "end-to-end" latency? It's 'quoted' & odd`
	chunks, err := helperTool(t, "echo").Retrieve(context.Background(), q)
	if err != nil || len(chunks) != 1 {
		t.Fatalf("chunks %v err %v", chunks, err)
	}
	if chunks[0].Section != q {
		t.Fatalf("the tool read %q from stdin", chunks[0].Section)
	}
	for _, a := range []string{"--index data/index/s512-o64", "--fields title_section", "--k 5", " -"} {
		if !strings.Contains(chunks[0].Text, a) {
			t.Errorf("args %q lack %q", chunks[0].Text, a)
		}
	}
}

func TestToolIsKilledAtItsTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := helperTool(t, "sleep").Retrieve(ctx, "q")
	var te *ToolError
	if !errors.As(err, &te) || !te.Timeout {
		t.Fatalf("err %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("the killed tool held the call for %v", el)
	}
}

func TestToolCrashKeepsStderr(t *testing.T) {
	_, err := helperTool(t, "crash").Retrieve(context.Background(), "q")
	var te *ToolError
	if !errors.As(err, &te) || te.Timeout || !strings.Contains(te.Msg, "boom") {
		t.Fatalf("err %v", err)
	}
}

// TestRealBM25Tool runs retrieval/bm25.py on the real index, when Python
// and data/index are present.
func TestRealBM25Tool(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("no python")
	}
	setting, err := ParseSetting("s512-ts-k5", filepath.Join(root, "data", "index"))
	if err != nil {
		t.Skip(err)
	}
	setting.IndexDir, _ = filepath.Rel(root, setting.IndexDir)
	tool := &ToolRetriever{Command: []string{"python", "-I", "retrieval/bm25.py"}, Setting: setting, Dir: root}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	chunks, err := tool.Retrieve(ctx, "What end-to-end latency does Moshi achieve in practice?")
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 5 || chunks[0].PaperID != "2410.00037v1" || chunks[0].Page != 1 {
		t.Fatalf("top chunk %+v of %d", chunks[0], len(chunks))
	}
}

// TestConfigFileMatchesTheProbe loads config/relay.json and checks its
// timeouts are the ones data/probe/probe.jsonl supports.
func TestConfigFileMatchesTheProbe(t *testing.T) {
	root := filepath.Join("..", "..")
	cfg, err := LoadConfig(filepath.Join(root, "config", "relay.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Source() != "real" {
		t.Fatalf("source %q for %s", cfg.Source(), cfg.BaseURL)
	}
	cfg.BaseURL = "http://127.0.0.1:8090/openai/v1"
	if cfg.Source() != "stand-in" {
		t.Fatal("changing only base_url must make it a stand-in run")
	}
	if cfg.VerifyContext != "retrieved" {
		t.Fatalf("verify_context %q: cited-only lets a Q16 draft citing 41.0 pass a verify that never sees 41.8", cfg.VerifyContext)
	}
	if cfg.Models.Understand != cfg.Models.Verify || cfg.Models.Understand == cfg.Models.Decide {
		t.Fatalf("understand and verify should share 20b, apart from 120b: %+v", cfg.Models)
	}
	b, err := os.ReadFile(filepath.Join(root, "data", "probe", "probe.jsonl"))
	if err != nil {
		t.Skip(err)
	}
	var recs []*groq.Record
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var r groq.Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, &r)
	}
	d, err := DeriveTimeouts(recs)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Timeouts.FirstTokenMS != d.FirstTokenMS || cfg.Timeouts.StallMS != d.StallMS || cfg.Timeouts.DecodeTokensPerS != d.DecodeTokensPerS {
		t.Fatalf("config timeouts %+v, probe supports first %d stall %d decode %.0f", cfg.Timeouts, d.FirstTokenMS, d.StallMS, d.DecodeTokensPerS)
	}
}

func TestParseSetting(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"s512-o64", "s256-o32"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, d, "chunks.jsonl"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := ParseSetting("s512-ts-k5", root)
	if err != nil || s.Size != 512 || s.Fields != "title_section" || s.K != 5 || filepath.Base(s.IndexDir) != "s512-o64" {
		t.Fatalf("%+v %v", s, err)
	}
	if s, err := ParseSetting("s256-tx-k10", root); err != nil || s.Fields != "text" || s.K != 10 {
		t.Fatalf("%+v %v", s, err)
	}
	if s, err := ParseSetting("none", root); err != nil || s.Name != SettingNone || s.IndexDir != "" {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"s1024-ts-k5", "s512-ts", "512-ts-k5", "s512-xx-k5", "s512-ts-k0"} {
		if _, err := ParseSetting(bad, root); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
