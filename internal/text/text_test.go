package text

import (
	"testing"
	"unicode/utf8"
)

func TestCutKeepsCharacters(t *testing.T) {
	s := "ab€cd" // € is 3 bytes: a b [3] c d
	for n := 0; n <= len(s); n++ {
		c, _ := Cut(s, n)
		if !utf8.ValidString(c) {
			t.Fatalf("Cut(%q, %d) = %q is not valid UTF-8", s, n, c)
		}
		if len(c) > n {
			t.Fatalf("Cut(%q, %d) = %q is longer than %d", s, n, c, n)
		}
	}
	if c, cut := Cut(s, 3); c != "ab" || !cut {
		t.Fatalf("Cut mid-character = %q, %v", c, cut)
	}
	if c, cut := Cut(s, 99); c != s || cut {
		t.Fatalf("Cut long = %q, %v", c, cut)
	}
}

func TestOneLine(t *testing.T) {
	if got := OneLine("a\n  b\tc", 10); got != "a b c" {
		t.Fatalf("OneLine = %q", got)
	}
	if got := OneLine("héllo wörld", 3); !utf8.ValidString(got) {
		t.Fatalf("OneLine cut invalid: %q", got)
	}
}
