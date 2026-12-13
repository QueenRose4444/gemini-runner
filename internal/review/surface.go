package review

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/policy"
	"github.com/QueenRose4444/gemini-runner/internal/proc"
	"github.com/QueenRose4444/gemini-runner/internal/text"
)

// Surface modes: which files decide what a safe-listed build or test command
// runs. Once one changed during the job, those commands go to the judge with
// the diff instead of running at once.
const (
	SurfaceOff    = "off"
	SurfaceConfig = "config" // build scripts, package scripts, tool config
	SurfaceTests  = "tests"  // config plus test files
)

// configNames: build and tool config that changes what a command runs.
var configNames = map[string]bool{
	"package.json": true, ".npmrc": true, ".yarnrc": true, ".yarnrc.yml": true,
	"pnpm-workspace.yaml": true, ".pnpmfile.cjs": true,
	"pytest.ini": true, "pyproject.toml": true, "setup.cfg": true, "setup.py": true,
	"tox.ini": true, "conftest.py": true, "noxfile.py": true,
	"cargo.toml": true, "build.rs": true, "rust-toolchain": true, "rust-toolchain.toml": true,
	"go.mod": true, "go.work": true, // a toolchain line downloads and runs a Go toolchain
	"makefile": true, "gnumakefile": true, "justfile": true,
	".golangci.yml": true, ".golangci.yaml": true, ".golangci.toml": true, ".golangci.json": true,
	".custom-gcl.yml": true, ".babelrc": true,
}

// configPrefixes: JavaScript tool configs, which are code (jest.config.ts, ...).
var configPrefixes = []string{"jest.config.", "vitest.config.", "vite.config.", "babel.config.",
	"webpack.config.", "rollup.config.", "eslint.config.", ".eslintrc", "playwright.config."}

// Folders not searched are policy.UnwatchedDirs (dependencies and big build
// output); the policy asks before a safe-listed command runs in one.

// maxSurfaceBody: larger files are hashed but their old text is not kept.
const maxSurfaceBody = 256 << 10

// maxFallback: how much of a file's new text is shown when git cannot diff it.
const maxFallback = 4000

func isSurface(rel, mode string) bool {
	name := strings.ToLower(filepath.Base(rel))
	dir := strings.ToLower(filepath.ToSlash(filepath.Dir(rel)))
	if configNames[name] || dir == ".cargo" || strings.HasSuffix(dir, "/.cargo") {
		return true
	}
	for _, p := range configPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	if mode != SurfaceTests {
		return false
	}
	if strings.HasSuffix(name, "_test.go") || strings.HasPrefix(name, "test_") && strings.HasSuffix(name, ".py") ||
		strings.HasSuffix(name, "_test.py") || strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") {
		return true
	}
	for _, part := range strings.Split(dir, "/") {
		if part == "tests" || part == "__tests__" {
			return true
		}
	}
	return false
}

type surfaceFile struct {
	size int64
	mod  time.Time
	hash string
	body []byte // nil when too large
}

// Surface is the start state of the execution-surface files.
type Surface struct {
	root  string
	mode  string
	files map[string]surfaceFile
}

// TakeSurface records the surface files under root. A nil Surface (mode off)
// reports no changes.
func TakeSurface(root, mode string) *Surface {
	if mode == SurfaceOff {
		return nil
	}
	if mode != SurfaceTests {
		mode = SurfaceConfig
	}
	s := &Surface{root: root, mode: mode}
	s.files = s.scan(nil)
	return s
}

// scan reads the surface files; files whose size and time match prev keep
// prev's hash without being read again.
func (s *Surface) scan(prev map[string]surfaceFile) map[string]surfaceFile {
	m := map[string]surfaceFile{}
	_ = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != s.root && policy.UnwatchedDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil || !isSurface(rel, s.mode) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if old, ok := prev[rel]; ok && old.size == fi.Size() && old.mod.Equal(fi.ModTime()) {
			m[rel] = old
			return nil
		}
		f := surfaceFile{size: fi.Size(), mod: fi.ModTime()}
		if b, err := os.ReadFile(p); err == nil {
			h := sha256.Sum256(b)
			f.hash = hex.EncodeToString(h[:])
			if len(b) <= maxSurfaceBody {
				f.body = b
			}
		}
		m[rel] = f
		return nil
	})
	return m
}

// minFileDiff is the least diff room one changed file gets; with more
// changed files than maxDiff/minFileDiff the rest are named without a diff.
const minFileDiff = 800

