package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/adrianpriza-ai/alps/config"
	"github.com/adrianpriza-ai/alps/pack"
)

func writeExecutableStub(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestClassifyPackageName(t *testing.T) {
	cases := map[string]packageKind{
		"foo.deb":                   kindDeb,
		"foo.rpm":                   kindRPM,
		"foo.pkg.tar.zst":           kindArch,
		"foo.pkg.tar.xz":            kindArch,
		"foo.pkg.tar.gz":            kindArch,
		"foo.pkg":                   kindMacPKG,
		"foo.dmg":                   kindMacDMG,
		"MyApp.app":                 kindMacApp,
		"foo.txt":                   kindUnknown,
		"package-without-extension": kindUnknown,
	}
	for name, want := range cases {
		if got := classifyPackageName(name); got != want {
			t.Errorf("classifyPackageName(%q) = %v, want %v", name, got, want)
		}
	}
	wantAPK := kindAlpineAPK
	if isAndroidRuntime() {
		wantAPK = kindAndroidAPK
	}
	if got := classifyPackageName("app.apk"); got != wantAPK {
		t.Errorf("classifyPackageName(app.apk) = %v, want %v", got, wantAPK)
	}
	if got := classifyPackagePath("/tmp/MyApp.app"); got != kindMacApp {
		t.Errorf("classifyPackagePath(.app) = %v, want kindMacApp", got)
	}
}

func TestPackageNameFromURL(t *testing.T) {
	cases := []struct {
		url     string
		want    string
		wantErr bool
	}{
		{"https://example.com/download/app.deb?token=1", "app.deb", false},
		{"https://example.com/app%20one.rpm", "app one.rpm", false},
		{"HTTPS://example.com/app.deb", "app.deb", false},
		{"http://example.com/app.deb", "", true},
		{"https://example.com/", "", true},
		{"https://example.com/%2e%2e", "", true},
		{"ftp://example.com/app.deb", "", true},
		{"not a url", "", true},
	}
	for _, tc := range cases {
		got, err := packageNameFromURL(tc.url)
		if (err != nil) != tc.wantErr {
			t.Errorf("packageNameFromURL(%q) error = %v, wantErr %v", tc.url, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("packageNameFromURL(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

func TestInstallFromURLRejectsPlainHTTP(t *testing.T) {
	out := captureStdout(t, func() {
		if installFromURL("http://example.com/app.deb", pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installFromURL accepted a plain HTTP URL")
		}
	})
	if !strings.Contains(out, "plain HTTP URL is not allowed") {
		t.Errorf("output = %q, want plain HTTP rejection", out)
	}
	if strings.Contains(out, "DRY-RUN") {
		t.Errorf("output = %q, must not reach dry-run for plain HTTP", out)
	}
}

func TestInstallFromURLHTTPSDoesNotWarnHTTP(t *testing.T) {
	out := captureStdout(t, func() {
		if !installFromURL("https://example.com/app.rpm", pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installFromURL dry-run returned false")
		}
	})
	if strings.Contains(strings.ToLower(out), "http is not encrypted") {
		t.Errorf("output = %q, HTTPS must not print the HTTP warning", out)
	}
	if !strings.Contains(out, "DRY-RUN: would download https://example.com/app.rpm and install .rpm package") {
		t.Errorf("output = %q, want dry-run URL message", out)
	}
}

func TestInstallFromURLUnsupportedType(t *testing.T) {
	out := captureStdout(t, func() {
		if installFromURL("https://example.com/app.txt", pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installFromURL returned true for unsupported file type")
		}
	})
	if !strings.Contains(out, "unsupported package file type: app.txt") {
		t.Errorf("output = %q, want unsupported type error", out)
	}
}

func TestDownloadPackageRejectsUntrustedCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("package"))
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "app.deb")
	err := downloadPackageFile(srv.URL+"/app.deb", dest)
	if err == nil {
		t.Fatal("downloadPackageFile accepted an untrusted test certificate")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "certificate") {
		t.Errorf("error = %v, want a certificate check error", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "browser") {
		t.Errorf("error = %v, must not claim browser-identical checks", err)
	}
}

func TestDownloadPackageTrustedClientSucceeds(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("package-bytes"))
	}))
	defer srv.Close()

	oldClient := packageHTTPClient
	packageHTTPClient = srv.Client()
	defer func() { packageHTTPClient = oldClient }()

	dest := filepath.Join(t.TempDir(), "app.deb")
	if err := downloadPackageFile(srv.URL+"/app.deb", dest); err != nil {
		t.Fatalf("downloadPackageFile returned error: %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "package-bytes" {
		t.Errorf("downloaded data = %q, want package-bytes", data)
	}
}

func TestDownloadPackageRejectsPlainHTTPURL(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "app.deb")
	err := downloadPackageFile("http://example.com/app.deb", dest)
	if err == nil {
		t.Fatal("downloadPackageFile accepted a plain HTTP URL")
	}
	if !strings.Contains(err.Error(), "non-HTTPS") {
		t.Errorf("error = %v, want non-HTTPS rejection", err)
	}
}

func TestDownloadPackageHTTPSizeCap(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.FormatInt(maxPackageDownloadBytes+1, 10))
	}))
	defer srv.Close()

	oldClient := packageHTTPClient
	packageHTTPClient = srv.Client()
	defer func() { packageHTTPClient = oldClient }()

	dest := filepath.Join(t.TempDir(), "big.deb")
	err := downloadPackageFile(srv.URL+"/big.deb", dest)
	if err == nil {
		t.Fatal("downloadPackageFile accepted an oversized response")
	}
	if !strings.Contains(err.Error(), "too large") {
		t.Errorf("error = %v, want too large", err)
	}
}

