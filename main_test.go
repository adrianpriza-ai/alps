package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/adrianpriza-ai/alps/config"
	"github.com/adrianpriza-ai/alps/pack"
	"github.com/adrianpriza-ai/alps/platform"
)

func TestIsArchUsesDistroIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	want := platform.IsArchBased()

	withPacman := t.TempDir()
	if err := os.WriteFile(filepath.Join(withPacman, "pacman"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", withPacman)
	if got := isArch(); got != want {
		t.Errorf("isArch() = %v with pacman in PATH, want distro result %v", got, want)
	}

	t.Setenv("PATH", t.TempDir())
	if got := isArch(); got != want {
		t.Errorf("isArch() = %v without pacman in PATH, want distro result %v", got, want)
	}
}

// writeArgvStub installs a fake package manager that appends its argv, one
// argument per line, to $ALPS_TEST_ARGV.
func writeArgvStub(t *testing.T, dir, name string) {
	t.Helper()
	script := "#!/bin/sh\nfor a in \"$@\"; do\n  printf '%s\\n' \"$a\" >> \"$ALPS_TEST_ARGV\"\ndone\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readArgvStub(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("stub argv file missing: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestPacmanInstallRepoPkgsPinsTargetsAfterSeparator(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("ALPS_TEST_ARGV", argvFile)

	stubDir := t.TempDir()
	writeArgvStub(t, stubDir, "pacman")
	t.Setenv("PATH", stubDir)

	pacmanInstallRepoPkgs([]string{"curl", "--hookdir=/tmp/x"}, true, true, false, config.Load())

	want := []string{"-S", "--noconfirm", "-p", "--", "curl", "--hookdir=/tmp/x"}
	if got := readArgvStub(t, argvFile); !slices.Equal(got, want) {
		t.Errorf("pacman argv = %v, want %v", got, want)
	}
}

func TestRunAptWithSnapFallbackPinsTargetsAfterSeparator(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("ALPS_TEST_ARGV", argvFile)

	// Only the apt stub is on PATH; no apt-cache or snap; fallback prompt skipped
	stubDir := t.TempDir()
	writeArgvStub(t, stubDir, "apt")
	t.Setenv("PATH", stubDir)

	runAptWithSnapFallback([]string{"curl", "wget", "-y"}, true, config.Load())

	want := []string{"install", "-y", "--dry-run", "--", "curl", "wget"}
	if got := readArgvStub(t, argvFile); !slices.Equal(got, want) {
		t.Errorf("apt argv = %v, want %v", got, want)
	}
}

func TestRunAptWithSnapFallbackRejectsFlagShapedOperand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("ALPS_TEST_ARGV", argvFile)

	stubDir := t.TempDir()
	writeArgvStub(t, stubDir, "apt")
	t.Setenv("PATH", stubDir)

	runAptWithSnapFallback([]string{"curl", "--hookdir=/tmp/x"}, true, config.Load())

	if _, err := os.Stat(argvFile); !os.IsNotExist(err) {
		t.Errorf("apt was invoked with a flag-shaped operand (argv file: %v)", err)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = old
		r.Close()
	}()
	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestPacmanInstallFilePkgsUsesDashU(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("ALPS_TEST_ARGV", argvFile)

	stubDir := t.TempDir()
	writeArgvStub(t, stubDir, "pacman")
	t.Setenv("PATH", stubDir)

	pkgFile := filepath.Join(t.TempDir(), "foo-1.0-1-x86_64.pkg.tar.zst")
	if err := os.WriteFile(pkgFile, []byte("package"), 0o644); err != nil {
		t.Fatal(err)
	}

	pacmanInstallFilePkgs([]string{pkgFile}, true, true, false, config.Load())

	want := []string{"-U", "--noconfirm", "-p", "--", pkgFile}
	if got := readArgvStub(t, argvFile); !slices.Equal(got, want) {
		t.Errorf("pacman argv = %v, want %v", got, want)
	}
}

func TestRunPacmanWithAURFallbackLocalFileUsesDashU(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("ALPS_TEST_ARGV", argvFile)

	stubDir := t.TempDir()
	writeArgvStub(t, stubDir, "pacman")
	t.Setenv("PATH", stubDir)

	pkgFile := filepath.Join(t.TempDir(), "foo.pkg.tar.zst")
	if err := os.WriteFile(pkgFile, []byte("package"), 0o644); err != nil {
		t.Fatal(err)
	}

	runPacmanWithAURFallback([]string{pkgFile, "-y"}, true, config.Load())

	want := []string{"-U", "--noconfirm", "-p", "--", pkgFile}
	if got := readArgvStub(t, argvFile); !slices.Equal(got, want) {
		t.Errorf("pacman argv = %v, want %v", got, want)
	}
}

func TestRunAptWithSnapFallbackNormalizesBareDebPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("ALPS_TEST_ARGV", argvFile)

	stubDir := t.TempDir()
	writeArgvStub(t, stubDir, "apt")
	t.Setenv("PATH", stubDir)

	runAptWithSnapFallback([]string{"foo.deb", "-n"}, true, config.Load())

	want := []string{"install", "--dry-run", "--", "./foo.deb"}
	if got := readArgvStub(t, argvFile); !slices.Equal(got, want) {
		t.Errorf("apt argv = %v, want %v", got, want)
	}
}

func TestInstallLocalFilesUseBackendFileFlags(t *testing.T) {
	cfg := config.Load()

	apkFile := filepath.Join(t.TempDir(), "foo.apk")
	apkOut := captureStdout(t, func() {
		runWithBackendFlagsExt([]string{"apk", "add"}, []string{apkFile}, cfg, "apk", "install", pack.Flags{DryRun: true})
	})
	if !strings.Contains(apkOut, "DRY-RUN: [priv] apk add --allow-untrusted -- "+apkFile) {
		t.Errorf("apk dry-run output = %q, want local file with --allow-untrusted", apkOut)
	}

	rpmOut := captureStdout(t, func() {
		runWithBackendFlagsExt([]string{"dnf", "install"}, []string{"foo.rpm"}, cfg, "dnf", "install", pack.Flags{DryRun: true})
	})
	if !strings.Contains(rpmOut, "DRY-RUN: [priv] dnf install -- ./foo.rpm") {
		t.Errorf("dnf dry-run output = %q, want normalized local RPM path", rpmOut)
	}

	urlOut := captureStdout(t, func() {
		runWithBackendFlagsExt([]string{"dnf", "install"}, []string{"https://example.com/foo.rpm"}, cfg, "dnf", "install", pack.Flags{DryRun: true})
	})
	if !strings.Contains(urlOut, "DRY-RUN: [priv] dnf install -- https://example.com/foo.rpm") {
		t.Errorf("dnf dry-run output = %q, want URL left unchanged", urlOut)
	}
}

func TestNormalizeLocalFileKeepsURL(t *testing.T) {
	const url = "https://example.com/foo.rpm"
	if got := normalizeLocalFile(url); got != url {
		t.Errorf("normalizeLocalFile(%q) = %q, want unchanged", url, got)
	}
	if isFilePath(url) {
		t.Errorf("isFilePath(%q) = true, want false", url)
	}
}

func TestApkLocalAPKBUILDDryRun(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "APKBUILD"), []byte("pkgname=foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := localAPKBUILDDir(dir); !ok || got != dir {
		t.Errorf("localAPKBUILDDir(%q) = %q, %v, want %q, true", dir, got, ok, dir)
	}
	if got, ok := localAPKBUILDDir(filepath.Join(dir, "APKBUILD")); !ok || got != dir {
		t.Errorf("localAPKBUILDDir(APKBUILD) = %q, %v, want %q, true", got, ok, dir)
	}

	t.Chdir(dir)
	if _, ok := localAPKBUILDDir(filepath.Base(dir)); ok {
		t.Errorf("localAPKBUILDDir(bare dir name) = true, want false")
	}
	if got, ok := localAPKBUILDDir("."); !ok || got != "." {
		t.Errorf("localAPKBUILDDir(.) = %q, %v, want ., true", got, ok)
	}

	out := captureStdout(t, func() {
		runWithBackendFlagsExt([]string{"apk", "add"}, []string{dir}, config.Load(), "apk", "install", pack.Flags{DryRun: true})
	})
	if !strings.Contains(out, "DRY-RUN: would build local APKBUILD in "+dir) {
		t.Errorf("output = %q, want APKBUILD dry-run message", out)
	}
	if strings.Contains(out, "-- "+dir) {
		t.Errorf("output = %q, APKBUILD directory must not be passed to apk", out)
	}
}

