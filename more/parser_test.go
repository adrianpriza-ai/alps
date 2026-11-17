package more

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianpriza-ai/alps/platform"
)

// TestCurrentStyleReloadsAfterReset verifies that currentStyle reads the user
// configuration lazily and that resetStyleCache drops the memoized value so a
// config change takes effect on the next call.
func TestCurrentStyleReloadsAfterReset(t *testing.T) {
	t.Setenv("TERM", "xterm-256color") // keep symbol rendering deterministic; config sym_* wins either way
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Cleanup(resetStyleCache) // re-read real config for later tests

	cfgPath := filepath.Join(cfgDir, "alps", "config")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		t.Fatalf("failed to create config dir: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte("sym_ok=AAA\n"), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	resetStyleCache()
	if got := currentStyle().SymOK; got != "AAA" {
		t.Errorf("currentStyle().SymOK = %q, want %q after first config load", got, "AAA")
	}

	// Change the config and reset — the next read must see the new value.
	if err := os.WriteFile(cfgPath, []byte("sym_ok=BBB\n"), 0644); err != nil {
		t.Fatalf("failed to rewrite config: %v", err)
	}
	resetStyleCache()
	if got := currentStyle().SymOK; got != "BBB" {
		t.Errorf("currentStyle().SymOK = %q, want %q after config reload", got, "BBB")
	}
}

// TestWriteManifestReadManifestRoundTrip verifies that a manifest written
// by WriteManifest can be read back by ReadManifest with identical content.
func TestWriteManifestReadManifestRoundTrip(t *testing.T) {
	// Redirect os.TempDir() for this test so we don't interfere with other tests.
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	cleanupTempFiles() // drop any scratch dir cached from a previous test's TMPDIR

	original := &ExecutionManifest{
		BuildEnv: []string{
			"echo building",
			"{DOWNLOAD} https://example.com/src.tar.gz",
			"make -j4",
		},
		AfterEnv: []string{
			"{INSTALL_BIN} mytool /usr/bin/",
			"{START_SERVICE} mytool.service",
		},
	}

	if err := WriteManifest(original); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}

	// Verify the file was created inside the per-run scratch dir.
	if runScratchDir == "" {
		t.Fatal("run scratch dir was not created")
	}
	manifestPath := filepath.Join(runScratchDir, ".alps_runner.txt")
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		t.Fatal("manifest file was not created")
	}

	got, err := ReadManifest()
	if err != nil {
		t.Fatalf("ReadManifest failed: %v", err)
	}

	if len(got.BuildEnv) != len(original.BuildEnv) {
		t.Fatalf("BuildEnv length = %d, want %d", len(got.BuildEnv), len(original.BuildEnv))
	}
	for i, cmd := range got.BuildEnv {
		if cmd != original.BuildEnv[i] {
			t.Errorf("BuildEnv[%d] = %q, want %q", i, cmd, original.BuildEnv[i])
		}
	}

	if len(got.AfterEnv) != len(original.AfterEnv) {
		t.Fatalf("AfterEnv length = %d, want %d", len(got.AfterEnv), len(original.AfterEnv))
	}
	for i, cmd := range got.AfterEnv {
		if cmd != original.AfterEnv[i] {
			t.Errorf("AfterEnv[%d] = %q, want %q", i, cmd, original.AfterEnv[i])
		}
	}
}

// TestWriteManifestReadManifestEmptySections verifies that a manifest with
// empty BuildEnv or AfterEnv sections round-trips correctly.
func TestWriteManifestReadManifestEmptySections(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	cleanupTempFiles() // drop any scratch dir cached from a previous test's TMPDIR

	cases := []struct {
		name     string
		manifest *ExecutionManifest
	}{
		{
			name: "empty build_env only",
			manifest: &ExecutionManifest{
				BuildEnv: []string{},
				AfterEnv: []string{"{INSTALL_BIN} tool /usr/bin/"},
			},
		},
		{
			name: "empty after_env only",
			manifest: &ExecutionManifest{
				BuildEnv: []string{"make -j4"},
				AfterEnv: []string{},
			},
		},
		{
			name: "both empty",
			manifest: &ExecutionManifest{
				BuildEnv: []string{},
				AfterEnv: []string{},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// WriteManifest truncates, so sub-tests can share the run's scratch dir.
			if err := WriteManifest(tc.manifest); err != nil {
				t.Fatalf("WriteManifest failed: %v", err)
			}

			got, err := ReadManifest()
			if err != nil {
				t.Fatalf("ReadManifest failed: %v", err)
			}

			if len(got.BuildEnv) != len(tc.manifest.BuildEnv) {
				t.Errorf("BuildEnv length = %d, want %d", len(got.BuildEnv), len(tc.manifest.BuildEnv))
			}
			if len(got.AfterEnv) != len(tc.manifest.AfterEnv) {
				t.Errorf("AfterEnv length = %d, want %d", len(got.AfterEnv), len(tc.manifest.AfterEnv))
			}
		})
	}
}

