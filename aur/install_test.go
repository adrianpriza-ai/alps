package aur

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gpgTempHome creates a short-path GPG homedir under /tmp rather than using
// t.TempDir() directly. On macOS, t.TempDir() generates paths under $TMPDIR
// (e.g. /var/folders/…/T/TestFoo12345/001) which can exceed the ~104-character
// Unix domain socket limit, causing gpg-agent to refuse to start and key
// generation to fail. Using /tmp directly keeps the socket path well within
// that limit on both Linux and macOS.
// The directory is registered for cleanup via t.Cleanup.
func requireGPGAgent(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not installed — skipping GPG signature test")
	}
	if _, err := exec.LookPath("gpg-agent"); err != nil {
		t.Skip("gpg-agent not installed — skipping GPG signature test")
	}
}

func gpgTempHome(t *testing.T) string {
	t.Helper()
	// Explicitly use /tmp, not os.TempDir(). On macOS os.TempDir() returns
	// the process-private $TMPDIR which is a very long path.
	dir, err := os.MkdirTemp("/tmp", "gpgt-")
	if err != nil {
		t.Fatalf("gpgTempHome: %v", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatalf("gpgTempHome chmod: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// TestVerifyPGPSignatureNoSigFile verifies that a missing .sig file
// produces no error (warning only) since most AUR packages don't ship signatures.
func TestVerifyPGPSignatureNoSigFile(t *testing.T) {
	dir := t.TempDir()
	// Create a dummy package file (no .sig file alongside)
	pkgPath := filepath.Join(dir, "test-pkg-1.0.0-1-x86_64.pkg.tar.zst")
	if err := os.WriteFile(pkgPath, []byte("fake package data"), 0644); err != nil {
		t.Fatalf("failed to create test package: %v", err)
	}

	err := verifyPGPSignature(pkgPath)
	if err != nil {
		t.Errorf("expected no error for missing .sig file, got: %v", err)
	}
}

// TestVerifyPGPSignatureValidSig verifies that a valid GPG signature passes verification.
func TestVerifyPGPSignatureValidSig(t *testing.T) {
	requireGPGAgent(t)

	// Create an ephemeral GPG homedir to avoid polluting the user's keyring.
	// Use gpgTempHome (short path under /tmp) rather than t.TempDir(): on
	// macOS, t.TempDir() returns a path under /var/folders/… which can
	// exceed the ~104-char Unix socket limit, preventing gpg-agent from
	// starting and causing --gen-key to fail.
	gpgHome := gpgTempHome(t)

	// Generate a test key (non-interactive, batch mode)
	keyConfig := `%no-protection
Key-Type: RSA
Key-Length: 2048
Subkey-Type: RSA
Subkey-Length: 2048
Name-Real: Test Signer
Name-Email: test@example.com
Expire-Date: 0
%commit
`
	configPath := filepath.Join(gpgHome, "batch.conf")
	if err := os.WriteFile(configPath, []byte(keyConfig), 0600); err != nil {
		t.Fatalf("failed to write GPG batch config: %v", err)
	}

	genKey := exec.Command("gpg", "--batch", "--homedir", gpgHome, "--gen-key", configPath)
	if out, err := genKey.CombinedOutput(); err != nil {
		t.Fatalf("gpg --gen-key failed: %v\n%s", err, string(out))
	}

	// Create a dummy package file
	dir := t.TempDir()
	pkgPath := filepath.Join(dir, "test-pkg-2.0.0-1-x86_64.pkg.tar.zst")
	pkgData := []byte("this is fake package content that we will sign")
	if err := os.WriteFile(pkgPath, pkgData, 0644); err != nil {
		t.Fatalf("failed to create test package: %v", err)
	}

	// Create a detached signature
	sigPath := pkgPath + ".sig"
	sign := exec.Command("gpg", "--batch", "--homedir", gpgHome,
		"--armor", "--detach-sign", "--output", sigPath, pkgPath)
	if out, err := sign.CombinedOutput(); err != nil {
		t.Fatalf("gpg --detach-sign failed: %v\n%s", err, string(out))
	}

	// Use GNUPGHOME so verifyPGPSignature checks against the isolated test
	// keyring instead of the user's default keyring. No import/cleanup needed.
	t.Setenv("GNUPGHOME", gpgHome)
	if err := verifyPGPSignature(pkgPath); err != nil {
		t.Errorf("expected valid signature to pass verification, got: %v", err)
	}
}

// TestVerifyPGPSignatureInvalidSig verifies that a tampered package
// (valid .sig, but modified file) fails verification.
func TestVerifyPGPSignatureInvalidSig(t *testing.T) {
	requireGPGAgent(t)

	gpgHome := gpgTempHome(t)

	keyConfig := `%no-protection
Key-Type: RSA
Key-Length: 2048
Name-Real: Tamper Test
Name-Email: tamper@example.com
Expire-Date: 0
%commit
`
	configPath := filepath.Join(gpgHome, "batch.conf")
	if err := os.WriteFile(configPath, []byte(keyConfig), 0600); err != nil {
		t.Fatalf("failed to write GPG batch config: %v", err)
	}

	genKey := exec.Command("gpg", "--batch", "--homedir", gpgHome, "--gen-key", configPath)
	if out, err := genKey.CombinedOutput(); err != nil {
		t.Fatalf("gpg --gen-key failed: %v\n%s", err, string(out))
	}

	// Create and sign a package
	dir := t.TempDir()
	pkgPath := filepath.Join(dir, "tampered-pkg-1.0.0-1-x86_64.pkg.tar.zst")
	if err := os.WriteFile(pkgPath, []byte("original content"), 0644); err != nil {
		t.Fatalf("failed to create test package: %v", err)
	}

	sigPath := pkgPath + ".sig"
	sign := exec.Command("gpg", "--batch", "--homedir", gpgHome,
		"--armor", "--detach-sign", "--output", sigPath, pkgPath)
	if out, err := sign.CombinedOutput(); err != nil {
		t.Fatalf("gpg --detach-sign failed: %v\n%s", err, string(out))
	}

	// Import the public key so gpg --verify can find it
	export := exec.Command("gpg", "--homedir", gpgHome, "--armor", "--export", "tamper@example.com")
	pubKey, err := export.Output()
	if err != nil {
		t.Fatalf("gpg --export failed: %v", err)
	}
	importCmd := exec.Command("gpg", "--import")
	importCmd.Stdin = strings.NewReader(string(pubKey))
	importCmd.CombinedOutput() //nolint:errcheck
	defer exec.Command("gpg", "--batch", "--yes", "--delete-keys", "tamper@example.com").Run()

	// Tamper with the package AFTER signing
	if err := os.WriteFile(pkgPath, []byte("TAMPERED content!!!"), 0644); err != nil {
		t.Fatalf("failed to tamper package: %v", err)
	}

	// Verification should FAIL
	err = verifyPGPSignature(pkgPath)
	if err == nil {
		t.Error("expected error for tampered package, got nil")
	}
	if !strings.Contains(err.Error(), "GPG verification FAILED") {
		t.Errorf("expected error message to contain 'GPG verification FAILED', got: %v", err)
	}
}

// TestVerifyPGPSignatureWrongKey verifies that a signature made with a
// different key fails verification.
func TestVerifyPGPSignatureWrongKey(t *testing.T) {
	requireGPGAgent(t)

	// Generate two separate keyrings with different keys
	signerHome := gpgTempHome(t)
	wrongKeyHome := gpgTempHome(t)

	// Signer key
	signerConfig := `%no-protection
Key-Type: RSA
Key-Length: 2048
Name-Real: Real Signer
Name-Email: real@example.com
Expire-Date: 0
%commit
`
	if err := os.WriteFile(filepath.Join(signerHome, "batch.conf"), []byte(signerConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("gpg", "--batch", "--homedir", signerHome, "--gen-key",
		filepath.Join(signerHome, "batch.conf")).CombinedOutput(); err != nil {
		t.Fatalf("gpg --gen-key (signer) failed: %v\n%s", err, string(out))
	}

	// Wrong key
	wrongConfig := `%no-protection
Key-Type: RSA
Key-Length: 2048
Name-Real: Wrong Key
Name-Email: wrong@example.com
Expire-Date: 0
%commit
`
	if err := os.WriteFile(filepath.Join(wrongKeyHome, "batch.conf"), []byte(wrongConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("gpg", "--batch", "--homedir", wrongKeyHome, "--gen-key",
		filepath.Join(wrongKeyHome, "batch.conf")).CombinedOutput(); err != nil {
		t.Fatalf("gpg --gen-key (wrong) failed: %v\n%s", err, string(out))
	}

	// Create and sign with the signer key
	dir := t.TempDir()
	pkgPath := filepath.Join(dir, "signed-pkg-1.0.0-1-x86_64.pkg.tar.zst")
	if err := os.WriteFile(pkgPath, []byte("signed content"), 0644); err != nil {
		t.Fatal(err)
	}

	sigPath := pkgPath + ".sig"
	sign := exec.Command("gpg", "--batch", "--homedir", signerHome,
		"--armor", "--detach-sign", "--output", sigPath, pkgPath)
	if out, err := sign.CombinedOutput(); err != nil {
		t.Fatalf("gpg --detach-sign failed: %v\n%s", err, string(out))
	}

	// Import only the WRONG key into the default keyring
	wrongExport := exec.Command("gpg", "--homedir", wrongKeyHome, "--armor", "--export", "wrong@example.com")
	wrongPub, err := wrongExport.Output()
	if err != nil {
		t.Fatal(err)
	}
	importCmd := exec.Command("gpg", "--import")
	importCmd.Stdin = strings.NewReader(string(wrongPub))
	importCmd.CombinedOutput() //nolint:errcheck
	defer exec.Command("gpg", "--batch", "--yes", "--delete-keys", "wrong@example.com").Run()

	// Verification should FAIL — wrong key can't verify
	err = verifyPGPSignature(pkgPath)
	if err == nil {
		t.Error("expected error for wrong key signature, got nil")
	}
}

// TestFindBuiltPackages verifies that findBuiltPackages correctly identifies
// .pkg.tar.* files while excluding .sig files and directories.
func TestFindBuiltPackages(t *testing.T) {
	dir := t.TempDir()

	// Create various files
	files := []struct {
		name    string
		isDir   bool
		wantPkg bool
	}{
		{"foo-1.0-1-x86_64.pkg.tar.zst", false, true},
		{"foo-1.0-1-x86_64.pkg.tar.zst.sig", false, false},
		{"bar-2.0-1-x86_64.pkg.tar.xz", false, true},
		{"bar-2.0-1-x86_64.pkg.tar.xz.sig", false, false},
		{"not-a-package.txt", false, false},
		{"subdir", true, false},
		{"pkg.tar.zst", false, false}, // no .pkg prefix
	}

	for _, f := range files {
		path := filepath.Join(dir, f.name)
		if f.isDir {
			if err := os.Mkdir(path, 0755); err != nil {
				t.Fatalf("failed to create dir %s: %v", f.name, err)
			}
		} else {
			if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
				t.Fatalf("failed to create file %s: %v", f.name, err)
			}
		}
	}

	pkgs, err := findBuiltPackages(dir, time.Time{})
	if err != nil {
		t.Fatalf("findBuiltPackages failed: %v", err)
	}

	// Should find exactly the two .pkg.tar.* files
	expectedCount := 2
	if len(pkgs) != expectedCount {
		t.Errorf("expected %d packages, got %d: %v", expectedCount, len(pkgs), pkgs)
	}

	for _, pkg := range pkgs {
		base := filepath.Base(pkg)
		if !strings.Contains(base, ".pkg.tar.") || strings.HasSuffix(base, ".sig") {
			t.Errorf("unexpected file in results: %s", base)
		}
	}
}

// TestFindBuiltPackagesEmpty verifies that findBuiltPackages returns nil
// for an empty directory.
func TestFindBuiltPackagesEmpty(t *testing.T) {
	dir := t.TempDir()
	pkgs, err := findBuiltPackages(dir, time.Time{})
	if err != nil {
		t.Fatalf("findBuiltPackages failed: %v", err)
	}
	if pkgs != nil {
		t.Errorf("expected nil for empty dir, got %v", pkgs)
	}
}

// TestFindBuiltPackagesNonexistent verifies that findBuiltPackages returns
// an error for a nonexistent directory.
func TestFindBuiltPackagesNonexistent(t *testing.T) {
	_, err := findBuiltPackages("/nonexistent/path/12345", time.Time{})
	if err == nil {
		t.Error("expected error for nonexistent directory, got nil")
	}
}

// TestFindBuiltPackagesSinceFiltersOldFiles verifies that findBuiltPackages
// skips archives whose mtime predates the given timestamp, so archives left
// behind by an earlier build are not handed to pacman -U.
func TestFindBuiltPackagesSinceFiltersOldFiles(t *testing.T) {
	dir := t.TempDir()

	oldPath := filepath.Join(dir, "old.pkg.tar.zst")
	newPath := filepath.Join(dir, "new.pkg.tar.zst")
	for _, p := range []string{oldPath, newPath} {
		if err := os.WriteFile(p, []byte("content"), 0644); err != nil {
			t.Fatalf("failed to create %s: %v", p, err)
		}
	}
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(oldPath, hourAgo, hourAgo); err != nil {
		t.Fatalf("os.Chtimes failed: %v", err)
	}

	pkgs, err := findBuiltPackages(dir, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("findBuiltPackages failed: %v", err)
	}
	if len(pkgs) != 1 {
		t.Fatalf("expected 1 package, got %d: %v", len(pkgs), pkgs)
	}
	if got := filepath.Base(pkgs[0]); got != "new.pkg.tar.zst" {
		t.Errorf("findBuiltPackages kept %q, want only new.pkg.tar.zst", got)
	}
}

// TestFindReusableBuiltPackageReturnsSplitPackageSet verifies that the reuse
// path collects every sibling archive of a split package at the requested
// version, deduplicates same-name archives, and drops stale versions.
// inspectBuiltPackage shells out to pacman -Qp, so a stub pacman on PATH
// parses "<name>-<pkgver>-<pkgrel>-<arch>.pkg.tar.*" names into "<name> <version>".
func TestFindReusableBuiltPackageReturnsSplitPackageSet(t *testing.T) {
	dir := t.TempDir()
	writeArchive := func(name string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00, 0x01}, 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	writeArchive("foo-1.0-1-x86_64.pkg.tar.zst")
	writeArchive("foo-docs-1.0-1-x86_64.pkg.tar.zst")
	writeArchive("foo-1.0-1-x86_64.pkg.tar")     // duplicate of the first by name+version
	writeArchive("foo-0.9-1-x86_64.pkg.tar.zst") // stale

	pacmanDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"base=$(basename \"$2\")\n" +
		"stem=${base%.pkg.tar.*}\n" +
		"ver=$(echo \"$stem\" | awk -F- '{print $(NF-2) \"-\" $(NF-1)}')\n" +
		"echo \"$stem\" | awk -F- -v v=\"$ver\" '{name=$1; for (i=2; i<=NF-3; i++) name=name \"-\" $i; print name, v}'\n"
	if err := os.WriteFile(filepath.Join(pacmanDir, "pacman"), []byte(script), 0755); err != nil {
		t.Fatalf("failed to write stub pacman: %v", err)
	}
	t.Setenv("PATH", pacmanDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	pkg := &Package{Name: "foo", Version: "1.0-1", PackageBase: "foo"}
	matches, err := findReusableBuiltPackage(pkg, dir)
	if err != nil {
		t.Fatalf("findReusableBuiltPackage failed: %v", err)
	}

	got := map[string]string{}
	for _, m := range matches {
		got[m.Name] = m.Version
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 matching archives, got %d: %+v", len(matches), matches)
	}
	if got["foo"] != "1.0-1" || got["foo-docs"] != "1.0-1" {
		t.Errorf("expected foo and foo-docs at 1.0-1, got %v", got)
	}
}

// TestValidUserName verifies the guard applied to SUDO_USER/DOAS_USER before
// the value is passed to sudo -u / doas -u.
func TestValidUserName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"root", true},
		{"alice", true},
		{"a.b-c_1", true},
		{"", false},
		{"-rf", false},
		{"a b", false},
		{"a;b", false},
		{"../../x", false},
	}
	for _, tt := range tests {
		if got := validUserName(tt.name); got != tt.want {
			t.Errorf("validUserName(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestOriginalUserRejectsInvalidNames verifies that an environment-supplied
// user name failing validation makes originalUser return empty, which sends
// unprivilegedCommand down its refusing-to-run-as-root error path.
func TestOriginalUserRejectsInvalidNames(t *testing.T) {
	t.Setenv("SUDO_USER", "-rf")
	t.Setenv("DOAS_USER", "")
	if got := originalUser(); got != "" {
		t.Errorf("originalUser with SUDO_USER=-rf = %q, want empty", got)
	}

	t.Setenv("SUDO_USER", "alice")
	if got := originalUser(); got != "alice" {
		t.Errorf("originalUser with SUDO_USER=alice = %q, want alice", got)
	}
}

// TestValidatePackageArchive covers the magic-byte gate that decides whether a
// cached .pkg.tar.* from ~/.cache/alps/aur/ is worth re-inspecting. A valid
// file must start with the zstd, xz, or gzip magic; anything else (including
// the empty file or a truncated download) is rejected.
func TestValidatePackageArchive(t *testing.T) {
	dir := t.TempDir()

	write := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}

	tests := []struct {
		name    string
		content []byte
		wantErr bool
	}{
		{"zstd", []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00, 0x01}, false},
		{"zstd_with_payload", append([]byte{0x28, 0xB5, 0x2F, 0xFD}, []byte("frame-data")...), false},
		{"xz", []byte{0xFD, 0x37, 0x7A, 0x58, 0x5A, 0x00, 0x01}, false},
		{"xz_with_payload", append([]byte{0xFD, 0x37, 0x7A, 0x58, 0x5A, 0x00}, []byte("stream")...), false},
		{"gzip", []byte{0x1F, 0x8B, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00}, false},
		{"empty", []byte{}, true},
		{"plain_text", []byte("this is not a package"), true},
		{"truncated_zstd", []byte{0x28, 0xB5, 0x2F}, true},
		{"wrong_xz_eos", []byte{0xFD, 0x37, 0x7A, 0x58, 0x5A, 0xFF}, true},
		{"single_byte_zstd", []byte{0x28}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := write("pkg-"+tc.name+".pkg.tar.zst", tc.content)
			err := validatePackageArchive(path)
			if tc.wantErr && err == nil {
				t.Errorf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("expected nil, got %v", err)
			}
		})
	}

	// Nonexistent path should surface the underlying os.Open error.
	if err := validatePackageArchive(filepath.Join(dir, "does-not-exist")); err == nil {
		t.Error("expected error for missing file, got nil")
	}
}

// TestVerifyAURRemoteMatch verifies that verifyAURRemote succeeds
// when the remote URL matches the expected URL.
func TestVerifyAURRemoteMatch(t *testing.T) {
	dir := t.TempDir()

	// Init a git repo with a known remote URL
	expectedURL := "https://aur.archlinux.org/test-pkg.git"
	init := exec.Command("git", "init", dir)
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, string(out))
	}
	remote := exec.Command("git", "-C", dir, "remote", "add", "origin", expectedURL)
	if out, err := remote.CombinedOutput(); err != nil {
		t.Fatalf("git remote add failed: %v\n%s", err, string(out))
	}

	err := verifyAURRemote(dir, expectedURL)
	if err != nil {
		t.Errorf("expected no error for matching URL, got: %v", err)
	}
}

// TestVerifyAURRemoteMismatch verifies that verifyAURRemote fails
// when the remote URL does not match the expected URL.
func TestVerifyAURRemoteMismatch(t *testing.T) {
	dir := t.TempDir()

	// Init a git repo with a WRONG remote URL (simulating URL rewriting)
	expectedURL := "https://aur.archlinux.org/test-pkg.git"
	wrongURL := "https://evil.example.com/test-pkg.git"
	init := exec.Command("git", "init", dir)
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, string(out))
	}
	remote := exec.Command("git", "-C", dir, "remote", "add", "origin", wrongURL)
	if out, err := remote.CombinedOutput(); err != nil {
		t.Fatalf("git remote add failed: %v\n%s", err, string(out))
	}

	err := verifyAURRemote(dir, expectedURL)
	if err == nil {
		t.Error("expected error for mismatched URL, got nil")
	}
	if !strings.Contains(err.Error(), "remote URL mismatch") {
		t.Errorf("expected 'remote URL mismatch' in error, got: %v", err)
	}
}

// TestVerifyAURRemoteNoRemote verifies that verifyAURRemote returns an error
// when the repo has no remote configured.
func TestVerifyAURRemoteNoRemote(t *testing.T) {
	dir := t.TempDir()
	init := exec.Command("git", "init", dir)
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, string(out))
	}
	// No remote added — get-url will fail
	err := verifyAURRemote(dir, "https://aur.archlinux.org/foo.git")
	if err == nil {
		t.Error("expected error for missing remote, got nil")
	}
}

