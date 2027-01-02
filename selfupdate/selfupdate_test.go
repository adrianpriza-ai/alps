package selfupdate

import (
	"crypto/sha256"
	"crypto/sha512"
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

func TestNonTermuxHostDoesNotPickTermuxAsset(t *testing.T) {
	if runtime.GOOS == "android" {
		t.Skip("Termux check runs on Android builds")
	}
	// PREFIX exists but has no /files/usr suffix, and TERMUX_VERSION is unset.
	t.Setenv("TERMUX_VERSION", "")
	t.Setenv("PREFIX", t.TempDir())
	if termuxDetected() {
		t.Error("termuxDetected() = true without a Termux prefix")
	}
	if got, err := AssetName("android", "arm64"); err == nil || got != "" {
		t.Errorf("AssetName(android, arm64) = %q, %v; want error on non-Termux build", got, err)
	}
	// The asset for the running platform must never be a Termux asset.
	got, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	if strings.HasPrefix(got, "alps-termux-") {
		t.Errorf("AssetName(%s, %s) = %q, want non-Termux asset", runtime.GOOS, runtime.GOARCH, got)
	}
	// Spoofed Termux variables must not make the host choose a Termux asset.
	t.Setenv("TERMUX_VERSION", "0.119.0")
	if got, err := AssetName(runtime.GOOS, runtime.GOARCH); err == nil && strings.HasPrefix(got, "alps-termux-") {
		t.Errorf("AssetName(%s, %s) = %q with spoofed Termux env, want non-Termux asset", runtime.GOOS, runtime.GOARCH, got)
	}
}

func TestDetectInstall(t *testing.T) {
	tests := []struct {
		name     string
		exe      string
		query    map[string]string
		bins     map[string]bool
		termux   bool
		wantKind InstallKind
		wantMgr  string
		wantPkg  string
		wantStep int
		wantSudo bool
	}{
		{
			name: "snap path", exe: "/snap/alps/current/bin/alps",
			wantKind: InstallManager, wantMgr: "snap", wantPkg: "alps", wantStep: 1, wantSudo: true,
		},
		{
			name: "flatpak path", exe: "/var/lib/flatpak/app/alps/current/bin/alps",
			wantKind: InstallManager, wantMgr: "flatpak", wantPkg: "alps", wantStep: 1,
		},
		{
			name: "homebrew path", exe: "/opt/homebrew/Cellar/alps/1.2.2/bin/alps",
			wantKind: InstallManager, wantMgr: "Homebrew", wantPkg: "alps", wantStep: 1,
		},
		{
			name: "apt owned", exe: "/usr/bin/alps",
			query:    map[string]string{"dpkg -S /usr/bin/alps": "alps: /usr/bin/alps\n"},
			wantKind: InstallManager, wantMgr: "apt", wantPkg: "alps", wantStep: 2, wantSudo: true,
		},
		{
			name: "termux dpkg owned", exe: "/data/data/com.termux/files/usr/bin/alps",
			query:    map[string]string{"dpkg -S /data/data/com.termux/files/usr/bin/alps": "alps: /data/data/com.termux/files/usr/bin/alps\n"},
			termux:   true,
			wantKind: InstallManager, wantMgr: "pkg (Termux)", wantPkg: "alps", wantStep: 2,
		},
		{
			name: "pacman owned", exe: "/usr/bin/alps-pm",
			query:    map[string]string{"pacman -Qo /usr/bin/alps-pm": "/usr/bin/alps-pm is owned by alps-pm 1.2.2-1\n"},
			wantKind: InstallLocalPackage, wantMgr: "pacman", wantPkg: "alps-pm",
		},
		{
			name: "rpm owned with dnf", exe: "/usr/bin/alps",
			query:    map[string]string{"rpm -qf --qf %{NAME} /usr/bin/alps": "alps\n"},
			bins:     map[string]bool{"dnf": true},
			wantKind: InstallManager, wantMgr: "dnf", wantPkg: "alps", wantStep: 1, wantSudo: true,
		},
		{
			name: "rpm owned without helper", exe: "/usr/bin/alps",
			query:    map[string]string{"rpm -qf --qf %{NAME} /usr/bin/alps": "alps\n"},
			wantKind: InstallManager, wantMgr: "rpm", wantPkg: "alps",
		},
		{
			name: "apk owned", exe: "/usr/bin/alps-pm",
			query:    map[string]string{"apk info --who-owns /usr/bin/alps-pm": "/usr/bin/alps-pm is owned by alps-pm-1.2.2-r0\n"},
			wantKind: InstallLocalPackage, wantMgr: "apk", wantPkg: "alps-pm",
		},
		{
			name: "manual install", exe: "/home/user/bin/alps",
			wantKind: InstallManual,
		},
	}
	oldQuery, oldLook, oldTermux := queryCmd, lookPath, termuxDetected
	defer func() { queryCmd, lookPath, termuxDetected = oldQuery, oldLook, oldTermux }()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queryCmd = func(name string, args ...string) (string, error) {
				if out, ok := tt.query[name+" "+strings.Join(args, " ")]; ok {
					return out, nil
				}
				return "", fmt.Errorf("not owned")
			}
			lookPath = func(file string) (string, error) {
				if tt.bins[file] {
					return "/usr/bin/" + file, nil
				}
				return "", fmt.Errorf("not found")
			}
			termuxDetected = func() bool { return tt.termux }
			inst := detectInstall(tt.exe)
			if inst.Kind != tt.wantKind {
				t.Fatalf("Kind = %v, want %v (install=%+v)", inst.Kind, tt.wantKind, inst)
			}
			if inst.Manager != tt.wantMgr {
				t.Errorf("Manager = %q, want %q", inst.Manager, tt.wantMgr)
			}
			if inst.Package != tt.wantPkg {
				t.Errorf("Package = %q, want %q", inst.Package, tt.wantPkg)
			}
			if len(inst.Steps) != tt.wantStep {
				t.Errorf("len(Steps) = %d, want %d", len(inst.Steps), tt.wantStep)
			}
			if inst.UseSudo != tt.wantSudo {
				t.Errorf("UseSudo = %v, want %v", inst.UseSudo, tt.wantSudo)
			}
		})
	}
}

