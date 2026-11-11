package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"the-relay/internal/groq"
)

// Cache keeps each successful model response under a hash of (model,
// messages, params), so a rerun after a bug doesn't spend budget twice.
// Real and stand-in responses live in separate directories, so a stand-in
// reply can never be served as a real one.
type Cache struct {
	dir         string
	read, write bool
}

// NewCache: mode readwrite reuses and stores; write only stores (for timing
// runs, where a hit would fake a latency); off does neither.
func NewCache(cfg CacheConfig, source string) *Cache {
	c := &Cache{dir: filepath.Join(cfg.Dir, source)}
	switch cfg.Mode {
	case "readwrite":
		c.read, c.write = true, true
	case "write":
		c.write = true
	}
	return c
}

// CacheKey hashes exactly what is sent to the provider.
func CacheKey(r groq.Request) string {
	params := map[string]any{"stream": true}
	if r.MaxCompletionTokens > 0 {
		params["max_completion_tokens"] = r.MaxCompletionTokens
	}
	if r.ReasoningEffort != "" {
		params["reasoning_effort"] = r.ReasoningEffort
	}
	if r.IncludeUsage {
		params["include_usage"] = true
	}
	b, _ := json.Marshal(struct {
		Model    string         `json:"model"`
		Messages []groq.Message `json:"messages"`
		Params   map[string]any `json:"params"` // marshalled with sorted keys
	}{r.Model, r.Messages, params})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (c *Cache) path(key string) string { return filepath.Join(c.dir, key[:2], key+".json") }

func (c *Cache) Reads() bool  { return c != nil && c.read }
func (c *Cache) Writes() bool { return c != nil && c.write }

// Get returns a stored response.
func (c *Cache) Get(key string) (*groq.Record, bool) {
	if c == nil || !c.read {
		return nil, false
	}
	b, err := os.ReadFile(c.path(key))
	if err != nil {
		return nil, false
	}
	var rec groq.Record
	if json.Unmarshal(b, &rec) != nil {
		return nil, false
	}
	return &rec, true
}

// Cacheable: a complete, successful stream. Errors, limits, timeouts and
// truncated replies are never stored.
func Cacheable(rec *groq.Record) bool {
	return rec.Status == 200 && rec.TransportError == "" && rec.TimedOut == "" &&
		!hasStreamError(rec) && rec.FinishReason == "stop"
}

// hasStreamError: a record read back from disk carries "stream_error": null,
// which is no error.
func hasStreamError(rec *groq.Record) bool {
	s := strings.TrimSpace(string(rec.StreamError))
	return s != "" && s != "null"
}

// Put stores rec if it is cacheable. The file is written then renamed, so a
// crash never leaves half a response.
func (c *Cache) Put(key string, rec *groq.Record) error {
	if c == nil || !c.write || !Cacheable(rec) {
		return nil
	}
	p := c.path(key)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	// A temp file of its own, so two identical calls in one burst can't
	// write into each other's file.
	f, err := os.CreateTemp(filepath.Dir(p), key+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if err := errors.Join(werr, f.Close()); err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	if err := os.Rename(f.Name(), p); err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}
