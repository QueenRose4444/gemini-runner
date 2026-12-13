package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// UnknownKeys returns a warning for every key in the JSON document that no
// setting reads, at any depth: a misspelt name is otherwise ignored without a
// word. Each warning names the key by its JSON path, for example
// `unknown key "extraSafes"` or `unknown key "ask.gemini.modle"`; items of a
// list are written with their index (`mcp.servers[0].comand`). A document that
// is not valid JSON gives no warnings (Load reports that).
func UnknownKeys(data []byte) []string {
	var out []string
	walkKeys(reflect.TypeOf(Config{}), json.RawMessage(data), "", &out)
	return out
}

// walkKeys checks raw (a JSON value) against Go type t.
func walkKeys(t reflect.Type, raw json.RawMessage, path string, out *[]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		if raw[0] != '{' {
			return
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			return
		}
		fields := jsonFields(t)
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p := k
			if path != "" {
				p = path + "." + k
			}
			ft, ok := fields[k]
			if !ok {
				// encoding/json also matches a key that differs only in
				// letter case, so the setting works; say how to spell it
				for name := range fields {
					if strings.EqualFold(name, k) {
						*out = append(*out, fmt.Sprintf("unknown key %q (it is read as %q; use that spelling)", p, name))
						ft, ok = fields[name], true
						break
					}
				}
				if !ok {
					*out = append(*out, fmt.Sprintf("unknown key %q", p))
					continue
				}
			}
			walkKeys(ft, obj[k], p, out)
		}
	case reflect.Slice:
		if raw[0] != '[' || t.Elem().Kind() != reflect.Struct {
			return
		}
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return
		}
		for i, it := range items {
			walkKeys(t.Elem(), it, fmt.Sprintf("%s[%d]", path, i), out)
		}
	}
}

// jsonFields maps the JSON name of each setting in struct type t to its type.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	m := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, ok := JSONName(f)
		if ok {
			m[name] = f.Type
		}
	}
	return m
}

// JSONName is the JSON key of a struct field, and false for a field that is
// not in the file (unexported or tagged "-").
func JSONName(f reflect.StructField) (string, bool) {
	if !f.IsExported() {
		return "", false
	}
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		name = f.Name
	}
	return name, true
}
