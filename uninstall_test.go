package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// These tests only touch temporary folders and a fake PATH store. Nothing
// here may reach the real user profile, registry or installed program.

type fakePath struct {
	value  string
	typ    uint32
	found  bool
	readEr error
	writes []string
	types  []uint32
}

func (f *fakePath) Read() (string, uint32, bool, error) { return f.value, f.typ, f.found, f.readEr }
func (f *fakePath) Write(v string, typ uint32) error {
	f.writes = append(f.writes, v)
	f.types = append(f.types, typ)
	f.value, f.typ = v, typ
	return nil
}

// uninstallFixture is a fake machine in a temporary folder.
type uninstallFixture struct {
	root string
	env  uninstallEnv
	path *fakePath
}

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newUninstallFixture(t *testing.T, goos string) *uninstallFixture {
	t.Helper()
	root := t.TempDir()
	f := &uninstallFixture{root: root, path: &fakePath{found: true, typ: regExpandSZ}}
	install := filepath.Join(root, "Local", "Programs", "gemini-runner")
	f.env = uninstallEnv{
		goos:           goos,
		home:           filepath.Join(root, "home"),
		exe:            filepath.Join(install, "gemini-runner.exe"),
		configPath:     filepath.Join(root, "config", "gemini-runner", "config.json"),
		jobsDir:        filepath.Join(root, "cache", "gemini-runner", "jobs"),
		defaultJobsDir: filepath.Join(root, "cache", "gemini-runner", "jobs"),
		pathEntries:    []string{install, `%LOCALAPPDATA%\Programs\gemini-runner`},
		paths:          f.path,
	}
	f.path.value = `C:\Windows;` + install + `;%USERPROFILE%\bin;D:\tools\gemini-runner-extra`
	write(t, f.env.exe, "exe")
	write(t, filepath.Join(f.env.home, ".claude", "skills", "gemini-runner", "SKILL.md"), "skill")
	write(t, filepath.Join(f.env.home, ".claude", "skills", "gemini-runner", "SKILL.md.new"), "new")
	write(t, filepath.Join(f.env.home, ".claude", "skills", "other-skill", "SKILL.md"), "keep me")
	write(t, f.env.configPath, "{}")
	write(t, filepath.Join(f.env.jobsDir, "job1", "status.json"), "{}")
	return f
}

func TestRemovePathEntries(t *testing.T) {
	entry := `C:\Users\x\AppData\Local\Programs\gemini-runner`
	entries := []string{entry, `%LOCALAPPDATA%\Programs\gemini-runner`}
	cases := []struct {
		name, in, want string
		removed        int
	}{
		{"middle", `C:\a;` + entry + `;C:\b`, `C:\a;C:\b`, 1},
		{"last", `C:\a;` + entry, `C:\a`, 1},
		{"only", entry, ``, 1},
		{"letter case and trailing slash", `C:\a;` + strings.ToUpper(entry) + `\;C:\b`, `C:\a;C:\b`, 1},
		{"unexpanded form", `C:\a;%LOCALAPPDATA%\Programs\gemini-runner;%USERPROFILE%\bin`, `C:\a;%USERPROFILE%\bin`, 1},
		{"twice", entry + `;C:\a;` + entry, `C:\a`, 2},
		{"similar entries stay", `C:\a;` + entry + `2;` + entry + `\bin;D:\gemini-runner`, `C:\a;` + entry + `2;` + entry + `\bin;D:\gemini-runner`, 0},
		{"empty segments and spaces stay", `C:\a;;` + entry + `; C:\b ;`, `C:\a;; C:\b ;`, 1},
		{"not there", `C:\a;C:\b;`, `C:\a;C:\b;`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, removed := removePathEntries(tc.in, entries)
			if got != tc.want || len(removed) != tc.removed {
				t.Fatalf("got %q (%d removed), want %q (%d)", got, len(removed), tc.want, tc.removed)
			}
		})
	}
}