func TestFindBuiltAPKs(t *testing.T) {
	dest := t.TempDir()
	files := map[string]bool{
		filepath.Join(dest, "main", "x86_64", "foo-1.0-r0.apk"):     true,
		filepath.Join(dest, "main", "x86_64", "foo-doc-1.0-r0.apk"): true,
		filepath.Join(dest, "main", "x86_64", "APKINDEX.tar.gz"):    false,
	}
	for path := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := findBuiltAPKs(dest)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(dest, "main", "x86_64", "foo-1.0-r0.apk"),
		filepath.Join(dest, "main", "x86_64", "foo-doc-1.0-r0.apk"),
	}
	if !slices.Equal(got, want) {
		t.Errorf("findBuiltAPKs() = %v, want %v", got, want)
	}
}

func TestInvokingUserValidation(t *testing.T) {
	t.Setenv("SUDO_USER", "-rf")
	t.Setenv("DOAS_USER", "")
	if u, _ := invokingUser(); u != "" {
		t.Errorf("invokingUser() with unsafe SUDO_USER = %q, want empty", u)
	}

	t.Setenv("SUDO_USER", "alice")
	if u, viaDoas := invokingUser(); u != "alice" || viaDoas {
		t.Errorf("invokingUser() = %q, %v, want alice, false", u, viaDoas)
	}

	t.Setenv("SUDO_USER", "")
	t.Setenv("DOAS_USER", "bob")
	if u, viaDoas := invokingUser(); u != "bob" || !viaDoas {
		t.Errorf("invokingUser() = %q, %v, want bob, true", u, viaDoas)
	}
}

