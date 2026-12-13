package update_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/update"
)

func makeZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func fakeServer(t *testing.T, tag, assetName string, archive []byte, badSum bool) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(archive)
	sumHex := hex.EncodeToString(sum[:])
	if badSum {
		sumHex = strings.Repeat("0", 64)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/test/repo/releases/latest", "/repos/test/repo/releases/tags/" + tag:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tag,
				"assets": []map[string]string{
					{"name": assetName, "browser_download_url": srv.URL + "/dl/" + assetName},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(archive)
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumHex + "  ./" + assetName + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestUpdateZipAndReplace(t *testing.T) {
	newBin := []byte("new-windows-binary-v0.2.0")
	archive := makeZip(t, "gemini-runner.exe", newBin)
	srv := fakeServer(t, "v0.2.0", "gemini-runner-windows-amd64.zip", archive, false)

	exe := filepath.Join(t.TempDir(), "gemini-runner.exe")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := update.Run(context.Background(), update.Options{
		Repo:           "test/repo",
		APIBase:        srv.URL,
		CurrentVersion: "v0.1.0",
		OS:             "windows",
		Arch:           "amd64",
		ExePath:        exe,
		Client:         srv.Client(),
		Out:            &out,
	})
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if !res.Updated || res.Latest != "v0.2.0" {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newBin) {
		t.Fatalf("exe content = %q, want %q", got, newBin)
	}
}

func TestUpdateTarGzAndUpToDate(t *testing.T) {
	newBin := []byte("new-linux-binary-v0.2.0")
	archive := makeTarGz(t, "./gemini-runner", newBin)
	srv := fakeServer(t, "v0.2.0", "gemini-runner-linux-amd64.tar.gz", archive, false)

	exe := filepath.Join(t.TempDir(), "gemini-runner")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	// Already up to date -> does not overwrite
	res, err := update.Run(context.Background(), update.Options{
		Repo:           "test/repo",
		APIBase:        srv.URL,
		CurrentVersion: "v0.2.0",
		OS:             "linux",
		Arch:           "amd64",
		ExePath:        exe,
		Client:         srv.Client(),
		Out:            &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated || !res.UpToDate {
		t.Fatalf("expected UpToDate, got %+v", res)
	}

	// CheckOnly does not touch exe
	res, err = update.Run(context.Background(), update.Options{
		Repo:           "test/repo",
		APIBase:        srv.URL,
		CurrentVersion: "v0.1.0",
		OS:             "linux",
		Arch:           "amd64",
		ExePath:        exe,
		CheckOnly:      true,
		Client:         srv.Client(),
		Out:            &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated {
		t.Fatalf("CheckOnly should not update")
	}

	// Actual tar.gz install
	res, err = update.Run(context.Background(), update.Options{
		Repo:           "test/repo",
		APIBase:        srv.URL,
		CurrentVersion: "v0.1.0",
		OS:             "linux",
		Arch:           "amd64",
		ExePath:        exe,
		Client:         srv.Client(),
		Out:            &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated {
		t.Fatalf("expected Updated")
	}
	got, _ := os.ReadFile(exe)
	if !bytes.Equal(got, newBin) {
		t.Fatalf("exe content = %q, want %q", got, newBin)
	}
}

func TestUpdateRejectsBadChecksum(t *testing.T) {
	archive := makeZip(t, "gemini-runner.exe", []byte("tampered"))
	srv := fakeServer(t, "v0.2.0", "gemini-runner-windows-amd64.zip", archive, true)

	exe := filepath.Join(t.TempDir(), "gemini-runner.exe")
	orig := []byte("original-safe-binary")
	if err := os.WriteFile(exe, orig, 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_, err := update.Run(context.Background(), update.Options{
		Repo:           "test/repo",
		APIBase:        srv.URL,
		CurrentVersion: "v0.1.0",
		OS:             "windows",
		Arch:           "amd64",
		ExePath:        exe,
		Client:         srv.Client(),
		Out:            &out,
	})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	got, _ := os.ReadFile(exe)
	if !bytes.Equal(got, orig) {
		t.Fatalf("exe was modified on checksum failure")
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b   string
		want   int
		wantOK bool
	}{
		{"v1.2.3", "v1.2.3", 0, true},
		{"1.2.3", "v1.2.3", 0, true},
		{"v1.2.3+abc", "v1.2.3", 0, true},
		{"v1.2.3", "v1.2.4", -1, true},
		{"v1.10.0", "v1.9.9", 1, true},
		{"v2.0.0", "v1.99.99", 1, true},
		{"v1.0.0-rc.1", "v1.0.0", -1, true},
		{"v1.0.0", "v1.0.0-rc.1", 1, true},
		{"v1.0.0-alpha", "v1.0.0-alpha.1", -1, true},
		{"v1.0.0-alpha.1", "v1.0.0-alpha.beta", -1, true},
		{"v1.0.0-alpha.beta", "v1.0.0-beta", -1, true},
		{"v1.0.0-beta.2", "v1.0.0-beta.11", -1, true},
		{"v1.0.0-beta.11", "v1.0.0-rc.1", -1, true},
		{"v1.0.0-rc.1", "v1.0.0-rc.1", 0, true},
		{"v0.0.0-20260101120000-abcdef123456", "v0.1.0", -1, true},
		{"v1.0.1-0.20260101120000-abcdef123456", "v1.0.0", 1, true},
		{"dev", "v1.0.0", 0, false},
		{"", "v1.0.0", 0, false},
		{"(devel)", "v1.0.0", 0, false},
		{"v1.0.0", "dev", 0, false},
		{"v1.2", "v1.2.3", 0, false},
		{"v1.2.x", "v1.2.3", 0, false},
		{"v1.2.3-", "v1.2.3", 0, false},
		{"v1.2.3-a..b", "v1.2.3", 0, false},
	}
	for _, c := range cases {
		got, ok := update.CompareVersions(c.a, c.b)
		if ok != c.wantOK || (ok && got != c.want) {
			t.Errorf("CompareVersions(%q, %q) = %d, %v; want %d, %v", c.a, c.b, got, ok, c.want, c.wantOK)
		}
	}
}

func runVersionCase(t *testing.T, tag, current string, force bool, target string, checkOnly bool) (update.Result, string, []byte) {
	t.Helper()
	if tag == "" {
		tag = "v0.2.0"
	}
	newBin := []byte("new-binary")
	archive := makeTarGz(t, "gemini-runner", newBin)
	srv := fakeServer(t, tag, "gemini-runner-linux-amd64.tar.gz", archive, false)
	exe := filepath.Join(t.TempDir(), "gemini-runner")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := update.Run(context.Background(), update.Options{
		Repo: "test/repo", APIBase: srv.URL, CurrentVersion: current, TargetVersion: target,
		OS: "linux", Arch: "amd64", ExePath: exe, Force: force, CheckOnly: checkOnly,
		Client: srv.Client(), Out: &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(exe)
	return res, out.String(), got
}

func TestUpdateDecisionByVersion(t *testing.T) {
	old := []byte("old-binary")
	nw := []byte("new-binary")
	cases := []struct {
		name      string
		current   string
		force     bool
		target    string
		checkOnly bool
		updated   bool
		newer     bool
		dev       bool
		say       string
		tag       string // the release's tag; "" is v0.2.0
		notSay    string
	}{
		{"older updates", "v0.1.0", false, "", false, true, false, false, "", "", ""},
		{"newer is left alone", "v0.3.0", false, "", false, false, true, false, "newer than the latest release", "", ""},
		{"newer with force installs", "v0.3.0", true, "", false, true, true, false, "", "", ""},
		{"newer with version installs", "v0.3.0", false, "v0.2.0", false, true, true, false, "", "", ""},
		{"newer check only", "v0.3.0", true, "", true, false, true, false, "newer than the latest release", "", ""},
		{"prerelease of latest updates", "v0.2.0-rc.1", false, "", false, true, false, false, "", "", ""},
		{"dev build is left alone", "dev", false, "", false, false, false, true, "development build", "", ""},
		{"dev build with force installs", "dev", true, "", false, true, false, true, "", "", ""},
		{"dev build check only", "dev", false, "", true, false, false, true, "development build", "", ""},
		{"dev build with version installs", "dev", false, "v0.2.0", false, true, false, true, "", "", ""},
		{"empty version with version installs", "", false, "v0.2.0", false, true, false, true, "", "", ""},
		{"dev build with version check only", "dev", false, "v0.2.0", true, false, false, true, "", "", ""},
		{"non-semver tag is left alone", "v0.1.0", false, "", false, false, false, false, "cannot be compared", "v0.2", "development build"},
		{"non-semver tag with force installs", "v0.1.0", true, "", false, true, false, false, "", "v0.2", ""},
		{"non-semver tag with version installs", "v0.1.0", false, "v0.2", false, true, false, false, "", "v0.2", ""},
		{"non-semver tag check only", "v0.1.0", true, "", true, false, false, false, "--force", "v0.2", "development build"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, out, got := runVersionCase(t, c.tag, c.current, c.force, c.target, c.checkOnly)
			if res.Updated != c.updated || res.Newer != c.newer || res.DevBuild != c.dev {
				t.Fatalf("result %+v, want updated=%v newer=%v dev=%v", res, c.updated, c.newer, c.dev)
			}
			want := old
			if c.updated {
				want = nw
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("exe = %q, want %q", got, want)
			}
			if c.say != "" && !strings.Contains(out, c.say) {
				t.Fatalf("output %q does not contain %q", out, c.say)
			}
			if c.notSay != "" && strings.Contains(out, c.notSay) {
				t.Fatalf("output %q contains %q", out, c.notSay)
			}
		})
	}
}