// TestSafeMakepkgEnvStripsSecrets verifies that sensitive environment variables
// (tokens, secrets, passwords, AWS keys) are stripped from the environment passed to makepkg.
func TestSafeMakepkgEnvStripsSecrets(t *testing.T) {
	// Set test environment variables
	t.Setenv("GITHUB_TOKEN", "ghp_secret_token_12345")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
	t.Setenv("DATABASE_PASSWORD", "super_secret_db_pass")
	t.Setenv("CUSTOM_API_KEY", "secret_key_value")
	t.Setenv("MY_PRIVATE_AUTH", "bearer_token")
	t.Setenv("MAKEFLAGS", "-j8")
	t.Setenv("PATH", "/usr/bin:/bin")

	env := safeMakepkgEnv()

	// Verify secrets are NOT present
	for _, e := range env {
		parts := strings.SplitN(e, "=", 2)
		key := parts[0]
		if isSensitiveEnvKey(key) {
			t.Errorf("safeMakepkgEnv leaked sensitive key %q: %s", key, e)
		}
		if key == "GITHUB_TOKEN" || key == "AWS_SECRET_ACCESS_KEY" ||
			key == "DATABASE_PASSWORD" || key == "CUSTOM_API_KEY" || key == "MY_PRIVATE_AUTH" {
			t.Errorf("safeMakepkgEnv contained forbidden variable %q", key)
		}
	}

	// Verify safe build flags ARE present
	hasMakeflags := false
	hasPath := false
	for _, e := range env {
		if strings.HasPrefix(e, "MAKEFLAGS=") {
			hasMakeflags = true
		}
		if strings.HasPrefix(e, "PATH=") {
			hasPath = true
		}
	}
	if !hasMakeflags {
		t.Error("safeMakepkgEnv stripped safe variable MAKEFLAGS")
	}
	if !hasPath {
		t.Error("safeMakepkgEnv stripped safe variable PATH")
	}
}

