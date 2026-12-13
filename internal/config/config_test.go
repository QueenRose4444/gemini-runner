package config_test

import (
	"os"
	"path/filepath"
	"strings"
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
	if c.Ask.Via != "gemini-then-claude" || c.Ask.Model != "haiku" || c.Ask.TimeoutSeconds != 90 ||
		c.Ask.Gemini.Model != "gemini-4-hydrogen" {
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

func loadJSON(t *testing.T, body string) config.Config {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAskTimeoutDefaultsByWhoAnswers(t *testing.T) {
	cases := []struct {
		name string
		json string
		via  string // overrides ask.via after Load, like --ask
		set  bool   // set ask.TimeoutSeconds after Load, like --ask-timeout
		want int
	}{
		{"claude keeps 90 s", `{}`, "", false, 90},
		{"file asks wait 30 min", `{"ask":{"via":"file"}}`, "", false, 1800},
		{"--ask file on the command line", `{}`, "file", false, 1800},
		{"file with the config's own timeout", `{"ask":{"via":"file","timeoutSeconds":120}}`, "", false, 120},
		{"file with an explicit 90 keeps 90", `{"ask":{"via":"file","timeoutSeconds":90}}`, "", false, 90},
		{"claude with a long timeout", `{"ask":{"timeoutSeconds":600}}`, "", false, 600},
		{"file with --ask-timeout", `{"ask":{"via":"file"}}`, "", true, 45},
		{"zero in the file is not a choice", `{"ask":{"via":"file","timeoutSeconds":0}}`, "", false, 1800},
		{"zero in the file for claude", `{"ask":{"timeoutSeconds":0}}`, "", false, 90},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := loadJSON(t, tc.json)
			if tc.via != "" {
				c.Ask.Via = tc.via
			}
			if tc.set {
				c.Ask.TimeoutSeconds, c.Ask.TimeoutSet = 45, true
			}
			c.Finish()
			if c.Ask.TimeoutSeconds != tc.want {
				t.Fatalf("timeout = %d, want %d", c.Ask.TimeoutSeconds, tc.want)
			}
		})
	}
}

func TestInstructions(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "rules.md"), []byte("  from the file\n"), 0o644)
	cfg := filepath.Join(dir, "config.json")
	os.WriteFile(cfg, []byte(`{"instructions":"inline","instructionsFile":"rules.md"}`), 0o644)
	c, err := config.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ReadInstructions()
	if err != nil || got != "inline\n\nfrom the file" {
		t.Fatalf("got %q, %v", got, err)
	}
	c.InstructionsFile = filepath.Join(dir, "missing.md")
	if _, err := c.ReadInstructions(); err == nil {
		t.Fatal("a missing instructions file must be an error")
	}
	c.InstructionsFile = ""
	c.Instructions = strings.Repeat("x", config.MaxInstructions+1)
	if _, err := c.ReadInstructions(); err == nil {
		t.Fatal("instructions over the limit must be an error")
	}
}