// Changed lists the surface files added, changed or removed since the start,
// a diff of them (about maxDiff bytes, shared between the files so that one
// big file cannot push the others out), and a key that is the same for the
// same set of changes, so an approval can be reused.
func (s *Surface) Changed(maxDiff int) (files []string, diff, key string) {
	if s == nil {
		return nil, "", ""
	}
	now := s.scan(s.files)
	for rel, f := range now {
		if old, ok := s.files[rel]; !ok || old.hash != f.hash {
			files = append(files, rel)
		}
	}
	for rel := range s.files {
		if _, ok := now[rel]; !ok {
			files = append(files, rel)
		}
	}
	if len(files) == 0 {
		return nil, "", ""
	}
	sort.Strings(files)
	h := sha256.New()
	shown := len(files)
	if limit := maxDiff / minFileDiff; shown > limit {
		shown = max(limit, 1)
	}
	pieces := make([]string, len(files))
	for i, rel := range files {
		old, had := s.files[rel]
		cur, has := now[rel]
		fmt.Fprintf(h, "%s\x00%s\x00%s\n", rel, old.hash, cur.hash)
		name := filepath.ToSlash(rel)
		switch {
		case i >= shown:
			pieces[i] = fmt.Sprintf("--- %s: changed (diff left out: too many changed files)\n", name)
		case !has:
			pieces[i] = fmt.Sprintf("--- %s: deleted\n", name)
		case had && old.body == nil || cur.body == nil && cur.size > maxSurfaceBody:
			pieces[i] = fmt.Sprintf("--- %s: changed (too large to show)\n", name)
		default:
			pieces[i] = fileDiff(name, old.body, had, cur.body)
		}
	}
	room := shareRoom(pieces[:shown], maxDiff)
	var d strings.Builder
	for i, p := range pieces {
		if i < shown {
			p = clip(p, room[i])
			if !strings.HasSuffix(p, "\n") {
				p += "\n"
			}
		}
		d.WriteString(p)
	}
	return files, d.String(), hex.EncodeToString(h.Sum(nil))[:16]
}

// shareRoom splits budget bytes between the pieces fairly: a piece shorter
// than its share keeps all of it and leaves the rest to the others; each
// piece gets at least minFileDiff.
func shareRoom(pieces []string, budget int) []int {
	room := make([]int, len(pieces))
	order := make([]int, len(pieces))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return len(pieces[order[a]]) < len(pieces[order[b]]) })
	left := budget
	for k, i := range order {
		share := max(left/(len(order)-k), minFileDiff)
		room[i] = min(len(pieces[i]), share)
		left -= room[i]
	}
	return room
}

// fileDiff is a unified diff of one file's old and new text, made by git
// outside any repository: GIT_CEILING_DIRECTORIES stops git looking for a
// repository above the temp folder, so no repository config is read. When
// git is missing or fails, the start of the new text is shown instead.
func fileDiff(name string, old []byte, had bool, cur []byte) string {
	tmp, err := os.MkdirTemp("", "gemini-runner-diff-")
	if err != nil {
		return fmt.Sprintf("--- %s: changed (no diff: %v)\n", name, err)
	}
	defer os.RemoveAll(tmp)
	a, b := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	if had {
		_ = os.WriteFile(a, old, 0o600)
	} else {
		a = os.DevNull
	}
	_ = os.WriteFile(b, cur, 0o600)
	cmd := exec.Command("git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.quotepath=false",
		"diff", "--no-index", "--no-ext-diff", "--no-textconv", "--text", "--no-color", "--", a, b)
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(tmp))
	proc.Hide(cmd)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) || len(out) == 0 {
		// exit status 1 only says the files differ; anything else is a failure
		why := "git printed nothing"
		if err != nil {
			why = err.Error()
		}
		return fmt.Sprintf("--- %s: changed (no diff: %s); its new text:\n%s\n", name, why, text.Clip(string(cur), maxFallback))
	}
	diffText := string(out)
	// name the project file instead of the temp copies
	lines := strings.Split(diffText, "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			lines[i] = "diff " + name
		case strings.HasPrefix(l, "--- ") && l != "--- /dev/null":
			lines[i] = "--- a/" + name
		case strings.HasPrefix(l, "+++ "):
			lines[i] = "+++ b/" + name
		}
	}
	return strings.Join(lines, "\n")
}
