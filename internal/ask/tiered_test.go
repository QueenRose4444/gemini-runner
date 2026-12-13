package ask_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/ask"
)

type fake struct {
	a   ask.Answer
	err error
	got []ask.Question
}

func (f *fake) Ask(_ context.Context, q ask.Question) (ask.Answer, error) {
	f.got = append(f.got, q)
	return f.a, f.err
}

func TestTiered(t *testing.T) {
	allow := ask.Answer{Decision: "allow", Reason: "fine", By: "gemini"}
	esc := ask.Answer{Decision: "escalate", Reason: "unsure", By: "gemini"}
	deny := ask.Answer{Decision: "deny", Reason: "no", By: "gemini"}
	claudeDeny := ask.Answer{Decision: "deny", Reason: "pushes", By: "claude", Cost: 0.01}
	for _, c := range []struct {
		name       string
		first      *fake
		second     *fake
		want       string
		secondUsed bool
	}{
		{"first allows", &fake{a: allow}, &fake{a: claudeDeny}, "allow", false},
		{"first escalates", &fake{a: esc}, &fake{a: claudeDeny}, "deny", true},
		{"first denies: second decides", &fake{a: deny}, &fake{a: ask.Answer{Decision: "allow", By: "claude"}}, "allow", true},
		{"first errors", &fake{err: errors.New("agy missing")}, &fake{a: claudeDeny}, "deny", true},
		{"no second: escalate is deny", &fake{a: esc}, nil, "deny", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr := ask.Tiered{First: c.first}
			if c.second != nil {
				tr.Second = c.second
			}
			a, err := tr.Ask(context.Background(), ask.Question{Why: "not on the safe list"})
			if err != nil {
				t.Fatal(err)
			}
			if a.Decision != c.want {
				t.Fatalf("decision %s, want %s", a.Decision, c.want)
			}
			used := c.second != nil && len(c.second.got) > 0
			if used != c.secondUsed {
				t.Fatalf("second used = %v", used)
			}
			if used && !strings.Contains(c.second.got[0].Why, "first, faster judge") {
				t.Fatalf("second not told: %q", c.second.got[0].Why)
			}
		})
	}
}
