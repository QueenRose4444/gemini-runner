package review

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/QueenRose4444/gemini-runner/internal/policy"
)

// agentFiles hashes agy's own config that a job could plant (hooks, rules,
// skills, plugins, GEMINI.md, AGENTS.md): every such file under root
// (dependency folders skipped), and the same names in each folder above
// root up to the repository top, which agy also reads. Keys are relative to
// root.
func agentFiles(root, top string) map[string]string {
	m := map[string]string{}
	add := func(p string) {
		if rel, err := filepath.Rel(root, p); err == nil {
			m[filepath.ToSlash(rel)] = hashFile(p)
		}
	}
	walk := func(start string, all bool) {
		_ = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := strings.ToLower(d.Name())
			if d.IsDir() {
				if p != start && policy.UnwatchedDirs[name] {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(start, p)
			if all || policy.IsAgentConfig(rel) {
				add(p)
			}
			return nil
		})
	}
	walk(root, false)
	if top == "" || relTo(top, root) == "" {
		return m
	}
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			name := strings.ToLower(e.Name())
			switch {
			case e.IsDir() && policy.AgentConfigDirs[name]:
				walk(filepath.Join(dir, e.Name()), true)
			case !e.IsDir() && policy.AgentConfigFiles[name]:
				add(filepath.Join(dir, e.Name()))
			}
		}
		if sameDir(dir, top) || filepath.Dir(dir) == dir {
			break
		}
	}
	return m
}

// AgentChanged lists agy config files added, changed or removed since the
// start. It only reads files.
func (b Baseline) AgentChanged() []string {
	if b.Root == "" {
		return nil
	}
	out := diffFiles("agy config: ", b.AgentFiles, agentFiles(b.Root, b.Top))
	sort.Strings(out)
	return out
}

// Hooks lists the agy hooks files that were there at the start: their
// commands run on agy's tool calls without asking the runner.
func (b Baseline) Hooks() []string {
	var out []string
	for f := range b.AgentFiles {
		if strings.EqualFold(filepath.Base(f), "hooks.json") {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}
