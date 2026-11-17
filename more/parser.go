package more

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/adrianpriza-ai/alps/config"
	"github.com/adrianpriza-ai/alps/platform"
	"github.com/adrianpriza-ai/alps/runner"
)

// unknownTokenRe matches any leftover {TOKEN} placeholders (all-caps identifier inside braces)
// that were not replaced during variable expansion. Used to strip them before shell execution.
var unknownTokenRe = regexp.MustCompile(`\{[A-Z][A-Z0-9_]*\}`)

// stripUnknownTokens removes unknown {ALL_CAPS_TOKEN} patterns from a string,
// but preserves patterns preceded by $ (e.g., ${HOME}, ${1}) which are shell expressions.
func stripUnknownTokens(s string) string {
	// Find all matches and build a set of positions to skip (those preceded by $)
	matches := unknownTokenRe.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}

	// Build a set of match indices that should be skipped (preceded by $)
	skip := make(map[int]bool)
	for _, loc := range matches {
		if loc[0] > 0 && s[loc[0]-1] == '$' {
			skip[loc[0]] = true
		}
	}

	// Build result string, skipping matches that are preceded by $
	var result strings.Builder
	prevEnd := 0
	for _, loc := range matches {
		if skip[loc[0]] {
			// This match is preceded by $, keep it
			result.WriteString(s[prevEnd:loc[1]])
		} else {
			// Strip this unknown token
			result.WriteString(s[prevEnd:loc[0]])
		}
		prevEnd = loc[1]
	}
	result.WriteString(s[prevEnd:])
	return result.String()
}

// ExecutionManifest represents the execution plan stored in the per-run
// scratch directory (os.TempDir()/.alps-run-*; /tmp on Linux, $PREFIX/tmp on
// Termux)
type ExecutionManifest struct {
	BuildEnv []string // Build environment commands (before installation)
	AfterEnv []string // After environment commands (installation macros)
}

// Scrape extracts command blocks from an Entry based on the operation type
func Scrape(e *Entry, op platform.OperationType) ([]string, error) {
	var lines []string

	switch op {
	case platform.OperationInstall:
		if len(e.CmdLines) == 0 {
			return nil, fmt.Errorf("package %q has no install commands (cmd_begin/cmd_end)", e.Name)
		}
		lines = append([]string(nil), e.CmdLines...)
	case platform.OperationRemove:
		// Try to get remove lines from entry first
		if len(e.RemoveLines) > 0 {
			lines = append([]string(nil), e.RemoveLines...)
		} else {
			// Fallback to installed.json if available
			rec, isInstalled := GetInstalled(e.Name)
			if !isInstalled {
				return nil, fmt.Errorf("package %q is not installed and has no remove commands", e.Name)
			}
			if len(rec.RemoveLines) == 0 {
				return nil, fmt.Errorf("package %q has no remove commands in installed.json", e.Name)
			}
			lines = append([]string(nil), rec.RemoveLines...)
		}
	case platform.OperationUpgrade:
		if len(e.UpgradeLines) > 0 {
			lines = append([]string(nil), e.UpgradeLines...)
		} else {
			// Fallback to cmd_lines if upgrade_lines not defined
			if len(e.CmdLines) == 0 {
				return nil, fmt.Errorf("package %q has no upgrade or install commands", e.Name)
			}
			lines = append([]string(nil), e.CmdLines...)
		}
	case platform.OperationPurge:
		// Try to get purge lines from entry first
		if len(e.PurgeLines) > 0 {
			lines = append([]string(nil), e.PurgeLines...)
		} else {
			// Fallback to installed.json if available
			rec, isInstalled := GetInstalled(e.Name)
			if !isInstalled {
				return nil, fmt.Errorf("package %q is not installed and has no purge commands", e.Name)
			}
			if len(rec.PurgeLines) == 0 {
				return nil, fmt.Errorf("package %q has no purge commands in installed.json", e.Name)
			}
			lines = append([]string(nil), rec.PurgeLines...)
		}
	default:
		return nil, fmt.Errorf("unknown operation type: %s", op)
	}

	return lines, nil
}

