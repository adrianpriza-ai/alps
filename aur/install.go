package aur

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/adrianpriza-ai/alps/config"
	"github.com/adrianpriza-ai/alps/priv"
	"github.com/adrianpriza-ai/alps/ui"
)

// Install - AUR install pipeline (helper or built-in)

// installPlan holds resolved install work.
type installPlan struct {
	AURPackages   []*Package        // in build order (deps first)
	RepoDeps      []string          // installed from pacman before building
	MakeDepsAdded []string          // makedeps not pre-installed; offered for removal after
	ReviewedHeads map[string]string // pkgName -> git HEAD shown to the user during review
	SyncedRepos   map[string]bool   // pkgName -> true if already synced in prefetch
}

type builtPackage struct {
	Path    string
	Name    string
	Version string
	ModTime time.Time
}

// detectHelperOnce ensures DetectHelper only calls exec.LookPath once.
// The result is cached for the lifetime of the process — AUR helpers
// don't appear or disappear mid-run, and this avoids redundant PATH
// scans on repeated Install() calls.
var (
	detectHelperOnce sync.Once
	detectedHelper   string
)

// DetectHelper returns the name of an installed AUR helper — "paru" or "yay" —
// or "" if neither is available. paru is preferred when both are installed.
// The result is memoized after the first call.
func DetectHelper() string {
	detectHelperOnce.Do(func() {
		for _, helper := range []string{"paru", "yay"} {
			if _, err := exec.LookPath(helper); err == nil {
				detectedHelper = helper
				return
			}
		}
	})
	return detectedHelper
}

// Install installs AUR packages.
func Install(pkgNames []string, noConfirm bool) error {
	if len(pkgNames) == 0 {
		return nil
	}
	if err := validatePkgNames(pkgNames); err != nil {
		return err
	}

	if helper := DetectHelper(); helper != "" {
		return installWithHelper(helper, pkgNames)
	}

	// Installing from AUR requires git (to clone) and base-devel (to build).
	if err := checkRequirements(true, true); err != nil {
		return err
	}

	plan, err := buildInstallPlan(pkgNames)
	if err != nil {
		return err
	}
	reviewed, err := collectUserInputs(plan, noConfirm)
	if err != nil {
		return err
	}
	plan.ReviewedHeads = reviewed
	return executeInstallPlan(plan, noConfirm)
}

// installWithHelper delegates the install to an installed AUR helper
// (paru/yay), which handles dependency resolution and prompting itself.
// --noconfirm is intentionally never passed: AUR installs must always be
// confirmed interactively, even when the caller requested no confirmations.
func installWithHelper(helper string, pkgNames []string) error {
	args := append([]string{"-S"}, pkgNames...)
	announceCommand("install", append([]string{helper}, args...)...)
	if err := priv.Invalidate(); err != nil {
		warnStderr("failed to invalidate sudo credentials before %s: %v", helper, err)
	}
	// AUR helpers run makepkg on untrusted PKGBUILDs; like the built-in
	// makepkg path, they must never execute as root. The no-root guarantee
	// lives in the helper binary, so it is enforced here instead of relying
	// on the helper's own (possibly older or shimmed) self-check.
	if os.Geteuid() == 0 {
		return fmt.Errorf("refusing to run %s as root: AUR helpers build PKGBUILDs unprivileged; run alps without sudo or let the built-in AUR backend handle it", helper)
	}
	cmd := exec.Command(helper, args...)
	// The helper runs makepkg on untrusted PKGBUILDs, so it gets the same
	// sanitized environment as the built-in build path — full inheritance
	// would leak secrets (GITHUB_TOKEN, AWS_*) into PKGBUILD execution.
	cmd.Env = append(safeMakepkgEnv(), "TERM=xterm-256color")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %w", helper, err)
	}
	return nil
}

// buildInstallPlan resolves the dep tree.
func buildInstallPlan(names []string) (*installPlan, error) {
	_, warn, _ := configSymbols()
	visited := make(map[string]bool)
	var ordered []*Package
	var repoDeps []string
	cache := newPkgCache()

	for _, name := range names {
		pkg, err := Info(name)
		if err != nil {
			return nil, err
		}
		if err := resolveDepTree(pkg, visited, &ordered, &repoDeps, warn, cache); err != nil {
			return nil, err
		}
	}

	// Track which makedeps aren't currently installed (for post-build offer)
	var makeAdded []string
	for _, pkg := range ordered {
		for _, dep := range pkg.MakeDepends {
			n := stripVerConstraint(dep)
			if !cache.IsInstalled(n) {
				makeAdded = append(makeAdded, n)
			}
		}
	}

	// Check for conflicts with installed packages before building
	var allConflicts []string
	for _, pkg := range ordered {
		if conflicts := checkConflicts(pkg.Conflicts); len(conflicts) > 0 {
			for _, conflict := range conflicts {
				allConflicts = append(allConflicts, fmt.Sprintf("%s conflicts with %s",
					ui.SanitizeRemote(pkg.Name), ui.SanitizeRemote(conflict)))
			}
		}
	}
	if len(allConflicts) > 0 {
		fmt.Printf("  :: WARNING: The following conflicts were detected:\n")
		for _, conflict := range allConflicts {
			fmt.Printf("     - %s\n", conflict)
		}
		fmt.Printf("  :: These conflicts will cause pacman -U to fail after compilation.\n")
		fmt.Printf("  :: You may need to manually remove conflicting packages first.\n")
	}

	return &installPlan{
		AURPackages:   ordered,
		RepoDeps:      dedup(repoDeps),
		MakeDepsAdded: dedup(makeAdded),
	}, nil
}

// resolveDepTree resolves dependencies recursively.
func resolveDepTree(pkg *Package, visited map[string]bool, ordered *[]*Package, repoDeps *[]string, warn string, cache *pkgCache) error {
	if visited[pkg.Name] {
		return nil
	}
	visited[pkg.Name] = true

	allDeps := append(pkg.Depends, pkg.MakeDepends...)
	for _, dep := range unsatisfiedDeps(allDeps) {
		name := stripVerConstraint(dep)

		// Dep names come from remote responses and reach pacman probes
		// before any other gate, so validate before the name becomes a
		// pacman operand.
		if err := validatePkgName(name); err != nil {
			return fmt.Errorf("dep %q required by %s: %w", name, pkg.Name, err)
		}

		if visited[name] {
			continue
		}

		if cache.InRepo(name) {
			*repoDeps = append(*repoDeps, name)
			continue
		}

		if cache.HasProvider(name) {
			continue
		}

		depPkg, err := findAURPackage(name)
		if err != nil {
			return fmt.Errorf("dep %q required by %s: %w", name, pkg.Name, err)
		}

		fmt.Printf("  %s  AUR dep: %s (required by %s)\n",
			warn, ui.SanitizeRemote(depPkg.Name), ui.SanitizeRemote(pkg.Name))
		if err := resolveDepTree(depPkg, visited, ordered, repoDeps, warn, cache); err != nil {
			return err
		}
	}

	*ordered = append(*ordered, pkg)
	return nil
}

// findAURPackage looks up a dep by name in AUR.
func findAURPackage(name string) (*Package, error) {
	pkg, err := Info(name)
	if err == nil {
		return pkg, nil
	}

	results, serr := Search(name)
	if serr != nil || len(results) == 0 {
		return nil, fmt.Errorf("not found in AUR")
	}

	limit := 5
	if len(results) < limit {
		limit = len(results)
	}
	fmt.Printf("\n  :: No exact AUR match for %q — select a provider:\n", name)
	for i, p := range results[:limit] {
		fmt.Printf("  %d) aur/%s %s — %s\n",
			i+1, ui.SanitizeRemote(p.Name), ui.SanitizeRemote(p.Version), ui.SanitizeRemote(p.Description))
	}
	fmt.Print("  0) abort\n  Choice: ")

	line := readLine()
	var choice int
	if _, err := fmt.Sscan(line, &choice); err != nil || choice < 1 || choice > limit {
		return nil, fmt.Errorf("no provider selected for %q", name)
	}
	selected := results[choice-1]
	return &selected, nil
}

func printInstallSummary(plan *installPlan, warn string) {
	if len(plan.RepoDeps) > 0 {
		fmt.Printf("  :: Repo dependencies: %s\n", ui.SanitizeRemote(strings.Join(plan.RepoDeps, "  ")))
	}

	fmt.Printf("\n  :: AUR packages to build (%d):\n", len(plan.AURPackages))
	for i, p := range plan.AURPackages {
		ood := ""
		if p.OutOfDate != 0 {
			ood = " [out-of-date]"
		}
		fmt.Printf("  %d. aur/%s %s%s\n", i+1, ui.SanitizeRemote(p.Name), ui.SanitizeRemote(p.Version), ood)
		if p.Description != "" {
			fmt.Printf("     %s\n", ui.SanitizeRemote(p.Description))
		}
	}

	for _, p := range plan.AURPackages {
		if p.OutOfDate != 0 {
			fmt.Printf("\n  %s  %s is flagged out-of-date\n", warn, ui.SanitizeRemote(p.Name))
		}
	}
}

