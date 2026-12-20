package runner

import (
	"fmt"
	"strings"
)

// configOption is one entry of the configOptions list that agy returns from
// session/new (model, thought_level, mode). A select option may hold a group of
// options instead of a value; both shapes are read.
type configOption struct {
	ID      string         `json:"id"`
	Options []configChoice `json:"options"`
}

type configChoice struct {
	Value   string         `json:"value"`
	Options []configChoice `json:"options"`
}

// values lists every selectable value, groups flattened.
func values(cs []configChoice) []string {
	var out []string
	for _, c := range cs {
		if c.Value != "" {
			out = append(out, c.Value)
		}
		out = append(out, values(c.Options)...)
	}
	return out
}

// checkOffered fails when agy lists choices for the option id and v is not one
// of them, naming what it does offer. agy's lists change with its updates (it
// dropped the "max" thinking level and added gemini-helium in 1.6), so the
// check uses the list of the running agy, not one built in. No list (an older
// agy, or session/resume) means no check.
func checkOffered(opts []configOption, id, v string) error {
	for _, o := range opts {
		if o.ID != id {
			continue
		}
		vals := values(o.Options)
		if len(vals) == 0 {
			return nil
		}
		for _, x := range vals {
			if x == v {
				return nil
			}
		}
		name := id
		switch id {
		case "model":
			name = "--model"
		case "thought_level":
			name = "--effort"
		}
		return fmt.Errorf("%s %q is not offered by this agy; it offers: %s", name, v, strings.Join(vals, ", "))
	}
	return nil
}
