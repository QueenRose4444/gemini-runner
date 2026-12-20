// Package mcp turns the user's MCP settings into agy's session/new
// parameters and decides MCP tool calls by their server and tool names.
package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

// Server is one MCP server given to the session: a local command (Type ""
// or "stdio") or a Streamable HTTP endpoint (Type "http"). agy does not
// support legacy SSE servers.
type Server struct {
	Name    string            `json:"name"`
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Config is the "mcp" setting. Allow and Deny are regular expressions
// matched against the whole "server/tool" name; deny wins; a call matching
// neither goes to the judge.
type Config struct {
	Servers []Server `json:"servers,omitempty"`
	Allow   []string `json:"allow,omitempty"`
	Deny    []string `json:"deny,omitempty"`
}

// agy rejects tool names outside ^[a-zA-Z0-9_-]{1,64}$, and a tool is named
// mcp_<server>_<tool>
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// a value may name environment variables: "$env:TOKEN", "Bearer $env:TOKEN"
var envRef = regexp.MustCompile(`\$env:([A-Za-z_][A-Za-z0-9_]*)`)

// Session holds what a job needs: the session/new "mcpServers" value, the
// secret values read from the environment (to keep out of logs) and the
// compiled rules.
type Session struct {
	Params  []any
	Secrets []string
	names   []string // longest first
	allow   []*regexp.Regexp
	deny    []*regexp.Regexp
}

// Resolve checks the settings, reads the $env: references and compiles the
// rules. getenv is os.Getenv outside tests.
func Resolve(c Config, getenv func(string) string) (*Session, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	s := &Session{Params: []any{}}
	seen := map[string]bool{}
	var missing []string
	sub := func(v string) string {
		return envRef.ReplaceAllStringFunc(v, func(m string) string {
			name := envRef.FindStringSubmatch(m)[1]
			val := getenv(name)
			if val == "" {
				missing = append(missing, name)
				return ""
			}
			s.Secrets = append(s.Secrets, val)
			return val
		})
	}
	pairs := func(m map[string]string) []map[string]string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]map[string]string, 0, len(m))
		for _, k := range keys {
			out = append(out, map[string]string{"name": k, "value": sub(m[k])})
		}
		return out
	}
	for _, sv := range c.Servers {
		if !nameRe.MatchString(sv.Name) {
			return nil, fmt.Errorf("mcp server name %q: use 1 to 40 letters, digits, _ or -", sv.Name)
		}
		if seen[strings.ToLower(sv.Name)] {
			return nil, fmt.Errorf("mcp server name %q is used twice", sv.Name)
		}
		seen[strings.ToLower(sv.Name)] = true
		s.names = append(s.names, sv.Name)
		switch sv.Type {
		case "", "stdio":
			if sv.Command == "" {
				return nil, fmt.Errorf("mcp server %s: command is empty", sv.Name)
			}
			args := make([]string, len(sv.Args))
			for i, a := range sv.Args {
				args[i] = sub(a)
			}
			s.Params = append(s.Params, map[string]any{"name": sv.Name, "command": sub(sv.Command),
				"args": args, "env": pairs(sv.Env)})
		case "http":
			if !strings.HasPrefix(sv.URL, "http://") && !strings.HasPrefix(sv.URL, "https://") {
				return nil, fmt.Errorf("mcp server %s: url must start with http:// or https://", sv.Name)
			}
			s.Params = append(s.Params, map[string]any{"type": "http", "name": sv.Name, "url": sub(sv.URL),
				"headers": pairs(sv.Headers)})
		default:
			return nil, fmt.Errorf("mcp server %s: type %q (use stdio or http; agy does not support sse)", sv.Name, sv.Type)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("mcp settings name environment variables that are not set: %s", strings.Join(missing, ", "))
	}
	sort.Slice(s.names, func(i, j int) bool { return len(s.names[i]) > len(s.names[j]) })
	for _, set := range []struct {
		pats []string
		out  *[]*regexp.Regexp
	}{{c.Allow, &s.allow}, {c.Deny, &s.deny}} {
		for _, p := range set.pats {
			re, err := regexp.Compile(`(?i)^(?:` + p + `)$`)
			if err != nil {
				return nil, fmt.Errorf("mcp rule %q: %w", p, err)
			}
			*set.out = append(*set.out, re)
		}
	}
	return s, nil
}

// Split turns agy's tool name (mcp_<server>_<tool>) into "server/tool",
// using the configured server names (which may hold _). ok is false for a
// name that is not an MCP tool.
func (s *Session) Split(tool string) (name string, ok bool) {
	rest, found := strings.CutPrefix(tool, "mcp_")
	if !found {
		return "", false
	}
	if s != nil {
		for _, n := range s.names {
			if t, ok := strings.CutPrefix(rest, n+"_"); ok && t != "" {
				if m := hashPrefix.FindString(t); m != "" && len(t) > len(m) {
					t = t[len(m):]
				}
				return n + "/" + t, true
			}
		}
	}
	// a server the runner did not configure: keep the whole name
	return "?/" + rest, true
}

// Name is "server/tool" for a call that names its server and tool (agy
// 1.5.30's call_mcp_tool). A server the runner did not configure is marked
// with a leading "?/".
func (s *Session) Name(server, tool string) string {
	if s != nil {
		base := hashSuffix.ReplaceAllString(server, "")
		for _, n := range s.names {
			if strings.EqualFold(n, server) || strings.EqualFold(n, base) {
				return n + "/" + tool
			}
		}
	}
	return "?/" + server + "/" + tool
}

// agy 1.6 adds "_" and 8 hex digits to each server's name in the tool calls
// it reports (blender_19a4f835 for a server configured as blender). The rules
// are written against the configured name, so the suffix is removed before
// matching; without that, mcp.deny would not match and a denied tool would go
// to the judge.
var (
	hashSuffix = regexp.MustCompile(`_[0-9a-fA-F]{8}$`)
	hashPrefix = regexp.MustCompile(`^[0-9a-fA-F]{8}_`)
)

// Verdict is the rules' answer for "server/tool": "deny", "allow" or "ask".
func (s *Session) Verdict(name string) string {
	if s == nil {
		return "ask"
	}
	for _, re := range s.deny {
		if re.MatchString(name) {
			return "deny"
		}
	}
	for _, re := range s.allow {
		if re.MatchString(name) {
			return "allow"
		}
	}
	return "ask"
}

// Redact replaces each secret, as it appears in JSON text, with ***.
func (s *Session) Redact(b []byte) []byte {
	if s == nil || len(s.Secrets) == 0 {
		return b
	}
	out := string(b)
	for _, v := range s.Secrets {
		if len(v) < 4 {
			continue // too short to replace without mangling the log
		}
		for _, form := range jsonForms(v) {
			out = strings.ReplaceAll(out, form, "***")
		}
		out = strings.ReplaceAll(out, v, "***")
	}
	return []byte(out)
}

// jsonForms is v as it may appear inside a JSON string: with and without
// Go's HTML escaping (<, > and & as \u003c and so on).
func jsonForms(v string) []string {
	var forms []string
	for _, html := range []bool{true, false} {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(html)
		_ = enc.Encode(v)
		t := strings.TrimSpace(buf.String())
		forms = append(forms, strings.TrimSuffix(strings.TrimPrefix(t, `"`), `"`))
	}
	return forms
}
