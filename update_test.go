package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestNewerThan(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.2.0", "1.1.9", true},
		{"1.10.0", "1.9.0", true},
		{"v2.0.0", "1.99.99", true},
		{"1.2.0", "1.2.0", false},
		{"1.1.0", "1.2.0", false},
		{"1.2.0", "1.2.0-rc1", true},
		{"1.2.0-rc1", "1.2.0", false},
		{"0.1.0", "dev", true},
	}
	for _, c := range cases {
		if got := newerThan(c.a, c.b); got != c.want {
			t.Errorf("newerThan(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// fakeRelease serves a GitHub release with a zip holding vmmanager.exe and checksums.txt.
func fakeRelease(t *testing.T, ver, exeContent string, badChecksum bool) *httptest.Server {
	t.Helper()
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	for name, body := range map[string]string{"vmmanager.exe": exeContent, "README.md": "readme", "LICENSE": "GPL"} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	zipData := zbuf.Bytes()
	sum := sha256.Sum256(zipData)
	hexSum := hex.EncodeToString(sum[:])
	if badChecksum {
		hexSum = strings.Repeat("0", 64)
	}
	name := assetName()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			http.Error(w, "no user agent", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, srv.URL+"/releases/tag/v"+ver, http.StatusFound)
		case "/releases/download/v" + ver + "/" + name:
			w.Write(zipData)
		case "/releases/download/v" + ver + "/checksums.txt":
			fmt.Fprintf(w, "%s  %s\n%s  other.zip\n", hexSum, name, strings.Repeat("1", 64))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	releasesURL = srv.URL + "/releases"
	return srv
}

func fakeExe(t *testing.T, dir string) string {
	exe := filepath.Join(dir, "bin", "vmmanager.exe")
	writeFile(t, exe, "old version")
	executablePath = func() (string, error) { return exe, nil }
	return exe
}

func TestApplyUpdateReplacesTheExe(t *testing.T) {
	f := setup(t)
	version = "1.0.0"
	fakeRelease(t, "1.1.0", "new version", false)
	exe := fakeExe(t, f.dir)

	rel, err := checkForUpdate(t.Context())
	if err != nil || rel == nil || rel.Version != "1.1.0" {
		t.Fatalf("check: %+v %v", rel, err)
	}
	got, err := applyUpdate(t.Context(), *rel)
	if err != nil || !sameFile(got, exe) {
		t.Fatalf("apply: %q %v", got, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new version" {
		t.Fatalf("exe not replaced: %q", b)
	}
	if b, _ := os.ReadFile(exe + ".old"); string(b) != "old version" {
		t.Fatalf("old exe not kept: %q", b)
	}
	cleanupOldExe()
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatal("the .old file should be removed on the next start")
	}
}

func TestApplyUpdateRefusesABadChecksum(t *testing.T) {
	f := setup(t)
	version = "1.0.0"
	fakeRelease(t, "1.1.0", "tampered", true)
	exe := fakeExe(t, f.dir)
	rel, _ := latestRelease(t.Context())
	if _, err := applyUpdate(t.Context(), rel); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected a checksum error, got %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old version" {
		t.Fatal("the exe must not change when the checksum fails")
	}
	if entries, _ := os.ReadDir(filepath.Dir(exe)); len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
}

func TestNoUpdateWhenUpToDateDevOrDisabled(t *testing.T) {
	setup(t)
	fakeRelease(t, "1.1.0", "x", false)

	version = "1.1.0"
	if rel, err := checkForUpdate(t.Context()); rel != nil || err != nil {
		t.Fatalf("same version: %+v %v", rel, err)
	}
	version = "dev"
	if rel, _ := checkForUpdate(t.Context()); rel != nil {
		t.Fatal("development builds never update")
	}
	version = "1.0.0"
	off := false
	updateConfig(func(c *Config) { c.CheckUpdates = &off })
	if rel, _ := checkForUpdate(t.Context()); rel != nil {
		t.Fatal(`"check_updates": false turns updates off`)
	}
}

func TestTUIOffersAndAppliesTheUpdate(t *testing.T) {
	f := setup(t)
	version = "1.0.0"
	fakeRelease(t, "1.1.0", "new version", false)
	exe := fakeExe(t, f.dir)

	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = run(m, m.Init())
	view := m.View()
	if !strings.Contains(view, "⬆ 1.1.0") || !strings.Contains(view, "Press U to update") {
		t.Fatalf("no update notice:\n%s", view)
	}
	m = press(m, "U")
	mm := m.(model)
	if !sameFile(mm.restartExe, exe) {
		t.Fatalf("restartExe = %q; notices: %+v", mm.restartExe, mm.notices)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new version" {
		t.Fatal("exe not replaced")
	}
	if !contains(f.tray, "quit") {
		t.Fatal("the old tray should be stopped")
	}
}

func TestUKeyWithoutUpdate(t *testing.T) {
	_, m := start(t)
	m = press(m, "U")
	if mm := m.(model); mm.restartExe != "" || !strings.Contains(m.View(), "No update available") {
		t.Fatal("U without an update should only say so")
	}
}

// sameFile: Windows paths may differ in short (8.3) and long names for the same file.
func sameFile(a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

func TestNoReleaseOrFilesNotUploadedYet(t *testing.T) {
	setup(t)
	version = "1.0.0"
	// No release: github.com redirects /releases/latest to /releases.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases", http.StatusFound)
		case "/v2/releases/latest":
			http.Redirect(w, r, "/v2/releases/tag/v1.2.0", http.StatusFound)
		default:
			http.NotFound(w, r) // the files of v1.2.0 are not uploaded yet
		}
	}))
	defer srv.Close()
	releasesURL = srv.URL + "/releases"
	if rel, err := checkForUpdate(t.Context()); rel != nil || err == nil || !strings.Contains(err.Error(), "no release") {
		t.Fatalf("no release: %+v %v", rel, err)
	}
	releasesURL = srv.URL + "/v2/releases"
	if rel, err := checkForUpdate(t.Context()); rel != nil || err == nil {
		t.Fatalf("a release without files must not be offered: %+v %v", rel, err)
	}
}
