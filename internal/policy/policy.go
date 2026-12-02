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
	"path/filepath"
	"regexp"
	"strings"
)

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
}

// Policy is a compiled rule set bound to the job's folders.
type Policy struct {
	safe  []*regexp.Regexp
	deny  []*regexp.Regexp
	roots []string // normalized; roots[0] is the working folder
}

// New compiles the rules. roots[0] is the agent's working folder.
func New(r Rules, roots []string) (*Policy, error) {
	p := &Policy{}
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
	for _, root := range roots {
		p.roots = append(p.roots, norm(root))
	}
	if len(p.roots) == 0 {
		return nil, fmt.Errorf("policy needs at least one root folder")
	}
	return p, nil
}

func norm(p string) string {
	p = filepath.Clean(p)
	p = strings.ReplaceAll(p, `\`, `/`)
	return strings.TrimSuffix(strings.ToLower(p), "/")
}

// Inside reports whether path (absolute, drive-root-relative like \x, or
// relative to the working folder) is inside one of the roots and not inside a
// .git folder. Paths with ~, $ or % (home and variables) are never inside.
func (p *Policy) Inside(path string) bool {
	path = strings.Trim(path, `"'`)
	if path == "" || strings.ContainsAny(path, "~$%") {
		return false
	}
	// agy writes some paths as /D:/x
	if len(path) >= 3 && (path[0] == '/' || path[0] == '\\') && path[2] == ':' {
		path = path[1:]
	}
	// a colon anywhere but after a drive letter: a PowerShell provider path
	// (FileSystem::, Env:, HKCU:), a -Param:value, a stream name, or a URL
	if c := strings.IndexByte(path, ':'); c >= 0 && (c != 1 || strings.IndexByte(path[2:], ':') >= 0) {
		return false
	}
	switch {
	case strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `//`):
		return false // UNC or device path
	case strings.HasPrefix(path, `\`) || strings.HasPrefix(path, `/`):
		// root of the current drive, not the project
		path = filepath.VolumeName(p.roots[0]) + path
	case !isAbs(path):
		path = filepath.Join(p.roots[0], path)
	}
	n := norm(path)
	for _, r := range p.roots {
		if n == r || strings.HasPrefix(n, r+"/") {
			for _, seg := range strings.Split(strings.TrimPrefix(n, r), "/") {
				// Windows drops trailing dots and spaces: ".git." is .git
				if strings.TrimRight(seg, ". ") == ".git" {
					return false
				}
			}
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
var harmlessRedirect = regexp.MustCompile(`(?i)[0-9*]?>&[0-9]|[0-9*]?>>?[ \t]*(\$null|nul)\b`)

// plainChars: everything a plain line may contain after the harmless
// redirects are removed. ; | & separate segments (& only as &&).
func plainChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	// no comma: PowerShell makes arrays of cmdlet arguments with it
	return strings.IndexByte(" \t_-./\\:=+*;|&", c) >= 0
}

// notPlain returns why line is not plain, or "".
func notPlain(line string) string {
	for i := 0; i < len(line); i++ {
		if line[i] >= 0x80 {
			return "non-ASCII characters"
		}
	}
	s := harmlessRedirect.ReplaceAllString(line, " ")
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !plainChar(c) {
			switch c {
			case '>', '<':
				return "a redirect to a file"
			case '"', '\'', '`':
				return "quotes"
			case '\n', '\r':
				return "several lines"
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

// Command decides a shell command line.
func (p *Policy) Command(line string) Decision {
	line = strings.TrimSpace(line)
	if line == "" {
		return Decision{Ask, "empty command"}
	}
	for _, re := range p.deny {
		if re.MatchString(line) {
			return Decision{Deny, "deny rule: " + re.String()[4:]}
		}
	}
	segs, hidden := splitSegments(line)
	left := "" // a cd earlier in the line that leaves the project
	for _, s := range segs {
		if t := tokens(s); len(t) > 0 && isCd(t[0]) && !p.cdSafe(s) && left == "" {
			left = s
		}
		if d, ok := p.deleteCheck(s); ok {
			if left != "" && d.Verdict != Deny {
				return Decision{Deny, "delete after leaving the project (" + left + ")"}
			}
			return d
		}
	}
	if hidden != "" {
		return Decision{Ask, "contains " + hidden}
	}
	if why := notPlain(line); why != "" {
		return Decision{Ask, "contains " + why}
	}
	for _, s := range segs {
		bare := strings.Join(strings.Fields(harmlessRedirect.ReplaceAllString(s, " ")), " ")
		if bare == "" {
			continue
		}
		if p.cdSafe(bare) {
			continue
		}
		t := strings.Fields(bare)
		if strings.ContainsAny(t[0], `/\:`) {
			return Decision{Ask, "program given with a path: " + t[0]}
		}
		if !p.isSafe(bare) {
			return Decision{Ask, "not on the safe list: " + bare}
		}
		for _, a := range t[1:] {
			for _, part := range strings.Split(a, "=") {
				if pathLike(part) && !p.Inside(part) {
					return Decision{Ask, "path outside the project: " + part}
				}
			}
		}
	}
	return Decision{Allow, "safe list"}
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
	case "cd", "set-location", "sl", "pushd", "chdir", "popd":
		return true
	}
	return false
}

// cdSafe allows changing folder inside the roots.
func (p *Policy) cdSafe(seg string) bool {
	t := tokens(seg)
	if len(t) == 0 || !isCd(t[0]) {
		return false
	}
	if strings.EqualFold(t[0], "popd") {
		return len(t) == 1
	}
	args := nonFlags(t[1:])
	if len(args) != 1 {
		return false
	}
	return p.Inside(args[0])
}

var deleteCmds = map[string]bool{"rm": true, "del": true, "erase": true, "rmdir": true, "rd": true,
	"remove-item": true, "ri": true, "rimraf": true}

// deleteCheck denies deletes that reach outside the roots; deletes inside
// the roots are asked. ok is false when seg is not a delete.
func (p *Policy) deleteCheck(seg string) (Decision, bool) {
	t := tokens(seg)
	if len(t) == 0 || !deleteCmds[strings.ToLower(strings.TrimSuffix(t[0], ".exe"))] {
		return Decision{}, false
	}
	for _, a := range nonFlags(t[1:]) {
		if strings.HasPrefix(a, "~") || strings.ContainsAny(a, "$%") {
			return Decision{Deny, "delete with a home or variable path: " + a}, true
		}
		if !p.Inside(a) {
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
	if p.Inside(path) {
		return Decision{Allow, "edit inside the project"}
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

func nonFlags(t []string) []string {
	var out []string
	for _, a := range t {
		if strings.HasPrefix(a, "-") || cmdFlag.MatchString(a) || a == "" {
			continue
		}
		out = append(out, a)
	}
	return out
}
