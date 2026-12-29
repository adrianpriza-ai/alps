package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAssetName(t *testing.T) {
	tests := []struct {
		goos, goarch, want string
		wantErr            bool
	}{
		{"linux", "amd64", "alps-linux-amd64", false},
		{"linux", "arm64", "alps-linux-arm64", false},
		{"linux", "arm", "alps-linux-armv7", false},
		{"darwin", "amd64", "alps-darwin-amd64", false},
		{"darwin", "arm64", "alps-darwin-arm64", false},
		{"windows", "amd64", "", true},
		{"linux", "386", "", true},
	}
	for _, tt := range tests {
		got, err := AssetName(tt.goos, tt.goarch)
		if (err != nil) != tt.wantErr {
			t.Errorf("AssetName(%s,%s) err = %v, wantErr %v", tt.goos, tt.goarch, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("AssetName(%s,%s) = %q, want %q", tt.goos, tt.goarch, got, tt.want)
		}
	}
}

func TestIsTermuxSkippedOnNonTermuxBuild(t *testing.T) {
	if runtime.GOOS == "android" {
		t.Skip("Termux check runs on Android builds")
	}
	t.Setenv("TERMUX_VERSION", "0.119.0")
	if isTermux() {
		t.Error("isTermux() = true on a non-Termux build")
	}
	if got, err := AssetName("android", "arm64"); err == nil || got != "" {
		t.Errorf("AssetName(android, arm64) = %q, %v; want error on non-Termux build", got, err)
	}
}

func TestPackageManager(t *testing.T) {
	tests := []struct {
		name, exe string
		owned     map[string]bool
		bins      map[string]bool
		wantMgr   string
		wantCmd   string
		wantOK    bool
	}{
		{
			name: "snap path", exe: "/snap/alps/current/bin/alps",
			wantMgr: "snap", wantCmd: "sudo snap refresh alps", wantOK: true,
		},
		{
			name: "flatpak path", exe: "/var/lib/flatpak/app/alps/current/bin/alps",
			wantMgr: "flatpak", wantCmd: "flatpak update", wantOK: true,
		},
		{
			name: "homebrew path", exe: "/opt/homebrew/Cellar/alps/1.2.2/bin/alps",
			wantMgr: "Homebrew", wantCmd: "brew upgrade alps", wantOK: true,
		},
		{
			name: "apt owned", exe: "/usr/bin/alps",
			owned:   map[string]bool{"dpkg": true},
			wantMgr: "apt", wantCmd: "sudo apt update && sudo apt install --only-upgrade alps", wantOK: true,
		},
		{
			name: "pacman owned", exe: "/usr/bin/alps",
			owned:   map[string]bool{"pacman": true},
			wantMgr: "pacman", wantCmd: "sudo pacman -Syu alps", wantOK: true,
		},
		{
			name: "rpm owned with dnf", exe: "/usr/bin/alps",
			owned:   map[string]bool{"rpm": true},
			bins:    map[string]bool{"dnf": true},
			wantMgr: "dnf", wantCmd: "sudo dnf upgrade alps", wantOK: true,
		},
		{
			name: "rpm owned without helper", exe: "/usr/bin/alps",
			owned:   map[string]bool{"rpm": true},
			wantMgr: "rpm", wantOK: true,
		},
		{
			name: "apk owned", exe: "/usr/bin/alps",
			owned:   map[string]bool{"apk": true},
			wantMgr: "apk", wantCmd: "sudo apk upgrade alps", wantOK: true,
		},
		{
			name: "manual install", exe: "/home/user/bin/alps",
			wantOK: false,
		},
	}
	oldProbe, oldLook := probeCmd, lookPath
	defer func() { probeCmd, lookPath = oldProbe, oldLook }()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			probeCmd = func(name string, args ...string) bool { return tt.owned[name] }
			lookPath = func(file string) (string, error) {
				if tt.bins[file] {
					return "/usr/bin/" + file, nil
				}
				return "", fmt.Errorf("not found")
			}
			mgr, cmd, ok := packageManager(tt.exe)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v (mgr=%q)", ok, tt.wantOK, mgr)
			}
			if mgr != tt.wantMgr {
				t.Errorf("mgr = %q, want %q", mgr, tt.wantMgr)
			}
			if cmd != tt.wantCmd {
				t.Errorf("cmd = %q, want %q", cmd, tt.wantCmd)
			}
		})
	}
}

func TestParseChecksum(t *testing.T) {
	sums := []byte("# comment\n" +
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef  alps-linux-amd64\n" +
		"ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789 *alps-darwin-arm64\n")
	got, err := ParseChecksum(sums, "alps-linux-amd64")
	if err != nil {
		t.Fatal(err)
	}
	if want := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"; got != want {
		t.Errorf("checksum = %q, want %q", got, want)
	}
	got, err = ParseChecksum(sums, "alps-darwin-arm64")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "abcdef01") {
		t.Errorf("checksum = %q, want lower-case digest", got)
	}
	if _, err := ParseChecksum(sums, "missing"); err == nil {
		t.Error("expected error for missing file")
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"v1.2.2", "v1.2.2", 0},
		{"v1.2.3", "v1.2.2", 1},
		{"1.2.2", "v1.2.3", -1},
		{"v1.10.0", "v1.9.9", 1},
		{"dev", "v0.0.1", -1},
		{"v1.0.0-rc1", "v1.0.0", -1},
	}
	for _, tt := range tests {
		if got := CompareVersions(tt.a, tt.b); got != tt.want {
			t.Errorf("CompareVersions(%q,%q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestCheckAndApply(t *testing.T) {
	assetName, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	binary := []byte("#!/bin/sh\necho new alps\n")
	sum := sha256.Sum256(binary)
	sumsBody := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName)

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v9.9.9",
				Assets: []Asset{
					{Name: assetName, URL: srv.URL + "/" + assetName},
					{Name: "SHA256SUMS", URL: srv.URL + "/SHA256SUMS"},
				},
			})
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(sumsBody))
		case "/" + assetName:
			_, _ = w.Write(binary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldClient, oldExe := apiURL, httpClient, executablePath
	apiURL = srv.URL + "/latest"
	httpClient = srv.Client()
	dir := t.TempDir()
	exe := filepath.Join(dir, "alps")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	executablePath = func() (string, error) { return exe, nil }
	defer func() { apiURL, httpClient, executablePath = oldAPI, oldClient, oldExe }()

	upd, err := Check("v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if !upd.Available() || upd.Latest != "v9.9.9" {
		t.Errorf("unexpected update info: %+v", upd)
	}
	if err := upd.Apply(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(binary) {
		t.Errorf("binary not replaced: got %q", got)
	}

	// Up-to-date check.
	upd2, err := Check("v9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	if upd2.Available() {
		t.Error("expected v9.9.9 to be up to date")
	}
}

func TestApplyRejectsChecksumMismatch(t *testing.T) {
	assetName, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tampered"))
	}))
	defer srv.Close()

	oldClient, oldExe := httpClient, executablePath
	httpClient = srv.Client()
	exe := filepath.Join(t.TempDir(), "alps")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	executablePath = func() (string, error) { return exe, nil }
	defer func() { httpClient, executablePath = oldClient, oldExe }()

	upd := &Update{
		Current:    "v1.0.0",
		Latest:     "v2.0.0",
		AssetName:  assetName,
		AssetURL:   srv.URL + "/" + assetName,
		Checksum:   strings.Repeat("0", 64),
		checksumOK: true,
	}
	if err := upd.Apply(); err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old" {
		t.Errorf("binary was modified on mismatch: %q", got)
	}
}