// reviewAURPKGBUILDs syncs each planned package's AUR repo and walks the
// user through reviewing it before building.
//
// On upgrades (#18) the checkout usually already exists: the previous HEAD is
// captured before syncing, and if upstream moved, the user is offered a
// focused git diff of what changed instead of wading through the entire
// PKGBUILD again — much harder to miss a malicious change in a diff.
// Fresh installs (no prior checkout) fall back to the full-file review.
func reviewAURPKGBUILDs(plan *installPlan, arrow string) (map[string]string, error) {
	reviewed := make(map[string]string)
	// Default to reviewing: PKGBUILDs run arbitrary shell code, so the safe
	// answer on a bare Enter must be to show them, not to skip the review.
	if readYesNo(fmt.Sprintf("  %s Review PKGBUILDs before building?", arrow), true) {
		for _, p := range plan.AURPackages {
			pkgDir, err := aurCacheDir(p.Name)
			if err != nil {
				return reviewed, err
			}
			// Capture the pre-sync HEAD so we can tell whether this is an
			// upgrade with actual repository changes.
			oldHead := gitHead(pkgDir)
			if err := cloneAUR(p, pkgDir); err != nil {
				return reviewed, err
			}
			reviewed[p.Name] = gitHead(pkgDir)
			if oldHead != "" && oldHead != gitHead(pkgDir) {
				shown, err := reviewPKGBUILDUpdate(pkgDir, oldHead, arrow)
				if err != nil {
					return reviewed, err
				}
				if shown {
					continue // change set was reviewed; skip the full-file dump
				}
			}
			if err := reviewPKGBUILD(filepath.Join(pkgDir, "PKGBUILD")); err != nil {
				return reviewed, err
			}
		}
	}
	return reviewed, nil
}

// gitHead returns the current HEAD commit of the git repository at dir, or
// "" when dir is not a repository (or has no commits yet).
func gitHead(dir string) string {
	cmd, err := unprivilegedGitCommand("-C", dir, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// shortHead truncates a git commit hash for display in messages.
func shortHead(head string) string {
	if len(head) > 12 {
		return head[:12]
	}
	return head
}

// verifyReviewedHeads checks that every reviewed checkout is still at the
// revision the user approved, returning an error naming the first package
// that moved. Packages without a recorded review are not checked.
func verifyReviewedHeads(reviewed map[string]string) error {
	for pkgName, reviewedHead := range reviewed {
		pkgDir, err := aurCacheDir(pkgName)
		if err != nil {
			return err
		}
		current := gitHead(pkgDir)
		if current != reviewedHead {
			return fmt.Errorf("%s: PKGBUILD changed after review (reviewed %s, found %s); re-run the install",
				pkgName, shortHead(reviewedHead), shortHead(current))
		}
	}
	return nil
}

// reviewPKGBUILDUpdate presents a diff-based review of an upgraded package:
// a per-file stat overview followed by (on request) the full PKGBUILD patch
// between oldHead and the freshly fetched HEAD.
// It returns true when the user engaged with (or consciously skipped) the
// change set, and false when the caller should fall back to reviewing the
// complete file — e.g. when the shallow history no longer contains oldHead
// and the diff cannot be computed.
func reviewPKGBUILDUpdate(pkgDir, oldHead, arrow string) (bool, error) {
	statCmd, err := unprivilegedGitCommand("-C", pkgDir, "--no-pager", "diff", "--stat", oldHead, "HEAD")
	if err != nil {
		return false, nil
	}
	statOut, err := statCmd.Output()
	if err != nil || strings.TrimSpace(string(statOut)) == "" {
		return false, nil
	}

	fmt.Printf("\n  :: %s changed since your last build:\n", filepath.Base(pkgDir))
	// The stat output carries hostile file names from the AUR repo.
	for _, line := range strings.Split(strings.TrimRight(ui.SanitizeRemote(string(statOut)), "\n"), "\n") {
		fmt.Printf("     %s\n", line)
	}

	viewDiff := readYesNo(fmt.Sprintf("  %s View the PKGBUILD diff? (recommended)", arrow), true)
	if !viewDiff {
		// Declining the focused diff does not count as a review: fall through
		// to the full-file view so the content is still shown before the user
		// approves the build.
		return false, nil
	}

	if err := runPKGBUILDDiff(pkgDir, oldHead); err != nil {
		// Shallow-clone pruning can drop the old snapshot; fall back to a
		// full review rather than skipping the security gate entirely.
		warnStderr("could not render PKGBUILD diff for %s: %v", filepath.Base(pkgDir), err)
		return false, nil
	}
	return true, nil
}

// runPKGBUILDDiff streams `git diff oldHead HEAD -- PKGBUILD` to the terminal.
// The diff body is hostile AUR content, so stdout goes through a sanitizing
// writer that drops control bytes (ESC included) before they reach the
// terminal. Stderr carries git's own diagnostics, not PKGBUILD content, so it
// stays unfiltered.
func runPKGBUILDDiff(pkgDir, oldHead string) error {
	cmd, err := unprivilegedGitCommand("-C", pkgDir, "--no-pager", "diff", oldHead, "HEAD", "--", "PKGBUILD")
	if err != nil {
		return err
	}
	cmd.Stdout = ui.NewSanitizingWriter(os.Stdout)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// collectUserInputs gathers confirmations before building and returns the
// git HEAD of each AUR checkout as it was shown to the user during review.
func collectUserInputs(plan *installPlan, noConfirm bool) (map[string]string, error) {
	_, warn, arrow := configSymbols()

	fmt.Println()
	fmt.Printf("  %s  AUR packages are user-produced content. Use at your own risk.\n", warn)
	fmt.Println()

	printInstallSummary(plan, warn)

	// --noconfirm: show the plan (above) but skip interactive prompts.
	if noConfirm {
		return map[string]string{}, nil
	}

	reviewed, err := reviewAURPKGBUILDs(plan, arrow)
	if err != nil {
		return reviewed, err
	}

	label := "Proceed with install?"
	if len(plan.AURPackages) > 1 {
		label = fmt.Sprintf("Proceed with all %d builds?", len(plan.AURPackages))
	}
	if !readYesNo(fmt.Sprintf("  %s %s", arrow, label), true) {
		return reviewed, fmt.Errorf("install cancelled by user")
	}
	return reviewed, nil
}

// installRepoDeps installs pacman repository dependencies before building.
// Dep names come from AUR RPC responses (remote input), so each is validated
// before it becomes a privileged pacman operand.
func installRepoDeps(deps []string, noConfirm bool, arrow string) error {
	if len(deps) == 0 {
		return nil
	}
	for _, dep := range deps {
		if err := validatePkgName(dep); err != nil {
			return fmt.Errorf("invalid repo dep %q: %w", dep, err)
		}
	}
	fmt.Printf("\n  %s installing repo deps: %s\n\n", arrow, strings.Join(deps, " "))
	args := []string{"pacman", "-S", "--needed"}
	if noConfirm {
		args = append(args, "--noconfirm")
	}
	args = append(args, "--")
	args = append(args, deps...)
	cmd, err := priv.Command(args...)
	if err != nil {
		return fmt.Errorf("privilege escalation failed: %w", err)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to install repo deps: %w", err)
	}
	return nil
}

// removeMakeDeps offers to remove build dependencies that were installed
// during the build process but are not needed at runtime.
func removeMakeDeps(makeDeps []string, noConfirm bool, okStr string) error {
	if len(makeDeps) == 0 {
		return nil
	}
	var toRemove []string
	for _, dep := range makeDeps {
		if isInstalled(dep) {
			toRemove = append(toRemove, dep)
		}
	}
	if len(toRemove) == 0 {
		return nil
	}
	fmt.Printf("\n  :: Build dependencies installed during build: %s\n", ui.SanitizeRemote(strings.Join(toRemove, "  ")))
	if !noConfirm {
		if !readYesNo("  Remove build dependencies?", false) {
			return nil
		}
	}
	rmArgs := []string{"pacman", "-Rns"}
	if noConfirm {
		rmArgs = append(rmArgs, "--noconfirm")
	}
	rmArgs = append(rmArgs, "--")
	rmArgs = append(rmArgs, toRemove...)
	rmCmd, err := priv.Command(rmArgs...)
	if err != nil {
		return fmt.Errorf("privilege escalation failed for makedep removal: %w", err)
	}
	rmCmd.Stdout = os.Stdout
	rmCmd.Stderr = os.Stderr
	rmCmd.Stdin = os.Stdin
	if err := rmCmd.Run(); err != nil {
		return fmt.Errorf("failed to remove build deps: %w", err)
	}
	fmt.Printf("  %s  build dependencies removed\n", okStr)
	return nil
}

// cleanupBuildCaches offers to remove build directories after installation.
func cleanupBuildCaches(builtDirs []string, noConfirm bool, okStr string) {
	if noConfirm || len(builtDirs) == 0 {
		return
	}
	fmt.Printf("\n  :: Build caches:\n")
	for _, dir := range builtDirs {
		fmt.Printf("     %s\n", ui.SanitizeRemote(dir))
	}
	if !readYesNo("  Keep build caches?", false) {
		for _, dir := range builtDirs {
			os.RemoveAll(dir)
		}
		fmt.Printf("  %s  caches removed\n", okStr)
	}
}

// executeInstallPlan installs repo deps and builds AUR packages.
func executeInstallPlan(plan *installPlan, noConfirm bool) error {
	ok, _, arrow := configSymbols()

	if err := installRepoDeps(plan.RepoDeps, noConfirm, arrow); err != nil {
		return err
	}

	// Fetch/clone every planned AUR repository up front, in parallel (#19),
	// so the sequential build loop below starts with all sources in place
	// instead of paying a network round-trip before each build.
	synced, err := prefetchAURRepos(plan.AURPackages)
	if err != nil {
		return err
	}
	plan.SyncedRepos = synced

	// The fetch above may have moved a checkout past the revision the user
	// reviewed; refuse to build anything that is no longer what was approved.
	if err := verifyReviewedHeads(plan.ReviewedHeads); err != nil {
		return err
	}

	var builtDirs []string
	// Builds are intentionally sequential: each makepkg invocation may
	// consume significant CPU and I/O, and running multiple in parallel
	// can cause resource contention without sandboxing. Parallel builds
	// could be added behind a flag in the future.
	for _, pkg := range plan.AURPackages {
		pkgDir, err := buildAndInstall(pkg, noConfirm, plan.SyncedRepos)
		if err != nil {
			return fmt.Errorf("failed to build %s: %w", pkg.Name, err)
		}
		// Filter out empty paths — buildAndInstall returns "" when a package
		// is skipped (--needed), and passing "" to os.RemoveAll is dangerous.
		if pkgDir != "" {
			builtDirs = append(builtDirs, pkgDir)
		}
	}

	if err := removeMakeDeps(plan.MakeDepsAdded, noConfirm, ok); err != nil {
		return err
	}

	cleanupBuildCaches(builtDirs, noConfirm, ok)
	return nil
}

// prefetchWorkers caps how many AUR repositories are cloned/fetched at once
// during the parallel prefetch phase. The work is network-bound, so a small
// fixed pool keeps latency down without hammering the AUR or spawning
// unbounded git processes.
const prefetchWorkers = 8

// prefetchAURRepos clones or updates every package's AUR checkout in
// parallel. Any failure aborts the plan before any build starts — better to
// fail fast than to compile for minutes and then discover a broken source.
// Returns a map of package names that were successfully synced.
func prefetchAURRepos(pkgs []*Package) (map[string]bool, error) {
	return prefetchRepos(pkgs, syncAURRepo)
}

// repoSyncFunc mirrors syncAURRepo's signature so tests can inject a stub.
type repoSyncFunc func(pkgName, pkgDir string, quiet bool) error

// prefetchRepos runs syncFn over all package cache dirs using a bounded
// worker pool. Output stays quiet during the fetches (parallel progress
// lines would interleave into garbage); results are reported sequentially
// once every worker has finished.
// Returns a map of package names that were successfully synced.
func prefetchRepos(pkgs []*Package, syncFn repoSyncFunc) (map[string]bool, error) {
	if len(pkgs) == 0 {
		return nil, nil
	}
	_, _, arrow := configSymbols()
	fmt.Printf("\n  %s fetching %d AUR repositories (%d workers)...\n",
		arrow, len(pkgs), min(prefetchWorkers, len(pkgs)))

	type result struct {
		name string
		err  error
	}
	results := make(chan result, len(pkgs))
	sem := make(chan struct{}, prefetchWorkers)
	var wg sync.WaitGroup

	for _, pkg := range pkgs {
		wg.Add(1)
		go func(p *Package) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			pkgDir, err := aurCacheDir(p.Name)
			if err == nil {
				err = syncFn(p.Name, pkgDir, true)
			}
			results <- result{name: p.Name, err: err}
		}(pkg)
	}
	wg.Wait()
	close(results)

	var failures []string
	synced := make(map[string]bool)
	for r := range results {
		if r.err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", r.name, r.err))
		} else {
			synced[r.name] = true
		}
	}
	if len(failures) > 0 {
		return nil, fmt.Errorf("failed to fetch AUR repositories:\n     %s",
			strings.Join(failures, "\n     "))
	}
	return synced, nil
}

// parseGPGStatus inspects gpg --status-fd output and reports whether the
// signature is good, valid, and made by a trusted key. A bare GOODSIG (or a
// zero exit status) is not enough: any key in the user's keyring can produce
// it, so TRUST_FULLY or TRUST_ULTIMATE is required.
func parseGPGStatus(out string) (goodSig, validSig, trusted bool) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[GNUPG:] ") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "[GNUPG:] "))
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "GOODSIG":
			goodSig = true
		case "VALIDSIG":
			validSig = true
		case "TRUST_FULLY", "TRUST_ULTIMATE":
			trusted = true
		case "BADSIG", "ERRSIG", "EXPKEYSIG", "REVKEYSIG", "NO_PUBKEY":
			goodSig = false
			validSig = false
		}
	}
	return goodSig, validSig, trusted
}

