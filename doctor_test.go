package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doctorFixture is a temporary home and jobs folder with a config file, and
// deps that run no real program: a program whose name contains "missing" is
// not found.
type doctorFixture struct {
	home    string
	jobs    string
	cfgPath string
	ran     []string
	deps    doctorDeps
}

func newDoctorFixture(t *testing.T, cfg string) *doctorFixture {
	t.Helper()
	dir := t.TempDir()
	f := &doctorFixture{home: filepath.Join(dir, "home"), jobs: filepath.Join(dir, "cache", "jobs"), cfgPath: filepath.Join(dir, "config.json")}
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg = strings.ReplaceAll(cfg, "JOBS", strings.ReplaceAll(f.jobs, `\`, `/`))
	if err := os.WriteFile(f.cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	f.deps = doctorDeps{
		lookPath: func(name string) (string, error) {
			if strings.Contains(name, "missing") {
				return "", errors.New("not found")
			}
			return name, nil
		},
		run: func(exe string, args ...string) (string, error) {
			f.ran = append(f.ran, exe+" "+strings.Join(args, " "))
			return "fake 1.2.3\nsecond line\n", nil
		},
		homeDir: func() (string, error) { return f.home, nil },
		skill:   []byte("bundled skill\n"),
	}
	return f
}

func (f *doctorFixture) installSkill(t *testing.T, text string) {
	t.Helper()
	p := filepath.Join(f.home, ".claude", "skills", "gemini-runner", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

const allProgramsConfig = `{"agyExe":"fake-agy","jobsDir":"JOBS","ask":{"claudeExe":"fake-claude"}}`

func TestDoctorAllPass(t *testing.T) {
	f := newDoctorFixture(t, allProgramsConfig)
	f.installSkill(t, "bundled skill\n")
	var out strings.Builder
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out.String())
	}
	s := out.String()
	for _, want := range []string{"ok    agy: fake-agy (fake 1.2.3)", "ok    claude: fake-claude (fake 1.2.3)", "ok    git:", "ok    skill:", "ok    jobs folder:", "ok    config:", "All checks passed."} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q\n%s", want, s)
		}
	}
	if strings.Contains(s, "FAIL") || strings.Contains(s, "fix:") {
		t.Errorf("unexpected failure text\n%s", s)
	}
	if _, err := os.Stat(f.jobs); err == nil {
		t.Errorf("doctor created the jobs folder %s", f.jobs)
	}
	entries, _ := os.ReadDir(filepath.Dir(f.jobs))
	if len(entries) != 0 {
		t.Errorf("doctor left files behind: %v", entries)
	}
}

func TestDoctorMissingAgyFails(t *testing.T) {
	f := newDoctorFixture(t, `{"agyExe":"/no/such/missing-agy","jobsDir":"JOBS","ask":{"claudeExe":"fake-claude"}}`)
	f.installSkill(t, "bundled skill\n")
	var out strings.Builder
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out.String())
	}
	s := out.String()
	if !strings.Contains(s, "FAIL  agy: not found (/no/such/missing-agy)") {
		t.Errorf("no clear agy failure line\n%s", s)
	}
	if !strings.Contains(s, `fix: install the Antigravity CLI`) || !strings.Contains(s, `"agyExe"`) {
		t.Errorf("no fix line for agy\n%s", s)
	}
	if !strings.Contains(s, "1 check(s) failed.") {
		t.Errorf("no summary\n%s", s)
	}
}

func TestDoctorVersionFailure(t *testing.T) {
	f := newDoctorFixture(t, allProgramsConfig)
	f.installSkill(t, "bundled skill\n")
	f.deps.run = func(exe string, args ...string) (string, error) {
		if exe == "fake-agy" {
			return "agy: broken install\n", errors.New("exit status 3")
		}
		return "v1\n", nil
	}
	var out strings.Builder
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "FAIL  agy: fake-agy --version failed: exit status 3 (agy: broken install)") {
		t.Errorf("no version failure line\n%s", out.String())
	}
}

func TestDoctorClaudeOnlyWarnsWithoutClaude(t *testing.T) {
	cfg := `{"agyExe":"fake-agy","jobsDir":"JOBS","ask":{"via":"deny","claudeExe":"missing-claude"},"review":{"via":"none"}}`
	f := newDoctorFixture(t, cfg)
	var out strings.Builder
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 0 {
		t.Fatalf("exit %d, want 0 (claude and the skill are optional here)\n%s", code, out.String())
	}
	s := out.String()
	if !strings.Contains(s, "warn  claude: not found") || !strings.Contains(s, "warn  skill: not installed") {
		t.Errorf("claude and skill should be warnings\n%s", s)
	}

	// the same config with review.via claude needs Claude again
	f2 := newDoctorFixture(t, strings.Replace(cfg, `"via":"none"`, `"via":"claude"`, 1))
	out.Reset()
	if code := runDoctor(&out, f2.cfgPath, f2.deps); code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "FAIL  claude: not found") {
		t.Errorf("claude should fail\n%s", out.String())
	}
}

func TestDoctorSkillStates(t *testing.T) {
	f := newDoctorFixture(t, allProgramsConfig)
	var out strings.Builder
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 1 || !strings.Contains(out.String(), "FAIL  skill: not installed") {
		t.Fatalf("missing skill: exit %d\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "fix: run: gemini-runner setup-claude") {
		t.Errorf("no fix line\n%s", out.String())
	}

	// an edited skill is the user's choice: a warning
	f.installSkill(t, "my own text\n")
	out.Reset()
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 0 || !strings.Contains(out.String(), "warn  skill:") {
		t.Fatalf("edited skill: exit %d\n%s", code, out.String())
	}

	// an older bundled version is out of date: a failure
	old := "an older bundled skill\n"
	bundledSkillHashes[hashSkill([]byte(old))] = "test"
	defer delete(bundledSkillHashes, hashSkill([]byte(old)))
	f.installSkill(t, old)
	out.Reset()
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 1 || !strings.Contains(out.String(), "FAIL  skill: ") || !strings.Contains(out.String(), "older release") {
		t.Fatalf("old skill: exit %d\n%s", code, out.String())
	}
}

func TestDoctorConfigProblems(t *testing.T) {
	f := newDoctorFixture(t, `{"agyExe":"fake-agy","jobsDir":"JOBS","ask":{"claudeExe":"fake-claude","modle":"x"},"extraSafes":[]}`)
	f.installSkill(t, "bundled skill\n")
	var out strings.Builder
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 0 {
		t.Fatalf("unknown keys must not fail doctor: exit %d\n%s", code, out.String())
	}
	for _, want := range []string{`warn  config: unknown key "ask.modle"`, `warn  config: unknown key "extraSafes"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q\n%s", want, out.String())
		}
	}

	if err := os.WriteFile(f.cfgPath, []byte(`{"model": `), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 1 || !strings.Contains(out.String(), "FAIL  config: ") {
		t.Fatalf("broken config: exit %d\n%s", code, out.String())
	}
}

func TestDoctorJobsFolderNotWritable(t *testing.T) {
	f := newDoctorFixture(t, allProgramsConfig)
	f.installSkill(t, "bundled skill\n")
	// a file where the folder should be: nothing can be created in it
	if err := os.MkdirAll(filepath.Dir(f.jobs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.jobs, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if code := runDoctor(&out, f.cfgPath, f.deps); code != 1 || !strings.Contains(out.String(), "FAIL  jobs folder: cannot write in") {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
}