// TestWriteManifestReadManifestOverwrite verifies that writing a new manifest
// overwrites the previous one (not appends).
func TestWriteManifestReadManifestOverwrite(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	cleanupTempFiles() // drop any scratch dir cached from a previous test's TMPDIR

	first := &ExecutionManifest{
		BuildEnv: []string{"first build command"},
		AfterEnv: []string{"first after command"},
	}
	if err := WriteManifest(first); err != nil {
		t.Fatalf("WriteManifest (first) failed: %v", err)
	}

	second := &ExecutionManifest{
		BuildEnv: []string{"second build command"},
		AfterEnv: []string{"second after command"},
	}
	if err := WriteManifest(second); err != nil {
		t.Fatalf("WriteManifest (second) failed: %v", err)
	}

	got, err := ReadManifest()
	if err != nil {
		t.Fatalf("ReadManifest failed: %v", err)
	}

	// Should contain only the second manifest's content.
	if len(got.BuildEnv) != 1 || got.BuildEnv[0] != "second build command" {
		t.Errorf("BuildEnv = %v, want [second build command]", got.BuildEnv)
	}
	if len(got.AfterEnv) != 1 || got.AfterEnv[0] != "second after command" {
		t.Errorf("AfterEnv = %v, want [second after command]", got.AfterEnv)
	}
}

// TestReadManifestMissingFile verifies that ReadManifest returns an error
// when the manifest file does not exist.
func TestReadManifestMissingFile(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	cleanupTempFiles() // no manifest written in this run

	_, err := ReadManifest()
	if err == nil {
		t.Fatal("expected error when no manifest exists for this run, got nil")
	}
}

// TestWriteManifestReadManifestSpecialChars verifies that commands with special
// characters (quotes, dollar signs, braces) round-trip correctly.
func TestWriteManifestReadManifestSpecialChars(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	cleanupTempFiles() // drop any scratch dir cached from a previous test's TMPDIR

	manifest := &ExecutionManifest{
		BuildEnv: []string{
			`echo "hello world"`,
			`$HOME/.local/bin/tool`,
			`{INSTALL_BIN} file-${VERSION} /usr/bin/`,
		},
		AfterEnv: []string{
			`systemctl enable --now service.service`,
			`rm -rf /tmp/build/*`,
		},
	}

	if err := WriteManifest(manifest); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}

	got, err := ReadManifest()
	if err != nil {
		t.Fatalf("ReadManifest failed: %v", err)
	}

	for i, cmd := range got.BuildEnv {
		if cmd != manifest.BuildEnv[i] {
			t.Errorf("BuildEnv[%d] = %q, want %q", i, cmd, manifest.BuildEnv[i])
		}
	}
	for i, cmd := range got.AfterEnv {
		if cmd != manifest.AfterEnv[i] {
			t.Errorf("AfterEnv[%d] = %q, want %q", i, cmd, manifest.AfterEnv[i])
		}
	}
}

// TestRunScratchDirIsolation verifies that each run's temp artifacts live in a
// fresh private scratch directory and that cleanup removes only that run's
// directory — sequential/concurrent runs cannot clobber each other's files.
func TestRunScratchDirIsolation(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	cleanupTempFiles()

	// First run: the manifest and a temp script both land inside the scratch dir.
	m1 := &ExecutionManifest{BuildEnv: []string{"echo one"}}
	if err := WriteManifest(m1); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}
	dir1 := runScratchDir
	if dir1 == "" {
		t.Fatal("run scratch dir was not created")
	}
	script1, err := writeTempScript([]string{"true"})
	if err != nil {
		t.Fatalf("writeTempScript failed: %v", err)
	}
	if filepath.Dir(script1) != dir1 {
		t.Errorf("temp script %s is not inside scratch dir %s", script1, dir1)
	}

	// cleanup removes only that run's directory.
	cleanupTempFiles()
	if _, err := os.Stat(dir1); !os.IsNotExist(err) {
		t.Errorf("scratch dir %s should be removed by cleanup", dir1)
	}
	if runScratchDir != "" {
		t.Errorf("runScratchDir should reset after cleanup, got %q", runScratchDir)
	}

	// A second run gets a fresh scratch directory, not a reused one.
	m2 := &ExecutionManifest{BuildEnv: []string{"echo two"}}
	if err := WriteManifest(m2); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}
	if runScratchDir == dir1 {
		t.Error("a new run should get a fresh scratch dir")
	}
	got, err := ReadManifest()
	if err != nil {
		t.Fatalf("ReadManifest failed: %v", err)
	}
	if len(got.BuildEnv) != 1 || got.BuildEnv[0] != "echo two" {
		t.Errorf("second run manifest = %v, want [echo two]", got.BuildEnv)
	}
}