// verifyPGPSignature checks the GPG signature of a built package.
// AUR packages are user-produced content, so GPG verification is performed when a signature is present.
// If the config option aur_require_gpg is set, a missing signature is treated as an error.
//
// gpg runs unprivileged with a sanitized environment (no root-run gpg reading
// user files). Exit status 0 only proves the signature is cryptographically
// valid for some key in the keyring, so the --status-fd lines must also show a
// trusted key (TRUST_FULLY / TRUST_ULTIMATE).
func verifyPGPSignature(pkgPath string) error {
	// Look for a corresponding .sig file alongside the package
	sigPath := pkgPath + ".sig"
	if _, err := os.Stat(sigPath); os.IsNotExist(err) {
		// No .sig file — AUR packages often don't ship signatures.
		if config.LoadCached().AURRequireGPG {
			return fmt.Errorf("missing GPG signature for %s and aur_require_gpg is set", filepath.Base(pkgPath))
		}
		// Print a warning but allow the install to proceed, since most
		// AUR PKGBUILDs don't produce detached signatures.
		warnStderr("no GPG signature found for %s (this is common for AUR packages — proceed with caution)", ui.SanitizeRemote(filepath.Base(pkgPath)))
		return nil
	}
	// Respect GNUPGHOME so tests can isolate verification to a temp keyring
	// without polluting the user's default keyring.
	args := []string{"--status-fd=1", "--verify"}
	if gnupgHome := os.Getenv("GNUPGHOME"); gnupgHome != "" {
		args = append(args, "--homedir", gnupgHome)
	}
	args = append(args, sigPath, pkgPath)
	cmd, err := unprivilegedCommand("gpg", args...)
	if err != nil {
		return fmt.Errorf("cannot run gpg for %s: %w", filepath.Base(pkgPath), err)
	}
	cmd.Env = safeMakepkgEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	goodSig, validSig, trusted := parseGPGStatus(stdout.String())
	if runErr != nil || !goodSig || !validSig || !trusted {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "signature is invalid or made by an untrusted key"
		}
		return fmt.Errorf("GPG verification FAILED for %s:\n%s\n\nRefusing to install a package with an invalid or untrusted signature.",
			filepath.Base(pkgPath), msg)
	}
	fmt.Printf("  :: GPG signature verified for %s\n", ui.SanitizeRemote(filepath.Base(pkgPath)))
	return nil
}

// findBuiltPackages returns all .pkg.tar.* files (excluding .sig files) in dir
// that were modified at or after since, so stale archives from earlier builds
// are not picked up.
func findBuiltPackages(dir string, since time.Time) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.Contains(name, ".pkg.tar.") && !strings.HasSuffix(name, ".sig") {
			if info, err := e.Info(); err == nil && info.ModTime().Before(since) {
				continue
			}
			pkgs = append(pkgs, filepath.Join(dir, name))
		}
	}
	return pkgs, nil
}

