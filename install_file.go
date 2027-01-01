package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/adrianpriza-ai/alps/config"
	"github.com/adrianpriza-ai/alps/pack"
	"github.com/adrianpriza-ai/alps/platform"
	"github.com/adrianpriza-ai/alps/priv"
	"github.com/adrianpriza-ai/alps/ui"
)

// packageKind is a local package file format.
type packageKind int

const (
	kindUnknown packageKind = iota
	kindDeb
	kindRPM
	kindArch
	kindAlpineAPK
	kindAndroidAPK
	kindMacApp
	kindMacPKG
	kindMacDMG
)

func (k packageKind) String() string {
	switch k {
	case kindDeb:
		return ".deb package"
	case kindRPM:
		return ".rpm package"
	case kindArch:
		return "Arch package"
	case kindAlpineAPK:
		return "Alpine .apk package"
	case kindAndroidAPK:
		return "Android .apk package"
	case kindMacApp:
		return "macOS .app bundle"
	case kindMacPKG:
		return "macOS .pkg installer"
	case kindMacDMG:
		return "macOS .dmg disk image"
	default:
		return "package file"
	}
}

func isAndroidRuntime() bool {
	return runtime.GOOS == "android" || platform.IsTermux()
}

// classifyPackageName returns the package format from a file name.
func classifyPackageName(name string) packageKind {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".deb"):
		return kindDeb
	case strings.HasSuffix(lower, ".rpm"):
		return kindRPM
	case strings.HasSuffix(lower, ".pkg.tar.zst"),
		strings.HasSuffix(lower, ".pkg.tar.xz"),
		strings.HasSuffix(lower, ".pkg.tar.gz"),
		strings.HasSuffix(lower, ".pkg.tar.bz2"):
		return kindArch
	case strings.HasSuffix(lower, ".apk"):
		if isAndroidRuntime() {
			return kindAndroidAPK
		}
		return kindAlpineAPK
	case strings.HasSuffix(lower, ".app"):
		return kindMacApp
	case strings.HasSuffix(lower, ".pkg"):
		return kindMacPKG
	case strings.HasSuffix(lower, ".dmg"):
		return kindMacDMG
	default:
		return kindUnknown
	}
}

func classifyPackagePath(p string) packageKind {
	if strings.HasSuffix(strings.ToLower(p), ".app") {
		return kindMacApp
	}
	return classifyPackageName(filepath.Base(p))
}

// packageNameFromURL returns a safe base file name from a URL path.
func packageNameFromURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "http" {
		return "", fmt.Errorf("plain HTTP URL is not allowed because the file is not encrypted and can be changed in transit; use HTTPS: %s", rawURL)
	}
	if scheme != "https" {
		return "", fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("missing host in URL %q", rawURL)
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" || name == "" {
		return "", fmt.Errorf("cannot get a package file name from URL %q", rawURL)
	}
	if decoded, err := url.PathUnescape(name); err == nil {
		name = decoded
	}
	if name == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("unsafe package file name %q from URL", name)
	}
	return name, nil
}

const maxPackageDownloadBytes int64 = 1 << 30

// packageHTTPClient downloads user-supplied package URLs. TLS verification
// checks the server certificate against the system CA store; insecure
// skip-verify is never set.
var packageHTTPClient = newSecureDownloadClient()

func newSecureDownloadClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if pool, err := x509.SystemCertPool(); err == nil && pool != nil {
		tlsConfig.RootCAs = pool
	}
	transport.TLSClientConfig = tlsConfig

	return &http.Client{
		Timeout:   15 * time.Minute,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "https" {
				return fmt.Errorf("refusing redirect to %s", req.URL.Scheme)
			}
			return nil
		},
	}
}

// friendlyDownloadError adds a short TLS message when certificate
// verification fails.
func friendlyDownloadError(err error) error {
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &unknown) || errors.As(err, &hostname) ||
		errors.As(err, &invalid) || errors.As(err, &certErr) {
		return fmt.Errorf("TLS certificate check failed: %w", err)
	}
	return err
}

