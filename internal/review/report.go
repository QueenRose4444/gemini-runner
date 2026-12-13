package review

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/text"
)

// permission is one line of events.jsonl with kind "permission".
type permission struct {
	T        float64 `json:"t"`
	Tool     string  `json:"tool"`
	Action   string  `json:"action"`
	Decision string  `json:"decision"`
	Reason   string  `json:"reason"`
	By       string  `json:"by"`
	Instead  string  `json:"instead"`
}

func readPermissions(jobDir string) []permission {
	f, err := os.Open(filepath.Join(jobDir, "events.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []permission
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var k struct{ Kind string }
		if json.Unmarshal(sc.Bytes(), &k) != nil || k.Kind != "permission" {
			continue
		}
		var p permission
		if json.Unmarshal(sc.Bytes(), &p) == nil {
			out = append(out, p)
		}
	}
	return out
}

// Report builds report.md.
func Report(jobDir, task string, st job.Status, b Baseline, c Changes, final string) string {
	var w strings.Builder
	fmt.Fprintf(&w, "# gemini-runner job %s\n\n", st.ID)
	fmt.Fprintf(&w, "| | |\n|---|---|\n")
	fmt.Fprintf(&w, "| State | **%s**%s |\n", st.State, ifs(st.Detail != "", " ("+st.Detail+")"))
	fmt.Fprintf(&w, "| Folder | `%s` |\n", st.Folder)
	fmt.Fprintf(&w, "| Model | %s, thinking %s, mode %s |\n", st.Model, st.Effort, st.Mode)
	fmt.Fprintf(&w, "| Time | %.0f s |\n", st.Seconds)
	u := st.Usage
	fmt.Fprintf(&w, "| Gemini tokens | %d total: %d input, %d output, %d cached read, %d thinking |\n", u.Total, u.Input, u.Output, u.CachedRead, u.Thought)
	fmt.Fprintf(&w, "| Prompts | %d |\n", st.Prompts)
	p := st.Permissions
	fmt.Fprintf(&w, "| Permissions | %d allowed, %d denied, %d asked (ask via %s%s) |\n", p.Allowed, p.Denied, p.Asked, st.Ask, ifs(p.AskedCost != "", ", "+p.AskedCost))
	if r := st.Review; r != nil {
		fmt.Fprintf(&w, "| Review | verdict **%s**, claude %s, %s, %.0f s (`review.md`) |\n", r.Verdict, r.Model, r.Cost, r.Seconds)
	}
	fmt.Fprintf(&w, "\n## Task\n\n%s\n", strings.TrimSpace(task))

	fmt.Fprintf(&w, "\n## Changes\n\n")
	switch {
	case len(c.Tampered) > 0:
		w.WriteString(tamperWarning(b, c.Tampered))
		if !b.Git {
			fmt.Fprintf(&w, "\n%s\n", b.Note)
		}
	case !b.Git:
		fmt.Fprintf(&w, "%s\n", b.Note)
	case len(c.Files) == 0:
		fmt.Fprintf(&w, "No files changed.\n")
	default:
		fmt.Fprintf(&w, "```\n%s\n```\n\nFull patch: `diff.patch` (against the folder's state when the job started).\n", c.Stat)
	}
	if b.Git && b.Note != "" {
		fmt.Fprintf(&w, "\nNote: %s\n", b.Note)
	}
	if len(c.Ignored) > 0 {
		fmt.Fprintf(&w, "\nGitignored files written during the job (not in the patch): %s%s\n",
			strings.Join(c.Ignored, ", "), ifs(c.IgnoredMore > 0, fmt.Sprintf(" and %d more", c.IgnoredMore)))
	}
	if len(b.Dirty) > 0 {
		fmt.Fprintf(&w, "\nAlready modified before the job (not in the patch unless changed again): %s\n", strings.Join(b.Dirty, ", "))
	}

	fmt.Fprintf(&w, "\n## Permission decisions\n\n")
	perms := readPermissions(jobDir)
	if len(perms) == 0 {
		fmt.Fprintf(&w, "None asked.\n")
	} else {
		fmt.Fprintf(&w, "| t (s) | Decision | Action | By | Reason |\n|---|---|---|---|---|\n")
		for _, x := range perms {
			reason := x.Reason
			if x.Instead != "" {
				reason += " Instead: " + x.Instead
			}
			fmt.Fprintf(&w, "| %.0f | %s | `%s` | %s | %s |\n", x.T, x.Decision, cell(x.Action, 140), cell(x.By, 40), cell(reason, 200))
		}
	}

	fmt.Fprintf(&w, "\n## Gemini's final reply\n\n%s\n", strings.TrimSpace(final))
	fmt.Fprintf(&w, "\nEverything Gemini said: `transcript.md`. Every event: `events.jsonl`. Raw ACP frames: `acp.jsonl`.\n")
	return w.String()
}

// tamperWarning says which git files changed and where to inspect them:
// entries for a nested repository start with its folder ("sub/dir: config"),
// the others belong to the job's own repository.
func tamperWarning(b Baseline, tampered []string) string {
	var own bool
	var nested []string
	seen := map[string]bool{}
	for _, t := range tampered {
		in := ""
		for rel := range b.Nested {
			if p := filepath.ToSlash(rel) + ": "; strings.HasPrefix(t, p) && len(rel) > len(in) {
				in = filepath.ToSlash(rel)
			}
		}
		switch {
		case in == "":
			own = true
		case !seen[in]:
			seen[in] = true
			nested = append(nested, in)
		}
	}
	var w strings.Builder
	fmt.Fprintf(&w, "**WARNING: git files changed during the job: %s.** They can make git run programs, so the runner ran no git command afterwards and did not start the review.", strings.Join(tampered, ", "))
	if own {
		where := b.GitDir
		if b.CommonDir != "" && !sameDir(b.CommonDir, b.GitDir) {
			where += "` and `" + b.CommonDir
		}
		if where == "" {
			where = filepath.Join(b.Top, ".git")
		}
		file := ""
		if _, ok := b.GitFiles[".git (file)"]; ok {
			file = fmt.Sprintf(" (and the `.git` file in `%s`)", b.Top)
		}
		fmt.Fprintf(&w, " Entries without a folder belong to the job's repository: inspect `%s`%s before running any git command in it.", where, file)
	}
	if len(nested) > 0 {
		sort.Strings(nested)
		fmt.Fprintf(&w, " Entries starting with a folder belong to the repository in that folder (inside `%s`): inspect the git folder of each (%s) before running any git command there.", b.Root, "`"+strings.Join(nested, "`, `")+"`")
	}
	w.WriteString("\n")
	return w.String()
}

func ifs(c bool, s string) string {
	if c {
		return s
	}
	return ""
}

func cell(s string, n int) string {
	s = text.OneLine(s, n)
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(s, "`", "'")
}