// BuildEnvMacros defines macros that should be executed in build_env
var BuildEnvMacros = map[string]bool{
	"BASH_RUN": true,
	"DOWNLOAD": true,
	"EXTRACT":  true,
	"SH":       true,
}

// AfterEnvMacros defines macros that should be executed in after_env
var AfterEnvMacros = map[string]bool{
	"INSTALL_BIN":     true,
	"INSTALL_LIB":     true,
	"INSTALL_CONF":    true,
	"INSTALL_MAN":     true,
	"INSTALL_SERVICE": true,
	"INSTALL_DIR":     true,
	"SYMLINK":         true,
	"ENABLE_SERVICE":  true,
	"DISABLE_SERVICE": true,
	"START_SERVICE":   true,
	"STOP_SERVICE":    true,
	"RESTART_SERVICE": true,
	"CREATE_USER":     true,
	"REMOVE_USER":     true,
}

// Filter separates build_env and after_env macros from scraped lines, creates temporary scripts,
// and generates an execution manifest.
// Note on Privilege Escalation & Macro Execution:
//   - Macros in BuildEnvMacros (DOWNLOAD, BASH_RUN, EXTRACT, SH) and AfterEnvMacros (INSTALL_*, *_SERVICE, *_USER)
//     are executed by Go with Go-level process privileges during manifest execution.
//   - Plain shell commands placed into temp scripts are wrapped in fakeroot when running under strict safety
//     (install/upgrade on Linux as non-root), and any inner sudo/doas/pkexec commands are stripped by stripSudo.
//     A line whose escalation survives stripping in some other spelling (env/command wrappers, quoted or
//     escaped names, absolute paths, command substitution, ...) is rejected outright instead, for installs
//     and removals alike.
func Filter(lines []string, ctx *MacroContext, op platform.OperationType) (*ExecutionManifest, error) {
	manifest := &ExecutionManifest{
		BuildEnv: []string{},
		AfterEnv: []string{},
	}

	stripEsc := shouldStripEscalation(op, ctx)
	expandedLines := expandPlaceholdersGlobally(lines, ctx)

	return processLines(expandedLines, stripEsc, manifest, op)
}

// shouldStripEscalation determines if privilege escalation should be stripped
func shouldStripEscalation(op platform.OperationType, ctx *MacroContext) bool {
	strict := ctx.Safety == "strict" || ctx.Safety == ""
	unix := !platform.IsTermux() && !platform.IsMacOS()
	if !strict || !unix || platform.IsRoot() {
		return false
	}
	// Installs/upgrades keep the build unprivileged and route installs through
	// typed macros. Remove/purge lines are escalated wholesale (after_env with
	// sudo), so their redundant inner sudo/doas/pkexec is stripped too instead
	// of being handed to the shell verbatim — and rejected outright when the
	// stripping would leave an escalation invocation behind.
	return op == platform.OperationInstall || op == platform.OperationUpgrade ||
		isRemovalOp(op)
}

// expandPlaceholdersGlobally expands placeholders in all lines
func expandPlaceholdersGlobally(lines []string, ctx *MacroContext) []string {
	expandedLines := make([]string, len(lines))
	for i, line := range lines {
		expandedLines[i] = expandPlaceholders(line, ctx)
	}
	return expandedLines
}

// processLines processes expanded lines and categorizes them into the manifest.
// It tracks which manifest section (buildEnv/afterEnv) the current buffer belongs to
// so that plain commands between macros land in the correct section.
func processLines(lines []string, stripEsc bool, manifest *ExecutionManifest, op platform.OperationType) (*ExecutionManifest, error) {
	var currentBuffer []string
	currentSection := "buildEnv" // tracks which manifest section the buffer targets
	if isRemovalOp(op) {
		// remove/purge commands act on installed system files and run through
		// the privileged after_env pass; installs keep build_env unprivileged.
		currentSection = "afterEnv"
	}

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		macro, _, isMacro := ParseMacro(line)

		if isMacro {
			if err := flushBuffer(currentBuffer, currentSection, manifest); err != nil {
				return nil, err
			}
			currentBuffer = []string{}

			categorizeMacro(line, macro, manifest, op)

			// Update section tracker: if the macro landed in AfterEnv, subsequent
			// plain commands should also buffer into AfterEnv. Only update for
			// macros that actually run (not skipped for this operation).
			if !skipMacroForOp(macro.Name, op) {
				if AfterEnvMacros[macro.Name] {
					currentSection = "afterEnv"
				} else if BuildEnvMacros[macro.Name] {
					currentSection = "buildEnv"
				}
			}
		} else {
			processedLine, err := processShellCommand(line, stripEsc)
			if err != nil {
				return nil, err
			}
			if processedLine != "" {
				currentBuffer = append(currentBuffer, processedLine)
			}
		}
	}

	if err := flushBuffer(currentBuffer, currentSection, manifest); err != nil {
		return nil, err
	}

	return manifest, nil
}