func TestHandleFileInstallArgsRejectsUnsupportedScheme(t *testing.T) {
	out := captureStdout(t, func() {
		remaining, handled, ok := handleFileInstallArgs(
			[]string{"ftp://example.com/app.deb", "curl"}, config.Load())
		if ok || !handled || remaining != nil {
			t.Fatalf("handleFileInstallArgs ok=%v handled=%v remaining=%v, want false,true,nil", ok, handled, remaining)
		}
	})
	if !strings.Contains(out, "unsupported URL scheme") {
		t.Errorf("output = %q, want unsupported URL scheme error", out)
	}
}

func TestHandleFileInstallArgsSeparatesURLAndPackageName(t *testing.T) {
	out := captureStdout(t, func() {
		remaining, handled, ok := handleFileInstallArgs(
			[]string{"https://example.com/app.deb", "curl", "-n"}, config.Load())
		if !ok || !handled {
			t.Fatalf("handleFileInstallArgs ok=%v handled=%v, want true,true", ok, handled)
		}
		gotOperands, flags := splitFlagsAll(remaining)
		if len(gotOperands) != 1 || gotOperands[0] != "curl" {
			t.Errorf("remaining operands = %v, want [curl]", gotOperands)
		}
		if !flags.DryRun {
			t.Error("dry-run flag was lost from remaining args")
		}
	})
	if strings.Contains(out, "not allowed") {
		t.Errorf("output = %q, HTTPS must not print a plain HTTP error", out)
	}
}

func TestAndroidAPKInstallDryRun(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "android" {
		t.Skip("Termux-style Android detection only applies on Linux/Android")
	}
	prefix := t.TempDir()
	t.Setenv("TERMUX_VERSION", "0.119.0")
	t.Setenv("PREFIX", prefix)

	stubDir := t.TempDir()
	writeExecutableStub(t, stubDir, "termux-open")
	t.Setenv("PATH", stubDir)

	apkFile := filepath.Join(t.TempDir(), "app.apk")
	if err := os.WriteFile(apkFile, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := classifyPackagePath(apkFile); got != kindAndroidAPK {
		t.Fatalf("classifyPackagePath(app.apk on Android) = %v, want kindAndroidAPK", got)
	}

	out := captureStdout(t, func() {
		if !installLocalPackage(apkFile, kindAndroidAPK, pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installLocalPackage Android APK dry-run returned false")
		}
	})
	want := "DRY-RUN: termux-open --content-type application/vnd.android.package-archive " + apkFile
	if !strings.Contains(out, want) {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestAlpineAPKInstallDryRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}
	t.Setenv("TERMUX_VERSION", "")
	t.Setenv("PREFIX", "")

	stubDir := t.TempDir()
	writeExecutableStub(t, stubDir, "apk")
	t.Setenv("PATH", stubDir)

	apkFile := filepath.Join(t.TempDir(), "pkg.apk")
	if err := os.WriteFile(apkFile, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := classifyPackagePath(apkFile); got != kindAlpineAPK {
		t.Fatalf("classifyPackagePath(pkg.apk on Linux) = %v, want kindAlpineAPK", got)
	}

	out := captureStdout(t, func() {
		if !installLocalPackage(apkFile, kindAlpineAPK, pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installLocalPackage Alpine APK dry-run returned false")
		}
	})
	want := "DRY-RUN: [priv] apk add --allow-untrusted -- " + apkFile
	if !strings.Contains(out, want) {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestDebPackageDryRunUsesApt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}
	if runtime.GOOS == "darwin" {
		t.Skip("macOS has no apt in this test")
	}
	t.Setenv("TERMUX_VERSION", "")
	t.Setenv("PREFIX", "")

	stubDir := t.TempDir()
	writeExecutableStub(t, stubDir, "apt")
	t.Setenv("PATH", stubDir)

	debFile := filepath.Join(t.TempDir(), "app.deb")
	if err := os.WriteFile(debFile, []byte("deb"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if !installLocalPackage(debFile, kindDeb, pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installLocalPackage .deb dry-run returned false")
		}
	})
	want := "DRY-RUN: [priv] apt install -- " + debFile
	if !strings.Contains(out, want) {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestRPMInstallDryRunUsesDNF(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test helper uses a Unix executable")
	}
	t.Setenv("TERMUX_VERSION", "")
	t.Setenv("PREFIX", "")

	stubDir := t.TempDir()
	writeExecutableStub(t, stubDir, "dnf")
	t.Setenv("PATH", stubDir)

	rpmFile := filepath.Join(t.TempDir(), "app.rpm")
	if err := os.WriteFile(rpmFile, []byte("rpm"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if !installLocalPackage(rpmFile, kindRPM, pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installLocalPackage .rpm dry-run returned false")
		}
	})
	want := "DRY-RUN: [priv] dnf install -- " + rpmFile
	if !strings.Contains(out, want) {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestMacPackageRequiresMacOS(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("test covers the non-macOS rejection path")
	}
	pkgFile := filepath.Join(t.TempDir(), "App.pkg")
	if err := os.WriteFile(pkgFile, []byte("pkg"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if installLocalPackage(pkgFile, kindMacPKG, pack.Flags{DryRun: true}, config.Load()) {
			t.Error("installLocalPackage .pkg on non-macOS returned true")
		}
	})
	if !strings.Contains(out, "can only be installed on macOS") {
		t.Errorf("output = %q, want macOS-only error", out)
	}
}

func TestIsFilePathRecognizesMacPackages(t *testing.T) {
	for _, name := range []string{"App.pkg", "App.dmg", "App.app"} {
		if !isFilePath(name) {
			t.Errorf("isFilePath(%q) = false, want true", name)
		}
	}
	if isFilePath("https://example.com/App.dmg") {
		t.Error("isFilePath(URL) = true, want false")
	}
}
