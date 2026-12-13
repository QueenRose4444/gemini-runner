package policy_test

import (
	"path/filepath"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
)

// Gemini must not write agy's own config: a .agents/hooks.json runs its
// command on agy's next tool call with no permission request (measured on
// agy 1.5.22).
func TestAgentConfigEdits(t *testing.T) {
	root := t.TempDir()
	p, err := policy.New(config.Default().Rules, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]policy.Verdict{
		".agents/hooks.json":                         policy.Deny,
		filepath.Join(root, ".agents", "hooks.json"): policy.Deny,
		"sub/.agent/rules/x.md":                      policy.Deny,
		"_agents/skills/x/SKILL.md":                  policy.Deny,
		"GEMINI.md":                                  policy.Deny,
		"docs/AGENTS.md":                             policy.Deny,
		".Agents./hooks.json":                        policy.Deny,
		"main.go":                                    policy.Allow,
		"docs/agents-guide.md":                       policy.Allow,
		"agents/x.go":                                policy.Allow,
	} {
		if got := p.Edit(path); got.Verdict != want {
			t.Errorf("Edit(%q) = %s (%s), want %s", path, got.Verdict, got.Reason, want)
		}
	}
	for line, want := range map[string]policy.Verdict{
		"go build -o .agents/hooks.json .": policy.Ask,
		"rm .agents/hooks.json":            policy.Deny,
		"go test ./...":                    policy.Allow,
	} {
		if got := p.Command(line); got.Verdict != want {
			t.Errorf("Command(%q) = %s (%s), want %s", line, got.Verdict, got.Reason, want)
		}
	}
	// a project inside a folder that happens to be called .agent is fine
	nested := filepath.Join(t.TempDir(), ".agent", "proj")
	p2, _ := policy.New(config.Default().Rules, []string{nested})
	if got := p2.Edit("main.go"); got.Verdict != policy.Allow {
		t.Errorf("root under .agent: %s (%s)", got.Verdict, got.Reason)
	}
	// the setting can send these edits to the judge instead
	r := config.Default().Rules
	r.AgentConfigEdits = "ask"
	p3, _ := policy.New(r, []string{root})
	if got := p3.Edit("AGENTS.md"); got.Verdict != policy.Ask {
		t.Errorf("ask mode: %s (%s)", got.Verdict, got.Reason)
	}
}