// flushBuffer writes buffered commands to a temp script and adds to the
// appropriate manifest section (buildEnv or afterEnv).
func flushBuffer(buffer []string, section string, manifest *ExecutionManifest) error {
	if len(buffer) == 0 {
		return nil
	}

	scriptPath, err := writeTempScript(buffer)
	if err != nil {
		return fmt.Errorf("failed to write temp script: %w", err)
	}

	shell := detectShell()
	cmd := fmt.Sprintf("%s %s", shell, scriptPath)
	switch section {
	case "afterEnv":
		manifest.AfterEnv = append(manifest.AfterEnv, cmd)
	default:
		manifest.BuildEnv = append(manifest.BuildEnv, cmd)
	}
	return nil
}

// detectShell finds the best available shell
func detectShell() string {
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash"
	}
	return "sh"
}

// categorizeMacro adds a macro to the appropriate manifest section
func categorizeMacro(line string, macro Macro, manifest *ExecutionManifest, op platform.OperationType) {
	if skipMacroForOp(macro.Name, op) {
		return // Skip install/creation macros during remove or purge
	}
	if BuildEnvMacros[macro.Name] {
		manifest.BuildEnv = append(manifest.BuildEnv, line)
	} else if AfterEnvMacros[macro.Name] {
		manifest.AfterEnv = append(manifest.AfterEnv, line)
	}
	// Unknown macros are silently ignored
}

// dropSkippedMacros returns commands with the macro lines that must not run
// for op removed, leaving plain shell commands untouched.
func dropSkippedMacros(commands []string, op platform.OperationType) []string {
	if !isRemovalOp(op) {
		return commands
	}
	kept := make([]string, 0, len(commands))
	for _, cmd := range commands {
		macro, _, isMacro := ParseMacro(strings.TrimSpace(cmd))
		if isMacro && skipMacroForOp(macro.Name, op) {
			continue
		}
		kept = append(kept, cmd)
	}
	return kept
}

// processShellCommand processes a plain shell command. With stripEsc (strict
// mode), a line that still invokes a privilege-escalation command after every
// spelling is considered is rejected instead of stripped: the prefix denylist
// cannot enumerate every spelling a manifest could hide an escalation in, so
// anything suspicious fails the operation rather than passing through.
func processShellCommand(line string, stripEsc bool) (string, error) {
	line = stripUnknownTokens(line)
	if stripEsc {
		if containsPrivEscInvocation(line) || endsInLineContinuation(line) {
			return "", fmt.Errorf("strict mode: refusing privilege-escalating manifest line %q", line)
		}
		line = stripSudo(line)
	}
	return line, nil
}

// privEscNameRe matches the names of privilege-escalation commands anywhere in
// a line. Token boundaries are verified separately in privEscTokenBoundary
// because RE2 has no look-around to assert them in the pattern itself.
var privEscNameRe = regexp.MustCompile(`sudo|doas|pkexec|su`)

