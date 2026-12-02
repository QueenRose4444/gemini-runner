// Package update checks GitHub Releases for a newer gemini-runner binary,
// verifies its SHA-256 checksum, and replaces the running executable.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	DefaultRepo    = "QueenRose4444/gemini-runner"
	DefaultAPIBase = "https://api.github.com"
	maxArchiveSize = 100 << 20 // 100 MiB
	maxSumsSize    = 1 << 20   // 1 MiB
)

// Options controls an update check or install.
type Options struct {
	Repo           string
	APIBase        string
	CurrentVersion string
	TargetVersion  string // empty means latest release
	OS             string
	Arch           string
	ExePath        string
	CheckOnly      bool
	Force          bool
	Client         *http.Client
	Out            io.Writer
}

// Result reports what Run did.
type Result struct {
	Current  string
	Latest   string
	Updated  bool
	UpToDate bool
	ExePath  string
}

type release struct {
	TagName string  `json:"tag_name"`
	Assets  []asset `json:"assets"`
}

type asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// AssetName returns the release archive filename for osName/arch.
func AssetName(osName, arch string) string {
	ext := ".tar.gz"
	if osName == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("gemini-runner-%s-%s%s", osName, arch, ext)
}

// BinaryName returns the executable filename inside the release archive.
func BinaryName(osName string) string {
	if osName == "windows" {
		return "gemini-runner.exe"
	}
	return "gemini-runner"
}

// SameVersion compares two version tags, ignoring a leading "v".
func SameVersion(a, b string) bool {
	na := strings.TrimPrefix(strings.TrimSpace(a), "v")
	nb := strings.TrimPrefix(strings.TrimSpace(b), "v")
	return na != "" && na == nb
}

// CleanupOldExe removes a leftover "<exe>.old" left behind by a previous
// Windows self-update. Errors are ignored.
func CleanupOldExe() {
	if exe, err := currentExe(); err == nil {
		_ = os.Remove(exe + ".old")
	}
}

func currentExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real, nil
	}
	return exe, nil
}

// Run checks for a release and, unless CheckOnly is true, downloads, verifies,
// and installs it over ExePath.
func Run(ctx context.Context, o Options) (Result, error) {
	if o.Repo == "" {
		o.Repo = DefaultRepo
	}
	if o.APIBase == "" {
		o.APIBase = DefaultAPIBase
	}
	if o.OS == "" {
		o.OS = runtime.GOOS
	}
	if o.Arch == "" {
		o.Arch = runtime.GOARCH
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: 60 * time.Second}
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.ExePath == "" && !o.CheckOnly {
		exe, err := currentExe()
		if err != nil {
			return Result{}, fmt.Errorf("locate executable: %w", err)
		}
		o.ExePath = exe
	}

	rel, err := fetchRelease(ctx, o)
	if err != nil {
		return Result{}, err
	}
	res := Result{Current: o.CurrentVersion, Latest: rel.TagName, ExePath: o.ExePath}
	if SameVersion(o.CurrentVersion, rel.TagName) {
		res.UpToDate = true
		if o.CheckOnly || !o.Force {
			fmt.Fprintf(o.Out, "gemini-runner %s is already up to date.\n", rel.TagName)
			return res, nil
		}
	}
	if o.CheckOnly {
		fmt.Fprintf(o.Out, "Update available: %s -> %s\n", o.CurrentVersion, rel.TagName)
		fmt.Fprintf(o.Out, "Run \"gemini-runner update\" to install it.\n")
		return res, nil
	}

	wantAsset := AssetName(o.OS, o.Arch)
	var archiveURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case wantAsset:
			archiveURL = a.URL
		case "SHA256SUMS.txt":
			sumsURL = a.URL
		}
	}
	if archiveURL == "" {
		return res, fmt.Errorf("release %s has no asset %s", rel.TagName, wantAsset)
	}
	if sumsURL == "" {
		return res, fmt.Errorf("release %s has no SHA256SUMS.txt", rel.TagName)
	}

	fmt.Fprintf(o.Out, "Downloading %s (%s)...\n", wantAsset, rel.TagName)
	sumsBytes, err := download(ctx, o, sumsURL, maxSumsSize)
	if err != nil {
		return res, fmt.Errorf("download SHA256SUMS.txt: %w", err)
	}
	wantHash, err := parseChecksum(string(sumsBytes), wantAsset)
	if err != nil {
		return res, err
	}
	archiveBytes, err := download(ctx, o, archiveURL, maxArchiveSize)
	if err != nil {
		return res, fmt.Errorf("download %s: %w", wantAsset, err)
	}
	gotHash := sha256.Sum256(archiveBytes)
	gotHex := hex.EncodeToString(gotHash[:])
	if !strings.EqualFold(gotHex, wantHash) {
		return res, fmt.Errorf("checksum mismatch for %s: got %s, expected %s", wantAsset, gotHex, wantHash)
	}

	binName := BinaryName(o.OS)
	var binBytes []byte
	if o.OS == "windows" {
		binBytes, err = extractFromZip(archiveBytes, binName)
	} else {
		binBytes, err = extractFromTarGz(archiveBytes, binName)
	}
	if err != nil {
		return res, fmt.Errorf("extract %s: %w", binName, err)
	}

	if err := replaceExe(o.ExePath, binBytes, o.OS == "windows"); err != nil {
		return res, fmt.Errorf("replace %s: %w", o.ExePath, err)
	}
	res.Updated = true
	fmt.Fprintf(o.Out, "Updated gemini-runner: %s -> %s (%s)\n", o.CurrentVersion, rel.TagName, o.ExePath)
	return res, nil
}