// installBuiltPackages installs pre-built .pkg.tar.* files via pacman -U,
// verifying GPG signatures before each install.
func installBuiltPackages(pkgPaths []string, noConfirm bool) error {
	for _, p := range pkgPaths {
		if err := verifyPGPSignature(p); err != nil {
			return err
		}
	}
	args := []string{"pacman", "-U"}
	if noConfirm {
		args = append(args, "--noconfirm")
	}
	args = append(args, pkgPaths...)
	announceCommand("install", args...)
	cmd, err := priv.Command(args...)
	if err != nil {
		return fmt.Errorf("privilege escalation failed: %w", err)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pacman -U failed: %w", err)
	}
	return nil
}

// buildAndInstall clones and builds pkg.
// versionSatisfied checks whether the installed version of pkg already
// satisfies the AUR target. VCS packages are always exempt because their
// versions encode upstream commits and must go through VCS detection.
func versionSatisfied(pkg *Package) (string, bool) {
	if IsVCSPackage(pkg.Name) {
		return "", false
	}
	installedVer := pkgInstalledVersion(pkg.Name)
	if installedVer == "" {
		return "", false
	}
	return installedVer, vercmp(pkg.Version, installedVer) <= 0
}

// buildPackage clones the AUR source, runs makepkg, verifies GPG
// signatures, and installs the resulting packages.
// If synced[pkg.Name] is true, the repository was already synced in the prefetch phase
// and cloneAUR is skipped.
func buildPackage(pkg *Package, pkgDir string, noConfirm bool, synced map[string]bool) error {
	_, _, arrow := configSymbols()

	if synced == nil || !synced[pkg.Name] {
		if err := cloneAUR(pkg, pkgDir); err != nil {
			return err
		}
	}

	fmt.Printf("\n  %s building %s %s...\n\n", arrow, ui.SanitizeRemote(pkg.Name), ui.SanitizeRemote(pkg.Version))
	if err := priv.Invalidate(); err != nil {
		warnStderr("failed to invalidate sudo credentials before makepkg: %v", err)
	}

	// Build only (no install) — we verify GPG signatures before installing.
	makepkgArgs := []string{"-s", "--nodeps"}
	if noConfirm {
		makepkgArgs = append(makepkgArgs, "--noconfirm")
	}
	makepkg, err := unprivilegedCommand("makepkg", makepkgArgs...)
	if err != nil {
		return err
	}
	makepkg.Env = safeMakepkgEnv()
	makepkg.Dir = pkgDir
	makepkg.Stdout = os.Stdout
	makepkg.Stderr = os.Stderr
	makepkg.Stdin = os.Stdin
	buildStart := time.Now()
	if err := makepkg.Run(); err != nil {
		return fmt.Errorf("makepkg failed: %w", err)
	}

	builtPkgs, err := findBuiltPackages(pkgDir, buildStart)
	if err != nil {
		return fmt.Errorf("failed to list built packages: %w", err)
	}
	if len(builtPkgs) == 0 {
		return fmt.Errorf("makepkg produced no packages in %s", pkgDir)
	}
	// Bind the built archives to the reviewed commit and PKGBUILD so a cache
	// reuse cannot install a swapped archive or an archive from older source.
	if err := writeBuildMarker(pkgDir, pkg, builtPkgs); err != nil {
		warnStderr("failed to write build marker for %s: %v", ui.SanitizeRemote(pkg.Name), err)
	}
	return installBuiltPackages(builtPkgs, noConfirm)
}

func buildAndInstall(pkg *Package, noConfirm bool, synced map[string]bool) (string, error) {
	ok, _, arrow := configSymbols()

	if err := validatePkgName(pkg.Name); err != nil {
		return "", fmt.Errorf("refusing to build package with invalid name %q: %w", pkg.Name, err)
	}

	if installedVer, satisfied := versionSatisfied(pkg); satisfied {
		fmt.Printf("  %s  %s %s is already installed (satisfies %s)\n",
			ok, ui.SanitizeRemote(pkg.Name), ui.SanitizeRemote(installedVer), ui.SanitizeRemote(pkg.Version))
		return "", nil
	}

	pkgDir, err := aurCacheDir(pkg.Name)
	if err != nil {
		return "", fmt.Errorf("failed to resolve cache dir: %w", err)
	}

	cached, err := findReusableBuiltPackage(pkg, pkgDir)
	if err != nil {
		return "", err
	}
	// Cached archives are only reusable when the checkout was already synced
	// to the reviewed source, a build marker ties the archive to that commit
	// and PKGBUILD, and the user explicitly opts in. Otherwise rebuild —
	// --noconfirm never reuses cached output, and an unsynced cache dir (for
	// example an AUR dep whose review was declined) may be stale.
	depSynced := synced != nil && synced[pkg.Name]
	if len(cached) > 0 && (noConfirm || !depSynced) {
		cached = nil
	}
	if len(cached) > 0 {
		cached = filterReusableByMarker(pkg, pkgDir, cached)
	}
	if len(cached) > 0 {
		fmt.Printf("\n  :: Found built package for aur/%s %s (%d archive(s))\n",
			ui.SanitizeRemote(pkg.Name), ui.SanitizeRemote(pkg.Version), len(cached))
		for _, c := range cached {
			fmt.Printf("     %s\n", ui.SanitizeRemote(c.Path))
		}
		useCached := readYesNo(fmt.Sprintf("  %s Install this existing build instead of rebuilding?", arrow), false)
		if useCached {
			missingSig := false
			for _, c := range cached {
				if _, err := os.Stat(c.Path + ".sig"); os.IsNotExist(err) {
					missingSig = true
					break
				}
			}
			if missingSig {
				useCached = readYesNo(fmt.Sprintf("  %s Cached archive has no GPG signature. Install it anyway?", arrow), false)
			}
		}
		if useCached {
			paths := make([]string, len(cached))
			for i, c := range cached {
				paths[i] = c.Path
			}
			if err := installBuiltPackages(paths, noConfirm); err != nil {
				return "", err
			}
			fmt.Printf("  %s  %s installed from existing build\n", ok, ui.SanitizeRemote(pkg.Name))
			return pkgDir, nil
		}
	}

	if err := buildPackage(pkg, pkgDir, noConfirm, synced); err != nil {
		return "", err
	}
	fmt.Printf("  %s  %s installed\n", ok, ui.SanitizeRemote(pkg.Name))
	return pkgDir, nil
}

// buildMarkerName is the file written into each AUR build directory after a
// successful makepkg run. It binds the built archives to the reviewed commit
// and PKGBUILD content so a cached archive cannot be silently swapped or
// reused after the source changed.
const buildMarkerName = ".alps-build-marker.json"

type buildMarker struct {
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	Commit         string            `json:"commit"`
	PKGBUILDSHA256 string            `json:"pkgbuild_sha256"`
	ArchiveSHA256  map[string]string `json:"archive_sha256"`
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func pkgbuildSHA256(dir string) (string, error) {
	return fileSHA256Hex(filepath.Join(dir, "PKGBUILD"))
}

// writeBuildMarker records the reviewed commit, PKGBUILD hash and the hash of
// each freshly built archive in dir.
func writeBuildMarker(dir string, pkg *Package, archivePaths []string) error {
	commit := gitHead(dir)
	if commit == "" {
		return fmt.Errorf("cannot bind build cache: no git HEAD in %s", dir)
	}
	pkgHash, err := pkgbuildSHA256(dir)
	if err != nil {
		return err
	}
	marker := buildMarker{
		Name:           pkg.Name,
		Version:        pkg.Version,
		Commit:         commit,
		PKGBUILDSHA256: pkgHash,
		ArchiveSHA256:  make(map[string]string, len(archivePaths)),
	}
	for _, p := range archivePaths {
		sum, err := fileSHA256Hex(p)
		if err != nil {
			return err
		}
		marker.ArchiveSHA256[filepath.Base(p)] = sum
	}
	data, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, buildMarkerName+".tmp")
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, buildMarkerName))
}