// TestUnprivilegedCommandNonRoot verifies that when running as non-root,
// unprivilegedCommand returns a direct execution command without sudo.
func TestUnprivilegedCommandNonRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root — skipping non-root test")
	}
	cmd, err := unprivilegedCommand("echo", "hello")
	if err != nil {
		t.Fatalf("unprivilegedCommand failed: %v", err)
	}
	if cmd.Path == "" && len(cmd.Args) == 0 {
		t.Fatal("empty command returned")
	}
	if cmd.Args[0] != "echo" {
		t.Errorf("expected command 'echo', got %q", cmd.Args[0])
	}
}

// installStubGitAndMakepkg puts a recording stub git and a failing stub
// makepkg at the front of PATH for the duration of the test. The git stub
// appends every invocation (one argument per line) to <dir>/git.log and then
// exits 1, so any clone/fetch attempt both shows up in the log and aborts
// the build. Returns the path to git.log.
func installStubGitAndMakepkg(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitLog := filepath.Join(dir, "git.log")
	gitStub := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\"; done >> " + gitLog + "\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(gitStub), 0755); err != nil {
		t.Fatalf("failed to write stub git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "makepkg"), []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatalf("failed to write stub makepkg: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return gitLog
}

// TestBuildPackageWithSyncedMapSkipsGit verifies that buildPackage with a
// populated synced map builds the existing checkout without touching git:
// the reviewed checkout must be the built checkout, not re-cloned after the
// user approved it. The nil-synced case is included as a control to show the
// stub actually catches a clone attempt.
func TestBuildPackageWithSyncedMapSkipsGit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root — makepkg path refuses root; skipping")
	}

	t.Run("populated synced map does not invoke git", func(t *testing.T) {
		gitLog := installStubGitAndMakepkg(t)
		pkg := &Package{Name: "stub-pkg", Version: "1.0-1"}

		err := buildPackage(pkg, t.TempDir(), false, map[string]bool{"stub-pkg": true})
		if err == nil {
			t.Fatal("expected an error (stub makepkg fails), got nil")
		}
		if !strings.Contains(err.Error(), "makepkg failed") {
			t.Errorf("expected to reach makepkg, got: %v", err)
		}
		if data, readErr := os.ReadFile(gitLog); readErr == nil && strings.TrimSpace(string(data)) != "" {
			t.Errorf("buildPackage invoked git despite synced map: %s", strings.TrimSpace(string(data)))
		}
	})

	t.Run("nil synced map invokes git", func(t *testing.T) {
		gitLog := installStubGitAndMakepkg(t)
		pkg := &Package{Name: "stub-pkg", Version: "1.0-1"}

		err := buildPackage(pkg, t.TempDir(), false, nil)
		if err == nil {
			t.Fatal("expected an error (stub git fails the clone), got nil")
		}
		if !strings.Contains(err.Error(), "git clone failed") {
			t.Errorf("expected the stub git clone to be attempted, got: %v", err)
		}
		if data, readErr := os.ReadFile(gitLog); readErr != nil || strings.TrimSpace(string(data)) == "" {
			t.Error("buildPackage with nil synced map did not invoke git")
		}
	})
}

