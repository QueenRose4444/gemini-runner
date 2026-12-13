// Package policy decides what to do with a permission request from the agent:
// allow it, deny it, or ask Claude.
//
// agy runs commands in Windows PowerShell, whose grammar (script blocks,
// (subexpressions), smart quotes, member calls, splatting) cannot be checked
// safely with patterns. So the rule is narrow on purpose: a command is
// allowed without asking only when it is a "plain" line (ASCII, a small
// character set, no quotes, no redirect except to $null or 2>&1), every
// segment is a bare program name matching the safe list, and every path-like
// argument is inside the project (never under .git). The deny list is checked
// first; everything that is neither denied nor plain-and-safe is asked.
package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// UnwatchedDirs are folders the runner does not search for build config or
// nested repositories (dependencies and big build output). A safe-listed
// command that runs in one, or names a path through one, is asked instead.
var UnwatchedDirs = map[string]bool{".git": true, "node_modules": true, "target": true,
	".venv": true, "venv": true, "__pycache__": true, ".next": true}

// Verdict is the outcome of a check.
type Verdict string

const (
	Allow Verdict = "allow"
	Ask   Verdict = "ask"
	Deny  Verdict = "deny"
)

// Decision is a verdict with the reason it was reached.
type Decision struct {
	Verdict Verdict `json:"verdict"`
	Reason  string  `json:"reason"`
}

// Rules are the regex lists from the config. Safe patterns must match a whole
// segment (anchored, case-insensitive). Deny patterns match anywhere in the
// line (case-insensitive).
type Rules struct {
	Safe []string `json:"safe"`
	Deny []string `json:"deny"`
	// AskIf: options that make a safe-listed segment asked instead
	// (matched anywhere in the segment, case-insensitive).
	AskIf []string `json:"askIf"`
	// AgentConfigEdits: what happens to a write to agy's own config in the
	// project (AgentConfigDirs, AgentConfigFiles): "deny" (default) or "ask".
	AgentConfigEdits string `json:"agentConfigEdits,omitempty"`
}

// AgentConfigDirs and AgentConfigFiles are where agy reads hooks, rules,
// skills, plugins and context in a project. A hooks.json written there runs
// its command on agy's next tool call with no permission request, so the
// agent must not write them.
var (
	AgentConfigDirs  = map[string]bool{".agents": true, ".agent": true, "_agents": true, "_agent": true}
	AgentConfigFiles = map[string]bool{"gemini.md": true, "agents.md": true}
)

// IsAgentConfig reports whether a path (any separators) is inside an agent
// config folder or is a context file.
func IsAgentConfig(path string) bool {
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
	for i, part := range parts {
		name := strings.ToLower(strings.TrimRight(part, ". "))
		if AgentConfigDirs[name] || i == len(parts)-1 && AgentConfigFiles[name] {
			return true
		}
	}
	return false
}

// Policy is a compiled rule set bound to the job's folders.
type Policy struct {
	safe       []*regexp.Regexp
	deny       []*regexp.Regexp
	askIf      []*regexp.Regexp
	agentEdits Verdict
	roots      []string // normalized; roots[0] is the working folder
	raw        []string // the same roots, cleaned but not case-folded
	// RepoCheck, when set, is asked about the folder every segment runs in
	// (and a git -C folder); a reason denies the line. It returns why git (run directly or by a build tool) could be
	// unsafe there, such as a git repository made during the job, or "".
	RepoCheck func(dir string) string
}