func TestAbuildCommandFlags(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}
	if os.Geteuid() == 0 {
		t.Skip("non-root args path not reachable as root")
	}
	cmd, err := abuildCommand("/tmp/pkg", "/tmp/dest", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"abuild", "-r", "-P", "/tmp/dest"}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("abuild args = %v, want %v", cmd.Args, want)
	}
	if cmd.Dir != "/tmp/pkg" {
		t.Errorf("abuild dir = %q, want /tmp/pkg", cmd.Dir)
	}
	if cmd.Env != nil {
		t.Errorf("abuild env = %v, want nil without SRCDEST", cmd.Env)
	}

	cmd, err = abuildCommand("/tmp/pkg", "/tmp/dest", "/tmp/pkg")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Env, "SRCDEST=/tmp/pkg") {
		t.Errorf("abuild env = %v, want SRCDEST=/tmp/pkg", cmd.Env)
	}
}

func TestBuildLocalAPKBUILDReviewShowsContents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}
	if os.Geteuid() == 0 {
		t.Skip("abuild command drops privileges as root")
	}
	dir := t.TempDir()
	const marker = "pkgname=review-marker"
	if err := os.WriteFile(filepath.Join(dir, "APKBUILD"), []byte(marker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubDir, "abuild"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubDir)

	var ok bool
	out := captureStdout(t, func() {
		ok = buildLocalAPKBUILD(dir, config.Load(), pack.Flags{})
	})
	if ok {
		t.Error("buildLocalAPKBUILD() = true without a terminal, want cancelled")
	}
	if !strings.Contains(out, marker) {
		t.Errorf("output = %q, want APKBUILD contents before the prompt", out)
	}
	if !strings.Contains(out, "Cancelled.") {
		t.Errorf("output = %q, want Cancelled message", out)
	}
}