// TestInstallWithHelperEnvStripsSecrets verifies that the environment handed
// to an AUR helper is the sanitized makepkg environment, not a full copy of
// the parent process environment: secrets must not reach helper/makepkg/
// PKGBUILD execution.
func TestInstallWithHelperEnvStripsSecrets(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root — installWithHelper refuses root; skipping")
	}
	dir := t.TempDir()
	envFile := filepath.Join(dir, "env.txt")
	helper := "#!/bin/sh\n" +
		"env > " + envFile + "\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "fakehelper"), []byte(helper), 0755); err != nil {
		t.Fatalf("failed to write stub helper: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GITHUB_TOKEN", "ghp_secret_token_12345")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
	t.Setenv("TERM", "dumb")

	if err := installWithHelper("fakehelper", []string{"stub-pkg"}); err != nil {
		t.Fatalf("installWithHelper failed: %v", err)
	}

	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("stub helper recorded no environment: %v", err)
	}
	hasTerm := false
	for _, line := range strings.Split(string(data), "\n") {
		key := line
		if idx := strings.Index(line, "="); idx >= 0 {
			key = line[:idx]
		}
		if key == "GITHUB_TOKEN" || key == "AWS_SECRET_ACCESS_KEY" {
			t.Errorf("helper environment leaked secret variable %q", key)
		}
		if line == "TERM=xterm-256color" {
			hasTerm = true
		}
	}
	if !hasTerm {
		t.Error("helper environment is missing forced TERM=xterm-256color")
	}
}