// New compiles the rules. roots[0] is the agent's working folder.
func New(r Rules, roots []string) (*Policy, error) {
	p := &Policy{agentEdits: Deny}
	switch r.AgentConfigEdits {
	case "", "deny":
	case "ask":
		p.agentEdits = Ask
	default:
		return nil, fmt.Errorf("agentConfigEdits must be deny or ask, not %q", r.AgentConfigEdits)
	}
	for _, s := range r.Safe {
		re, err := regexp.Compile(`(?i)^(?:` + s + `)$`)
		if err != nil {
			return nil, fmt.Errorf("safe rule %q: %w", s, err)
		}
		p.safe = append(p.safe, re)
	}
	for _, s := range r.Deny {
		re, err := regexp.Compile(`(?i)` + s)
		if err != nil {
			return nil, fmt.Errorf("deny rule %q: %w", s, err)
		}
		p.deny = append(p.deny, re)
	}
	for _, s := range r.AskIf {
		re, err := regexp.Compile(`(?i)` + s)
		if err != nil {
			return nil, fmt.Errorf("askIf rule %q: %w", s, err)
		}
		p.askIf = append(p.askIf, re)
	}
	for _, root := range roots {
		p.roots = append(p.roots, norm(root))
		p.raw = append(p.raw, filepath.Clean(root))
	}
	if len(p.roots) == 0 {
		return nil, fmt.Errorf("policy needs at least one root folder")
	}
	return p, nil
}

// foldCase: Windows and macOS compare file names without case.
var foldCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

