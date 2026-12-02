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