func TestFetchBuildFile(t *testing.T) {
	binArch, pacArch, apkArch, ok := archNames(runtime.GOARCH)
	if !ok {
		t.Skip("unsupported architecture")
	}
	binary := []byte("#!/bin/sh\necho new alps\n")
	sum256 := sha256.Sum256(binary)
	sum256Hex := hex.EncodeToString(sum256[:])
	sum512 := sha512.Sum512(binary)
	sum512Hex := hex.EncodeToString(sum512[:])
	asset := "alps-linux-" + binArch

	pkgbuild := fmt.Sprintf(`pkgname=alps-pm
pkgver=9.9.9
url="https://github.com/adrianpriza-ai/alps"
source_%s=(
  "%s::${url}/releases/download/v${pkgver}/%s"
  "SHA256SUMS::${url}/releases/download/v${pkgver}/SHA256SUMS"
)
sha256sums_%s=('%s'
                   'deadbeef')
`, pacArch, asset, asset, pacArch, sum256Hex)

	apkbuild := fmt.Sprintf(`pkgname=alps-pm
pkgver=9.9.9
_url="https://github.com/adrianpriza-ai/alps/releases/download/v$pkgver"
case "$CARCH" in
%s)
	_bin_arch="%s"
	source="%s::$_url/%s
SHA256SUMS::$_url/SHA256SUMS"
	sha512sums="
%s  %s
deadbeef  SHA256SUMS
"
	;;
esac
`, apkArch, binArch, asset, asset, sum512Hex, asset)

	badPKGBUILD := strings.Replace(pkgbuild, "pkgver=9.9.9", "pkgver=0.1.0", 1)

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/PKGBUILD":
			_, _ = w.Write([]byte(pkgbuild))
		case "/BADPKGBUILD":
			_, _ = w.Write([]byte(badPKGBUILD))
		case "/APKBUILD":
			_, _ = w.Write([]byte(apkbuild))
		case "/" + asset:
			_, _ = w.Write(binary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldClient, oldSources := httpClient, buildFileSources
	httpClient = srv.Client()
	buildFileSources = map[string][]string{
		"pacman": {srv.URL + "/PKGBUILD"},
		"apk":    {srv.URL + "/APKBUILD"},
	}
	defer func() { httpClient, buildFileSources = oldClient, oldSources }()

	upd := &Update{
		Current:    "v1.0.0",
		Latest:     "v9.9.9",
		AssetName:  asset,
		AssetURL:   srv.URL + "/" + asset,
		Checksum:   sum256Hex,
		checksumOK: true,
	}

	dir, err := FetchBuildFile(upd, "pacman")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	got, err := os.ReadFile(filepath.Join(dir, "PKGBUILD"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != pkgbuild {
		t.Errorf("PKGBUILD content mismatch")
	}

	dir2, err := FetchBuildFile(upd, "apk")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir2)
	got, err = os.ReadFile(filepath.Join(dir2, "APKBUILD"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != apkbuild {
		t.Errorf("APKBUILD content mismatch")
	}
	// The verified binary stays in the build dir so abuild reuses it.
	got, err = os.ReadFile(filepath.Join(dir2, asset))
	if err != nil {
		t.Fatalf("verified asset missing from build dir: %v", err)
	}
	if string(got) != string(binary) {
		t.Errorf("verified asset content mismatch")
	}

	buildFileSources["pacman"] = []string{srv.URL + "/BADPKGBUILD"}
	if _, err := FetchBuildFile(upd, "pacman"); err == nil {
		t.Error("expected version mismatch error")
	}
}

func TestRefreshExtras(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "alps-pm")
	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldExe, oldLook, oldRun := executablePath, lookPath, runCompletion
	defer func() { executablePath, lookPath, runCompletion = oldExe, oldLook, oldRun }()
	executablePath = func() (string, error) { return exe, nil }
	lookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
	runCompletion = func(exe, shell string) ([]byte, error) {
		switch shell {
		case "bash":
			return []byte("# bash\ncomplete -F _alps_completions alps\n"), nil
		case "fish":
			return []byte("complete -c alps -f\n"), nil
		case "zsh":
			return []byte("#compdef alps\n_arguments\n"), nil
		}
		return nil, fmt.Errorf("bad shell %s", shell)
	}

	if err := RefreshExtras(); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "alps")); err != nil || target != "alps-pm" {
		t.Errorf("alps symlink = %q, %v; want alps-pm", target, err)
	}
	check := func(rel, want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(home, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s does not contain %q: %q", rel, want, data)
		}
	}
	check(".local/share/bash-completion/completions/alps", "complete -F _alps_completions alps alps-pm")
	check(".config/fish/completions/alps.fish", "-c alps ")
	check(".config/fish/completions/alps-pm.fish", "-c alps-pm ")
	check(".zsh/completion/_alps", "#compdef alps alps-pm")
	if target, err := os.Readlink(filepath.Join(home, ".local/share/bash-completion/completions/alps-pm")); err != nil || target != "alps" {
		t.Errorf("bash alps-pm symlink = %q, %v; want alps", target, err)
	}
}

func TestIsSystemBinDir(t *testing.T) {
	tests := []struct {
		exe  string
		want bool
	}{
		{"/usr/bin/alps", true},
		{"/usr/local/bin/alps", true},
		{"/bin/alps", true},
		{"/sbin/alps", true},
		{"/usr2/bin/alps", false},
		{"/opt/alps", false},
		{"/home/u/.local/bin/alps", false},
	}
	for _, tt := range tests {
		if got := isSystemBinDir(tt.exe); got != tt.want {
			t.Errorf("isSystemBinDir(%q) = %v, want %v", tt.exe, got, tt.want)
		}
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

func TestCheckFallbackToLatestRedirect(t *testing.T) {
	assetName, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	binary := []byte("#!/bin/sh\necho new alps\n")
	sum := sha256.Sum256(binary)
	sumsBody := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName)
	tagPath := "/adrianpriza-ai/alps/releases/tag/v9.9.9"
	downloadBase := "/adrianpriza-ai/alps/releases/download"

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down":
			http.Error(w, "down", http.StatusInternalServerError)
		case "/badtag":
			_ = json.NewEncoder(w).Encode(Release{TagName: "not-a-tag"})
		case "/adrianpriza-ai/alps/releases/latest":
			http.Redirect(w, r, tagPath, http.StatusFound)
		case "/badredirect":
			http.Redirect(w, r, "/elsewhere/tag/v9.9.9", http.StatusFound)
		case "/insecure":
			http.Redirect(w, r, "http://"+r.Host+tagPath, http.StatusFound)
		case "/otherhost":
			http.Redirect(w, r, "https://example.com"+tagPath, http.StatusFound)
		case downloadBase + "/v9.9.9/SHA256SUMS":
			_, _ = w.Write([]byte(sumsBody))
		case downloadBase + "/v9.9.9/" + assetName:
			_, _ = w.Write(binary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldLatest, oldBase, oldClient := apiURL, latestURL, releaseDownloadBase, httpClient
	defer func() { apiURL, latestURL, releaseDownloadBase, httpClient = oldAPI, oldLatest, oldBase, oldClient }()
	httpClient = srv.Client()
	latestURL = srv.URL + "/adrianpriza-ai/alps/releases/latest"
	releaseDownloadBase = srv.URL + downloadBase

	for _, apiPath := range []string{"/down", "/badtag"} {
		apiURL = srv.URL + apiPath
		upd, err := Check("v1.0.0")
		if err != nil {
			t.Fatalf("api=%s: %v", apiPath, err)
		}
		if upd.Latest != "v9.9.9" || !upd.Available() {
			t.Errorf("api=%s: unexpected update info: %+v", apiPath, upd)
		}
		wantAsset := srv.URL + downloadBase + "/v9.9.9/" + assetName
		if upd.AssetURL != wantAsset {
			t.Errorf("api=%s: AssetURL = %q, want %q", apiPath, upd.AssetURL, wantAsset)
		}
		if want := hex.EncodeToString(sum[:]); upd.Checksum != want {
			t.Errorf("api=%s: Checksum = %q, want %q", apiPath, upd.Checksum, want)
		}
	}

	// A redirect to an unexpected location must return an error.
	for _, path := range []string{"/badredirect", "/insecure", "/otherhost"} {
		latestURL = srv.URL + path
		if _, err := Check("v1.0.0"); err == nil {
			t.Errorf("path=%s: expected error for bad redirect location", path)
		}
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

func TestVerifyInstalledAt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script binary")
	}
	exe := filepath.Join(t.TempDir(), "alps")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho 'alps v2.0.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInstalledAt(exe, "v2.0.0"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	err := VerifyInstalledAt(exe, "v3.0.0")
	if err == nil {
		t.Fatal("expected error for old installed version")
	}
	if !strings.Contains(err.Error(), "installed alps is still v2.0.0") {
		t.Errorf("unexpected error text: %v", err)
	}
}
