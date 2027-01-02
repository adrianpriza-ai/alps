// Package selfupdate updates the alps binary in place from the latest GitHub
// release. It downloads only over HTTPS, checks the SHA-256 of the downloaded
// binary against the release's SHA256SUMS asset, and replaces the running
// binary atomically.
package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/adrianpriza-ai/alps/platform"
	"github.com/adrianpriza-ai/alps/priv"
)

const (
	releaseRepo = "adrianpriza-ai/alps"
)

var (
	apiURL = "https://api.github.com/repos/" + releaseRepo + "/releases/latest"
	// latestURL is the release page. GitHub redirects it to
	// /<repo>/releases/tag/<tag>. It is the fallback when the API fails.
	latestURL           = "https://github.com/" + releaseRepo + "/releases/latest"
	releaseDownloadBase = "https://github.com/" + releaseRepo + "/releases/download"

	// executablePath, queryCmd, lookPath, termuxDetected and runCompletion
	// are variables so tests can substitute them.
	executablePath = os.Executable
	queryCmd       = func(name string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, name, args...).Output()
		return string(out), err
	}
	lookPath = exec.LookPath
	// termuxDetected reports whether the process runs in Termux. It uses the
	// shared platform check so fork prefixes are detected the same way
	// everywhere.
	termuxDetected = platform.IsTermux
	runCompletion  = generateCompletion
	httpClient     = &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("refusing non-HTTPS redirect to %s", req.URL.Redacted())
			}
			return nil
		},
	}
)

const (
	maxAPIBytes       = 1 << 20
	maxChecksumsBytes = 1 << 20
	maxBinaryBytes    = 200 << 20
)

// Asset is one file attached to a GitHub release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// Release is the subset of the GitHub release JSON that alps needs.
type Release struct {
	TagName string  `json:"tag_name"`
	Assets  []Asset `json:"assets"`
}

// Update describes the result of a release check.
type Update struct {
	Current    string
	Latest     string
	AssetName  string
	AssetURL   string
	Checksum   string
	checksumOK bool
}

// Available reports whether the latest release is newer than Current.
func (u *Update) Available() bool {
	return IsNewer(u.Current, u.Latest)
}

var tagRe = regexp.MustCompile(`^v[0-9][0-9A-Za-z.+-]*$`)

// AssetName returns the release asset name for a GOOS/GOARCH pair.
func AssetName(goos, goarch string) (string, error) {
	// Termux binaries are built with GOOS=android. An Android userland
	// outside Termux has no supported install path.
	if goos == "android" && termuxDetected() {
		switch goarch {
		case "arm64":
			return "alps-termux-aarch64", nil
		case "arm":
			return "alps-termux-arm", nil
		case "amd64":
			return "alps-termux-x86_64", nil
		}
	}
	switch goos {
	case "linux":
		switch goarch {
		case "amd64":
			return "alps-linux-amd64", nil
		case "arm64":
			return "alps-linux-arm64", nil
		case "arm":
			return "alps-linux-armv7", nil
		}
	case "darwin":
		switch goarch {
		case "amd64":
			return "alps-darwin-amd64", nil
		case "arm64":
			return "alps-darwin-arm64", nil
		}
	}
	return "", fmt.Errorf("no prebuilt binary for %s/%s", goos, goarch)
}

// InstallKind describes how the running alps binary was installed.
type InstallKind int

const (
	// InstallManual is a direct binary install with no package manager owner.
	InstallManual InstallKind = iota
	// InstallManager is a package managed by a package manager with a remote
	// repository. The manager updates the whole package, including its files.
	InstallManager
	// InstallLocalPackage is a pacman or apk package built from the project's
	// PKGBUILD/APKBUILD. The package is rebuilt for the new release.
	InstallLocalPackage
)

// Install describes the detected installation of the running binary.
type Install struct {
	Kind    InstallKind
	Manager string
	Package string
	// Steps are the commands that update the package. They are empty when
	// the package manager has no update path (for example a bare rpm).
	Steps   [][]string
	UseSudo bool
}

var safePkgNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+._-]*$`)

func validPkgName(s string) bool {
	return s != "" && len(s) <= 128 && safePkgNameRe.MatchString(s)
}

// Detect returns how the running alps binary was installed.
func Detect() Install {
	exe, err := executablePath()
	if err != nil {
		return Install{Kind: InstallManual}
	}
	return detectInstall(exe)
}

func detectInstall(exe string) Install {
	paths := []string{exe}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != exe {
		paths = append(paths, resolved)
	}
	for _, p := range paths {
		switch {
		case strings.HasPrefix(p, "/snap/") || strings.HasPrefix(p, "/var/lib/snapd/"):
			return managerInstall("snap", "alps", [][]string{{"snap", "refresh", "alps"}}, true)
		case strings.HasPrefix(p, "/var/lib/flatpak/") || strings.HasPrefix(p, "/app/"):
			return managerInstall("flatpak", "alps", [][]string{{"flatpak", "update"}}, false)
		case strings.Contains(p, "/Cellar/") || strings.Contains(p, "/homebrew/"):
			return managerInstall("Homebrew", "alps", [][]string{{"brew", "upgrade", "alps"}}, false)
		}
	}

	for _, p := range paths {
		if owner, ok := dpkgOwner(p); ok {
			if termuxDetected() {
				return managerInstall("pkg (Termux)", owner, aptSteps(owner), false)
			}
			return managerInstall("apt", owner, aptSteps(owner), true)
		}
		if owner, ok := pacmanOwner(p); ok {
			return Install{Kind: InstallLocalPackage, Manager: "pacman", Package: owner}
		}
		if owner, ok := rpmOwner(p); ok {
			for _, c := range []struct {
				bin  string
				argv []string
			}{
				{"dnf", []string{"dnf", "upgrade", "-y", owner}},
				{"zypper", []string{"zypper", "--non-interactive", "update", owner}},
				{"yum", []string{"yum", "update", "-y", owner}},
			} {
				if _, err := lookPath(c.bin); err == nil {
					return managerInstall(c.bin, owner, [][]string{c.argv}, true)
				}
			}
			return Install{Kind: InstallManager, Manager: "rpm", Package: owner}
		}
		if owner, ok := apkOwner(p); ok {
			return Install{Kind: InstallLocalPackage, Manager: "apk", Package: owner}
		}
	}
	return Install{Kind: InstallManual}
}

func managerInstall(manager, pkg string, steps [][]string, sudo bool) Install {
	return Install{Kind: InstallManager, Manager: manager, Package: pkg, Steps: steps, UseSudo: sudo}
}

func aptSteps(pkg string) [][]string {
	return [][]string{
		{"apt-get", "update"},
		{"apt-get", "install", "-y", "--only-upgrade", pkg},
	}
}

// dpkgOwner returns the dpkg package that owns path.
func dpkgOwner(p string) (string, bool) {
	out, err := queryCmd("dpkg", "-S", p)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		i := strings.Index(line, ": ")
		if i <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:i])
		if validPkgName(name) {
			return name, true
		}
	}
	return "", false
}

// pacmanOwner returns the pacman package that owns path.
func pacmanOwner(p string) (string, bool) {
	out, err := queryCmd("pacman", "-Qo", p)
	if err != nil {
		return "", false
	}
	const marker = " is owned by "
	for _, line := range strings.Split(out, "\n") {
		i := strings.Index(line, marker)
		if i < 0 {
			continue
		}
		name := strings.SplitN(strings.TrimSpace(line[i+len(marker):]), " ", 2)[0]
		if validPkgName(name) {
			return name, true
		}
	}
	return "", false
}

// rpmOwner returns the rpm package that owns path.
func rpmOwner(p string) (string, bool) {
	out, err := queryCmd("rpm", "-qf", "--qf", "%{NAME}", p)
	if err != nil {
		return "", false
	}
	name := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	if validPkgName(name) {
		return name, true
	}
	return "", false
}

// apkOwner returns the apk package that owns path.
func apkOwner(p string) (string, bool) {
	out, err := queryCmd("apk", "info", "--who-owns", p)
	if err != nil {
		return "", false
	}
	const marker = " is owned by "
	for _, line := range strings.Split(out, "\n") {
		i := strings.Index(line, marker)
		if i < 0 {
			continue
		}
		rest := strings.TrimSpace(line[i+len(marker):])
		// Output is name-version-rN.
		if j := strings.LastIndex(rest, "-r"); j > 0 {
			rest = rest[:j]
		}
		if j := strings.LastIndex(rest, "-"); j > 0 {
			rest = rest[:j]
		}
		if validPkgName(rest) {
			return rest, true
		}
	}
	return "", false
}

// ParseChecksum returns the SHA-256 hex digest listed for filename in a
// SHA256SUMS file (sha256sum output format).
func ParseChecksum(sums []byte, filename string) (string, error) {
	for _, raw := range strings.Split(string(sums), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name != filename {
			continue
		}
		if len(hash) != 64 {
			return "", fmt.Errorf("invalid checksum length for %s", filename)
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return "", fmt.Errorf("invalid checksum for %s: %w", filename, err)
		}
		return hash, nil
	}
	return "", fmt.Errorf("no checksum found for %s", filename)
}

type semver struct {
	parts []int
	pre   string
}

func parseVersion(v string) (semver, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if v == "" || v == "dev" {
		return semver{}, false
	}
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		pre := ""
		if v[i] == '-' {
			pre = v[i+1:]
			if j := strings.Index(pre, "+"); j >= 0 {
				pre = pre[:j]
			}
		}
		v = v[:i]
		sv := parseParts(v)
		if sv == nil {
			return semver{}, false
		}
		return semver{parts: sv, pre: pre}, true
	}
	sv := parseParts(v)
	if sv == nil {
		return semver{}, false
	}
	return semver{parts: sv}, true
}

func parseParts(v string) []int {
	if v == "" {
		return nil
	}
	fields := strings.Split(v, ".")
	parts := make([]int, len(fields))
	for i, f := range fields {
		if f == "" {
			return nil
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return nil
		}
		parts[i] = n
	}
	return parts
}

// CompareVersions compares two version strings. It returns -1 when a < b,
// 0 when equal, and 1 when a > b. An unparseable version (for example "dev")
// sorts below every numeric version.
func CompareVersions(a, b string) int {
	va, okA := parseVersion(a)
	vb, okB := parseVersion(b)
	switch {
	case !okA && !okB:
		return 0
	case !okA:
		return -1
	case !okB:
		return 1
	}
	n := len(va.parts)
	if len(vb.parts) > n {
		n = len(vb.parts)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(va.parts) {
			x = va.parts[i]
		}
		if i < len(vb.parts) {
			y = vb.parts[i]
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	// A pre-release sorts below its final release.
	switch {
	case va.pre == "" && vb.pre == "":
		return 0
	case va.pre == "":
		return 1
	case vb.pre == "":
		return -1
	case va.pre < vb.pre:
		return -1
	case va.pre > vb.pre:
		return 1
	}
	return 0
}

// IsNewer reports whether latest is newer than current.
func IsNewer(current, latest string) bool {
	return CompareVersions(latest, current) > 0
}

func requireHTTPS(raw string) error {
	if len(raw) < 8 || !strings.EqualFold(raw[:8], "https://") {
		return fmt.Errorf("refusing non-HTTPS URL: %s", raw)
	}
	return nil
}

func fetchBytes(url string, limit int64) ([]byte, error) {
	if err := requireHTTPS(url); err != nil {
		return nil, err
	}
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("response from %s exceeds %d bytes", url, limit)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response from %s exceeds %d bytes", url, limit)
	}
	return data, nil
}

// Check queries the latest GitHub release and resolves the asset and checksum
// for the current platform. When the GitHub API fails or returns a bad tag, it
// falls back to the github.com releases/latest redirect, like install.sh.
func Check(current string) (*Update, error) {
	assetName, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}

	rel, apiErr := fetchReleaseMetadata()
	if apiErr != nil {
		tag, err := latestTagFromRedirect()
		if err != nil {
			return nil, fmt.Errorf("failed to query latest release: %v; fallback failed: %w", apiErr, err)
		}
		rel = Release{
			TagName: tag,
			Assets: []Asset{
				{Name: assetName, URL: releaseDownloadBase + "/" + tag + "/" + assetName},
				{Name: "SHA256SUMS", URL: releaseDownloadBase + "/" + tag + "/SHA256SUMS"},
			},
		}
	}

	var assetURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case assetName:
			assetURL = a.URL
		case "SHA256SUMS":
			sumsURL = a.URL
		}
	}
	if assetURL == "" {
		return nil, fmt.Errorf("release %s has no asset %s", rel.TagName, assetName)
	}
	if sumsURL == "" {
		return nil, fmt.Errorf("release %s has no SHA256SUMS asset", rel.TagName)
	}

	sums, err := fetchBytes(sumsURL, maxChecksumsBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to download SHA256SUMS: %w", err)
	}
	want, err := ParseChecksum(sums, assetName)
	if err != nil {
		return nil, err
	}

	return &Update{
		Current:    current,
		Latest:     rel.TagName,
		AssetName:  assetName,
		AssetURL:   assetURL,
		Checksum:   want,
		checksumOK: true,
	}, nil
}

// fetchReleaseMetadata reads the release JSON from the GitHub API and checks
// that it has a valid tag.
func fetchReleaseMetadata() (Release, error) {
	var rel Release
	data, err := fetchBytes(apiURL, maxAPIBytes)
	if err != nil {
		return rel, fmt.Errorf("failed to query latest release: %w", err)
	}
	if err := json.Unmarshal(data, &rel); err != nil {
		return rel, fmt.Errorf("invalid release metadata: %w", err)
	}
	if !tagRe.MatchString(rel.TagName) {
		return rel, fmt.Errorf("unexpected release tag %q", rel.TagName)
	}
	return rel, nil
}

// latestTagFromRedirect asks github.com for releases/latest without following
// the redirect, then reads the tag from the Location header.
func latestTagFromRedirect() (string, error) {
	c := *httpClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := c.Get(latestURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return "", fmt.Errorf("unexpected HTTP %d from %s", resp.StatusCode, latestURL)
	}
	loc, err := resp.Location()
	if err != nil {
		return "", fmt.Errorf("no redirect location from %s", latestURL)
	}
	if err := requireHTTPS(loc.String()); err != nil {
		return "", err
	}
	base, err := url.Parse(latestURL)
	if err != nil || !strings.EqualFold(loc.Host, base.Host) {
		return "", fmt.Errorf("refusing redirect to %s", loc.Redacted())
	}
	prefix := "/" + releaseRepo + "/releases/tag/"
	if !strings.HasPrefix(loc.Path, prefix) {
		return "", fmt.Errorf("unexpected redirect location %s", loc.Redacted())
	}
	tag := strings.TrimPrefix(loc.Path, prefix)
	if strings.Contains(tag, "/") || !tagRe.MatchString(tag) {
		return "", fmt.Errorf("unexpected release tag %q", tag)
	}
	return tag, nil
}

func downloadFile(url, dst string) (string, error) {
	if err := requireHTTPS(url); err != nil {
		return "", err
	}
	resp, err := httpClient.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	if resp.ContentLength > maxBinaryBytes {
		return "", fmt.Errorf("download from %s is too large", url)
	}

	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxBinaryBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(dst)
		return "", copyErr
	}
	if closeErr != nil {
		os.Remove(dst)
		return "", closeErr
	}
	if n > maxBinaryBytes {
		os.Remove(dst)
		return "", fmt.Errorf("download from %s is too large", url)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Executable returns the path of the running binary without resolving
// symlinks. Capture it before an update replaces the file: on Linux
// os.Executable can point to the deleted old binary after the replace, and a
// stable symlink path keeps pointing to the new binary after a package update.
func Executable() (string, error) {
	exe, err := executablePath()
	if err != nil {
		return "", fmt.Errorf("cannot find current executable: %w", err)
	}
	return exe, nil
}

// Apply downloads the verified binary and replaces the running executable.
func (u *Update) Apply() error {
	if !u.checksumOK || u.Checksum == "" {
		return fmt.Errorf("no checksum recorded for %s", u.AssetName)
	}
	exe, err := Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	tmp, err := os.CreateTemp("", "alps-selfupdate-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)

	got, err := downloadFile(u.AssetURL, tmpPath)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(u.Checksum)) != 1 {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", u.AssetName, got, u.Checksum)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return err
	}
	return replaceBinary(tmpPath, exe)
}

func replaceBinary(src, exe string) error {
	dir := filepath.Dir(exe)
	if err := stageAndRename(src, dir, exe); err == nil {
		return nil
	} else if os.Geteuid() == 0 {
		return err
	}

	if err := priv.Ensure(); err != nil {
		return fmt.Errorf("cannot write %s and no privilege escalation is available: %w", dir, err)
	}
	cmd, err := priv.Command("install", "-m", "0755", src, exe)
	if err != nil {
		return err
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("could not install new binary: %w", err)
	}
	return nil
}

func stageAndRename(src, dir, exe string) error {
	staged, err := os.CreateTemp(dir, ".alps-update-*")
	if err != nil {
		return err
	}
	stagedPath := staged.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(stagedPath)
		}
	}()

	in, err := os.Open(src)
	if err != nil {
		staged.Close()
		return err
	}
	if _, err := io.Copy(staged, in); err != nil {
		in.Close()
		staged.Close()
		return err
	}
	in.Close()
	if err := staged.Chmod(0o755); err != nil {
		staged.Close()
		return err
	}
	if err := staged.Sync(); err != nil {
		staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	if err := os.Rename(stagedPath, exe); err != nil {
		return err
	}
	cleanup = false
	return nil
}

const (
	siteURL            = "https://alps-project.pages.dev"
	maxBuildFileBytes  = 1 << 20
	maxCompletionBytes = 1 << 20
)

var buildFileSources = map[string][]string{
	"pacman": {
		siteURL + "/PKGBUILD",
		"https://raw.githubusercontent.com/adrianpriza-ai/alps/pages/PKGBUILD",
	},
	"apk": {
		siteURL + "/APKBUILD",
		"https://raw.githubusercontent.com/adrianpriza-ai/alps/pages/APKBUILD",
	},
}

// FetchBuildFile downloads and verifies the package build file for u, writes
// it to a new temporary directory, and returns that directory. The caller must
// remove the directory.
func FetchBuildFile(u *Update, manager string) (string, error) {
	if u == nil {
		return "", fmt.Errorf("no update information")
	}
	if !u.checksumOK || u.Checksum == "" {
		return "", fmt.Errorf("no checksum recorded for %s", u.AssetName)
	}
	urls, ok := buildFileSources[manager]
	if !ok {
		return "", fmt.Errorf("no package build support for %s", manager)
	}
	var data []byte
	var lastErr error
	for _, rawURL := range urls {
		b, err := fetchBytes(rawURL, maxBuildFileBytes)
		if err == nil {
			data = b
			break
		}
		lastErr = err
	}
	if data == nil {
		return "", fmt.Errorf("could not download %s build file: %w", manager, lastErr)
	}

	dir, err := os.MkdirTemp("", "alps-selfupdate-"+manager+"-*")
	if err != nil {
		return "", err
	}
	name := "PKGBUILD"
	switch manager {
	case "pacman":
		if err := validatePKGBUILD(data, u); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	case "apk":
		name = "APKBUILD"
		if u.AssetName == "" || strings.ContainsAny(u.AssetName, `/\`) {
			os.RemoveAll(dir)
			return "", fmt.Errorf("invalid asset name %q", u.AssetName)
		}
		// Keep the verified binary in the build directory so abuild finds
		// it in SRCDEST and does not download it again.
		sha512Hex, err := verifyAssetSHA512(u, filepath.Join(dir, u.AssetName))
		if err != nil {
			os.RemoveAll(dir)
			return "", err
		}
		if err := validateAPKBUILD(data, u, sha512Hex); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// verifyAssetSHA512 downloads the release asset to dest, checks its SHA-256
// against the value from SHA256SUMS, and returns its SHA-512 hex digest.
// The caller removes the build directory on error.
func verifyAssetSHA512(u *Update, dest string) (string, error) {
	got, err := downloadFile(u.AssetURL, dest)
	if err != nil {
		return "", fmt.Errorf("download failed: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(u.Checksum)) != 1 {
		return "", fmt.Errorf("checksum mismatch for %s: got %s, want %s", u.AssetName, got, u.Checksum)
	}
	f, err := os.Open(dest)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha512.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func archNames(goarch string) (bin, pacArch, apkArch string, ok bool) {
	switch goarch {
	case "amd64":
		return "amd64", "x86_64", "x86_64", true
	case "arm64":
		return "arm64", "aarch64", "aarch64", true
	case "arm":
		return "armv7", "armv7h", "armv7", true
	}
	return "", "", "", false
}

func expandShellVars(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "${"+k+"}", v)
		s = strings.ReplaceAll(s, "$"+k, v)
	}
	return s
}

func stripShellComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '#':
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return line[:i]
			}
		}
	}
	return line
}

func shellVar(data []byte, name string) string {
	prefix := name + "="
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		v := strings.TrimSpace(stripShellComment(line[len(prefix):]))
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		return v
	}
	return ""
}

func splitShellWords(s string) []string {
	var words []string
	var cur strings.Builder
	var quote rune
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return words
}

// shellArray reads a shell array assignment such as name=( ... ).
func shellArray(data []byte, name string) []string {
	lines := strings.Split(string(data), "\n")
	start := -1
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, name+"=(") {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	var b strings.Builder
	for i := start; i < len(lines); i++ {
		line := stripShellComment(lines[i])
		if i == start {
			line = line[strings.Index(line, "=(")+2:]
		}
		if j := strings.Index(line, ")"); j >= 0 {
			b.WriteString(line[:j])
			break
		}
		b.WriteString(line)
		b.WriteString(" ")
	}
	return splitShellWords(b.String())
}

// shellMultilineVar reads a double-quoted shell value that may span lines.
func shellMultilineVar(block []byte, name string) string {
	lines := strings.Split(string(block), "\n")
	prefix := name + "=\""
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if !strings.HasPrefix(t, prefix) {
			continue
		}
		rest := t[len(prefix):]
		if j := strings.Index(rest, "\""); j >= 0 {
			return rest[:j]
		}
		var b strings.Builder
		b.WriteString(rest)
		b.WriteString("\n")
		for j := i + 1; j < len(lines); j++ {
			line := lines[j]
			if k := strings.Index(line, "\""); k >= 0 {
				b.WriteString(line[:k])
				return b.String()
			}
			b.WriteString(line)
			b.WriteString("\n")
		}
		return b.String()
	}
	return ""
}

func splitSource(entry string) (name, rawURL string) {
	if i := strings.Index(entry, "::"); i >= 0 {
		return entry[:i], entry[i+2:]
	}
	if j := strings.LastIndex(entry, "/"); j >= 0 {
		return entry[j+1:], entry
	}
	return entry, entry
}

// validatePKGBUILD checks that the PKGBUILD is for this release and platform
// and fetches the verified binary with the checksum from SHA256SUMS.
func validatePKGBUILD(data []byte, u *Update) error {
	binArch, pacArch, _, ok := archNames(runtime.GOARCH)
	if !ok {
		return fmt.Errorf("unsupported architecture %s", runtime.GOARCH)
	}
	version := strings.TrimPrefix(u.Latest, "v")
	if got := shellVar(data, "pkgname"); got != "alps-pm" {
		return fmt.Errorf("PKGBUILD has unexpected package name %q", got)
	}
	if got := shellVar(data, "pkgver"); got != version {
		return fmt.Errorf("PKGBUILD version %q does not match release %s", got, u.Latest)
	}
	asset := "alps-linux-" + binArch
	if u.AssetName != asset {
		return fmt.Errorf("release asset %s does not match this architecture", u.AssetName)
	}
	sources := shellArray(data, "source_"+pacArch)
	sums := shellArray(data, "sha256sums_"+pacArch)
	vars := map[string]string{
		"url":    "https://github.com/adrianpriza-ai/alps",
		"pkgver": version,
	}
	wantURL := "https://github.com/adrianpriza-ai/alps/releases/download/v" + version + "/" + asset
	found := -1
	for i, entry := range sources {
		name, raw := splitSource(entry)
		if name != asset {
			continue
		}
		if got := expandShellVars(raw, vars); got != wantURL {
			return fmt.Errorf("PKGBUILD source URL for %s is %q, want %q", asset, got, wantURL)
		}
		found = i
		break
	}
	if found < 0 {
		return fmt.Errorf("PKGBUILD has no source for %s", asset)
	}
	if found >= len(sums) {
		return fmt.Errorf("PKGBUILD has no checksum for %s", asset)
	}
	if !strings.EqualFold(strings.Trim(sums[found], `"'`), u.Checksum) {
		return fmt.Errorf("PKGBUILD checksum for %s does not match the release SHA256SUMS", asset)
	}
	return nil
}