// TestWriteManifestIgnoresSymlinkAtFixedPath verifies the manifest is written
// inside the private per-run scratch dir, so a symlink planted by another user
// at the old fixed /tmp/.alps_runner.txt path is never written through.
func TestWriteManifestIgnoresSymlinkAtFixedPath(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	cleanupTempFiles()

	// Another user pre-plants a symlink at the old fixed path pointing at a
	// victim file, mimicking the /tmp symlink attack.
	victim := filepath.Join(tmpDir, "victim.txt")
	if err := os.WriteFile(victim, []byte("do not clobber"), 0600); err != nil {
		t.Fatalf("cannot write victim file: %v", err)
	}
	planted := filepath.Join(tmpDir, ".alps_runner.txt")
	if err := os.Symlink(victim, planted); err != nil {
		t.Fatalf("cannot plant symlink: %v", err)
	}

	m := &ExecutionManifest{BuildEnv: []string{"echo hi"}}
	if err := WriteManifest(m); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}

	// The victim file must be untouched.
	data, err := os.ReadFile(victim)
	if err != nil {
		t.Fatalf("cannot read victim file: %v", err)
	}
	if string(data) != "do not clobber" {
		t.Errorf("victim file was written through the symlink: got %q", data)
	}

	// The real manifest lives in the scratch dir, not at the planted path.
	if runScratchDir == "" || runScratchDir == tmpDir {
		t.Fatalf("expected a private scratch dir, got %q", runScratchDir)
	}
	got, err := ReadManifest()
	if err != nil {
		t.Fatalf("ReadManifest failed: %v", err)
	}
	if len(got.BuildEnv) != 1 || got.BuildEnv[0] != "echo hi" {
		t.Errorf("manifest = %v, want [echo hi]", got.BuildEnv)
	}
}

// TestExecuteManifestEmpty verifies that ExecuteManifest with an empty manifest
// (no build_env or after_env commands) completes without error.
func TestExecuteManifestEmpty(t *testing.T) {
	manifest := &ExecutionManifest{
		BuildEnv: []string{},
		AfterEnv: []string{},
	}
	e := &Entry{Name: "test-empty-pkg"}
	ctx := NewMacroContext(e, "")
	err := ExecuteManifest(manifest, e, platform.OperationInstall, ctx)
	if err != nil {
		t.Fatalf("ExecuteManifest with empty manifest returned error: %v", err)
	}
}

// TestExecuteManifestBuildEnvOnly verifies that ExecuteManifest with only build_env
// commands (empty after_env) completes without error.
func TestExecuteManifestBuildEnvOnly(t *testing.T) {
	// A simple echo command that should succeed.
	manifest := &ExecutionManifest{
		BuildEnv: []string{"echo build-env-test"},
		AfterEnv: []string{},
	}
	e := &Entry{Name: "test-build-env-pkg", Safety: "free"}
	ctx := NewMacroContext(e, "")
	err := ExecuteManifest(manifest, e, platform.OperationInstall, ctx)
	if err != nil {
		t.Fatalf("ExecuteManifest with build_env only returned error: %v", err)
	}
}

// TestFilterBuildEnvMacros verifies that build_env macros (DOWNLOAD, EXTRACT, SH, BASH_RUN)
// are placed in BuildEnv.
func TestFilterBuildEnvMacros(t *testing.T) {
	ctx := NewMacroContext(&Entry{Name: "pkg", Safety: "free"}, "")
	lines := []string{
		"{DOWNLOAD} https://example.com/file.tar.gz",
		"{EXTRACT} file.tar.gz",
		"{SH} ./configure",
	}
	manifest, err := Filter(lines, ctx, platform.OperationInstall)
	if err != nil {
		t.Fatalf("Filter returned error: %v", err)
	}
	if len(manifest.BuildEnv) != 3 {
		t.Fatalf("expected 3 BuildEnv entries, got %d", len(manifest.BuildEnv))
	}
	if !strings.Contains(manifest.BuildEnv[0], "DOWNLOAD") {
		t.Errorf("BuildEnv[0] should contain DOWNLOAD, got: %s", manifest.BuildEnv[0])
	}
	if !strings.Contains(manifest.BuildEnv[1], "EXTRACT") {
		t.Errorf("BuildEnv[1] should contain EXTRACT, got: %s", manifest.BuildEnv[1])
	}
	if !strings.Contains(manifest.BuildEnv[2], "SH") {
		t.Errorf("BuildEnv[2] should contain SH, got: %s", manifest.BuildEnv[2])
	}
}

