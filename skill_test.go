package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// skillHome points the user's home at a temporary folder.
func skillHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestSetupClaudeKeepsAnEditedSkill(t *testing.T) {
	home := skillHome(t)
	p := filepath.Join(home, ".claude", "skills", "gemini-runner", "SKILL.md")

	if err := cmdSetupClaude([]string{"--quiet"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != string(claudeSkill) {
		t.Fatalf("first install wrong: %v", err)
	}

	// running it again with no edits is fine and leaves no .new file
	if err := cmdSetupClaude([]string{"--quiet"}); err != nil {
		t.Fatal(err)
	}
	if fileExists(p + ".new") {
		t.Fatal("SKILL.md.new written for an unedited skill")
	}

	// the user edits it
	edited := string(claudeSkill) + "\nMy own rule: always say hello.\n"
	if err := os.WriteFile(p, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdSetupClaude(nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != edited {
		t.Fatal("the edited skill was overwritten")
	}
	if got, err := os.ReadFile(p + ".new"); err != nil || string(got) != string(claudeSkill) {
		t.Fatalf("SKILL.md.new missing or wrong: %v", err)
	}

	// --force replaces it and removes the .new file
	if err := cmdSetupClaude([]string{"--force", "--quiet"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != string(claudeSkill) {
		t.Fatal("--force did not replace the edited skill")
	}
	if fileExists(p + ".new") {
		t.Fatal("SKILL.md.new left behind after --force")
	}
}

func TestSetupClaudeSaysSoWhenQuietKeepsAnEdit(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, "SKILL.md")
	if err := os.WriteFile(p, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := installSkill(&out, p, []byte("bundled"), false, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Kept your edited Claude Code skill") || !strings.Contains(out.String(), "--force") {
		t.Fatalf("quiet run hid the kept edit: %q", out.String())
	}
}

func TestSetupClaudeReplacesAnOlderBundledSkill(t *testing.T) {
	p := filepath.Join(t.TempDir(), "SKILL.md")
	old := "text of an earlier release\r\n"
	bundledSkillHashes[hashSkill([]byte(old))] = "test"
	defer delete(bundledSkillHashes, hashSkill([]byte(old)))
	if err := os.WriteFile(p, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := installSkill(&strings.Builder{}, p, []byte("bundled"), false, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != "bundled" {
		t.Fatalf("an unedited older skill was not replaced: %q", got)
	}
	if fileExists(p + ".new") {
		t.Fatal("SKILL.md.new written for an unedited older skill")
	}
}

func TestClassifySkillIgnoresLineEndings(t *testing.T) {
	if classifySkill([]byte("a\r\nb\r\n"), []byte("a\nb\n")) != skillCurrent {
		t.Fatal("CRLF copy of the bundled text should count as current")
	}
	if classifySkill([]byte("a\nc\n"), []byte("a\nb\n")) != skillEdited {
		t.Fatal("different text should count as edited")
	}
}

func TestSetupClaudeRefusesMissingProject(t *testing.T) {
	skillHome(t)
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	for _, args := range [][]string{{"--project", missing}, {"--project", missing, "--remove"}} {
		err := cmdSetupClaude(args)
		if err == nil || codeOf(err) != exitUsage {
			t.Fatalf("%v: err = %v, want a usage error", args, err)
		}
	}
	if fileExists(missing) {
		t.Fatal("the missing project folder was created")
	}
}
