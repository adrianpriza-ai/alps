// Package selfupdate updates the alps binary in place from the latest GitHub
// release. It downloads only over HTTPS, checks the SHA-256 of the downloaded
// binary against the release's SHA256SUMS asset, and replaces the running
// binary atomically.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/adrianpriza-ai/alps/priv"
)

const (
	releaseRepo = "adrianpriza-ai/alps"
)

var (
	apiURL = "https://api.github.com/repos/" + releaseRepo + "/releases/latest"

	// executablePath, probeCmd and lookPath are variables so tests can
	// substitute them.
	executablePath = os.Executable
	probeCmd       = func(name string, args ...string) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, name, args...).Run() == nil
	}
	lookPath   = exec.LookPath
	httpClient = &http.Client{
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

// isTermux reports whether this process is a Termux build (GOOS=android)
// running inside Termux. Other builds skip the Termux check, so environment
// variables on a normal Linux host cannot make them choose a Termux asset.
// platform.IsTermux also accepts Linux builds with Termux variables, so it
// cannot be used for this asset choice.
func isTermux() bool {
	if runtime.GOOS != "android" {
		return false
	}
	prefix := os.Getenv("PREFIX")
	if os.Getenv("TERMUX_VERSION") == "" && prefix != "/data/data/com.termux/files/usr" {
		return false
	}
	if prefix == "" {
		prefix = "/data/data/com.termux/files/usr"
	}
	info, err := os.Stat(prefix)
	return err == nil && info.IsDir()
}

// AssetName returns the release asset name for a GOOS/GOARCH pair.
func AssetName(goos, goarch string) (string, error) {
	// Termux binaries are built with GOOS=android. An Android userland
	// outside Termux has no supported install path.
	if goos == "android" && isTermux() {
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

// PackageManager returns the package manager that owns the running alps
// binary (for example "apt", "pacman", "dnf", "apk", "Homebrew", "snap",
// "flatpak") and a command to update alps with it. ok is false when no
// supported package manager owns the binary.
func PackageManager() (manager, updateCmd string, ok bool) {
	exe, err := executablePath()
	if err != nil {
		return "", "", false
	}
	return packageManager(exe)
}

func packageManager(exe string) (manager, updateCmd string, ok bool) {
	paths := []string{exe}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != exe {
		paths = append(paths, resolved)
	}
	for _, p := range paths {
		switch {
		case strings.HasPrefix(p, "/snap/") || strings.HasPrefix(p, "/var/lib/snapd/"):
			return "snap", "sudo snap refresh alps", true
		case strings.HasPrefix(p, "/var/lib/flatpak/") || strings.HasPrefix(p, "/app/"):
			return "flatpak", "flatpak update", true
		case strings.Contains(p, "/Cellar/") || strings.Contains(p, "/homebrew/"):
			return "Homebrew", "brew upgrade alps", true
		}
	}

	for _, p := range paths {
		if probeCmd("dpkg", "-S", p) {
			if isTermux() {
				return "pkg (Termux)", "pkg install alps", true
			}
			return "apt", "sudo apt update && sudo apt install --only-upgrade alps", true
		}
		if probeCmd("pacman", "-Qo", p) {
			return "pacman", "sudo pacman -Syu alps", true
		}
		if probeCmd("rpm", "-qf", p) {
			return rpmManager()
		}
		if probeCmd("apk", "info", "--who-owns", p) {
			return "apk", "sudo apk upgrade alps", true
		}
	}
	return "", "", false
}

// rpmManager names the higher-level manager in front of rpm when one is
// installed. Without one it returns an empty update command so the caller
// can tell the user to use their system package manager.
func rpmManager() (manager, updateCmd string, ok bool) {
	for _, c := range []struct{ bin, update string }{
		{"dnf", "sudo dnf upgrade alps"},
		{"zypper", "sudo zypper update alps"},
		{"yum", "sudo yum update alps"},
	} {
		if _, err := lookPath(c.bin); err == nil {
			return c.bin, c.update, true
		}
	}
	return "rpm", "", true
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
// for the current platform.
func Check(current string) (*Update, error) {
	data, err := fetchBytes(apiURL, maxAPIBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to query latest release: %w", err)
	}
	var rel Release
	if err := json.Unmarshal(data, &rel); err != nil {
		return nil, fmt.Errorf("invalid release metadata: %w", err)
	}
	if !tagRe.MatchString(rel.TagName) {
		return nil, fmt.Errorf("unexpected release tag %q", rel.TagName)
	}

	assetName, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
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

// Apply downloads the verified binary and replaces the running executable.
func (u *Update) Apply() error {
	if !u.checksumOK || u.Checksum == "" {
		return fmt.Errorf("no checksum recorded for %s", u.AssetName)
	}
	exe, err := executablePath()
	if err != nil {
		return fmt.Errorf("cannot find current executable: %w", err)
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