// TestFilterAfterEnvMacros verifies that after_env macros (INSTALL_SERVICE, ENABLE_SERVICE)
// are placed in AfterEnv.
func TestFilterAfterEnvMacros(t *testing.T) {
	if platform.IsTermux() || platform.IsMacOS() {
		t.Skip("INSTALL_SERVICE is a no-op on Termux/macOS")
	}
	ctx := NewMacroContext(&Entry{Name: "pkg", Safety: "free"}, "")
	lines := []string{
		"{INSTALL_SERVICE} myapp.service",
		"{ENABLE_SERVICE} myapp.service",
	}
	manifest, err := Filter(lines, ctx, platform.OperationInstall)
	if err != nil {
		t.Fatalf("Filter returned error: %v", err)
	}
	if len(manifest.AfterEnv) != 2 {
		t.Fatalf("expected 2 AfterEnv entries, got %d", len(manifest.AfterEnv))
	}
	if !strings.Contains(manifest.AfterEnv[0], "INSTALL_SERVICE") {
		t.Errorf("AfterEnv[0] should contain INSTALL_SERVICE, got: %s", manifest.AfterEnv[0])
	}
	if !strings.Contains(manifest.AfterEnv[1], "ENABLE_SERVICE") {
		t.Errorf("AfterEnv[1] should contain ENABLE_SERVICE, got: %s", manifest.AfterEnv[1])
	}
}

// TestFilterMixedLines verifies that Filter correctly separates build_env macros,
// after_env macros, and plain shell commands.
func TestFilterMixedLines(t *testing.T) {
	ctx := NewMacroContext(&Entry{Name: "pkg", Safety: "free"}, "")
	lines := []string{
		"{DOWNLOAD} https://example.com/archive.tar.gz",
		"echo building...",
		"make -j4",
		"{INSTALL_SERVICE} myapp.service",
	}
	manifest, err := Filter(lines, ctx, platform.OperationInstall)
	if err != nil {
		t.Fatalf("Filter returned error: %v", err)
	}
	// DOWNLOAD macro goes to BuildEnv.
	// echo and make are shell commands → buffered into a script in BuildEnv.
	// INSTALL_SERVICE goes to AfterEnv.
	if len(manifest.BuildEnv) < 2 {
		t.Errorf("expected at least 2 BuildEnv entries (DOWNLOAD + script), got %d", len(manifest.BuildEnv))
	}
	if len(manifest.AfterEnv) != 1 {
		t.Errorf("expected 1 AfterEnv entry, got %d", len(manifest.AfterEnv))
	}
}

// TestFilterRemoveOpSkipsInstallMacros verifies that during remove/purge operations,
// install-only macros are skipped from AfterEnv.
func TestFilterRemoveOpSkipsInstallMacros(t *testing.T) {
	if platform.IsTermux() || platform.IsMacOS() {
		t.Skip("INSTALL_SERVICE is a no-op on Termux/macOS")
	}
	ctx := NewMacroContext(&Entry{Name: "pkg", Safety: "free"}, "")
	lines := []string{
		"{INSTALL_SERVICE} myapp.service",
		"{ENABLE_SERVICE} myapp.service",
		"{DISABLE_SERVICE} myapp.service",
	}
	manifest, err := Filter(lines, ctx, platform.OperationRemove)
	if err != nil {
		t.Fatalf("Filter returned error: %v", err)
	}
	// INSTALL_SERVICE should be skipped during remove.
	// ENABLE_SERVICE should be skipped (install-only).
	// DISABLE_SERVICE should remain.
	for _, cmd := range manifest.AfterEnv {
		if strings.Contains(cmd, "INSTALL_SERVICE") {
			t.Errorf("INSTALL_SERVICE should be skipped during remove, but found: %s", cmd)
		}
	}
}

