package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

//go:embed skills/gemini-runner/SKILL.md
var claudeSkill []byte

// bundledSkillHashes are the SHA-256 hashes (of the text with LF line
// endings) of the SKILL.md files earlier releases shipped. An installed skill
// with one of these hashes was never edited, so setup-claude may replace it.
// When the bundled skill changes, add the hash of the version it replaces
// (hashSkill of `git show <commit>:skills/gemini-runner/SKILL.md`).
var bundledSkillHashes = map[string]string{
	"b2579415a4defc9ad646b4156e14ca0271caf24c923848ca5bde4b431036cb11": "an earlier release",
	"7023f40f998609181301fe5ffbb238cfa4db9bba5f02b8c65f12f83ed3ddcac3": "an earlier release",
	"d1066ff90ec46c6dd0c5974d3b231d5c74480fe77dcbfc828a6e0113797e24d2": "an earlier release",
	"52d1adeb9b0d3fec50de0fdaab35b5bc14959cc37be22f329600fdc32097e567": "an earlier release",
	"b9b809492d0ce26a6c430bab7416de5e166703d6468d3097367a49d1b16cdea8": "an earlier release",
	"34615a8ead1348cfbff286b233747dcb4d3263214cb27df82c4512afde00698f": "an earlier release",
}

// hashSkill is the SHA-256 of a skill file, ignoring CRLF line endings (an
// editor on Windows may have rewritten them).
func hashSkill(b []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

// skillState says how an installed SKILL.md relates to the bundled one.
type skillState int

const (
	skillCurrent skillState = iota // the same text as the bundled skill
	skillOld                       // a skill an earlier release shipped, unedited
	skillEdited                    // anything else: the user changed it
)

func classifySkill(installed, bundled []byte) skillState {
	h := hashSkill(installed)
	switch {
	case h == hashSkill(bundled):
		return skillCurrent
	case bundledSkillHashes[h] != "":
		return skillOld
	}
	return skillEdited
}

// claudeSkillPath is where setup-claude puts SKILL.md: under the user's home,
// or under projectDir when it is given.
func claudeSkillPath(projectDir string) (string, error) {
	if projectDir != "" {
		abs, err := filepath.Abs(projectDir)
		if err != nil {
			return "", err
		}
		return filepath.Join(abs, ".claude", "skills", "gemini-runner", "SKILL.md"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "skills", "gemini-runner", "SKILL.md"), nil
}

// checkProjectDir refuses a --project folder that does not exist, so a typo
// does not create a stray .claude folder.
func checkProjectDir(dir string) error {
	if dir == "" {
		return nil
	}
	st, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return usageErr("--project %q: that folder does not exist", dir)
	}
	if err != nil {
		return usageErr("--project %q: %v", dir, err)
	}
	if !st.IsDir() {
		return usageErr("--project %q is not a folder", dir)
	}
	return nil
}

func cmdSetupClaude(args []string) error {
	fs := flag.NewFlagSet("setup-claude", flag.ExitOnError)
	project := fs.String("project", "", "install into <dir>/.claude/skills instead of ~/.claude/skills (the folder must exist)")
	remove := fs.Bool("remove", false, "remove the installed Claude Code skill")
	force := fs.Bool("force", false, "replace an installed skill you have edited")
	quiet := fs.Bool("quiet", false, "minimal output")
	fs.Parse(args)

	if err := checkProjectDir(*project); err != nil {
		return err
	}
	p, err := claudeSkillPath(*project)
	if err != nil {
		return err
	}
	if *remove {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_ = os.Remove(filepath.Dir(p)) // only succeeds if empty
		if !*quiet {
			fmt.Printf("Removed Claude Code skill (%s)\n", p)
		}
		return nil
	}
	return installSkill(os.Stdout, p, claudeSkill, *force, *quiet)
}

// installSkill writes the bundled skill to p. A skill the user has edited is
// kept: the new text goes beside it as SKILL.md.new, and only force replaces
// the edited file.
func installSkill(w io.Writer, p string, bundled []byte, force, quiet bool) error {
	say := func(format string, a ...any) {
		if !quiet {
			fmt.Fprintf(w, format+"\n", a...)
		}
	}
	newPath := p + ".new"
	installed, err := os.ReadFile(p)
	switch {
	case err == nil:
		switch classifySkill(installed, bundled) {
		case skillCurrent:
			_ = os.Remove(newPath)
			say("The Claude Code skill is already up to date (%s)", p)
			return nil
		case skillEdited:
			if !force {
				if err := os.WriteFile(newPath, bundled, 0o644); err != nil {
					return err
				}
				// shown even with --quiet: the skill was not updated
				fmt.Fprintf(w, "Kept your edited Claude Code skill (%s).\n", p)
				fmt.Fprintf(w, "The current version is in %s; compare the two, or run setup-claude --force to replace yours.\n", newPath)
				return nil
			}
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, bundled, 0o644); err != nil {
		return err
	}
	_ = os.Remove(newPath)
	say("Installed Claude Code skill to %s", p)
	say("Claude Code picks it up automatically (or invoke it with /gemini-runner).")
	say("Optional: add a line to your CLAUDE.md if you want Claude to reach for it proactively:")
	say("  For well-defined coding tasks, delegate to Gemini via the gemini-runner skill and review before committing.")
	return nil
}