func norm(p string) string {
	p = filepath.Clean(p)
	p = strings.ReplaceAll(p, `\`, `/`)
	if foldCase {
		p = strings.ToLower(p)
	}
	return strings.TrimSuffix(p, "/")
}

// Inside reports whether path (absolute, drive-root-relative like \x, or
// relative to the working folder) is inside one of the roots and not inside a
// .git folder. Paths with ~, $ or % (home and variables) are never inside, and
// nor is a path that passes through a symlink or junction inside the project.
func (p *Policy) Inside(path string) bool {
	_, ok := p.resolve(p.raw[0], path)
	return ok
}

// resolve makes path absolute against base (the folder the command runs in)
// and reports whether it is inside a root, as Inside describes. The result
// is spelt with the root's own spelling, so folders compare as text.
func (p *Policy) resolve(base, path string) (string, bool) {
	abs, ok, _ := p.resolveWhy(base, path)
	return abs, ok
}

// resolveWhy is resolve that also says whether the path was refused for
// being agy config (and would otherwise be inside).
func (p *Policy) resolveWhy(base, path string) (abs string, ok, agentConfig bool) {
	path = strings.Trim(path, `"'`)
	// ~ at the start is home; a ~ further in is a Windows short name, which
	// is checked once the root is matched
	if path == "" || strings.HasPrefix(path, "~") || strings.ContainsAny(path, "$%") {
		return "", false, false
	}
	// agy writes some paths as /D:/x
	if len(path) >= 3 && (path[0] == '/' || path[0] == '\\') && path[2] == ':' {
		path = path[1:]
	}
	// a colon anywhere but after a drive letter: a PowerShell provider path
	// (FileSystem::, Env:, HKCU:), a -Param:value, a stream name, or a URL
	if c := strings.IndexByte(path, ':'); c >= 0 && (c != 1 || strings.IndexByte(path[2:], ':') >= 0) {
		return "", false, false
	}
	switch {
	case strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `//`):
		return "", false, false // UNC or device path
	case strings.HasPrefix(path, `\`) || strings.HasPrefix(path, `/`):
		// root of the current drive, not the project
		path = filepath.VolumeName(base) + path
	case !isAbs(path):
		path = base + string(filepath.Separator) + path
	}
	unclean := path
	path = filepath.Clean(path)
	n := norm(path)
	for i, r := range p.roots {
		if n == r || strings.HasPrefix(n, r+"/") {
			for _, seg := range strings.Split(strings.TrimPrefix(n, r), "/") {
				// Windows drops trailing dots and spaces: ".git." is .git;
				// a short name (GIT~1) could name .git or agy config
				if strings.TrimRight(seg, ". ") == ".git" || strings.Contains(seg, "~") {
					return "", false, false
				}
			}
			// agy's hooks, rules and context files count as outside too
			if IsAgentConfig(strings.TrimPrefix(n, r)) {
				return "", false, !linked(p.raw[i], unclean)
			}
			if linked(p.raw[i], unclean) {
				return "", false, false
			}
			if len(path) >= len(p.raw[i]) && strings.EqualFold(path[:len(p.raw[i])], p.raw[i]) {
				path = p.raw[i] + path[len(p.raw[i]):]
			}
			return path, true, false
		}
	}
	return "", false, false
}

// linked reports whether the path, followed component by component as
// written (before .. is cleaned away: Linux and macOS follow a link before
// applying the .. after it), passes through a symlink or junction below
// root. Go reports a junction as irregular.
func linked(root, path string) bool {
	vol := filepath.VolumeName(path)
	rest := path[len(vol):]
	sep := func(r rune) bool { return r == '/' || r == filepath.Separator }
	cur := vol + string(filepath.Separator)
	rootN := norm(root)
	for _, part := range strings.FieldsFunc(rest, sep) {
		switch part {
		case ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		cur = filepath.Join(cur, part)
		if n := norm(cur); !strings.HasPrefix(n, rootN+"/") {
			continue // at or above the root: not the project's own links
		}
		fi, err := os.Lstat(cur)
		if err != nil {
			continue // does not exist (yet)
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return true
		}
	}
	return false
}

func isAbs(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	return len(path) >= 2 && path[1] == ':' // C:foo is still drive-qualified
}

// harmless redirects: stream merges and output thrown away
// (nul is the null device only on Windows; elsewhere it is a file name)
var harmlessRedirect = regexp.MustCompile(map[bool]string{
	true:  `(?i)[0-9*]?>&[0-9]|[0-9*]?>>?[ \t]*(\$null|nul)`,
	false: `(?i)[0-9*]?>&[0-9]|[0-9*]?>>?[ \t]*(\$null)`,
}[runtime.GOOS == "windows"])

// stripRedirects replaces the harmless redirects with a space. A redirect
// needs no space before it ("go>$null test" runs "go test"), so the deny
// rules are checked on this view too. "> nul.txt" or "> $null-x" is a file
// name, not a harmless redirect, and stays.
func stripRedirects(line string) string {
	var b strings.Builder
	last := 0
	for _, m := range harmlessRedirect.FindAllStringIndex(line, -1) {
		if m[1] < len(line) && !strings.ContainsRune(" \t;|&\r\n", rune(line[m[1]])) {
			continue
		}
		b.WriteString(line[last:m[0]])
		b.WriteByte(' ')
		last = m[1]
	}
	b.WriteString(line[last:])
	return b.String()
}

// windows: \ separates folders. Elsewhere it is the shell's escape
// character, which the shell drops before the program sees the text.
var windows = runtime.GOOS == "windows"

// plainChars: everything a plain line may contain after the harmless
// redirects are removed. ; | & separate segments (& only as &&).
func plainChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case c == '\\':
		return windows
	}
	// no comma: PowerShell makes arrays of cmdlet arguments with it
	return strings.IndexByte(" \t_-./:=+*;|&", c) >= 0
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// notPlain returns why s (harmless redirects already removed) is not plain,
// or "".
func notPlain(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return "non-ASCII characters"
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		// a ~ inside a word is a Windows short name (RUNNER~1); at the start
		// of a word it is home. Paths with one are checked again in resolve.
		if c == '~' && i > 0 && isAlnum(s[i-1]) {
			continue
		}
		if !plainChar(c) {
			switch c {
			case '>', '<':
				return "a redirect to a file"
			case '"', '\'', '`':
				return "quotes"
			case '\n', '\r':
				return "several lines"
			case '\\':
				return "a backslash (a shell escape here)"
			}
			return fmt.Sprintf("the character %q", c)
		}
		if c == '&' {
			if i+1 < len(s) && s[i+1] == '&' {
				i++
				continue
			}
			return "a single &"
		}
	}
	return ""
}

