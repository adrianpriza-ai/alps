package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/adrianpriza-ai/alps/config"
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

	// Only the apt stub is on PATH: no apt-cache (so every operand stays a
	// repo target) and no snap (so the fallback prompt is skipped).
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
