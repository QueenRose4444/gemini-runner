package main

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/config"
)

// The schema is written by hand, so these tests keep it in step with the
// Config struct and with the values the code accepts.

type node = map[string]any

func loadSchema(t *testing.T) node {
	t.Helper()
	var s node
	if err := json.Unmarshal(configSchema, &s); err != nil {
		t.Fatalf("config.schema.json is not JSON: %v", err)
	}
	return s
}

func propNames(n node) []string {
	props, _ := n["properties"].(node)
	var names []string
	for k := range props {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func structNames(t reflect.Type) []string {
	var names []string
	for i := 0; i < t.NumField(); i++ {
		if name, ok := config.JSONName(t.Field(i)); ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// checkNode compares one schema node with the Go type behind it.
func checkNode(t *testing.T, path string, n node, typ reflect.Type) {
	t.Helper()
	switch typ.Kind() {
	case reflect.Struct:
		if n["type"] != "object" || n["additionalProperties"] != false {
			t.Errorf("%s: must be an object with additionalProperties false", path)
		}
		if got, want := propNames(n), structNames(typ); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: schema properties %q, struct json tags %q", path, got, want)
			return
		}
		props := n["properties"].(node)
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if name, ok := config.JSONName(f); ok {
				checkNode(t, path+"."+name, props[name].(node), f.Type)
			}
		}
	case reflect.Slice:
		if n["type"] != "array" {
			t.Errorf("%s: must be an array", path)
			return
		}
		items, _ := n["items"].(node)
		if items == nil {
			t.Errorf("%s: array without items", path)
			return
		}
		checkNode(t, path+"[]", items, typ.Elem())
	case reflect.Map:
		if n["type"] != "object" {
			t.Errorf("%s: must be an object", path)
		}
		if ap, _ := n["additionalProperties"].(node); ap["type"] != "string" {
			t.Errorf("%s: map values must be strings", path)
		}
	case reflect.String:
		if _, enum := n["enum"]; n["type"] != "string" && !enum {
			t.Errorf("%s: must be a string or an enum", path)
		}
	case reflect.Int:
		if n["type"] != "integer" {
			t.Errorf("%s: must be an integer", path)
		}
	case reflect.Bool:
		if n["type"] != "boolean" {
			t.Errorf("%s: must be a boolean", path)
		}
	default:
		t.Errorf("%s: no rule for kind %s", path, typ.Kind())
	}
}

func TestSchemaMatchesConfigStruct(t *testing.T) {
	s := loadSchema(t)
	if s["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Errorf("$schema = %v, want draft 2020-12", s["$schema"])
	}
	checkNode(t, "config", s, reflect.TypeOf(config.Config{}))
}

// enumAt follows a property path in the schema and returns its enum.
func enumAt(t *testing.T, s node, path ...string) []string {
	t.Helper()
	n := s
	for _, p := range path {
		props, _ := n["properties"].(node)
		next, _ := props[p].(node)
		if next == nil {
			t.Fatalf("schema has no %v", path)
		}
		n = next
	}
	if items, ok := n["items"].(node); ok {
		n = items
	}
	var out []string
	vals, _ := n["enum"].([]any)
	for _, v := range vals {
		out = append(out, v.(string))
	}
	return out
}

func TestSchemaEnumsMatchTheCode(t *testing.T) {
	s := loadSchema(t)
	cases := []struct {
		path []string
		want []string
	}{
		{[]string{"review", "via"}, reviewValues},
		{[]string{"effort"}, effortValues},
		{[]string{"mode"}, modeValues},
		{[]string{"ask", "via"}, askValues},
		{[]string{"surfaceCheck"}, surfaceVals},
		{[]string{"rules", "agentConfigEdits"}, []string{"deny", "ask"}},
		{[]string{"mcp", "servers", "type"}, []string{"", "stdio", "http"}},
	}
	for _, tc := range cases {
		path := tc.path
		if path[0] == "mcp" {
			// servers is an array: its items hold the properties
			mcp := s["properties"].(node)["mcp"].(node)["properties"].(node)["servers"].(node)["items"].(node)
			got := enumAt(t, mcp, "type")
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%v enum = %q, want %q", path, got, tc.want)
			}
			continue
		}
		if got := enumAt(t, s, path...); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v enum = %q, want %q", path, got, tc.want)
		}
	}
}

func TestExampleConfigMatchesSchema(t *testing.T) {
	if got := config.UnknownKeys(suggestedConfig); len(got) != 0 {
		t.Fatalf("config.example.json has keys no setting reads: %q", got)
	}
	var c config.Config
	if err := json.Unmarshal(suggestedConfig, &c); err != nil {
		t.Fatal(err)
	}
	if c.Schema != config.SchemaURL {
		t.Errorf("config.example.json $schema = %q, want %q", c.Schema, config.SchemaURL)
	}
	var s node
	if err := json.Unmarshal(configSchema, &s); err != nil {
		t.Fatal(err)
	}
	if s["$id"] != config.SchemaURL {
		t.Errorf("schema $id = %v, want %q", s["$id"], config.SchemaURL)
	}
}