func readBuildMarker(dir string) (*buildMarker, error) {
	data, err := os.ReadFile(filepath.Join(dir, buildMarkerName))
	if err != nil {
		return nil, err
	}
	var m buildMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// filterReusableByMarker keeps only cached archives that are bound to the
// current reviewed checkout (same commit and PKGBUILD bytes) by a build-time
// marker, and whose content still matches the recorded hash.
func filterReusableByMarker(pkg *Package, pkgDir string, cached []builtPackage) []builtPackage {
	if len(cached) == 0 {
		return nil
	}
	marker, err := readBuildMarker(pkgDir)
	if err != nil {
		warnStderr("cached build for %s has no valid build marker (%v); rebuilding", ui.SanitizeRemote(pkg.Name), err)
		return nil
	}
	commit := gitHead(pkgDir)
	pkgHash, err := pkgbuildSHA256(pkgDir)
	if err != nil {
		return nil
	}
	if marker.Name != pkg.Name || marker.Version != pkg.Version ||
		commit == "" || marker.Commit != commit || marker.PKGBUILDSHA256 != pkgHash {
		warnStderr("cached build for %s does not match the reviewed source; rebuilding", ui.SanitizeRemote(pkg.Name))
		return nil
	}
	var kept []builtPackage
	for _, c := range cached {
		want, ok := marker.ArchiveSHA256[filepath.Base(c.Path)]
		if !ok {
			continue
		}
		got, err := fileSHA256Hex(c.Path)
		if err != nil || got != want {
			continue
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 {
		warnStderr("cached build for %s is not bound to the reviewed source; rebuilding", ui.SanitizeRemote(pkg.Name))
	}
	return kept
}

// findReusableBuiltPackage returns every cached archive in pkgDir that matches
// pkg (by name, provides, or package base) at exactly pkg.Version, newest
// first. When several archives share a package name only the newest is kept.
func findReusableBuiltPackage(pkg *Package, pkgDir string) ([]builtPackage, error) {
	entries, err := os.ReadDir(pkgDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read build cache %s: %w", pkgDir, err)
	}

	var matches []builtPackage
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.Contains(name, ".pkg.tar.") || strings.HasSuffix(name, ".sig") {
			continue
		}
		path := filepath.Join(pkgDir, name)
		// Verify package integrity before reusing cached package.
		// pacman -Qkp does not exist on stock pacman, and shelling out
		// to `tar -tf` adds a fork+exec per candidate file. Checking the
		// archive's magic bytes (zstd / xz / gzip) is cheaper, requires
		// no external tool, and is sufficient for "this looks like a
		// real .pkg.tar.*".
		if err := validatePackageArchive(path); err != nil {
			warnStderr("cached package %s is corrupted (%v), skipping", ui.SanitizeRemote(filepath.Base(path)), err)
			continue
		}
		built, err := inspectBuiltPackage(path)
		if err != nil {
			continue
		}
		// For split packages, check if the built package matches the requested name.
		// The PackageBase field helps identify packages from the same PKGBUILD.
		nameMatch := built.Name == pkg.Name
		// Also check if this package provides the requested package
		providesMatch := false
		for _, provides := range pkg.Provides {
			if stripVerConstraint(provides) == built.Name {
				providesMatch = true
				break
			}
		}
		// For split packages, also match the pkgbase itself and sibling members
		// built from the same PKGBUILD (named <pkgbase>-<suffix>).
		pkgbaseMatch := pkg.PackageBase != "" &&
			(built.Name == pkg.PackageBase || strings.HasPrefix(built.Name, pkg.PackageBase+"-"))

		if !nameMatch && !providesMatch && !pkgbaseMatch {
			continue
		}
		if built.Version != pkg.Version {
			continue
		}
		if info, err := entry.Info(); err == nil {
			built.ModTime = info.ModTime()
		}
		matches = append(matches, *built)
	}
	if len(matches) == 0 {
		return nil, nil
	}
	newest := make(map[string]builtPackage, len(matches))
	for _, m := range matches {
		if cur, ok := newest[m.Name]; !ok || m.ModTime.After(cur.ModTime) {
			newest[m.Name] = m
		}
	}
	result := make([]builtPackage, 0, len(newest))
	for _, m := range newest {
		result = append(result, m)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ModTime.After(result[j].ModTime)
	})
	return result, nil
}

func inspectBuiltPackage(path string) (*builtPackage, error) {
	out, err := exec.Command("pacman", "-Qp", path).Output()
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return nil, fmt.Errorf("unexpected pacman -Qp output for %s", path)
	}
	return &builtPackage{
		Path:    path,
		Name:    fields[0],
		Version: fields[1],
	}, nil
}

// validatePackageArchive checks that path looks like a real tar-compressed
// package by reading its leading magic bytes. It accepts zstd (.pkg.tar.zst,
// the modern default), xz (.pkg.tar.xz, still common), and gzip (.pkg.tar.gz,
// legacy). Anything else — including the empty file, a directory, or a
// truncated/corrupt download — is rejected without shelling out. This is the
// cheap "is this a real package file?" gate used when reusing a cached build
// from ~/.cache/alps/aur/; full integrity (per-file checksum vs the local DB)
// is still pacman's job at install time.
func validatePackageArchive(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var head [6]byte
	n, err := io.ReadFull(f, head[:])
	if err != nil {
		return fmt.Errorf("unreadable (%d bytes): %w", n, err)
	}

	// Magic bytes per format spec:
	//   zstd: 28 B5 2F FD
	//   xz:   FD 37 7A 58 5A 00
	//   gzip: 1F 8B
	switch {
	case n >= 4 && head[0] == 0x28 && head[1] == 0xB5 && head[2] == 0x2F && head[3] == 0xFD:
		return nil
	case n >= 6 && head[0] == 0xFD && head[1] == 0x37 && head[2] == 0x7A && head[3] == 0x58 && head[4] == 0x5A && head[5] == 0x00:
		return nil
	case n >= 2 && head[0] == 0x1F && head[1] == 0x8B:
		return nil
	}
	return fmt.Errorf("not a recognised tar archive (magic=% x)", head[:n])
}

func installBuiltPackage(path string, noConfirm bool) error {
	// Verify GPG signature before installing, even for cached packages.
	// This prevents installing tampered or corrupted .pkg.tar.* files
	// from ~/.cache/alps/aur/.
	if err := verifyPGPSignature(path); err != nil {
		return err
	}
	args := []string{"pacman", "-U"}
	if noConfirm {
		args = append(args, "--noconfirm")
	}
	args = append(args, path)
	announceCommand("install", args...)
	cmd, err := priv.Command(args...)
	if err != nil {
		return fmt.Errorf("privilege escalation failed: %w", err)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pacman -U failed for %s: %w", path, err)
	}
	return nil
}

// verifyAURRemote checks that the git remote URL for a cached AUR repo
// matches the expected AUR origin exactly. This prevents silent source
// hijack via ~/.gitconfig URL rewriting or DNS manipulation.
func verifyAURRemote(pkgDir, expectedURL string) error {
	cmd, err := unprivilegedGitCommand("-C", pkgDir, "remote", "get-url", "origin")
	if err != nil {
		return fmt.Errorf("failed to read git remote for %s: %w", pkgDir, err)
	}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("failed to read git remote for %s: %w", pkgDir, err)
	}
	remoteURL := strings.TrimSpace(string(out))
	if remoteURL != expectedURL {
		return fmt.Errorf("remote URL mismatch for %s: got %q, expected %q\n"+
			"This could indicate URL rewriting (~/.gitconfig) or a DNS hijack.",
			pkgDir, remoteURL, expectedURL)
	}
	return nil
}

// Clone clones an AUR package repository to the current directory for inspection.
func Clone(pkgName string) error {
	if err := validatePkgName(pkgName); err != nil {
		return fmt.Errorf("refusing to clone package with invalid name %q: %w", pkgName, err)
	}

	// Get package info to verify it exists in AUR
	pkg, err := Info(pkgName)
	if err != nil {
		return fmt.Errorf("package %s not found in AUR: %w", pkgName, err)
	}

	gitURL := fmt.Sprintf("https://aur.archlinux.org/%s.git", pkgName)
	targetDir := pkgName

	// Check if directory already exists
	if _, err := os.Stat(targetDir); err == nil {
		return fmt.Errorf("directory %s already exists", targetDir)
	}

	s := config.LoadCached().Style
	fmt.Printf("  %s cloning %s from AUR...\n", s.SymArrow, pkgName)
	cmd, err := unprivilegedGitCommand("clone", "--depth=1", gitURL, targetDir)
	if err != nil {
		return err
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone failed: %w", err)
	}

	fmt.Printf("Successfully cloned %s to %s\n", pkgName, targetDir)
	fmt.Printf("Version: %s\n", ui.SanitizeRemote(pkg.Version))
	fmt.Printf("Description: %s\n", ui.SanitizeRemote(pkg.Description))
	return nil
}

// cloneAUR clones or updates the AUR git repo for pkg into pkgDir,
// printing progress messages.
func cloneAUR(pkg *Package, pkgDir string) error {
	return syncAURRepo(pkg.Name, pkgDir, false)
}