// TestResolveDepTreeRejectsInvalidDepName verifies that a dep name failing
// validation (e.g. option-shaped "--bad") aborts resolution before the name
// reaches any pacman probe.
func TestResolveDepTreeRejectsInvalidDepName(t *testing.T) {
	installStubPacman(t, 1) // exit 1: every probe reports "missing"

	pkg := &Package{Name: "parent-pkg", Depends: []string{"--bad"}}
	var ordered []*Package
	var repoDeps []string
	err := resolveDepTree(pkg, make(map[string]bool), &ordered, &repoDeps, "!", newPkgCache())
	if err == nil {
		t.Fatal("expected an error for an invalid dep name, got nil")
	}
	if !strings.Contains(err.Error(), `dep "--bad"`) {
		t.Errorf("error should name the invalid dep, got: %v", err)
	}
	if !strings.Contains(err.Error(), "parent-pkg") {
		t.Errorf("error should name the requiring package, got: %v", err)
	}
}

// TestResolveLocalDepsRejectsInvalidDepName verifies the same dep-name gate
// on the local PKGBUILD resolution path.
func TestResolveLocalDepsRejectsInvalidDepName(t *testing.T) {
	installStubPacman(t, 1) // exit 1: every probe reports "missing"

	_, _, err := resolveLocalDeps([]string{"--bad"}, newPkgCache(), "!")
	if err == nil {
		t.Fatal("expected an error for an invalid dep name, got nil")
	}
	if !strings.Contains(err.Error(), `dep "--bad"`) {
		t.Errorf("error should name the invalid dep, got: %v", err)
	}
}