func TestUninstallDryRunChangesNothing(t *testing.T) {
	f := newUninstallFixture(t, "windows")
	before := f.path.value
	var out strings.Builder
	err := runUninstall(&out, f.env, uninstallOpts{purge: true, dryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"would: remove the Claude Code skill", "would: remove ", "from your user PATH", "would: remove your config file", "would: remove the jobs folder", "would: rename the program", "Dry run: nothing was changed."} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q\n%s", want, s)
		}
	}
	if strings.Contains(s, "done:") {
		t.Errorf("a dry run reported done\n%s", s)
	}
	for _, p := range []string{f.env.exe, f.env.configPath, filepath.Join(f.env.jobsDir, "job1", "status.json"),
		filepath.Join(f.env.home, ".claude", "skills", "gemini-runner", "SKILL.md")} {
		if !fileExists(p) {
			t.Errorf("dry run removed %s", p)
		}
	}
	if len(f.path.writes) != 0 || f.path.value != before {
		t.Errorf("dry run wrote the PATH: %q", f.path.writes)
	}
}

func TestUninstallWindowsWithoutPurge(t *testing.T) {
	f := newUninstallFixture(t, "windows")
	install := filepath.Dir(f.env.exe)
	var out strings.Builder
	if err := runUninstall(&out, f.env, uninstallOpts{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	skillDir := filepath.Join(f.env.home, ".claude", "skills", "gemini-runner")
	if fileExists(filepath.Join(skillDir, "SKILL.md")) || fileExists(filepath.Join(skillDir, "SKILL.md.new")) || fileExists(skillDir) {
		t.Error("the skill folder is still there")
	}
	if !fileExists(filepath.Join(f.env.home, ".claude", "skills", "other-skill", "SKILL.md")) {
		t.Error("another skill was removed")
	}
	// only the installer's entry left the PATH, and the type is kept
	if want := `C:\Windows;%USERPROFILE%\bin;D:\tools\gemini-runner-extra`; f.path.value != want {
		t.Errorf("PATH = %q, want %q", f.path.value, want)
	}
	if len(f.path.writes) != 1 || f.path.types[0] != regExpandSZ {
		t.Errorf("PATH writes %q types %v, want one REG_EXPAND_SZ write", f.path.writes, f.path.types)
	}
	// the exe was renamed, not deleted; config and jobs are kept
	if fileExists(f.env.exe) || !fileExists(f.env.exe+".old") {
		t.Errorf("exe not renamed to .old: %v", dirNames(install))
	}
	if !fileExists(f.env.configPath) || !fileExists(f.env.jobsDir) {
		t.Error("config or jobs removed without --purge")
	}
	if !strings.Contains(out.String(), "--purge") || !strings.Contains(out.String(), ".old") {
		t.Errorf("no notes about --purge and .old\n%s", out.String())
	}
}

func dirNames(dir string) []string {
	es, _ := os.ReadDir(dir)
	var n []string
	for _, e := range es {
		n = append(n, e.Name())
	}
	return n
}

func TestUninstallKeepsRegSZ(t *testing.T) {
	f := newUninstallFixture(t, "windows")
	f.path.typ = regSZ
	if err := runUninstall(&strings.Builder{}, f.env, uninstallOpts{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.path.types, []uint32{regSZ}) {
		t.Errorf("types written = %v, want [REG_SZ]", f.path.types)
	}
}

func TestUninstallPathNotListedOrUnreadable(t *testing.T) {
	f := newUninstallFixture(t, "windows")
	f.path.value = `C:\Windows;C:\Tools`
	var out strings.Builder
	if err := runUninstall(&out, f.env, uninstallOpts{}); err != nil {
		t.Fatal(err)
	}
	if len(f.path.writes) != 0 || !strings.Contains(out.String(), "has no gemini-runner entry") {
		t.Errorf("PATH written when it had no entry: %q\n%s", f.path.writes, out.String())
	}

	f = newUninstallFixture(t, "windows")
	f.path.readEr = errors.New("access denied")
	out.Reset()
	if err := runUninstall(&out, f.env, uninstallOpts{}); err != nil {
		t.Fatal(err)
	}
	if len(f.path.writes) != 0 || !strings.Contains(out.String(), "left alone: access denied") {
		t.Errorf("an unreadable PATH was written\n%s", out.String())
	}
}

func TestUninstallPurgeAndUnix(t *testing.T) {
	f := newUninstallFixture(t, "linux")
	f.env.paths = nil
	var out strings.Builder
	if err := runUninstall(&out, f.env, uninstallOpts{purge: true}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if fileExists(f.env.exe) || fileExists(f.env.exe+".old") {
		t.Error("exe not deleted")
	}
	if fileExists(f.env.configPath) || fileExists(filepath.Dir(f.env.configPath)) {
		t.Error("config file or its empty folder left")
	}
	if fileExists(f.env.jobsDir) || fileExists(filepath.Dir(f.env.jobsDir)) {
		t.Error("jobs folder left")
	}
	if strings.Contains(out.String(), "user PATH") {
		t.Errorf("PATH step on a system without one\n%s", out.String())
	}
}

func TestUninstallPurgeKeepsMovedJobsFolder(t *testing.T) {
	f := newUninstallFixture(t, "linux")
	f.env.paths = nil
	f.env.jobsDir = filepath.Join(f.root, "my-work")
	write(t, filepath.Join(f.env.jobsDir, "notes.txt"), "mine")
	var out strings.Builder
	if err := runUninstall(&out, f.env, uninstallOpts{purge: true}); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(f.env.jobsDir, "notes.txt")) {
		t.Fatal("a jobs folder outside the default place was deleted")
	}
	if !fileExists(f.env.defaultJobsDir) {
		t.Fatal("the default jobs folder was removed although the config points elsewhere")
	}
	if !strings.Contains(out.String(), "left alone") {
		t.Errorf("no note about the moved jobs folder\n%s", out.String())
	}
}

func TestUninstallProjectSkill(t *testing.T) {
	f := newUninstallFixture(t, "linux")
	f.env.paths = nil
	proj := filepath.Join(f.root, "proj")
	write(t, filepath.Join(proj, ".claude", "skills", "gemini-runner", "SKILL.md"), "skill")
	if err := runUninstall(&strings.Builder{}, f.env, uninstallOpts{project: proj}); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(proj, ".claude", "skills", "gemini-runner")) {
		t.Error("project skill left")
	}
	if !fileExists(proj) {
		t.Error("the project folder itself was removed")
	}
}

func TestUninstallNothingToRemove(t *testing.T) {
	f := newUninstallFixture(t, "linux")
	f.env.paths = nil
	f.env.exe = ""
	f.env.home = filepath.Join(f.root, "empty-home")
	var out strings.Builder
	if err := runUninstall(&out, f.env, uninstallOpts{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Nothing to remove.") {
		t.Errorf("output: %s", out.String())
	}
}

// The real environment is built from HOME, APPDATA and the like; point them
// at a temporary folder and check nothing resolves outside it.
func TestNewUninstallEnvFollowsEnvironment(t *testing.T) {
	root := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, filepath.Join(root, "home"))
	}
	t.Setenv("APPDATA", filepath.Join(root, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg-config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "xdg-cache"))
	env, err := newUninstallEnv()
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{"home": env.home, "config": env.configPath, "jobs": env.jobsDir, "default jobs": env.defaultJobsDir} {
		if !strings.HasPrefix(p, root) {
			t.Fatalf("%s resolved outside the temp folder: %s", name, p)
		}
	}
	for _, e := range env.pathEntries {
		if !strings.HasPrefix(e, root) && !strings.HasPrefix(e, "%LOCALAPPDATA%") {
			t.Fatalf("PATH entry outside the temp folder: %s", e)
		}
	}
	// (env.paths is the real registry on Windows and env.exe the test
	// program: neither is used here)
}