// aurGitEnv returns the environment for AUR git transport commands. The user
// and system git configs are disabled: `url.<base>.insteadOf` rewriting in
// ~/.gitconfig applies at transport time, so a stored remote URL can match
// verifyAURRemote while the fetch silently goes to a different host. The AUR
// remotes are public anonymous HTTPS URLs, so no credentials are needed.
func aurGitEnv() []string {
	return append(safeMakepkgEnv(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
}

// unprivilegedGitCommand creates a git command that drops privileges (when
// invoked via sudo/doas) and disables user/system git config. The config
// overrides are passed as `env VAR=...` arguments after the sudo/doas prefix,
// not only in cmd.Env: sudo's env_reset can strip environment variables set on
// the sudo process before git starts.
func unprivilegedGitCommand(args ...string) (*exec.Cmd, error) {
	gitArgs := append([]string{
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"git",
	}, args...)
	cmd, err := unprivilegedCommand("env", gitArgs...)
	if err != nil {
		return nil, err
	}
	cmd.Env = aurGitEnv()
	return cmd, nil
}

// syncAURRepo ensures pkgDir holds a fresh checkout of pkgName's AUR
// repository: an existing checkout is verified (remote URL) and fetched,
// otherwise a shallow clone is created.
//
// The same routine backs both the install pipeline and VCS update checks;
// when quiet is true no progress output is printed (update scans stay silent),
// but security failures — such as a tampered remote URL — are always fatal.
func syncAURRepo(pkgName, pkgDir string, quiet bool) error {
	var _, _, arrow = configSymbols()

	gitURL := fmt.Sprintf("https://aur.archlinux.org/%s.git", pkgName)
	// The package cache is user-writable, so never follow a symlink planted at
	// the cache path or at .git: git would then fetch/reset in another
	// directory. A plain .git file (worktree) is still treated as "not a repo".
	dirInfo, dirErr := os.Lstat(pkgDir)
	if dirErr == nil {
		if dirInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to use symlinked cache path %s", pkgDir)
		}
		if !dirInfo.IsDir() {
			return fmt.Errorf("refusing to use non-directory cache path %s", pkgDir)
		}
	}
	hasGitDir := false
	if dirErr == nil {
		if gi, err := os.Lstat(filepath.Join(pkgDir, ".git")); err == nil {
			if gi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to use symlinked .git in %s", pkgDir)
			}
			hasGitDir = gi.IsDir()
		}
	}

	if hasGitDir {
		if !quiet {
			fmt.Printf("  %s updating %s...\n", arrow, ui.SanitizeRemote(pkgName))
		}

		// Verify the remote URL BEFORE fetching to prevent communicating
		// with a hijacked origin. If the cached repo was tampered with,
		// we must not send any network traffic to the wrong server.
		if err := verifyAURRemote(pkgDir, gitURL); err != nil {
			return err
		}

		// Fetch the latest commit — use HEAD instead of hardcoding master
		// to support AUR repos with different default branches.
		fetch, err := unprivilegedGitCommand("-C", pkgDir, "fetch", "--depth=1", "origin", "HEAD")
		if err != nil {
			return err
		}
		fetch.Stdout = nil
		fetch.Stderr = stderrFor(quiet)
		if err := fetch.Run(); err != nil {
			return fmt.Errorf("git fetch failed for %s: %w", pkgName, err)
		}

		reset, err := unprivilegedGitCommand("-C", pkgDir, "reset", "--hard", "FETCH_HEAD")
		if err != nil {
			return err
		}
		reset.Stdout = nil
		reset.Stderr = stderrFor(quiet)
		if err := reset.Run(); err != nil {
			return fmt.Errorf("git reset failed for %s: %w", pkgName, err)
		}
		return nil
	}

	if dirErr == nil {
		os.RemoveAll(pkgDir)
	}
	if err := os.MkdirAll(filepath.Dir(pkgDir), 0755); err != nil {
		return fmt.Errorf("failed to create cache dir: %w", err)
	}

	if !quiet {
		fmt.Printf("  %s cloning %s...\n", arrow, gitURL)
	}
	cmd, err := unprivilegedGitCommand("clone", "--depth=1", gitURL, pkgDir)
	if err != nil {
		return err
	}
	cmd.Stdout = nil
	cmd.Stderr = stderrFor(quiet)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone failed for %s: %w", pkgName, err)
	}
	return nil
}

// stderrFor returns the destination for subprocess diagnostics: visible
// during normal installs, suppressed during quiet background syncs.
// We use io.Discard rather than nil so callers always get a valid
// io.Writer — nil works by accident on *os.File but is an undocumented
// contract that breaks on any wrapper type.
func stderrFor(quiet bool) io.Writer {
	if quiet {
		return io.Discard
	}
	return os.Stderr
}

// Local builds and ABS fetching

func resolveLocalDeps(allDeps []string, cache *pkgCache, warn string) ([]string, []*Package, error) {
	var repoDeps []string
	var aurOrdered []*Package
	visited := make(map[string]bool)

	for _, dep := range unsatisfiedDeps(allDeps) {
		name := stripVerConstraint(dep)
		if err := validatePkgName(name); err != nil {
			return nil, nil, fmt.Errorf("dep %q: %w", name, err)
		}
		if cache.InRepo(name) {
			repoDeps = append(repoDeps, name)
			continue
		}
		if cache.HasProvider(name) {
			continue
		}
		aurPkg, err := findAURPackage(name)
		if err != nil {
			return nil, nil, fmt.Errorf("dep %q: %w", name, err)
		}
		if err := resolveDepTree(aurPkg, visited, &aurOrdered, &repoDeps, warn, cache); err != nil {
			return nil, nil, err
		}
	}
	return dedup(repoDeps), aurOrdered, nil
}

func reviewAndConfirmLocalBuild(pkgbuildPath string, noConfirm bool, arrow string) error {
	if noConfirm {
		return nil
	}
	if err := reviewPKGBUILD(pkgbuildPath); err != nil {
		return err
	}
	if !readYesNo(fmt.Sprintf("  %s Proceed with build?", arrow), true) {
		return fmt.Errorf("build cancelled by user")
	}
	return nil
}

func runMakepkg(dir string, pkgname string, noConfirm bool, arrow, ok string) error {
	fmt.Printf("\n  %s building %s from local PKGBUILD...\n\n", arrow, ui.SanitizeRemote(pkgname))
	if err := priv.Invalidate(); err != nil {
		warnStderr("failed to invalidate sudo credentials before makepkg: %v", err)
	}

	makepkgArgs := []string{"-s", "--nodeps"}
	if noConfirm {
		makepkgArgs = append(makepkgArgs, "--noconfirm")
	}
	makepkg, err := unprivilegedCommand("makepkg", makepkgArgs...)
	if err != nil {
		return err
	}
	makepkg.Env = safeMakepkgEnv()
	makepkg.Dir = dir
	makepkg.Stdout = os.Stdout
	makepkg.Stderr = os.Stderr
	makepkg.Stdin = os.Stdin
	buildStart := time.Now()
	if err := makepkg.Run(); err != nil {
		return fmt.Errorf("makepkg failed: %w", err)
	}

	// Verify GPG signatures on all built packages before installing
	builtPkgs, err := findBuiltPackages(dir, buildStart)
	if err != nil {
		return fmt.Errorf("failed to list built packages in %s: %w", dir, err)
	}
	if len(builtPkgs) == 0 {
		return fmt.Errorf("makepkg produced no packages in %s", dir)
	}

	if err := installBuiltPackages(builtPkgs, noConfirm); err != nil {
		return err
	}

	fmt.Printf("  %s  %s built and installed\n", ok, ui.SanitizeRemote(pkgname))
	return nil
}

// BuildLocal builds from a local PKGBUILD.
func BuildLocal(dir string, noConfirm bool) error {
	return buildLocal(dir, noConfirm, true)
}

// BuildLocalVerified builds a package from a PKGBUILD whose content and binary
// checksum were verified by the caller. It does not require git.
func BuildLocalVerified(dir string) error {
	return buildLocal(dir, true, false)
}

