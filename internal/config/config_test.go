package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/config"
)

func TestLoadMergesSuggestedConfigAndKeepsBuiltInRules(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	custom := `{
  "model": "gemini-4-hydrogen",
  "effort": "high",
  "ask": {
    "model": "haiku"
  },
  "extraSafe": ["make test"],
  "extraDeny": ["\\bterraform\\s+apply\\b"]
}`
	if err := os.WriteFile(p, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	c.Finish()

	if c.Model != "gemini-4-hydrogen" || c.Effort != "high" {
		t.Fatalf("override lost: model=%q effort=%q", c.Model, c.Effort)
	}
	// Unspecified fields in nested structs keep their defaults
	if c.Ask.Via != "claude" || c.Ask.Model != "haiku" || c.Ask.TimeoutSeconds != 90 {
		t.Fatalf("ask merge wrong: %+v", c.Ask)
	}
	if c.Review.Via != "claude" || c.Review.Model != "opus" {
		t.Fatalf("review defaults lost: %+v", c.Review)
	}
	// Built-in rules remain intact plus extraSafe/extraDeny
	if len(c.Rules.Safe) != len(config.DefaultSafe)+1 {
		t.Fatalf("safe count = %d, want %d", len(c.Rules.Safe), len(config.DefaultSafe)+1)
	}
	if len(c.Rules.Deny) != len(config.DefaultDeny)+1 {
		t.Fatalf("deny count = %d, want %d", len(c.Rules.Deny), len(config.DefaultDeny)+1)
	}
}