// TestBuildMarkerBindsCachedArchive verifies M2: a cached archive is reusable
// only while it matches the build marker's recorded hash; tampering with the
// archive makes it ineligible for reuse.
func TestBuildMarkerBindsCachedArchive(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: unprivilegedCommand refuses git")
	}
	dir := t.TempDir()
	initTestRepo(t, dir, "pkgname=foo\npkgver=1.0\n")
	archive := filepath.Join(dir, "foo-1.0-1-x86_64.pkg.tar.zst")
	if err := os.WriteFile(archive, []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00, 0x01}, 0644); err != nil {
		t.Fatal(err)
	}
	pkg := &Package{Name: "foo", Version: "1.0-1"}
	if err := writeBuildMarker(dir, pkg, []string{archive}); err != nil {
		t.Fatalf("writeBuildMarker: %v", err)
	}
	cached := []builtPackage{{Path: archive, Name: "foo", Version: "1.0-1"}}
	if got := filterReusableByMarker(pkg, dir, cached); len(got) != 1 {
		t.Fatalf("expected marker-bound archive to be reusable, got %d", len(got))
	}
	if err := os.WriteFile(archive, []byte{0x28, 0xB5, 0x2F, 0xFD, 0xFF, 0xFF}, 0644); err != nil {
		t.Fatal(err)
	}
	if got := filterReusableByMarker(pkg, dir, cached); len(got) != 0 {
		t.Fatalf("tampered archive must not be reusable, got %d", len(got))
	}
}