func TestCommandAnnouncementsSanitizeTerminalControls(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}

	// OSC 52 sequence (clipboard hijack) followed by a benign filename:
	// ESC and BEL must not reach the terminal, only printable text.
	malicious := "\x1b]52;c;cGF5bG9hZA==\x07evil.pkg.tar.zst"
	cfg := *config.LoadCached()
	// Drop the configured ANSI colors so the captured output has no ESC of
	// its own and any control byte must come from the untrusted argument.
	cfg.Style.ColorPrimary = ""
	cfg.Style.ColorSuccess = ""
	cfg.Style.ColorWarning = ""
	cfg.Style.ColorError = ""
	cfg.Style.ColorInfo = ""
	cfg.Style.ColorDim = ""
	cfg.Style.ColorReset = ""
	cfg.Style.ColorBold = ""

	for name, announce := range map[string]func() string{
		"announceCommand": func() string {
			return captureStdout(t, func() {
				announceCommand(&cfg, "install", "pacman", "-U", malicious)
			})
		},
		"announceExtra": func() string {
			return captureStdout(t, func() {
				announceExtra(&cfg, "snap", "install", pack.Flags{}, malicious)
			})
		},
		"runLocalCommand dry-run": func() string {
			return captureStdout(t, func() {
				runLocalCommand("install", []string{"dpkg", "-i", malicious}, false, pack.Flags{DryRun: true}, &cfg)
			})
		},
	} {
		out := announce()
		if strings.ContainsAny(out, "\x1b\x07") {
			t.Errorf("%s emitted terminal control bytes: %q", name, out)
		}
		if !strings.Contains(out, "evil.pkg.tar.zst") {
			t.Errorf("%s output = %q, want visible package name", name, out)
		}
	}

	// The announced command must be display-only: the subprocess still gets
	// the original, unmodified argument.
	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("ALPS_TEST_ARGV", argvFile)
	stubDir := t.TempDir()
	writeArgvStub(t, stubDir, "fake-installer")
	stub := filepath.Join(stubDir, "fake-installer")

	out := captureStdout(t, func() {
		if !runLocalCommand("install", []string{stub, malicious}, false, pack.Flags{}, &cfg) {
			t.Fatal("runLocalCommand failed")
		}
	})
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("runLocalCommand announcement emitted terminal control bytes: %q", out)
	}
	wantArgv := []string{malicious}
	if got := readArgvStub(t, argvFile); !slices.Equal(got, wantArgv) {
		t.Errorf("subprocess argv = %q, want unmodified %q", got, wantArgv)
	}
}

func TestPacmanWithAURFallbackLocalPKGBUILD(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "PKGBUILD"), []byte("pkgname=foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := localPKGBUILDDir(dir); !ok || got != dir {
		t.Errorf("localPKGBUILDDir(%q) = %q, %v, want %q, true", dir, got, ok, dir)
	}
	if got, ok := localPKGBUILDDir(filepath.Join(dir, "PKGBUILD")); !ok || got != dir {
		t.Errorf("localPKGBUILDDir(PKGBUILD) = %q, %v, want %q, true", got, ok, dir)
	}

	t.Chdir(dir)
	if _, ok := localPKGBUILDDir(filepath.Base(dir)); ok {
		t.Errorf("localPKGBUILDDir(bare dir name) = true, want false")
	}
	if got, ok := localPKGBUILDDir("."); !ok || got != "." {
		t.Errorf("localPKGBUILDDir(.) = %q, %v, want ., true", got, ok)
	}

	out := captureStdout(t, func() {
		runPacmanWithAURFallback([]string{dir}, true, config.Load())
	})
	if !strings.Contains(out, "DRY-RUN: would build local PKGBUILD in "+dir) {
		t.Errorf("output = %q, want PKGBUILD dry-run message", out)
	}
}