func downloadPackageFile(rawURL, dest string) error {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("refusing non-HTTPS download %q", rawURL)
	}
	resp, err := packageHTTPClient.Get(rawURL)
	if err != nil {
		return friendlyDownloadError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	if resp.ContentLength > maxPackageDownloadBytes {
		return fmt.Errorf("file from %s is too large (%d bytes, limit %d)", rawURL, resp.ContentLength, maxPackageDownloadBytes)
	}

	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxPackageDownloadBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(dest)
		return copyErr
	}
	if closeErr != nil {
		os.Remove(dest)
		return closeErr
	}
	if n > maxPackageDownloadBytes {
		os.Remove(dest)
		return fmt.Errorf("file from %s exceeds %d bytes", rawURL, maxPackageDownloadBytes)
	}
	return nil
}

// handleFileInstallArgs processes URL and local package file operands before
// the normal backend path. It returns the args still needed for package names.
func handleFileInstallArgs(args []string, cfg *config.Config) (remaining []string, handled bool, ok bool) {
	operands, flags := splitFlagsAll(args)
	counts := map[string]int{}
	var ordered []string
	for _, op := range operands {
		if !isSpecialInstallOperand(op) {
			continue
		}
		counts[op]++
		ordered = append(ordered, op)
	}
	if len(ordered) == 0 {
		return args, false, true
	}

	for _, op := range ordered {
		if !installOperand(op, flags, cfg) {
			return nil, true, false
		}
	}

	remaining = make([]string, 0, len(args))
	for _, a := range args {
		if counts[a] > 0 {
			counts[a]--
			continue
		}
		remaining = append(remaining, a)
	}
	return remaining, true, true
}

func isSpecialInstallOperand(op string) bool {
	if strings.Contains(op, "://") {
		return true
	}
	if _, ok := localPKGBUILDDir(op); ok {
		return false
	}
	if _, ok := localAPKBUILDDir(op); ok {
		return false
	}
	return isFilePath(op)
}

func installOperand(op string, f pack.Flags, cfg *config.Config) bool {
	if strings.Contains(op, "://") {
		return installFromURL(op, f, cfg)
	}
	kind := classifyPackagePath(op)
	if kind == kindUnknown {
		ui.Msgf(cfg, ui.LevelError, "unsupported package file type: %s", op)
		return false
	}
	return installLocalPackage(op, kind, f, cfg)
}

func installFromURL(rawURL string, f pack.Flags, cfg *config.Config) bool {
	if len(rawURL) >= 8 && strings.EqualFold(rawURL[:8], "https://") {
		rawURL = "https://" + rawURL[8:]
	} else if len(rawURL) >= 7 && strings.EqualFold(rawURL[:7], "http://") {
		rawURL = "http://" + rawURL[7:]
	}
	name, err := packageNameFromURL(rawURL)
	if err != nil {
		ui.Msgf(cfg, ui.LevelError, "%v", err)
		return false
	}
	kind := classifyPackageName(name)
	if kind == kindUnknown {
		ui.Msgf(cfg, ui.LevelError, "unsupported package file type: %s", name)
		return false
	}
	if f.DryRun {
		ui.Msgf(cfg, ui.LevelWarn, "DRY-RUN: would download %s and install %s", rawURL, kind)
		return true
	}

	tmpDir, err := os.MkdirTemp("", "alps-pkg-*")
	if err != nil {
		ui.Msgf(cfg, ui.LevelError, "%v", err)
		return false
	}
	defer os.RemoveAll(tmpDir)

	dest := filepath.Join(tmpDir, name)
	ui.Msgf(cfg, ui.LevelInfo, "Downloading %s", rawURL)
	if err := downloadPackageFile(rawURL, dest); err != nil {
		ui.Msgf(cfg, ui.LevelError, "download failed: %v", err)
		return false
	}
	ui.Msgf(cfg, ui.LevelInfo, "Downloaded %s", name)
	return installLocalPackage(dest, kind, f, cfg)
}

func installLocalPackage(p string, kind packageKind, f pack.Flags, cfg *config.Config) bool {
	info, err := os.Stat(p)
	if err != nil {
		ui.Msgf(cfg, ui.LevelError, "package file not found: %s", p)
		return false
	}
	if kind == kindMacApp {
		if !info.IsDir() {
			ui.Msgf(cfg, ui.LevelError, "not an app bundle: %s", p)
			return false
		}
	} else if info.IsDir() {
		ui.Msgf(cfg, ui.LevelError, "not a package file: %s", p)
		return false
	}

	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}

	switch kind {
	case kindDeb:
		return installDebPackage(p, f, cfg)
	case kindRPM:
		return installRPMPackage(p, f, cfg)
	case kindArch:
		return installArchPackage(p, f, cfg)
	case kindAlpineAPK:
		return installAlpineAPK(p, f, cfg)
	case kindAndroidAPK:
		return installAndroidAPK(p, f, cfg)
	case kindMacApp, kindMacPKG, kindMacDMG:
		return installMacPackage(kind, p, f, cfg)
	default:
		ui.Msgf(cfg, ui.LevelError, "unsupported package file type: %s", p)
		return false
	}
}

