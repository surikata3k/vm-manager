package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Updates come from the GitHub releases of this repository. Each release has one zip per
// architecture (vmmanager_windows_<arch>.zip, no version in the name so that
// /releases/latest/download/… links never change) and checksums.txt, made by GoReleaser.
//
// The GitHub API is not used: without a token it allows 60 requests an hour per IP, which a
// school or office network shares. github.com/<repo>/releases/latest redirects to the latest
// tag instead, with no such limit, and the files are downloaded from /releases/download/<tag>/.

const repoSlug = "surikata3k/vm-manager"

var (
	releasesURL    = "https://github.com/" + repoSlug + "/releases"
	httpClient     = &http.Client{Timeout: 2 * time.Minute}
	executablePath = os.Executable
	updateEvery    = 6 * time.Hour
)

const maxDownload = 200 << 20 // 200 MB: far more than the app needs

type Release struct {
	Version   string // without the "v"
	URL       string // release page
	Asset     string // zip for this architecture
	AssetName string
	SHA256    string // of the zip, from the release's checksums.txt
}

func assetName() string { return "vmmanager_windows_" + runtime.GOARCH + ".zip" }

// updatesEnabled: not for development builds, and "check_updates": false turns it off.
func updatesEnabled() bool {
	if version == "dev" {
		return false
	}
	c := loadConfig().CheckUpdates
	return c == nil || *c
}

func get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "vm-manager-updater")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return resp, nil
}

var tagRe = regexp.MustCompile(`/releases/tag/(v?[0-9]+\.[0-9]+\.[0-9]+[0-9A-Za-z.+-]*)$`)

// latestTag reads the tag that github.com/<repo>/releases/latest redirects to.
func latestTag(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, releasesURL+"/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "vm-manager-updater")
	noRedirect := *httpClient
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("%s/latest: HTTP %d", releasesURL, resp.StatusCode)
	}
	m := tagRe.FindStringSubmatch(resp.Header.Get("Location"))
	if m == nil {
		return "", errors.New("no release published yet")
	}
	return m[1], nil
}

// latestRelease finds the latest release and the checksum of its zip for this architecture.
// A release whose files are not uploaded yet (GoReleaser takes a few minutes) is an error.
func latestRelease(ctx context.Context) (Release, error) {
	tag, err := latestTag(ctx)
	if err != nil {
		return Release{}, err
	}
	base := releasesURL + "/download/" + url.PathEscape(tag) + "/"
	rel := Release{
		Version:   strings.TrimPrefix(tag, "v"),
		URL:       releasesURL + "/tag/" + url.PathEscape(tag),
		AssetName: assetName(),
	}
	rel.Asset = base + rel.AssetName
	rel.SHA256, err = checksumFor(ctx, base+"checksums.txt", rel.AssetName)
	if err != nil {
		return rel, fmt.Errorf("release %s: %w", tag, err)
	}
	return rel, nil
}

// checkForUpdate returns the latest release if it is newer than this build.
func checkForUpdate(ctx context.Context) (*Release, error) {
	if !updatesEnabled() {
		return nil, nil
	}
	rel, err := latestRelease(ctx)
	if err != nil {
		return nil, err
	}
	if !newerThan(rel.Version, version) {
		return nil, nil
	}
	return &rel, nil
}

// newerThan compares versions like 1.10.2 > 1.9.0. A pre-release (1.2.0-rc1) is older than 1.2.0.
func newerThan(a, b string) bool {
	pa, pb := parseVersion(a), parseVersion(b)
	for i := 0; i < 4; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parseVersion(v string) [4]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	final := 1
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		if v[i] == '-' {
			final = 0
		}
		v = v[:i]
	}
	var out [4]int
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	out[3] = final
	return out
}

// applyUpdate downloads the release, checks its SHA-256 against checksums.txt and replaces
// the running .exe (Windows lets you rename a running .exe, not overwrite it: the old one is
// kept as .old and removed on the next start). It returns the path of the new .exe.
func applyUpdate(ctx context.Context, rel Release) (string, error) {
	want := rel.SHA256
	if len(want) != 64 {
		return "", errors.New("the release has no checksum for " + rel.AssetName)
	}
	resp, err := get(ctx, rel.Asset)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxDownload {
		return "", errors.New("the download is too big")
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, want) {
		return "", fmt.Errorf("checksum mismatch for %s: the download is damaged or was tampered with", rel.AssetName)
	}
	newExe, err := exeFromZip(data)
	if err != nil {
		return "", err
	}

	exe, err := executablePath()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	tmp := exe + ".new"
	if err := os.WriteFile(tmp, newExe, 0o755); err != nil {
		return "", fmt.Errorf("cannot write next to %s: %w", exe, err)
	}
	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Rename(old, exe) // put the working version back
		os.Remove(tmp)
		return "", err
	}
	return exe, nil
}

func checksumFor(ctx context.Context, checksumsURL, name string) (string, error) {
	resp, err := get(ctx, checksumsURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return f[0], nil
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

func exeFromZip(data []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if strings.EqualFold(filepath.Base(f.Name), "vmmanager.exe") {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxDownload))
		}
	}
	return nil, errors.New("vmmanager.exe not found in the download")
}

// cleanupOldExe removes the .exe left by the last update (it fails while the old one still runs).
func cleanupOldExe() {
	if exe, err := executablePath(); err == nil {
		os.Remove(exe + ".old")
	}
}