func buildLocal(dir string, noConfirm, needGit bool) error {
	ok, warn, arrow := configSymbols()

	if err := checkRequirements(needGit, true); err != nil {
		return err
	}

	pkgbuildPath := filepath.Join(dir, "PKGBUILD")
	if _, err := os.Stat(pkgbuildPath); os.IsNotExist(err) {
		return fmt.Errorf("no PKGBUILD found in %s", dir)
	}

	deps, makedeps, pkgname, err := parsePKGBUILD(pkgbuildPath)
	if err != nil {
		return fmt.Errorf("failed to parse PKGBUILD: %w", err)
	}

	fmt.Println()
	fmt.Printf("  %s  Building from a local PKGBUILD — review before proceeding.\n", warn)
	fmt.Println()
	fmt.Printf("  :: Building local package: %s\n", ui.SanitizeRemote(pkgname))

	allDeps := append(deps, makedeps...)
	repoDeps, aurOrdered, err := resolveLocalDeps(allDeps, newPkgCache(), warn)
	if err != nil {
		return err
	}

	// Review before anything is built or installed: AUR dep PKGBUILDs run
	// arbitrary shell code during makepkg, so the review gate must come
	// before the dep build loop and repo-dep installation, not after.
	if err := reviewAndConfirmLocalBuild(pkgbuildPath, noConfirm, arrow); err != nil {
		return err
	}
	var depReviewed map[string]string
	if len(aurOrdered) > 0 {
		depPlan := &installPlan{AURPackages: aurOrdered}
		var err error
		depReviewed, err = reviewAURPKGBUILDs(depPlan, arrow)
		if err != nil {
			return err
		}
	}

	if err := installRepoDeps(repoDeps, noConfirm, arrow); err != nil {
		return err
	}

	// Repo-dep installation may take a while; make sure each dep checkout is
	// still at the revision the user reviewed before anything is built from
	// it, mirroring the gate in executeInstallPlan.
	if err := verifyReviewedHeads(depReviewed); err != nil {
		return err
	}

	// reviewAURPKGBUILDs cloned each reviewed dep: mark those checkouts as
	// synced so buildPackage builds the reviewed tree instead of re-fetching
	// it (git clone/fetch+reset --hard) after the review. Deps the user
	// declined to review are not in the map and get cloned as before.
	depSynced := make(map[string]bool)
	for name := range depReviewed {
		depSynced[name] = true
	}

	// Check for conflicts with installed packages before building AUR deps.
	// This mirrors the conflict check in buildInstallPlan so that BuildLocal
	// users get the same upfront warning instead of discovering conflicts
	// at pacman -U time.
	var allConflicts []string
	for _, pkg := range aurOrdered {
		if conflicts := checkConflicts(pkg.Conflicts); len(conflicts) > 0 {
			for _, conflict := range conflicts {
				allConflicts = append(allConflicts, fmt.Sprintf("%s conflicts with %s",
					ui.SanitizeRemote(pkg.Name), ui.SanitizeRemote(conflict)))
			}
		}
	}
	if len(allConflicts) > 0 {
		fmt.Printf("  :: WARNING: The following conflicts were detected:\n")
		for _, conflict := range allConflicts {
			fmt.Printf("     - %s\n", conflict)
		}
		fmt.Printf("  :: These conflicts will cause pacman -U to fail after compilation.\n")
		fmt.Printf("  :: You may need to manually remove conflicting packages first.\n")
	}

	var builtDirs []string
	for _, aurPkg := range aurOrdered {
		fmt.Printf("\n  %s building AUR dep: %s\n", arrow, ui.SanitizeRemote(aurPkg.Name))
		pkgDir, err := buildAndInstall(aurPkg, noConfirm, depSynced)
		if err != nil {
			return fmt.Errorf("failed to build dep %s: %w", ui.SanitizeRemote(aurPkg.Name), err)
		}
		if pkgDir != "" {
			builtDirs = append(builtDirs, pkgDir)
		}
	}

	if err := runMakepkg(dir, pkgname, noConfirm, arrow, ok); err != nil {
		return err
	}

	cleanupBuildCaches(builtDirs, noConfirm, ok)

	return nil
}

// createUserDir creates dir owned by the invoking user. Under sudo/doas the
// helper commands run as the invoking user, so the cache directory they write
// into must not be a root-owned directory they cannot enter.
func createUserDir(dir string) error {
	if os.Geteuid() == 0 {
		cmd, err := unprivilegedCommand("mkdir", "-p", "--", dir)
		if err != nil {
			return err
		}
		cmd.Env = safeMakepkgEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("failed to create dir %s: %w: %s", dir, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create dir: %w", err)
	}
	return nil
}

// FetchABS downloads a PKGBUILD from the Arch Build System.
func FetchABS(pkgName string) (string, error) {
	if err := validatePkgName(pkgName); err != nil {
		return "", err
	}
	_, _, arrow := configSymbols()

	outDir, err := aurCacheDir("abs-" + pkgName)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(outDir); err == nil {
		if err := os.RemoveAll(outDir); err != nil {
			return "", fmt.Errorf("failed to clear dir: %w", err)
		}
	}
	if err := createUserDir(outDir); err != nil {
		return "", err
	}

	// asp is cleaner when available; no git required for this path.
	// Runs unprivileged so root never executes a user-path tool or writes
	// root-owned files into the user's cache.
	if _, err := exec.LookPath("asp"); err == nil {
		fmt.Printf("  %s fetching %s from ABS via asp...\n", arrow, ui.SanitizeRemote(pkgName))
		cmd, err := unprivilegedCommand("asp", "export", pkgName)
		if err != nil {
			return "", err
		}
		cmd.Env = safeMakepkgEnv()
		cmd.Dir = outDir
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("asp export failed: %w", err)
		}
		sub := filepath.Join(outDir, pkgName)
		if _, err := os.Stat(sub); err == nil {
			return sub, nil
		}
		return outDir, nil
	}

	// Fallback: Arch GitLab — git is required for this path
	if err := checkRequirements(true, false); err != nil {
		return "", fmt.Errorf("asp not found and git unavailable for fallback: %w", err)
	}
	gitURL := fmt.Sprintf("%s%s.git", absGitLab, pkgName)
	fmt.Printf("  %s fetching %s from Arch GitLab...\n", arrow, ui.SanitizeRemote(pkgName))
	cmd, err := unprivilegedGitCommand("clone", "--depth=1", gitURL, outDir)
	if err != nil {
		return "", err
	}
	cmd.Stdout = nil
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("failed to fetch %s from ABS: %w\n  (is it a valid official package?)", pkgName, err)
	}
	return outDir, nil
}

// parsePKGBUILD extracts deps, makedeps, and pkgname from a PKGBUILD.
//
// Limitations (line-based heuristic, not a bash parser):
//   - Multi-line quoted values (pkgname='foo\nbar') are not handled.
//   - Array elements containing spaces inside single quotes
//     (depends=('foo bar')) are split on the space; only double-quoted
//     or unquoted tokens survive.
//   - Indirect variable references (depends=(${_myarray[@]})) are not
//     resolved.
//
// These are acceptable for the local-build use case where we just need
// a rough dep list for the conflict/repo check — not for full PKGBUILD
// semantics.
func parsePKGBUILD(path string) (deps, makedeps []string, pkgname string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, "", err
	}
	var inDeps, inMake bool
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "pkgname="):
			pkgname = strings.Trim(t[8:], `'"() `)
		case strings.HasPrefix(t, "depends=(") || strings.HasPrefix(t, "depends+=("):
			inDeps = true
			inner := strings.TrimPrefix(t, "depends=(")
			inner = strings.TrimPrefix(inner, "+")
			inner = strings.TrimSuffix(inner, ")")
			deps = append(deps, parseArrayLine(inner)...)
			if strings.Contains(t, ")") {
				inDeps = false
			}
		case strings.HasPrefix(t, "makedepends=(") || strings.HasPrefix(t, "makedepends+=("):
			inMake = true
			inner := strings.TrimPrefix(t, "makedepends=(")
			inner = strings.TrimPrefix(inner, "+")
			inner = strings.TrimSuffix(inner, ")")
			makedeps = append(makedeps, parseArrayLine(inner)...)
			if strings.Contains(t, ")") {
				inMake = false
			}
		case inDeps:
			if strings.Contains(t, ")") {
				inDeps = false
				t = strings.TrimSuffix(t, ")")
			}
			deps = append(deps, parseArrayLine(t)...)
		case inMake:
			if strings.Contains(t, ")") {
				inMake = false
				t = strings.TrimSuffix(t, ")")
			}
			makedeps = append(makedeps, parseArrayLine(t)...)
		}
	}
	return deps, makedeps, pkgname, nil
}

func parseArrayLine(s string) []string {
	var out []string
	for _, tok := range strings.Fields(s) {
		tok = strings.Trim(tok, `'"`)
		if tok != "" && !strings.HasPrefix(tok, "#") {
			out = append(out, tok)
		}
	}
	return out
}

