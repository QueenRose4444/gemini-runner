package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/update"
)

//go:embed config.example.json
var suggestedConfig []byte

//go:embed skills/gemini-runner/SKILL.md
var claudeSkill []byte

// cmdUpdate exits 10 for "update --check" when an update is available.
func cmdUpdate(args []string) (int, error) {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	check := fs.Bool("check", false, "only check if a newer release is available (exit 10 if there is one, 0 if up to date)")
	force := fs.Bool("force", false, "reinstall even if already on the latest version")
	target := fs.String("version", "", "install a specific release tag (e.g. v0.1.0)")
	noSkill := fs.Bool("no-skill", false, "do not refresh an installed Claude Code skill")
	fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := update.Run(ctx, update.Options{
		CurrentVersion: versionString(),
		TargetVersion:  *target,
		CheckOnly:      *check,
		Force:          *force,
	})
	if err != nil {
		return exitError, err
	}
	if res.Updated && !*noSkill {
		if p, err := claudeSkillPath(""); err == nil {
			if _, err := os.Stat(p); err == nil {
				cmd := exec.Command(res.ExePath, "setup-claude", "--quiet")
				if out, err := cmd.CombinedOutput(); err != nil {
					fmt.Fprintf(os.Stderr, "warning: could not refresh Claude Code skill: %v (%s)\n", err, out)
				} else {
					fmt.Printf("Refreshed Claude Code skill (%s)\n", p)
				}
			}
		}
	}
	return updateExit(*check, res), nil
}

// updateExit is 10 when --check found an update, otherwise 0.
func updateExit(check bool, res update.Result) int {
	if check && res.Available {
		return exitUpdateAvail
	}
	return 0
}

func cmdConfig(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		configUsage()
		return nil
	}
	switch args[0] {
	case "path":
		p := config.DefaultPath()
		if p == "" {
			return errors.New("could not determine user config folder")
		}
		fmt.Println(p)
		return nil
	case "init":
		fs := flag.NewFlagSet("config init", flag.ExitOnError)
		force := fs.Bool("force", false, "overwrite an existing config file")
		ifMissing := fs.Bool("if-missing", false, "do nothing if a config file already exists")
		quiet := fs.Bool("quiet", false, "suppress informational output when skipped")
		outPath := fs.String("path", "", "destination file (default: user config path)")
		fs.Parse(args[1:])

		p := *outPath
		if p == "" {
			p = config.DefaultPath()
		}
		if p == "" {
			return errors.New("could not determine user config folder; pass --path")
		}
		if _, err := os.Stat(p); err == nil {
			if *ifMissing {
				if !*quiet {
					fmt.Printf("Kept existing config: %s\n", p)
				}
				return nil
			}
			if !*force {
				return fmt.Errorf("config already exists at %s (pass --force to overwrite with the suggested config)", p)
			}
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, suggestedConfig, 0o644); err != nil {
			return err
		}
		fmt.Printf("Wrote suggested config to %s\n", p)
		fmt.Println("Edit it freely to change models, effort, timeouts, or add extraSafe/extraDeny rules.")
		return nil
	case "show":
		fs := flag.NewFlagSet("config show", flag.ExitOnError)
		cfgPath := fs.String("config", "", "config file")
		fs.Parse(args[1:])
		c, err := loadConfig(*cfgPath)
		if err != nil {
			return err
		}
		c.Finish()
		b, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	default:
		configUsage()
		return fmt.Errorf("unknown config subcommand %q", args[0])
	}
}

func configUsage() {
	fmt.Fprint(os.Stderr, `gemini-runner config: manage your user configuration

  gemini-runner config path               print the default config file path
  gemini-runner config init [--force]     write a suggested config.json to customize
  gemini-runner config show [--config F]  print the effective merged config as JSON
`)
}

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

func cmdSetupClaude(args []string) error {
	fs := flag.NewFlagSet("setup-claude", flag.ExitOnError)
	project := fs.String("project", "", "install into <dir>/.claude/skills instead of ~/.claude/skills")
	remove := fs.Bool("remove", false, "remove the installed Claude Code skill")
	quiet := fs.Bool("quiet", false, "minimal output")
	fs.Parse(args)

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
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, claudeSkill, 0o644); err != nil {
		return err
	}
	if !*quiet {
		fmt.Printf("Installed Claude Code skill to %s\n", p)
		fmt.Println("Claude Code picks it up automatically (or invoke it with /gemini-runner).")
		fmt.Println("Optional: add a line to your CLAUDE.md if you want Claude to reach for it proactively:")
		fmt.Println(`  For well-defined coding tasks, delegate to Gemini via the gemini-runner skill and review before committing.`)
	}
	return nil
}