func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func installDebPackage(p string, f pack.Flags, cfg *config.Config) bool {
	if hasCommand("apt") || hasCommand("apt-get") {
		realApt := pack.DetectRealApt()
		return runBackendCommand([]string{realApt, "install"}, []string{normalizeLocalFile(p)}, cfg, realApt, "install", f, nil)
	}
	if hasCommand("dpkg") {
		return runLocalCommand("install", []string{"dpkg", "-i", p}, true, f, cfg)
	}
	ui.Msg(cfg, ui.LevelError, "Cannot install .deb: apt and dpkg were not found")
	return false
}

func installRPMPackage(p string, f pack.Flags, cfg *config.Config) bool {
	for _, mgr := range []string{"dnf", "zypper"} {
		if hasCommand(mgr) {
			return runBackendCommand([]string{mgr, "install"}, []string{normalizeLocalFile(p)}, cfg, mgr, "install", f, nil)
		}
	}
	if hasCommand("yum") {
		args := []string{"yum", "install"}
		if f.NoConfirm {
			args = append(args, "-y")
		}
		args = append(args, "--", normalizeLocalFile(p))
		return runLocalCommand("install", args, true, f, cfg)
	}
	if hasCommand("rpm") {
		return runLocalCommand("install", []string{"rpm", "-U", p}, true, f, cfg)
	}
	ui.Msg(cfg, ui.LevelError, "Cannot install .rpm: dnf, zypper, yum and rpm were not found")
	return false
}

func installArchPackage(p string, f pack.Flags, cfg *config.Config) bool {
	if !hasCommand("pacman") {
		ui.Msg(cfg, ui.LevelError, "Cannot install Arch package: pacman was not found")
		return false
	}
	return pacmanInstallFilePkgs([]string{p}, f.DryRun, f.NoConfirm, f.Force, cfg)
}

func installAlpineAPK(p string, f pack.Flags, cfg *config.Config) bool {
	if !hasCommand("apk") {
		ui.Msg(cfg, ui.LevelError, "Cannot install Alpine .apk: apk was not found")
		return false
	}
	return runBackendCommand([]string{"apk", "add"}, []string{normalizeLocalFile(p)}, cfg, "apk", "install", f, []string{"--allow-untrusted"})
}

func installAndroidAPK(p string, f pack.Flags, cfg *config.Config) bool {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if hasCommand("termux-open") {
		return runLocalCommand("install", []string{"termux-open", "--content-type", "application/vnd.android.package-archive", abs}, false, f, cfg)
	}
	if hasCommand("adb") {
		return runLocalCommand("install", []string{"adb", "install", "-r", abs}, false, f, cfg)
	}
	if pm := androidPMCommand(); pm != "" {
		return runLocalCommand("install", []string{pm, "install", "-r", abs}, false, f, cfg)
	}
	ui.Msg(cfg, ui.LevelError, "No Android APK installer found (need termux-open, adb, or pm)")
	return false
}

