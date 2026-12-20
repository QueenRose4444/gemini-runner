package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/mcp"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestResolve(t *testing.T) {
	c := mcp.Config{
		Servers: []mcp.Server{
			{Name: "docs", Command: "node", Args: []string{"server.js"}, Env: map[string]string{"TOKEN": "$env:DOCS_TOKEN"}},
			{Name: "my_api", Type: "http", URL: "https://example.com/mcp", Headers: map[string]string{"Authorization": "Bearer $env:API_KEY"}},
		},
		Allow: []string{`docs/(search|read_.*)`},
		Deny:  []string{`my_api/delete.*`},
	}
	s, err := mcp.Resolve(c, env(map[string]string{"DOCS_TOKEN": "tok-123456", "API_KEY": "key<&>789"}))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s.Params)
	want := `[{"args":["server.js"],"command":"node","env":[{"name":"TOKEN","value":"tok-123456"}],"name":"docs"},` +
		`{"headers":[{"name":"Authorization","value":"Bearer key\u003c\u0026\u003e789"}],"name":"my_api","type":"http","url":"https://example.com/mcp"}]`
	if string(b) != want {
		t.Fatalf("params\n got %s\nwant %s", b, want)
	}
	// the logged frame never holds a secret
	if r := string(s.Redact(b)); strings.Contains(r, "tok-123456") || strings.Contains(r, "789") {
		t.Fatalf("not redacted: %s", r)
	}
	for tool, want := range map[string]string{
		"mcp_docs_search":       "docs/search",
		"mcp_my_api_delete_all": "my_api/delete_all",
		"mcp_other_x":           "?/other_x",
	} {
		got, ok := s.Split(tool)
		if !ok || got != want {
			t.Errorf("Split(%q) = %q, %v; want %q", tool, got, ok, want)
		}
	}
	if got := s.Name("DOCS", "search"); got != "docs/search" {
		t.Errorf("Name = %q", got)
	}
	if got := s.Name("other", "x"); got != "?/other/x" {
		t.Errorf("Name of an unknown server = %q", got)
	}
	// agy 1.6.1 (2026-12-20) reports ServerName "blender_19a4f835" for a server
	// configured as "blender"; the deny rule must still match
	if got := s.Name("my_api_19a4f835", "delete_all"); got != "my_api/delete_all" || s.Verdict(got) != "deny" {
		t.Errorf("Name with agy's hash suffix = %q (%s)", got, s.Verdict(got))
	}
	if got, _ := s.Split("mcp_my_api_19a4f835_delete_all"); got != "my_api/delete_all" {
		t.Errorf("Split with agy's hash = %q", got)
	}
	if got := s.Name("other_19a4f835", "x"); got != "?/other_19a4f835/x" {
		t.Errorf("unknown server with a hash = %q", got)
	}
	if _, ok := s.Split("run_command"); ok {
		t.Error("run_command is not an MCP tool")
	}
	for name, want := range map[string]string{
		"docs/search":       "allow",
		"docs/read_page":    "allow",
		"docs/write_page":   "ask",
		"docs/searchx":      "ask", // whole-name match
		"my_api/delete_all": "deny",
		"my_api/get":        "ask",
	} {
		if got := s.Verdict(name); got != want {
			t.Errorf("Verdict(%q) = %s, want %s", name, got, want)
		}
	}
}

func TestResolveErrors(t *testing.T) {
	for name, c := range map[string]mcp.Config{
		"space in name":  {Servers: []mcp.Server{{Name: "Da Vinci", Command: "x"}}},
		"twice":          {Servers: []mcp.Server{{Name: "a", Command: "x"}, {Name: "A", Command: "y"}}},
		"no command":     {Servers: []mcp.Server{{Name: "a"}}},
		"sse":            {Servers: []mcp.Server{{Name: "a", Type: "sse", URL: "https://x"}}},
		"bad url":        {Servers: []mcp.Server{{Name: "a", Type: "http", URL: "ftp://x"}}},
		"unset variable": {Servers: []mcp.Server{{Name: "a", Command: "x", Env: map[string]string{"T": "$env:NOPE"}}}},
		"bad rule":       {Allow: []string{"("}},
	} {
		if _, err := mcp.Resolve(c, env(nil)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
