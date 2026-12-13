package policy_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
)

// A path through a junction or symlink inside the project is not inside,
// even though its text is.
func TestInsideRefusesLinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
			t.Skipf("mklink /J: %v: %s", err, out)
		}
	} else if err := os.Symlink(outside, link); err != nil {
		t.Skip(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := policy.New(config.Default().Rules, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"real/x.txt":     true,
		"new/deeper/x":   true,
		"link":           false,
		"link/x.txt":     false,
		"link/new/x.txt": false,
	} {
		if got := p.Inside(path); got != want {
			t.Errorf("Inside(%q) = %v, want %v", path, got, want)
		}
	}
	if d := p.Command("go build -o link/out.exe ."); d.Verdict != policy.Ask {
		t.Errorf("build through a link: %s (%s)", d.Verdict, d.Reason)
	}
	// Linux and macOS follow the link before applying the .. after it
	if d := p.Command("go build -o link/../evil.exe ."); d.Verdict != policy.Ask {
		t.Errorf("build through link/..: %s (%s)", d.Verdict, d.Reason)
	}
	if d := p.Edit("link/../evil.go"); d.Verdict != policy.Deny {
		t.Errorf("edit through link/..: %s (%s)", d.Verdict, d.Reason)
	}
	if d := p.Command("rm link/x"); d.Verdict != policy.Deny {
		t.Errorf("delete through a link: %s (%s)", d.Verdict, d.Reason)
	}
}

func TestRepoCheck(t *testing.T) {
	p, err := policy.New(config.Default().Rules, []string{`D:\proj\app`})
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	p.RepoCheck = func(dir string) string {
		dirs = append(dirs, dir)
		if filepath.Base(dir) == "evil" {
			return "nested repository made during the job"
		}
		return ""
	}
	if d := p.Command("cd evil; git status"); d.Verdict != policy.Deny {
		t.Errorf("git in a new repo: %s (%s)", d.Verdict, d.Reason)
	}
	// quotes send a line to the judge; they must not hide the repository
	for _, l := range []string{`cd evil; git status ""`, "git -C evil status", "git -C sub -C ../evil log", `Set-Location evil; & git status`} {
		if d := p.Command(l); d.Verdict != policy.Deny {
			t.Errorf("%q: %s (%s)", l, d.Verdict, d.Reason)
		}
	}
	dirs = nil
	if d := p.Command("cd sub; go test; cd ..; go vet"); d.Verdict != policy.Allow {
		t.Errorf("plain: %s (%s)", d.Verdict, d.Reason)
	}
	want := []string{`D:\proj\app\sub`, `D:\proj\app`}
	if runtime.GOOS != "windows" {
		return
	}
	if len(dirs) != len(want) {
		t.Fatalf("checked %v, want %v", dirs, want)
	}
	for i := range want {
		if dirs[i] != want[i] {
			t.Fatalf("checked %v, want %v", dirs, want)
		}
	}
}

func TestRunsCode(t *testing.T) {
	p, err := policy.New(config.Default().Rules, []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string]bool{
		"git status":                         false,
		"cd sub; git diff | Select-String x": false,
		"pwd":                                false,
		"go test ./...":                      true,
		"git status; npm test":               true,
		"git>$null status; go vet ./...":     true,
		`npm "test"`:                         true,
	} {
		if got := p.RunsCode(line); got != want {
			t.Errorf("RunsCode(%q) = %v, want %v", line, got, want)
		}
	}
}

// A ~ inside the root's own spelling (a Windows short name such as
// RUNNER~1) is fine; a ~ below the root could be a short name for .git or
// agy config, and a leading ~ is home.
func TestInsideTilde(t *testing.T) {
	root := filepath.Join(t.TempDir(), "RUN~1")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := policy.New(config.Default().Rules, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		filepath.Join(root, "x.txt"): true,
		"x.txt":                      true,
		"GIT~1/hooks/pre-commit":     false,
		"sub/AGENTS~1.MD":            false,
		"~/x":                        false,
	} {
		if got := p.Inside(path); got != want {
			t.Errorf("Inside(%q) = %v, want %v", path, got, want)
		}
	}
	for line, want := range map[string]policy.Verdict{
		"go test " + root:       policy.Allow,
		"go test ./...":         policy.Allow,
		"go test ~":             policy.Ask,
		"go test ~/x":           policy.Ask,
		"go test ./GIT~1/hooks": policy.Ask,
		"go vet -C=~/x ./...":   policy.Ask,
	} {
		if got := p.Command(line).Verdict; got != want {
			t.Errorf("Command(%q) = %v, want %v", line, got, want)
		}
	}
}