// TestBuildMarkerRejectsStaleSourceOrMissingMarker verifies M2: no marker or a
// marker from an older commit/PKGBUILD blocks cache reuse.
func TestBuildMarkerRejectsStaleSourceOrMissingMarker(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: unprivilegedCommand refuses git")
	}
	dir := t.TempDir()
	initTestRepo(t, dir, "pkgname=foo\npkgver=1.0\n")
	archive := filepath.Join(dir, "foo-1.0-1-x86_64.pkg.tar.zst")
	if err := os.WriteFile(archive, []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00, 0x01}, 0644); err != nil {
		t.Fatal(err)
	}
	pkg := &Package{Name: "foo", Version: "1.0-1"}
	cached := []builtPackage{{Path: archive, Name: "foo", Version: "1.0-1"}}
	if got := filterReusableByMarker(pkg, dir, cached); len(got) != 0 {
		t.Fatalf("missing marker must reject reuse, got %d", len(got))
	}
	if err := writeBuildMarker(dir, pkg, []string{archive}); err != nil {
		t.Fatal(err)
	}
	commitChange(t, dir, "update source")
	if got := filterReusableByMarker(pkg, dir, cached); len(got) != 0 {
		t.Fatalf("stale marker after source change must reject reuse, got %d", len(got))
	}
}