func apkArchBlock(data []byte, carch string) []byte {
	lines := strings.Split(string(data), "\n")
	inCase := false
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if !inCase {
			if t == `case "$CARCH" in` {
				inCase = true
			}
			continue
		}
		if t == "esac" {
			break
		}
		if t == carch+")" {
			start := i + 1
			for j := start; j < len(lines); j++ {
				if strings.TrimSpace(lines[j]) == ";;" {
					return []byte(strings.Join(lines[start:j], "\n"))
				}
			}
			break
		}
	}
	return nil
}

// validateAPKBUILD checks that the APKBUILD is for this release and platform
// and lists the verified binary with the matching SHA-512 checksum.
func validateAPKBUILD(data []byte, u *Update, sha512Hex string) error {
	binArch, _, apkArch, ok := archNames(runtime.GOARCH)
	if !ok {
		return fmt.Errorf("unsupported architecture %s", runtime.GOARCH)
	}
	version := strings.TrimPrefix(u.Latest, "v")
	if got := shellVar(data, "pkgname"); got != "alps-pm" {
		return fmt.Errorf("APKBUILD has unexpected package name %q", got)
	}
	if got := shellVar(data, "pkgver"); got != version {
		return fmt.Errorf("APKBUILD version %q does not match release %s", got, u.Latest)
	}
	asset := "alps-linux-" + binArch
	if u.AssetName != asset {
		return fmt.Errorf("release asset %s does not match this architecture", u.AssetName)
	}
	wantBase := "https://github.com/adrianpriza-ai/alps/releases/download/v" + version
	gotBase := strings.TrimRight(expandShellVars(shellVar(data, "_url"), map[string]string{"pkgver": version}), "/")
	if gotBase != wantBase {
		return fmt.Errorf("APKBUILD _url is %q, want %q", gotBase, wantBase)
	}
	block := apkArchBlock(data, apkArch)
	if len(block) == 0 {
		return fmt.Errorf("APKBUILD has no block for %s", apkArch)
	}
	sources := strings.Fields(shellMultilineVar(block, "source"))
	wantURL := wantBase + "/" + asset
	foundSource := false
	for _, entry := range sources {
		name, raw := splitSource(entry)
		if name != asset {
			continue
		}
		if got := expandShellVars(raw, map[string]string{"_url": wantBase, "pkgver": version}); got != wantURL {
			return fmt.Errorf("APKBUILD source URL for %s is %q, want %q", asset, got, wantURL)
		}
		foundSource = true
		break
	}
	if !foundSource {
		return fmt.Errorf("APKBUILD has no source for %s", asset)
	}
	lines := strings.Split(shellMultilineVar(block, "sha512sums"), "\n")
	foundSum := false
	for _, raw := range lines {
		fields := strings.Fields(raw)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == asset {
			if !strings.EqualFold(fields[0], sha512Hex) {
				return fmt.Errorf("APKBUILD sha512 checksum for %s does not match the release binary", asset)
			}
			foundSum = true
			break
		}
	}
	if !foundSum {
		return fmt.Errorf("APKBUILD has no sha512 checksum for %s", asset)
	}
	return nil
}

