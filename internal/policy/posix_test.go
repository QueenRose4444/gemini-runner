package policy_test

import (
	"runtime"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
)

// Off Windows a backslash is the shell's escape character: the shell drops
// it, so "-\exec" is "-exec" and "./\../x" is "./../x".
func TestPosixShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell rules")
	}
	p, err := policy.New(config.Default().Rules, []string{"/home/me/proj"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		line string
		want policy.Verdict
	}{
		{`go test -\exec=sh ./...`, policy.Deny},
		{`go build -o ./\../evil .`, policy.Ask},
		{`go build -o ./.g\it/hooks/pre-commit .`, policy.Ask},
		{`cd ./\..; git status`, policy.Ask},
		{`rm ./\../important`, policy.Deny},
		{"rm -rf ./tmp /ab", policy.Deny},
		{"go>&1 test -exec=sh", policy.Deny},
		{"go test ./... 2>&1", policy.Allow},
		// nul is a file name here, not the null device
		{"git diff > nul", policy.Ask},
		{"go vet ./... >> nul", policy.Ask},
		{"cd sub; go test ./...", policy.Allow},
		{"rm -rf build", policy.Ask},
	} {
		if got := p.Command(c.line); got.Verdict != c.want {
			t.Errorf("%q: got %s (%s), want %s", c.line, got.Verdict, got.Reason, c.want)
		}
	}
}