func fetchRelease(ctx context.Context, o Options) (release, error) {
	base := strings.TrimRight(o.APIBase, "/")
	url := fmt.Sprintf("%s/repos/%s/releases/latest", base, o.Repo)
	if o.TargetVersion != "" {
		tag := o.TargetVersion
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		url = fmt.Sprintf("%s/repos/%s/releases/tags/%s", base, o.Repo, tag)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gemini-runner/"+o.CurrentVersion)
	resp, err := o.Client.Do(req)
	if err != nil {
		return release{}, fmt.Errorf("check releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return release{}, fmt.Errorf("release not found (%s)", url)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return release{}, fmt.Errorf("GitHub API returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var rel release
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxSumsSize)).Decode(&rel); err != nil {
		return release{}, fmt.Errorf("decode release: %w", err)
	}
	if rel.TagName == "" {
		return release{}, errors.New("release response missing tag_name")
	}
	return rel, nil
}

func download(ctx context.Context, o Options, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gemini-runner/"+o.CurrentVersion)
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, nil
}

func parseChecksum(sums, assetName string) (string, error) {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == assetName {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS.txt has no entry for %s", assetName)
}

func extractFromZip(data []byte, binName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if path.Base(strings.ReplaceAll(f.Name, "\\", "/")) == binName {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxArchiveSize))
		}
	}
	return nil, fmt.Errorf("%s not found in zip", binName)
}

func extractFromTarGz(data []byte, binName string) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if path.Base(h.Name) == binName {
			return io.ReadAll(io.LimitReader(tr, maxArchiveSize))
		}
	}
	return nil, fmt.Errorf("%s not found in tar.gz", binName)
}

func replaceExe(exePath string, binBytes []byte, isWindows bool) error {
	dir := filepath.Dir(exePath)
	tmpPath := exePath + ".new"
	if err := os.WriteFile(tmpPath, binBytes, 0o755); err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if !isWindows {
		if err := os.Rename(tmpPath, exePath); err != nil {
			return err
		}
		cleanupTmp = false
		return nil
	}

	// On Windows a running executable cannot be overwritten directly, but it
	// can be renamed out of the way in the same directory.
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	hadOld := false
	if _, err := os.Stat(exePath); err == nil {
		if err := os.Rename(exePath, oldPath); err != nil {
			return fmt.Errorf("move current binary in %s: %w", dir, err)
		}
		hadOld = true
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		if hadOld {
			_ = os.Rename(oldPath, exePath)
		}
		return err
	}
	cleanupTmp = false
	_ = os.Remove(oldPath) // may fail while this process is still running; cleaned up on next run
	return nil
}