// privEscTokenChars are the characters that extend an escalation command name
// into a larger identifier (sudoers, pkexec-bin, gsudo) and therefore must not
// sit directly before or after a match. Shell punctuation, whitespace, quotes,
// escapes, and path separators all count as token boundaries, which is what
// makes absolute paths like /bin/sudo, quoted ('sudo') and escaped (\sudo)
// names, post-& positions, and command substitution ($(sudo ...)) match.
func privEscTokenChar(c byte) bool {
	return c == '_' || c == '-' || c == '.' || c == '@' || c == '%' || c == '+' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// containsPrivEscInvocation reports whether a manifest line invokes a
// privilege-escalation command (sudo, doas, pkexec, su) at a token boundary.
// stripPrivEsc only rewrites known prefixes, so it silently passes live
// escalations hidden in other spellings — env/command wrappers, quoted or
// escaped names, absolute paths like /bin/sudo, post-& positions, and command
// substitution. Matching is deliberately suspicious (no full shell parsing):
// the escalation name anywhere at a token boundary counts, even inside quotes.
func containsPrivEscInvocation(line string) bool {
	for _, loc := range privEscNameRe.FindAllStringIndex(line, -1) {
		if loc[0] > 0 && privEscTokenChar(line[loc[0]-1]) {
			continue
		}
		if loc[1] < len(line) && privEscTokenChar(line[loc[1]]) {
			continue
		}
		return true
	}
	return false
}

// endsInLineContinuation reports whether a line ends in a backslash
// continuation. The shell joins the next physical line onto this one, and the
// per-line checks below never see the joined text, so a continuation line
// cannot be analyzed — fail closed on it.
func endsInLineContinuation(line string) bool {
	return strings.HasSuffix(strings.TrimRight(line, " \t"), "\\")
}

// expandPlaceholders expands known placeholder tokens in a line.
// It intentionally does NOT strip unknown {TOKEN} patterns so that
// macro prefixes like {DOWNLOAD} survive to be parsed by ParseMacro.
func expandPlaceholders(line string, ctx *MacroContext) string {
	// Use replaceVars without stripping unknown tokens so macro prefixes like
	// {DOWNLOAD} survive to be parsed by ParseMacro.
	return replaceVars(line, ctx, false)
}

// runScratchDir is the per-run scratch directory holding the execution
// manifest and the temp scripts it references. It is created on first use
// with a random 0700 name under os.TempDir() and removed by cleanupTempFiles
// at the end of the operation. Because the path is unpredictable and private,
// concurrent alps processes never clobber each other's files and other users
// cannot plant a symlink at a fixed path for a privileged install to write
// through.
var runScratchDir string

// ensureRunScratchDir returns the per-run scratch directory, creating it on
// first use. os.MkdirTemp randomizes the name and applies 0700 permissions,
// mirroring how the temp scripts were already created with os.CreateTemp.
// If the cached directory no longer exists (removed out from under the run)
// a fresh one is created in its place.
func ensureRunScratchDir() (string, error) {
	if runScratchDir != "" {
		if _, err := os.Stat(runScratchDir); err == nil {
			return runScratchDir, nil
		}
		runScratchDir = "" // stale reference — recreate below
	}
	dir, err := os.MkdirTemp(os.TempDir(), ".alps-run-")
	if err != nil {
		return "", fmt.Errorf("cannot create run scratch directory: %w", err)
	}
	runScratchDir = dir
	return dir, nil
}

// writeTempScript writes a temporary script file inside the per-run scratch
// directory and returns its path.
// Security: the scratch directory has a random 0700 name and scripts keep
// restrictive owner-only permissions, so no fixed, predictable path exists in
// the shared temp dir for another user to race or pre-create.
func writeTempScript(lines []string) (string, error) {
	dir, err := ensureRunScratchDir()
	if err != nil {
		return "", err
	}

	content := "set -e\n" + strings.Join(lines, "\n")
	f, err := os.CreateTemp(dir, ".alps_run_*.sh")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := f.Chmod(0700); err != nil {
		return "", err
	}
	if _, err := f.WriteString(content); err != nil {
		return "", err
	}
	return f.Name(), nil
}

// WriteManifest writes the execution manifest to .alps_runner.txt inside the
// per-run scratch directory (see ensureRunScratchDir), so the file lives in a
// private, unpredictable directory instead of at a fixed 0644 path in the
// shared temp dir. Successive writes in the same run replace the file.
func WriteManifest(manifest *ExecutionManifest) error {
	dir, err := ensureRunScratchDir()
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(dir, ".alps_runner.txt")

	var content strings.Builder
	content.WriteString("build_env\n")
	for _, cmd := range manifest.BuildEnv {
		content.WriteString(cmd + "\n")
	}
	content.WriteString("after_env\n")
	for _, cmd := range manifest.AfterEnv {
		content.WriteString(cmd + "\n")
	}

	return os.WriteFile(manifestPath, []byte(content.String()), 0600)
}

// ReadManifest reads the execution manifest written by WriteManifest in this
// run from .alps_runner.txt inside the per-run scratch directory.
func ReadManifest() (*ExecutionManifest, error) {
	if runScratchDir == "" {
		return nil, fmt.Errorf("no execution manifest found for this run")
	}
	manifestPath := filepath.Join(runScratchDir, ".alps_runner.txt")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}

	manifest := &ExecutionManifest{
		BuildEnv: []string{},
		AfterEnv: []string{},
	}

	lines := strings.Split(string(data), "\n")
	var currentSection string

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if line == "build_env" {
			currentSection = "build_env"
			continue
		}
		if line == "after_env" {
			currentSection = "after_env"
			continue
		}

		switch currentSection {
		case "build_env":
			manifest.BuildEnv = append(manifest.BuildEnv, line)
		case "after_env":
			manifest.AfterEnv = append(manifest.AfterEnv, line)
		}
	}

	return manifest, nil
}