// TestSyncAURRepoRejectsSymlinks verifies L6: a symlinked cache directory or a
// symlinked .git is refused before any git command runs.
func TestSyncAURRepoRejectsSymlinks(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	link := filepath.Join(root, "pkg-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := syncAURRepo("foo", link, true); err == nil || !strings.Contains(err.Error(), "symlinked cache path") {
		t.Fatalf("expected symlinked cache path error, got: %v", err)
	}
	dir := filepath.Join(root, "pkg-dir")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := syncAURRepo("foo", dir, true); err == nil || !strings.Contains(err.Error(), "symlinked .git") {
		t.Fatalf("expected symlinked .git error, got: %v", err)
	}
}

// TestEditorIsSafeAllowlist verifies L2: only known editor binaries pass;
// shells and interpreters are rejected so EDITOR=sh cannot run the PKGBUILD.
func TestEditorIsSafeAllowlist(t *testing.T) {
	for _, ed := range []string{"nano", "vim", "/usr/bin/vim", "micro", "nvim"} {
		if !editorIsSafe(ed) {
			t.Errorf("editorIsSafe(%q) = false, want true", ed)
		}
	}
	for _, ed := range []string{"", "sh", "bash", "/bin/sh", "zsh", "fish", "python3", "perl", "nano -w", "vi;rm -rf /", "-nano"} {
		if editorIsSafe(ed) {
			t.Errorf("editorIsSafe(%q) = true, want false", ed)
		}
	}
}

// TestUnprivilegedGitCommandEnvAfterPrivilegePrefix verifies L7: the git
// config overrides are passed as env(1) arguments, so they survive sudo's
// env_reset, and are also present in the process environment.
func TestUnprivilegedGitCommandEnvAfterPrivilegePrefix(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: unprivilegedCommand requires SUDO_USER/DOAS_USER")
	}
	cmd, err := unprivilegedGitCommand("-C", ".", "status")
	if err != nil {
		t.Fatalf("unprivilegedGitCommand: %v", err)
	}
	args := strings.Join(cmd.Args, " ")
	for _, want := range []string{"env", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "git"} {
		if !strings.Contains(args, want) {
			t.Errorf("git command args %q missing %q", args, want)
		}
	}
	env := strings.Join(cmd.Env, "\n")
	for _, want := range []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null"} {
		if !strings.Contains(env, want) {
			t.Errorf("git command env missing %q", want)
		}
	}
}

// TestParseGPGStatusRequiresTrust verifies L3: a good signature from an
// untrusted key is rejected; trusted/ultimate keys pass.
func TestParseGPGStatusRequiresTrust(t *testing.T) {
	cases := []struct {
		name, out            string
		good, valid, trusted bool
	}{
		{"untrusted key", "[GNUPG:] GOODSIG 1 Foo\n[GNUPG:] VALIDSIG ABC 2026-01-01\n[GNUPG:] TRUST_UNDEFINED 0 pgp\n", true, true, false},
		{"trusted key", "[GNUPG:] GOODSIG 1 Foo\n[GNUPG:] VALIDSIG ABC 2026-01-01\n[GNUPG:] TRUST_FULLY 0 pgp\n", true, true, true},
		{"ultimate trust", "[GNUPG:] GOODSIG 1 Foo\n[GNUPG:] VALIDSIG ABC 2026-01-01\n[GNUPG:] TRUST_ULTIMATE 0 pgp\n", true, true, true},
		{"bad signature", "[GNUPG:] BADSIG 1 Foo\n[GNUPG:] TRUST_ULTIMATE 0 pgp\n", false, false, true},
	}
	for _, tc := range cases {
		g, v, tr := parseGPGStatus(tc.out)
		if g != tc.good || v != tc.valid || tr != tc.trusted {
			t.Errorf("%s: parseGPGStatus = (%v,%v,%v), want (%v,%v,%v)", tc.name, g, v, tr, tc.good, tc.valid, tc.trusted)
		}
	}
}

// TestFetchABSUsesAspUnprivileged verifies M4: the asp path runs through the
// unprivileged command wrapper and exports into a user-writable cache dir.
func TestFetchABSUsesAspUnprivileged(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: requires SUDO_USER/DOAS_USER for the unprivileged path")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SUDO_USER", "")
	t.Setenv("DOAS_USER", "")
	bin := t.TempDir()
	script := "#!/bin/sh\nmkdir -p \"$2\"\nprintf 'pkgname=foo\\n' > \"$2/PKGBUILD\"\n"
	if err := os.WriteFile(filepath.Join(bin, "asp"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := FetchABS("foo")
	if err != nil {
		t.Fatalf("FetchABS: %v", err)
	}
	if filepath.Base(dir) != "foo" {
		t.Errorf("FetchABS returned %q, want path ending in foo", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "PKGBUILD")); err != nil {
		t.Errorf("expected PKGBUILD in %s: %v", dir, err)
	}
}