func androidPMCommand() string {
	if p, err := exec.LookPath("pm"); err == nil {
		return p
	}
	for _, p := range []string{"/system/bin/pm", "/system/xbin/pm"} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func installMacPackage(kind packageKind, p string, f pack.Flags, cfg *config.Config) bool {
	if !platform.IsMacOS() {
		ui.Msgf(cfg, ui.LevelError, "%s can only be installed on macOS", kind)
		return false
	}
	switch kind {
	case kindMacPKG:
		return runLocalCommand("install", []string{"installer", "-pkg", p, "-target", "/"}, true, f, cfg)
	case kindMacApp:
		return installMacAppBundle(p, f, cfg)
	case kindMacDMG:
		return installMacDMG(p, f, cfg)
	}
	return false
}

func installMacAppBundle(appPath string, f pack.Flags, cfg *config.Config) bool {
	dst := filepath.Join("/Applications", filepath.Base(appPath))
	if filepath.Clean(appPath) == filepath.Clean(dst) {
		ui.Msgf(cfg, ui.LevelError, "%s is already in /Applications", filepath.Base(appPath))
		return false
	}
	if _, err := os.Stat(dst); err == nil {
		if !f.Force {
			ui.Msgf(cfg, ui.LevelError, "%s already exists (use -f to replace it)", dst)
			return false
		}
		// Remove the old bundle first: ditto merges into an existing directory
		// and cp -R would copy the new bundle inside it.
		if !runLocalCommand("remove", []string{"rm", "-rf", dst}, true, f, cfg) {
			return false
		}
	}
	args := []string{"ditto", appPath, dst}
	if !hasCommand("ditto") {
		if !hasCommand("cp") {
			ui.Msg(cfg, ui.LevelError, "Cannot install .app: ditto and cp were not found")
			return false
		}
		args = []string{"cp", "-R", appPath, dst}
	}
	return runLocalCommand("install", args, true, f, cfg)
}

func installMacDMG(dmgPath string, f pack.Flags, cfg *config.Config) bool {
	if f.DryRun {
		fmt.Printf("DRY-RUN: hdiutil attach -nobrowse -readonly -mountpoint <temp> %s\n", dmgPath)
		fmt.Println("DRY-RUN: would install the .app or .pkg inside the disk image")
		return true
	}
	if !hasCommand("hdiutil") {
		ui.Msg(cfg, ui.LevelError, "Cannot install .dmg: hdiutil was not found")
		return false
	}
	mountDir, err := os.MkdirTemp("", "alps-dmg-*")
	if err != nil {
		ui.Msgf(cfg, ui.LevelError, "%v", err)
		return false
	}
	defer os.RemoveAll(mountDir)

	attach := exec.Command("hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mountDir, dmgPath) // #nosec G204
	attach.Stdout = os.Stdout
	attach.Stderr = os.Stderr
	if err := attach.Run(); err != nil {
		ui.Msgf(cfg, ui.LevelError, "hdiutil attach failed: %v", err)
		return false
	}
	defer func() {
		_ = exec.Command("hdiutil", "detach", mountDir, "-quiet").Run()
	}()

	var payload string
	var payloadKind packageKind
	_ = filepath.WalkDir(mountDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || payload != "" {
			return nil
		}
		lower := strings.ToLower(d.Name())
		if d.IsDir() && strings.HasSuffix(lower, ".app") {
			payload, payloadKind = p, kindMacApp
			return filepath.SkipAll
		}
		if !d.IsDir() && strings.HasSuffix(lower, ".pkg") {
			payload, payloadKind = p, kindMacPKG
			return filepath.SkipAll
		}
		return nil
	})
	if payload == "" {
		ui.Msg(cfg, ui.LevelError, "No .app or .pkg found inside the disk image")
		return false
	}
	if payloadKind == kindMacApp {
		return installMacAppBundle(payload, f, cfg)
	}
	return runLocalCommand("install", []string{"installer", "-pkg", payload, "-target", "/"}, true, f, cfg)
}

// runLocalCommand runs a local installer command with optional privilege
// escalation. Dry-run prints the command instead of running it.
func runLocalCommand(verb string, args []string, useSudo bool, f pack.Flags, cfg *config.Config) bool {
	if len(args) == 0 {
		return false
	}
	if useSudo && platform.IsTermux() {
		useSudo = false
	}
	display := ui.SanitizeRemote(strings.Join(args, " "))
	if f.DryRun {
		prefix := ""
		if useSudo {
			prefix = "[priv] "
		}
		fmt.Printf("DRY-RUN: %s%s\n", prefix, display)
		return true
	}
	ui.Msgf(cfg, ui.LevelInfo, "%s %s(%s)%s", verb, cfg.Style.ColorDim, display, cfg.Style.ColorReset)
	fmt.Println()

	var cmd *exec.Cmd
	var err error
	if useSudo {
		if err := ensureSudo(); err != nil {
			ui.Msgf(cfg, ui.LevelError, "privilege escalation failed: %v", err)
			return false
		}
		cmd, err = priv.Command(args...)
		if err != nil {
			ui.Msgf(cfg, ui.LevelError, "%v", err)
			return false
		}
	} else {
		cmd = exec.Command(args[0], args[1:]...)
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		ui.Msgf(cfg, ui.LevelError, "%s failed: %v", args[0], err)
		return false
	}
	ui.Msg(cfg, ui.LevelOK, "Done.")
	return true
}