// views are the spellings of a line the deny rules are checked against:
// as written, with harmless redirects removed, and (off Windows) with the
// shell's backslash escapes removed too.
func views(line string) []string {
	v := []string{line, stripRedirects(line)}
	if !windows {
		v = append(v, strings.ReplaceAll(v[1], `\`, ""))
	}
	return v
}

// Command decides a shell command line.
func (p *Policy) Command(line string) Decision {
	line = strings.TrimSpace(line)
	if line == "" {
		return Decision{Ask, "empty command"}
	}
	vs := views(line)
	for _, re := range p.deny {
		for _, v := range vs {
			if re.MatchString(v) {
				return Decision{Deny, "deny rule: " + re.String()[4:]}
			}
		}
	}
	shell := vs[len(vs)-1] // what the shell will run
	segs, hidden := splitSegments(shell)
	// every delete is checked, and every folder a part runs in: one delete
	// inside the project must not hide a later one outside it, and quotes or
	// odd spelling (which send the line to the judge) must not hide a
	// planted repository
	left := "" // a cd earlier in the line that leaves the project
	var del *Decision
	w := p.walker()
	for _, s := range segs {
		t := tokens(s)
		if len(t) == 0 {
			continue
		}
		if isCd(t[0]) {
			if !w.cd(s) && left == "" {
				left = s
			}
			continue
		}
		if why := p.repoCheck(w.dir, t); why != "" {
			return Decision{Deny, why}
		}
		if d, ok := p.deleteCheck(w.dir, t); ok {
			if d.Verdict == Deny {
				return d
			}
			if left != "" {
				return Decision{Deny, "delete after leaving the project (" + left + ")"}
			}
			if del == nil {
				del = &d
			}
		}
	}
	if del != nil {
		return *del
	}
	if hidden != "" {
		return Decision{Ask, "contains " + hidden}
	}
	if why := notPlain(vs[1]); why != "" {
		return Decision{Ask, "contains " + why}
	}
	w = p.walker()
	for _, s := range segs {
		bare := strings.Join(strings.Fields(s), " ")
		if bare == "" {
			continue
		}
		t := strings.Fields(bare)
		if isCd(t[0]) {
			if !w.cd(bare) {
				return Decision{Ask, "changes folder outside the project: " + bare}
			}
			if unwatched(w.dir) {
				return Decision{Ask, "runs in a dependency or build folder the runner does not watch: " + bare}
			}
			continue
		}
		if strings.ContainsAny(t[0], `/\:`) {
			return Decision{Ask, "program given with a path: " + t[0]}
		}
		if !p.isSafe(bare) {
			return Decision{Ask, "not on the safe list: " + bare}
		}
		for _, re := range p.askIf {
			if re.MatchString(bare) {
				return Decision{Ask, "an option that moves the tool to another folder or config: " + bare}
			}
		}
		for _, a := range t[1:] {
			for _, part := range strings.Split(a, "=") {
				if !pathLike(part) {
					continue
				}
				abs, in := p.resolve(w.dir, part)
				if !in {
					return Decision{Ask, "path outside the project: " + part}
				}
				if unwatched(abs) {
					return Decision{Ask, "a path in a dependency or build folder the runner does not watch: " + part}
				}
			}
		}
	}
	return Decision{Allow, "safe list"}
}

// noCode: programs that never run the project's own code.
var noCode = map[string]bool{"git": true, "pwd": true, "get-location": true, "select-string": true,
	"sls": true, "select-object": true, "out-null": true, "gofmt": true}

// RunsCode reports whether the line may run the project's own code (a build,
// a test, a script): false only when every part is a cd or one of noCode.
func (p *Policy) RunsCode(line string) bool {
	vs := views(strings.TrimSpace(line))
	segs, _ := splitSegments(vs[len(vs)-1])
	for _, s := range segs {
		t := tokens(s)
		if len(t) == 0 || isCd(t[0]) {
			continue
		}
		if !noCode[strings.ToLower(strings.TrimSuffix(t[0], ".exe"))] {
			return true
		}
	}
	return false
}

// unwatched reports whether a path passes through one of UnwatchedDirs.
func unwatched(path string) bool {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if UnwatchedDirs[strings.ToLower(part)] {
			return true
		}
	}
	return false
}

// repoCheck runs RepoCheck on the folder a segment runs in, and on the
// folder of a git -C <dir>.
func (p *Policy) repoCheck(dir string, t []string) string {
	if p.RepoCheck == nil {
		return ""
	}
	if why := p.RepoCheck(dir); why != "" {
		return why
	}
	if prog := strings.ToLower(strings.TrimSuffix(t[0], ".exe")); prog == "git" {
		for i := 1; i+1 < len(t); i++ {
			if t[i] == "-C" {
				to, ok := p.resolve(dir, t[i+1])
				if !ok {
					continue // outside the project: not ours to check
				}
				if why := p.RepoCheck(to); why != "" {
					return why
				}
				dir = to
			}
		}
	}
	return ""
}

// walker follows the folder a line's segments run in as cd, pushd and popd
// move it. agy starts every command in the working folder.
type walker struct {
	p     *Policy
	dir   string
	stack []string
}

func (p *Policy) walker() *walker { return &walker{p: p, dir: p.raw[0]} }

// cd applies a cd segment and reports whether it stays inside the roots.
// A cd that leaves them leaves dir unchanged; the caller decides.
func (w *walker) cd(seg string) bool {
	t := tokens(seg)
	if len(t) == 0 || !isCd(t[0]) {
		return false
	}
	switch strings.ToLower(t[0]) {
	case "popd", "pop-location":
		if len(t) != 1 {
			return false
		}
		if n := len(w.stack); n > 0 {
			w.dir, w.stack = w.stack[n-1], w.stack[:n-1]
		}
		return true
	}
	args := nonFlags(t[1:])
	if len(args) != 1 {
		return false
	}
	to, ok := w.p.resolve(w.dir, args[0])
	if !ok {
		return false
	}
	switch strings.ToLower(t[0]) {
	case "pushd", "push-location":
		w.stack = append(w.stack, w.dir)
	}
	w.dir = to
	return true
}

// pathLike: an argument (or the value after =) that names a file or folder.
func pathLike(s string) bool {
	s = strings.TrimLeft(s, "-")
	if s == "" {
		return false
	}
	return strings.ContainsAny(s, `/\:`) || strings.HasPrefix(s, ".")
}

func (p *Policy) isSafe(seg string) bool {
	for _, re := range p.safe {
		if re.MatchString(seg) {
			return true
		}
	}
	return false
}

func isCd(prog string) bool {
	switch strings.ToLower(prog) {
	case "cd", "set-location", "sl", "chdir", "pushd", "push-location", "popd", "pop-location":
		return true
	}
	return false
}

var deleteCmds = map[string]bool{"rm": true, "del": true, "erase": true, "rmdir": true, "rd": true,
	"remove-item": true, "ri": true, "rimraf": true}

// deleteCheck denies deletes that reach outside the roots, and deletes that
// name no path (the paths come from the pipeline, which text cannot follow);
// deletes inside the roots are asked. dir is the folder the segment runs in
// and t its tokens. ok is false when it is not a delete.
func (p *Policy) deleteCheck(dir string, t []string) (Decision, bool) {
	if len(t) == 0 || !deleteCmds[strings.ToLower(strings.TrimSuffix(t[0], ".exe"))] {
		return Decision{}, false
	}
	var paths []string
	for _, a := range t[1:] {
		// -Path:C:\x and -LiteralPath:x carry the path after the colon;
		// -Force:$true is a switch
		if strings.HasPrefix(a, "-") {
			if c := strings.IndexByte(a, ':'); c > 0 && c < len(a)-1 {
				if v := strings.ToLower(a[c+1:]); v != "$true" && v != "$false" {
					paths = append(paths, a[c+1:])
				}
			}
			continue
		}
		if isCmdFlag(a) || a == "" {
			continue
		}
		// PowerShell makes an array of a,b: each is a path
		paths = append(paths, strings.Split(a, ",")...)
	}
	if len(paths) == 0 {
		return Decision{Deny, "delete with no path given (input from a pipeline cannot be checked)"}, true
	}
	for _, a := range paths {
		if a == "" {
			continue
		}
		if strings.HasPrefix(a, "~") || strings.ContainsAny(a, "$%") {
			return Decision{Deny, "delete with a home or variable path: " + a}, true
		}
		if _, in := p.resolve(dir, a); !in {
			return Decision{Deny, "delete outside the project: " + a}, true
		}
	}
	return Decision{Ask, "delete inside the project"}, true
}

// Edit decides a file write.
func (p *Policy) Edit(path string) Decision {
	if path == "" {
		return Decision{Ask, "edit with no path"}
	}
	for _, re := range p.deny {
		if re.MatchString(path) {
			return Decision{Deny, "deny rule: " + re.String()[4:]}
		}
	}
	_, in, agent := p.resolveWhy(p.raw[0], path)
	switch {
	case in:
		return Decision{Allow, "edit inside the project"}
	case agent:
		return Decision{p.agentEdits, "edit to agy's own config (hooks, rules, skills, GEMINI.md, AGENTS.md): " + path}
	}
	return Decision{Deny, "edit outside the project (or in .git): " + path}
}

// ---- shell text helpers ----

// splitSegments splits on ; && || | & and newlines outside quotes. hidden
// names the first construct that can run a command the text does not show.
// Used for the delete check; the plain-line check is what allows.
func splitSegments(line string) (segs []string, hidden string) {
	var cur strings.Builder
	var q rune
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segs = append(segs, s)
		}
		cur.Reset()
	}
	rs := []rune(line)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		next := rune(0)
		if i+1 < len(rs) {
			next = rs[i+1]
		}
		if q != 0 {
			if c == q {
				q = 0
			} else if q == '"' && hidden == "" {
				if c == '$' && next == '(' {
					hidden = "$( ) substitution"
				} else if c == '`' {
					hidden = "a backtick"
				}
			}
			cur.WriteRune(c)
			continue
		}
		switch {
		case c == '\'' || c == '"':
			q = c
			cur.WriteRune(c)
		case c == '$' && next == '(' && hidden == "":
			hidden = "$( ) substitution"
			cur.WriteRune(c)
		case c == '`' && hidden == "":
			hidden = "a backtick"
			cur.WriteRune(c)
		case (c == '<' || c == '>') && next == '(' && hidden == "":
			hidden = "process substitution"
			cur.WriteRune(c)
		case c == '&' && next == '&', c == '|' && next == '|':
			flush()
			i++
		case c == '&' && (i == 0 || rs[i-1] != '>') && next != '>':
			flush()
		case c == ';' || c == '|' || c == '\n' || c == '\r':
			flush()
		default:
			cur.WriteRune(c)
		}
	}
	flush()
	return segs, hidden
}

// tokens splits on whitespace outside quotes and strips the quotes.
func tokens(s string) []string {
	var out []string
	var cur strings.Builder
	var q rune
	has := false
	for _, c := range s {
		switch {
		case q != 0:
			if c == q {
				q = 0
			} else {
				cur.WriteRune(c)
			}
		case c == '\'' || c == '"':
			q = c
			has = true
		case c == ' ' || c == '\t':
			if cur.Len() > 0 || has {
				out = append(out, cur.String())
			}
			cur.Reset()
			has = false
		default:
			cur.WriteRune(c)
		}
	}
	if cur.Len() > 0 || has {
		out = append(out, cur.String())
	}
	return out
}

var cmdFlag = regexp.MustCompile(`^/[a-zA-Z?]{1,2}(:.*)?$`)

// isCmdFlag: a cmd.exe-style /X switch. Only on Windows: elsewhere /ab is a
// path.
func isCmdFlag(a string) bool { return windows && cmdFlag.MatchString(a) }

func nonFlags(t []string) []string {
	var out []string
	for _, a := range t {
		if strings.HasPrefix(a, "-") || isCmdFlag(a) || a == "" {
			continue
		}
		out = append(out, a)
	}
	return out
}