// styleMu/styleCache memoize the configured output style so execution helpers
// can use user-configured symbols without threading *config.Config through
// every call site. resetStyleCache clears the cache, so a style change
// (or a config reload) takes effect on the next call.
var (
	styleMu     sync.Mutex
	styleLoaded bool
	styleCache  config.Style
)

// currentStyle returns the user's configured output style, loaded once and
// cached until resetStyleCache is called.
func currentStyle() config.Style {
	styleMu.Lock()
	defer styleMu.Unlock()
	if !styleLoaded {
		styleCache = config.Load().Style
		styleLoaded = true
	}
	return styleCache
}

// resetStyleCache drops the cached style so the next currentStyle call
// re-reads the user's configuration files.
func resetStyleCache() {
	styleMu.Lock()
	defer styleMu.Unlock()
	styleCache = config.Style{}
	styleLoaded = false
}

// envStepLabel maps an operation to a user-facing label for the after_env
// phase: installs/upgrades run "post-install" steps, removals run "cleanup".
func envStepLabel(op platform.OperationType) string {
	if isRemovalOp(op) {
		return "cleanup"
	}
	return "post-install"
}

// Executes execution manifest with proper error handling, wraps build_env and after_env with fakeroot if safety=strict, and avoids automatic cleanup/removal.
func ExecuteManifest(manifest *ExecutionManifest, e *Entry, op platform.OperationType, ctx *MacroContext) error {
	afterEnvSudo := !platform.IsTermux() && !platform.IsMacOS()

	// Get build directory for macro context and change to it
	pkgDir, err := getBuildDir(e.Name)
	if err != nil {
		return err
	}
	ctx.BuildDir = pkgDir

	// Change to package-specific build directory
	originalDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get current directory: %w", err)
	}
	if err := os.Chdir(pkgDir); err != nil {
		return fmt.Errorf("failed to change to build directory %s: %w", pkgDir, err)
	}
	defer os.Chdir(originalDir) // Always restore original directory

	// Execute build_env first
	if err := executeBuildEnv(manifest.BuildEnv, op, ctx); err != nil {
		return err
	}

	// Only execute after_env if build_env succeeded
	if err := executeAfterEnv(manifest.AfterEnv, afterEnvSudo, ctx, op); err != nil {
		return err
	}

	return nil
}

// executeBuildEnv executes all build_env commands with proper privilege handling
func executeBuildEnv(commands []string, op platform.OperationType, ctx *MacroContext) error {
	if len(commands) == 0 {
		return nil
	}

	fmt.Printf("  %s executing build (%d command(s))\n", currentStyle().SymArrow, len(commands))
	for _, cmd := range commands {
		expanded, err := expandAndWrapCommand(cmd, op, ctx)
		if err != nil {
			return err
		}
		if expanded == "" {
			continue
		}

		if err := executeCommand(expanded, false); err != nil {
			return fmt.Errorf("build command failed: %w", err)
		}
	}
	return nil
}

