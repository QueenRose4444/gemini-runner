package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/config"
)

func TestUnknownKeys(t *testing.T) {
	cases := []struct {
		name string
		json string
		want []string
	}{
		{"none", `{"model":"m","ask":{"via":"deny","gemini":{"model":"g"}},"extraSafe":[]}`, nil},
		{"schema key is known", `{"$schema":"https://example.invalid/s.json","model":"m"}`, nil},
		{"top level", `{"extraSafes":[]}`, []string{`unknown key "extraSafes"`}},
		{"nested", `{"ask":{"modle":"x","gemini":{"effort":"low","level":1}}}`,
			[]string{`unknown key "ask.gemini.level"`, `unknown key "ask.modle"`}},
		{"review and rules", `{"review":{"vai":"none"},"rules":{"safes":[]}}`,
			[]string{`unknown key "review.vai"`, `unknown key "rules.safes"`}},
		{"list items", `{"mcp":{"servers":[{"name":"a"},{"name":"b","comand":"x"}],"alow":[]}}`,
			[]string{`unknown key "mcp.alow"`, `unknown key "mcp.servers[1].comand"`}},
		{"free-form maps are not checked", `{"mcp":{"servers":[{"name":"a","env":{"ANY_NAME":"1"},"headers":{"X-Any":"1"}}]}}`, nil},
		{"different letter case", `{"Model":"m"}`, []string{`unknown key "Model" (it is read as "model"; use that spelling)`}},
		{"wrong type is left to the JSON decoder", `{"ask":"deny","mcp":{"servers":{"a":1}}}`, nil},
		{"not JSON", `{nope`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := config.UnknownKeys([]byte(tc.json))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoadCheckedWarnsButLoads(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"model":"m1","extraSafes":["x"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, warnings, err := config.LoadChecked(p)
	if err != nil {
		t.Fatalf("LoadChecked: %v", err)
	}
	if c.Model != "m1" {
		t.Fatalf("the known key was not used: model=%q", c.Model)
	}
	if len(warnings) != 1 || warnings[0] != `unknown key "extraSafes"` {
		t.Fatalf("warnings = %q", warnings)
	}
	// Load ignores the warnings and still works
	if c2, err := config.Load(p); err != nil || c2.Model != "m1" {
		t.Fatalf("Load: %v model=%q", err, c2.Model)
	}
}
