package runner

import (
	"encoding/json"
	"strings"
	"testing"
)

// The shape agy 1.6.1 returned from session/new on 2026-12-20 (trimmed).
const agy161Options = `[
 {"id":"model","currentValue":"gemini-4-neon","options":[
  {"value":"gemini-4-neon","name":"Gemini Neon"},
  {"value":"gemini-helium","name":"Gemini Helium"},
  {"value":"gemini-pro-orchestrator-neon","name":"Orchestrator (Neon)"}]},
 {"id":"thought_level","currentValue":"high","options":[
  {"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"}]},
 {"id":"grouped","options":[{"group":"g","options":[{"value":"a"},{"value":"b"}]}]}
]`

func TestCheckOffered(t *testing.T) {
	var opts []configOption
	if err := json.Unmarshal([]byte(agy161Options), &opts); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		id, v, wantErr string
	}{
		{"model", "gemini-helium", ""},
		{"model", "gemini-4-neon", ""},
		{"model", "gemini-5-nope", `--model "gemini-5-nope" is not offered by this agy; it offers: gemini-4-neon, gemini-helium, gemini-pro-orchestrator-neon`},
		{"thought_level", "xhigh", ""},
		{"thought_level", "max", `--effort "max" is not offered`},
		{"grouped", "b", ""},
		{"grouped", "c", `grouped "c" is not offered`},
		{"not-listed", "anything", ""},
	}
	for _, c := range cases {
		err := checkOffered(opts, c.id, c.v)
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s=%s: unexpected error %v", c.id, c.v, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s=%s: got %v, want %q", c.id, c.v, err, c.wantErr)
		}
	}
	if err := checkOffered(nil, "model", "x"); err != nil {
		t.Errorf("no list: %v", err)
	}
}