// executeAfterEnv executes all after_env commands with proper privilege handling
func executeAfterEnv(commands []string, useSudo bool, ctx *MacroContext, op platform.OperationType) error {
	// Drop install/creation macros during remove or purge. This is a safety net
	// in case categorizeMacro let them through; both use skipMacroForOp.
	commands = dropSkippedMacros(commands, op)

	if len(commands) == 0 {
		return nil
	}

	// Allow tests to disable sudo for operations that don't need it
	if os.Getenv("ALPS_TEST_NO_SUDO") == "1" {
		useSudo = false
	}

	label := envStepLabel(op)
	fmt.Printf("  %s executing %s (%d command(s))\n", currentStyle().SymArrow, label, len(commands))
	for _, cmd := range commands {
		expanded, err := ExpandMacros([]string{cmd}, ctx)
		if err != nil {
			return fmt.Errorf("failed to expand %s macro: %w", label, err)
		}
		if len(expanded) > 0 && expanded[0] != "" {
			cmd = expanded[0]
		} else {
			continue
		}

		if err := executeCommand(cmd, useSudo); err != nil {
			return fmt.Errorf("%s command failed: %w", label, err)
		}
	}
	return nil
}

// expandAndWrapCommand expands macros and wraps command with fakeroot if needed
func expandAndWrapCommand(cmd string, op platform.OperationType, ctx *MacroContext) (string, error) {
	expanded, err := ExpandMacros([]string{cmd}, ctx)
	if err != nil {
		return "", fmt.Errorf("failed to expand build macro: %w", err)
	}
	if len(expanded) == 0 || expanded[0] == "" {
		return "", nil // Skip empty commands (macros that execute in Go)
	}

	result := expanded[0]

	if ctx != nil && ctx.Op == "" && op != "" {
		ctx.Op = op
	}

	if shouldWrapWithFakeroot(ctx) {
		if err := requireFakeroot(); err != nil {
			return "", err
		}
		result = wrapWithFakeroot(result, ctx)
	}

	return result, nil
}

// executeCommand executes a single command with optional sudo
// Uses the new runner for consistent command execution
func executeCommand(cmd string, useSudo bool) error {
	r := runner.NewDefaultRunner(false)
	shellCmd := runner.BuildShellCommand(cmd)
	if useSudo && !platform.IsTermux() {
		shellCmd = shellCmd.WithPrivilege()
	}
	return r.Run(context.Background(), shellCmd)
}

// privEscPrefixes lists known privilege escalation commands and their absolute paths.
var privEscPrefixes = []string{
	"sudo ", "sudo\t", "/usr/bin/sudo ", "/usr/bin/sudo\t",
	"/usr/local/bin/sudo ", "/usr/local/bin/sudo\t",
	"doas ", "doas\t", "/usr/bin/doas ", "/usr/bin/doas\t",
	"/usr/local/bin/doas ", "/usr/local/bin/doas\t",
	"pkexec ", "pkexec\t", "/usr/bin/pkexec ", "/usr/bin/pkexec\t",
	// su is special: "su -c 'command'" — strip it too
	"su -c ", "/usr/bin/su -c ",
}

// commonFlags lists flag prefixes that may follow sudo/doas/pkexec (without args).
var commonFlags = []string{
	"-E ", "-H ", "-S ", "-A ", "-k ", "-n ", "-p ", "-u ", "-g ",
	"-E\t", "-H\t", "-S\t", "-A\t", "-k\t", "-n\t", "-p\t", "-u\t", "-g\t",
	"--preserve-env=", "--non-interactive ", "--reset-timestamp ",
	"-- ",
}