// RefreshExtras updates the files that go with a direct binary install: the
// alps/alps-pm symlink and generated shell completions.
func RefreshExtras() error {
	exe, err := executablePath()
	if err != nil {
		return fmt.Errorf("cannot find current executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	base := filepath.Base(exe)
	if base != "alps" && base != "alps-pm" {
		return nil
	}
	dir := filepath.Dir(exe)
	both := base == "alps-pm"
	if !both {
		if _, err := os.Lstat(filepath.Join(dir, "alps-pm")); err == nil {
			both = true
		}
	}

	var errs []error
	if base == "alps-pm" {
		if _, err := os.Lstat(filepath.Join(dir, "alps")); os.IsNotExist(err) {
			if err := symlinkPrivileged(filepath.Join(dir, "alps"), "alps-pm"); err != nil {
				errs = append(errs, err)
			}
		}
	}

	for _, t := range completionTargets(exe) {
		if _, err := lookPath(t.shell); err != nil {
			if _, statErr := os.Stat(t.file(completionFileName(t.shell))); statErr != nil {
				continue
			}
		}
		script, err := runCompletion(exe, t.shell)
		if err != nil {
			errs = append(errs, fmt.Errorf("could not generate %s completions: %w", t.shell, err))
			continue
		}
		if err := writeCompletions(t, script, both); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type compTarget struct {
	shell string
	dir   string
}

func (t compTarget) file(name string) string {
	return filepath.Join(t.dir, name)
}

func completionFileName(shell string) string {
	switch shell {
	case "bash":
		return "alps"
	case "fish":
		return "alps.fish"
	case "zsh":
		return "_alps"
	}
	return "alps"
}

// isSystemBinDir reports whether exe is installed in a system-wide location,
// such as /usr/bin, /usr/local/bin or /bin. install.sh installs system
// binaries to /usr/local/bin.
func isSystemBinDir(exe string) bool {
	for _, dir := range []string{"/usr/", "/bin/", "/sbin/"} {
		if strings.HasPrefix(exe, dir) {
			return true
		}
	}
	return false
}

func completionTargets(exe string) []compTarget {
	home := os.Getenv("HOME")
	var bashDir, fishDir, zshDir string
	switch {
	case runtime.GOOS == "android" && termuxDetected():
		prefix := os.Getenv("PREFIX")
		if prefix == "" {
			prefix = "/data/data/com.termux/files/usr"
		}
		bashDir = filepath.Join(prefix, "share", "bash-completion", "completions")
		fishDir = filepath.Join(prefix, "share", "fish", "vendor_completions.d")
		zshDir = filepath.Join(prefix, "share", "zsh", "site-functions")
	case runtime.GOOS == "darwin":
		bashDir = filepath.Join(home, ".bash_completion.d")
		fishDir = filepath.Join(home, ".config", "fish", "completions")
		zshDir = "/usr/local/share/zsh/site-functions"
	case isSystemBinDir(exe):
		bashDir = "/usr/share/bash-completion/completions"
		fishDir = "/usr/share/fish/vendor_completions.d"
		zshDir = "/usr/share/zsh/site-functions"
	default:
		bashDir = filepath.Join(home, ".local", "share", "bash-completion", "completions")
		fishDir = filepath.Join(home, ".config", "fish", "completions")
		zshDir = filepath.Join(home, ".zsh", "completion")
	}
	return []compTarget{
		{"bash", bashDir},
		{"fish", fishDir},
		{"zsh", zshDir},
	}
}

var (
	bashCompleteRe = regexp.MustCompile(`(?m)^complete -F _alps_completions alps$`)
	zshCompdefRe   = regexp.MustCompile(`(?m)^#compdef alps$`)
)

func writeCompletions(t compTarget, script []byte, both bool) error {
	switch t.shell {
	case "bash":
		out := script
		if both {
			out = bashCompleteRe.ReplaceAll(script, []byte("complete -F _alps_completions alps alps-pm"))
		}
		if err := writeFilePrivileged(t.file("alps"), out, 0o644); err != nil {
			return fmt.Errorf("could not write bash completions: %w", err)
		}
		if both {
			if err := symlinkPrivileged(t.file("alps-pm"), "alps"); err != nil {
				return fmt.Errorf("could not write bash completions: %w", err)
			}
		}
	case "fish":
		if err := writeFilePrivileged(t.file("alps.fish"), script, 0o644); err != nil {
			return fmt.Errorf("could not write fish completions: %w", err)
		}
		if both {
			pm := bytes.ReplaceAll(script, []byte("-c alps "), []byte("-c alps-pm "))
			if err := writeFilePrivileged(t.file("alps-pm.fish"), pm, 0o644); err != nil {
				return fmt.Errorf("could not write fish completions: %w", err)
			}
		}
	case "zsh":
		out := script
		if both {
			out = zshCompdefRe.ReplaceAll(script, []byte("#compdef alps alps-pm"))
		}
		if err := writeFilePrivileged(t.file("_alps"), out, 0o644); err != nil {
			return fmt.Errorf("could not write zsh completions: %w", err)
		}
	}
	return nil
}

func writeFilePrivileged(dst string, content []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err == nil {
		tmp, err := os.CreateTemp(dir, ".alps-comp-*")
		if err == nil {
			tmpPath := tmp.Name()
			_, werr := tmp.Write(content)
			cerr := tmp.Close()
			if werr == nil && cerr == nil {
				if err := os.Chmod(tmpPath, mode); err == nil {
					if err := os.Rename(tmpPath, dst); err == nil {
						return nil
					}
				}
			}
			os.Remove(tmpPath)
		}
	}
	tmp, err := os.CreateTemp("", "alps-comp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	if err := priv.Ensure(); err != nil {
		return fmt.Errorf("cannot write %s and no privilege escalation is available: %w", dst, err)
	}
	mk, err := priv.Command("mkdir", "-p", dir)
	if err != nil {
		return err
	}
	if out, err := mk.CombinedOutput(); err != nil {
		return fmt.Errorf("mkdir %s failed: %w: %s", dir, err, strings.TrimSpace(string(out)))
	}
	cmd, err := priv.Command("install", "-m", fmt.Sprintf("%04o", mode.Perm()), tmpPath, dst)
	if err != nil {
		return err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("install %s failed: %w: %s", dst, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func symlinkPrivileged(link, target string) error {
	if err := os.Remove(link); err == nil || os.IsNotExist(err) {
		if err := os.Symlink(target, link); err == nil {
			return nil
		}
	}
	if err := priv.Ensure(); err != nil {
		return fmt.Errorf("cannot create symlink %s and no privilege escalation is available: %w", link, err)
	}
	cmd, err := priv.Command("ln", "-sf", "--", target, link)
	if err != nil {
		return err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ln %s failed: %w: %s", link, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func generateCompletion(exe, shell string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "completion", shell)
	var buf limitedBuffer
	buf.limit = maxCompletionBytes
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, fmt.Errorf("completion output exceeds %d bytes", b.limit)
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

func installedVersionAt(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "version").Output()
	if err != nil {
		return "", fmt.Errorf("could not run %s version: %w", exe, err)
	}
	clean := ansiRe.ReplaceAllString(string(out), "")
	return versionTokenRe.FindString(clean), nil
}

var (
	ansiRe         = regexp.MustCompile(`\x1b\][^\x07]*(?:\x07|\x1b\\)|\x1b\[[0-9;?]*[ -/]*[@-~]`)
	versionTokenRe = regexp.MustCompile(`v[0-9][0-9A-Za-z.+-]*`)
)

// VerifyInstalledAt checks that the binary at exe reports at least latest.
// Use it after an update, where the running process can still point to the
// old deleted file.
func VerifyInstalledAt(exe, latest string) error {
	if exe == "" {
		return fmt.Errorf("no install path for the updated binary")
	}
	v, err := installedVersionAt(exe)
	if err != nil {
		return err
	}
	if v == "" {
		return fmt.Errorf("could not read the installed alps version; check the update result")
	}
	if CompareVersions(latest, v) > 0 {
		return fmt.Errorf("installed alps is still %s (expected %s); check the update result", v, latest)
	}
	return nil
}