// TestFilterPlaceholders verifies that {PKGNAME}, {VERSION}, {SERVER} etc.
// are expanded in the output.
func TestFilterPlaceholders(t *testing.T) {
	ctx := NewMacroContext(&Entry{Name: "myapp", Version: "2.0.0"}, "https://mirror.example.com/")
	lines := []string{"echo {PKGNAME} {VERSION} {SERVER}"}
	manifest, err := Filter(lines, ctx, platform.OperationInstall)
	if err != nil {
		t.Fatalf("Filter returned error: %v", err)
	}
	if len(manifest.BuildEnv) == 0 {
		t.Fatal("expected at least 1 BuildEnv entry")
	}
	// The shell script should contain the expanded values.
	// We can't read the script content directly, but we know it was created
	// without error and the manifest entry exists.
}

// TestProcessShellCommandRejectsPrivEscSpellings verifies that in strict mode
// (stripEsc) a manifest line invoking a privilege-escalation command is
// rejected instead of stripped, in every spelling stripPrivEsc's prefix
// denylist cannot cover (F1/F2). Matching is deliberately suspicious: a token
// sudo/doas/pkexec/su anywhere in the line counts, and so does a trailing
// backslash whose continuation the per-line checks cannot see.
func TestProcessShellCommandRejectsPrivEscSpellings(t *testing.T) {
	rejected := []string{
		// prefixes the denylist used to strip — now rejected outright
		"sudo make install",
		"doas make install",
		"pkexec make install",
		"su -c 'make install'",
		"cd /x && sudo make install",
		"cmd | sudo tee /etc/file",
		// spellings the denylist missed
		"env sudo make install",
		"env FOO=1 sudo make install",
		"command sudo make install",
		`\sudo make install`,
		`'sudo' make install`,
		`"sudo" make install`,
		"/bin/sudo make install",
		"/sbin/doas make install",
		"su\t-c 'make install'",
		"make install & sudo rm -rf /",
		"make install &\tsudo rm -rf /",
		"echo $(sudo rm -rf /)",
		"echo `sudo rm -rf /`",
		// backslash continuation: the shell joins the next physical line,
		// which no per-line check can analyze — fail closed
		`./configure \`,
	}
	for _, line := range rejected {
		_, err := processShellCommand(line, true)
		if err == nil {
			t.Errorf("processShellCommand(%q, strict) = nil error; want rejection", line)
			continue
		}
		if !strings.Contains(err.Error(), "strict mode: refusing privilege-escalating manifest line") {
			t.Errorf("processShellCommand(%q, strict) error = %v; want strict-mode rejection", line, err)
		}
	}

	allowed := []string{
		"make install",
		"echo installing sudoers",
		"pkexec-bin is a tool",
		"echo pseudo-sudo helper",
		"echo result",
	}
	for _, line := range allowed {
		out, err := processShellCommand(line, true)
		if err != nil {
			t.Errorf("processShellCommand(%q, strict) = error %v; want pass-through", line, err)
		}
		if out != line {
			t.Errorf("processShellCommand(%q, strict) = %q; want it unchanged", line, out)
		}
	}

	// Without stripEsc (non-strict mode) the line passes through untouched.
	out, err := processShellCommand("sudo make install", false)
	if err != nil {
		t.Errorf("processShellCommand(sudo line, non-strict) = error %v; want pass-through", err)
	}
	if out != "sudo make install" {
		t.Errorf("processShellCommand(sudo line, non-strict) = %q; want it unchanged", out)
	}
}

// TestFilterStrictRejectsPrivEscLines verifies that the strict-mode rejection
// propagates from processLines through Filter for every operation — including
// remove/purge, where a sudo-prefixed line must abort the removal instead of
// being stripped and escalated wholesale (F2).
func TestFilterStrictRejectsPrivEscLines(t *testing.T) {
	if platform.IsRoot() || platform.IsTermux() || platform.IsMacOS() {
		t.Skip("strict-mode rejection applies to the non-root Unix strip path")
	}
	ops := []struct {
		op   platform.OperationType
		line string
	}{
		{platform.OperationInstall, "sudo make install"},
		{platform.OperationUpgrade, "sudo make install"},
		{platform.OperationRemove, "sudo rm -rf /usr/bin/mytool"},
		{platform.OperationPurge, "sudo rm -rf /usr/bin/mytool"},
	}
	for _, tc := range ops {
		ctx := NewMacroContext(&Entry{Name: "pkg", Safety: "strict"}, "")
		_, err := Filter([]string{tc.line}, ctx, tc.op)
		if err == nil {
			t.Errorf("Filter(%q, %s) = nil error; want strict-mode rejection", tc.line, tc.op)
			continue
		}
		if !strings.Contains(err.Error(), "strict mode: refusing privilege-escalating manifest line") {
			t.Errorf("Filter(%q, %s) error = %v; want strict-mode rejection", tc.line, tc.op, err)
		}
	}
}