// stripPrivEsc removes privilege escalation commands (sudo, doas, pkexec, su)
// and their common flags from the beginning of a command string, and also from
// the start of each segment after shell operators (&&, ||, ;, |).
func stripPrivEsc(cmd string) string {
	trimmed := strings.TrimSpace(cmd)

	stripped := false
	for _, prefix := range privEscPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			trimmed = strings.TrimSpace(trimmed[len(prefix):])
			stripped = true
			break
		}
	}

	if stripped {
		for {
			skipped := false
			for _, flag := range commonFlags {
				if strings.HasPrefix(trimmed, flag) {
					trimmed = strings.TrimSpace(trimmed[len(flag):])
					skipped = true
					break
				}
			}
			if !skipped {
				break
			}
		}
	}

	return stripPrivEscAfterOps(trimmed)
}

// shellOperators are the command-separator sequences that stripPrivEscAfterOps
// splits on. "&" alone is intentionally excluded (it backgrounds a process).
var shellOperators = []string{"&&", "||", ";", "|"}

// splitShellOps splits a command on shell operators (&&, ||, ;, |) that appear
// outside of quotes. It returns the text segments (including surrounding
// whitespace) and the operator that followed each segment.
func splitShellOps(cmd string) (segments []string, ops []string) {
	var cur strings.Builder
	inSingle, inDouble := false, false
	i := 0
	for i < len(cmd) {
		c := cmd[i]

		if inSingle {
			cur.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
			i++
			continue
		}
		if inDouble {
			cur.WriteByte(c)
			if c == '"' && (i == 0 || cmd[i-1] != '\\') {
				inDouble = false
			}
			i++
			continue
		}

		if c == '\'' {
			inSingle = true
			cur.WriteByte(c)
			i++
			continue
		}
		if c == '"' {
			inDouble = true
			cur.WriteByte(c)
			i++
			continue
		}

		// Two-char operators (&&, ||) take priority over single-char.
		matched := false
		if i+1 < len(cmd) {
			two := cmd[i : i+2]
			for _, op := range shellOperators {
				if len(op) == 2 && two == op {
					segments = append(segments, cur.String())
					ops = append(ops, op)
					cur.Reset()
					i += 2
					matched = true
					break
				}
			}
		}
		if matched {
			continue
		}

		// Single-char operators (; and |).
		one := string(c)
		for _, op := range shellOperators {
			if len(op) == 1 && one == op {
				segments = append(segments, cur.String())
				ops = append(ops, op)
				cur.Reset()
				i++
				matched = true
				break
			}
		}
		if matched {
			continue
		}

		cur.WriteByte(c)
		i++
	}
	segments = append(segments, cur.String())
	return segments, ops
}

// stripPrivEscAfterOps scans the command for shell operators outside quotes and
// strips privilege-escalation prefixes from the segment that follows each one.
// The first segment is also stripped, so callers can use this on a raw command
// that starts with sudo.
func stripPrivEscAfterOps(cmd string) string {
	segments, ops := splitShellOps(cmd)
	for i := range segments {
		segments[i] = stripOnePrivEsc(segments[i])
	}
	var b strings.Builder
	for i, seg := range segments {
		if i > 0 {
			b.WriteString(ops[i-1])
		}
		b.WriteString(seg)
	}
	return b.String()
}

// stripOnePrivEsc strips a privilege-escalation prefix (and its flags) from the
// start of a string, preserving leading and trailing whitespace.
func stripOnePrivEsc(seg string) string {
	// Separate leading whitespace from content.
	content := strings.TrimLeft(seg, " \t")
	lead := seg[:len(seg)-len(content)]

	for _, prefix := range privEscPrefixes {
		if strings.HasPrefix(content, prefix) {
			rest := strings.TrimPrefix(content, prefix)
			// Strip common flags that follow the escalation command.
			for {
				skipped := false
				for _, flag := range commonFlags {
					if strings.HasPrefix(rest, flag) {
						rest = strings.TrimPrefix(rest, flag)
						skipped = true
						break
					}
				}
				if !skipped {
					break
				}
			}
			return lead + rest
		}
	}
	return seg
}

// stripSudo is an alias for stripPrivEsc for backward compatibility.
func stripSudo(cmd string) string {
	return stripPrivEsc(cmd)
}