// reviewPKGBUILD reviews a PKGBUILD.
func reviewPKGBUILD(path string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read PKGBUILD: %w", err)
	}
	// PKGBUILD content is hostile AUR input; sanitize once at the source so
	// the summary, red-flag lines and full-file dump below are all covered.
	lines := strings.Split(ui.SanitizeRemote(string(content)), "\n")
	important := []string{"pkgname", "pkgver", "pkgrel", "arch", "license", "source", "sha", "md5", "url=", "depends", "makedepends"}

	fmt.Println("\n  :: PKGBUILD summary ::")
	fmt.Printf("  NOTE: This is a summary only — it is NOT a security review.\n")
	fmt.Printf("        PKGBUILDs can run arbitrary shell commands. Review the full\n")
	fmt.Printf("        file below or in your editor before proceeding.\n")
	fmt.Println("  " + strings.Repeat("-", 44))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		lower := strings.ToLower(t)
		for _, key := range important {
			if strings.HasPrefix(lower, key) {
				fmt.Printf("     %s\n", t)
				break
			}
		}
	}

	// Scan for common red flags that indicate the PKGBUILD may be
	// downloading or executing untrusted code. This is a lightweight
	// heuristic — it does not replace human review, but catches the
	// most obvious patterns for users who skip the full file inspection.
	redFlags := []string{
		"curl ", "wget ", // fetching remote content
		"| sh", "| bash", // piping to a shell
		"eval ",      // dynamic code execution
		"/dev/stdin", // reading arbitrary stdin
		"rm -rf /",   // catastrophic removal (unlikely but free to flag)
	}
	var flagged []string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		lower := strings.ToLower(t)
		for _, flag := range redFlags {
			if strings.Contains(lower, flag) {
				flagged = append(flagged, t)
				break // one flag per line is enough
			}
		}
	}
	if len(flagged) > 0 {
		fmt.Println()
		fmt.Printf("  ⚠ Potential red flags (%d):\n", len(flagged))
		for _, f := range flagged {
			fmt.Printf("     %s\n", f)
		}
		fmt.Printf("  These patterns can indicate remote code execution. Review carefully.\n")
	}

	fmt.Println("  " + strings.Repeat("-", 44))

	editor := os.Getenv("EDITOR")
	if editor == "" || !editorIsSafe(editor) {
		editor = "nano"
	}
	reviewed := false
	if readYesNo(fmt.Sprintf("  Open PKGBUILD in editor (%s)?", editor), false) {
		// Under sudo/doas the editor runs as the invoking user, not root.
		cmd, err := unprivilegedCommand(editor, path)
		if err != nil {
			return fmt.Errorf("cannot launch editor safely: %w", err)
		}
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			warnStderr("editor %s failed: %v", editor, err)
		} else {
			reviewed = true
		}
	}
	if !reviewed {
		// Full-file view defaults to Yes so pressing Enter shows the content.
		if readYesNo("  View full PKGBUILD in terminal?", true) {
			fmt.Println()
			for _, line := range lines {
				fmt.Printf("  %s\n", line)
			}
			fmt.Println()
			reviewed = true
		}
	}
	if !reviewed {
		// Declining to view the file is not a review: require an explicit
		// acknowledgement, defaulting to No so a bare Enter aborts.
		if !readYesNo("  You did not view the PKGBUILD. Confirm you reviewed it yourself and want to continue?", false) {
			return fmt.Errorf("PKGBUILD review not completed")
		}
	}
	return nil
}

// - Root detection & privilege dropping for makepkg -
// makepkg refuses to run as root ("Running makepkg as root is not allowed").
// When invoked via sudo/doas, unprivilegedCommand drops privileges to the
// original user so makepkg and git run safely without root permissions.
// Running as pure root (no SUDO_USER / DOAS_USER) is rejected with an error.

// originalUser returns the non-root user who invoked the command via sudo/doas,
// or "" if not running under privilege escalation or if the value is not a
// well-formed user name.
func originalUser() string {
	if u := os.Getenv("SUDO_USER"); u != "" && u != "root" && validUserName(u) {
		return u
	}
	if u := os.Getenv("DOAS_USER"); u != "" && u != "root" && validUserName(u) {
		return u
	}
	return ""
}

// validUserName reports whether name is safe to pass to `sudo -u`/`doas -u`:
// non-empty, no leading dash (which sudo would parse as an option), and only
// characters valid in a user name.
func validUserName(name string) bool {
	if name == "" || strings.HasPrefix(name, "-") {
		return false
	}
	return validUserNameRe.MatchString(name)
}

var validUserNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// unprivilegedCommand creates an exec.Cmd configured to run as a non-root user.
// If the process is running as root under sudo or doas, it executes the command
// via sudo -u $SUDO_USER -H (or doas -u $DOAS_USER).
//
// The -H flag sets HOME to the invoking user's home directory so that makepkg
// and git can write to ~/.cache and ~/.config. If the user's home directory is
// read-only for the dropped user (e.g. NFS mount with restricted permissions),
// the build may fail — this is expected to be resolved by the user, not the tool.
//
// If running as pure root (no invoking user), it returns an error because makepkg
// strictly forbids root execution.
func unprivilegedCommand(name string, args ...string) (*exec.Cmd, error) {
	if os.Geteuid() != 0 {
		return exec.Command(name, args...), nil
	}

	orig := originalUser()
	if orig == "" {
		return nil, fmt.Errorf(
			"refusing to run %s as root: Arch Linux makepkg does not allow root execution.\n"+
				"Please run alps as a regular user (alps will request sudo privileges for pacman when needed).",
			name,
		)
	}

	if os.Getenv("DOAS_USER") != "" {
		fullArgs := append([]string{"-u", orig, "--", name}, args...)
		return exec.Command("doas", fullArgs...), nil
	}

	fullArgs := append([]string{"-u", orig, "-H", "--", name}, args...)
	return exec.Command("sudo", fullArgs...), nil
}

// - Environment variable sanitization for makepkg -
// makepkg executes PKGBUILD shell functions (prepare, build, package) which
// can read any exported env var. Sensitive vars like GITHUB_TOKEN, AWS keys,
// DATABASE_URL, etc. must not leak into the build subprocess.

// isSensitiveEnvKey returns true if key contains patterns associated with secrets.
func isSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, sub := range []string{
		"TOKEN", "SECRET", "PASSWORD", "PASSWD", "AUTH",
		"API_KEY", "APIKEY", "CREDENTIAL", "AWS_", "GITHUB_",
		"GITLAB_", "NPM_", "DOCKER_", "SSH_AUTH_SOCK",
	} {
		if strings.Contains(upper, sub) {
			return true
		}
	}
	return false
}

// safeMakepkgEnv returns a minimal, sanitized environment for makepkg and git.
// Only variables needed for building are kept; everything else (especially
// tokens and secrets) is stripped.
//
// Some allowed vars (BUILDDIR, PKGEXT, SRCPKGNAME, etc.) are read by makepkg's
// own C code but also accessible to PKGBUILD shell functions (build(), package()).
// We allow them because they are safe in practice and useful for custom builds,
// but this is a deliberate tradeoff: PKGBUILDs could theoretically read them to
// make build decisions. The alternative — only allowing vars makepkg's C code
// reads — would break common PKGBUILD patterns without a clear security win.
func safeMakepkgEnv() []string {
	allowed := map[string]bool{
		"PATH":            true,
		"HOME":            true,
		"USER":            true,
		"LOGNAME":         true,
		"SHELL":           true,
		"LANG":            true,
		"LC_ALL":          true,
		"LC_COLLATE":      true,
		"LC_CTYPE":        true,
		"LC_MESSAGES":     true,
		"LC_NUMERIC":      true,
		"LC_TIME":         true,
		"TERM":            true,
		"COLORTERM":       true,
		"TMPDIR":          true,
		"CC":              true,
		"CXX":             true,
		"CFLAGS":          true,
		"CXXFLAGS":        true,
		"CPPFLAGS":        true,
		"LDFLAGS":         true,
		"MAKEFLAGS":       true,
		"MAKEJ":           true,
		"NINJAFLAGS":      true,
		"RUSTFLAGS":       true,
		"GOFLAGS":         true,
		"GOPROXY":         true,
		"PKG_CONFIG_PATH": true,
		"XDG_DATA_HOME":   true,
		"XDG_CONFIG_HOME": true,
		"XDG_CACHE_HOME":  true,
		"XDG_RUNTIME_DIR": true,
		"PKGEXT":          true,
		"SRCEXT":          true,
		"BUILDDIR":        true,
		"SRCPKGNAME":      true,
		"startdir":        true,
		"srcdir":          true,
		"pkgdir":          true,
		"pkgbase":         true,
		"pkgver":          true,
		"pkgrel":          true,
		"arch":            true,
		"MAKEPKG_CONF":    true,
		"PACMAN_CONF":     true,
	}
	// Proxy env vars come in case-folded pairs: some tools honour lowercase,
	// others uppercase. Populate both forms from a single source list.
	for _, p := range []string{"http_proxy", "https_proxy", "ftp_proxy", "all_proxy", "no_proxy"} {
		allowed[p] = true
		allowed[strings.ToUpper(p)] = true
	}

	var env []string
	for _, e := range os.Environ() {
		key := e
		if idx := strings.Index(e, "="); idx >= 0 {
			key = e[:idx]
		}
		if allowed[key] && !isSensitiveEnvKey(key) {
			env = append(env, e)
		}
	}
	// Always ensure TERM is set for colored output
	hasTerm := false
	for _, e := range env {
		if strings.HasPrefix(e, "TERM=") {
			hasTerm = true
			break
		}
	}
	if !hasTerm {
		env = append(env, "TERM=xterm-256color")
	}
	return env
}
