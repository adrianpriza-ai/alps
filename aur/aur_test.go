package aur

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/adrianpriza-ai/alps/config"
)

// testServerTransport routes requests through the given test server URL,
// preserving the original path and query but replacing scheme and host.
type testServerTransport struct {
	target *url.URL
}

func (t *testServerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req.URL.Scheme = t.target.Scheme
	req.URL.Host = t.target.Host
	return http.DefaultTransport.RoundTrip(req)
}

// --- validatePkgName / validatePkgNames ---

func TestValidatePkgNameValid(t *testing.T) {
	valid := []string{
		"bash", "foo-bar", "my_pkg", "test@1.0", "python@3", "a.b-c+d_e", "UPPERCASE",
	}
	for _, name := range valid {
		if err := validatePkgName(name); err != nil {
			t.Errorf("validatePkgName(%q) returned error: %v", name, err)
		}
	}
}

func TestValidatePkgNameInvalid(t *testing.T) {
	invalid := []string{
		"",                       // empty
		"foo bar",                // space
		"foo/bar",                // slash
		"foo;bar",                // semicolon
		"$(rm -rf)",              // shell injection
		"pkg\nname",              // newline
		"..foo",                  // traversal sequence
		"a..b",                   // traversal sequence
		".hidden",                // leading dot
		strings.Repeat("a", 256), // over-long
	}
	for _, name := range invalid {
		if err := validatePkgName(name); err == nil {
			t.Errorf("validatePkgName(%q) expected error, got nil", name)
		}
	}
}

func TestValidatePkgNames(t *testing.T) {
	if err := validatePkgNames([]string{"bash", "coreutils"}); err != nil {
		t.Errorf("validatePkgNames([bash coreutils]) = %v", err)
	}
	if err := validatePkgNames([]string{"bash", "bad name"}); err == nil {
		t.Error("validatePkgNames expected error for invalid name")
	}
}

// --- stripVerConstraint ---

func TestStripVerConstraint(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"bash", "bash"},
		{"bash>=4.0", "bash"},
		{"git<=2.40", "git"},
		{"openssh!=", "openssh"},
		{"pkg>1.0", "pkg"},
		{"dep<2.0", "dep"},
		{"x=y", "x"},
	}
	for _, tc := range tests {
		got := stripVerConstraint(tc.in)
		if got != tc.want {
			t.Errorf("stripVerConstraint(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// --- dedup ---

func TestDedup(t *testing.T) {
	in := []string{"b", "a", "b", "c", "a", "d"}
	got := dedup(in)
	want := []string{"b", "a", "c", "d"}
	if len(got) != len(want) {
		t.Fatalf("dedup(%v) = %v, want %v", in, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("dedup[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// --- Search / Info with fake server ---

func TestSearchWithFakeServer(t *testing.T) {
	response := rpcResponse{
		Results: []Package{
			{Name: "bash", Version: "5.2.26", Description: "GNU Bourne Again Shell"},
			{Name: "bash-doc", Version: "5.2.26", Description: "Bash documentation"},
		},
	}
	body, _ := json.Marshal(response)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(body)
	}))
	defer srv.Close()

	origClient := aurHTTPClient
	testURL, _ := url.Parse(srv.URL)
	aurHTTPClient = &http.Client{Transport: &testServerTransport{target: testURL}}
	defer func() { aurHTTPClient = origClient }()

	results, err := Search("bash")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Name != "bash" {
		t.Errorf("first result = %q, want bash (sorted by votes desc)", results[0].Name)
	}
}

func TestSearchQueryTooLong(t *testing.T) {
	long := strings.Repeat("a", 201)
	_, err := Search(long)
	if err == nil {
		t.Error("Search(expected error for long query) = nil")
	}
	if !strings.Contains(err.Error(), "too long") {
		t.Errorf("expected 'too long' error, got: %v", err)
	}
}

func TestInfoWithFakeServer(t *testing.T) {
	response := rpcResponse{
		Results: []Package{
			{Name: "curl", Version: "8.5.0", Description: "URL transfer client"},
		},
	}
	body, _ := json.Marshal(response)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(body)
	}))
	defer srv.Close()

	origClient := aurHTTPClient
	testURL, _ := url.Parse(srv.URL)
	aurHTTPClient = &http.Client{Transport: &testServerTransport{target: testURL}}
	defer func() { aurHTTPClient = origClient }()

	pkg, err := Info("curl")
	if err != nil {
		t.Fatalf("Info failed: %v", err)
	}
	if pkg.Name != "curl" {
		t.Errorf("Info().Name = %q, want curl", pkg.Name)
	}
	if pkg.Version != "8.5.0" {
		t.Errorf("Info().Version = %q, want 8.5.0", pkg.Version)
	}
}

func TestInfoNotFound(t *testing.T) {
	response := rpcResponse{Results: []Package{}}
	body, _ := json.Marshal(response)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(body)
	}))
	defer srv.Close()

	origClient := aurHTTPClient
	testURL, _ := url.Parse(srv.URL)
	aurHTTPClient = &http.Client{Transport: &testServerTransport{target: testURL}}
	defer func() { aurHTTPClient = origClient }()

	_, err := Info("nonexistent-package-xyz")
	if err == nil {
		t.Fatal("expected error for nonexistent package, got nil")
	}
	if !strings.Contains(err.Error(), ErrPkgNotFound.Error()) {
		t.Errorf("expected %q error, got: %v", ErrPkgNotFound, err)
	}
}

func TestInfoBatchWithFakeServer(t *testing.T) {
	packages := map[string]rpcResponse{
		"git":  {Results: []Package{{Name: "git", Version: "2.44.0"}}},
		"curl": {Results: []Package{{Name: "curl", Version: "8.5.0"}}},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// URL path ends with the package name: /rpc/v5/info/{name}
		parts := strings.Split(r.URL.Path, "/")
		name := parts[len(parts)-1]
		resp, ok := packages[name]
		if !ok {
			resp = rpcResponse{Results: []Package{}}
		}
		body, _ := json.Marshal(resp)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(body)
	}))
	defer srv.Close()

	origClient := aurHTTPClient
	testURL, _ := url.Parse(srv.URL)
	aurHTTPClient = &http.Client{Transport: &testServerTransport{target: testURL}}
	defer func() { aurHTTPClient = origClient }()

	results, err := InfoBatch([]string{"git", "curl"})
	if err != nil {
		t.Fatalf("InfoBatch failed: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results["git"] == nil || results["git"].Version != "2.44.0" {
		t.Errorf("results[git] incorrect: %+v", results["git"])
	}
	if results["curl"] == nil || results["curl"].Version != "8.5.0" {
		t.Errorf("results[curl] incorrect: %+v", results["curl"])
	}
}

// --- Exists ---

// TestExistsWithFakeServer covers Exists against the fake RPC server, both
// for a package that resolves and one that comes back empty.
func TestExistsWithFakeServer(t *testing.T) {
	handlerFor := func(body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write(body)
		}
	}

	foundBody, _ := json.Marshal(rpcResponse{Results: []Package{{Name: "curl", Version: "8.5.0"}}})
	emptyBody, _ := json.Marshal(rpcResponse{Results: []Package{}})

	t.Run("package exists", func(t *testing.T) {
		srv := httptest.NewServer(handlerFor(foundBody))
		defer srv.Close()
		origClient := aurHTTPClient
		testURL, _ := url.Parse(srv.URL)
		aurHTTPClient = &http.Client{Transport: &testServerTransport{target: testURL}}
		defer func() { aurHTTPClient = origClient }()

		if !Exists("curl") {
			t.Error("Exists(curl) = false, want true")
		}
	})

	t.Run("package not found", func(t *testing.T) {
		srv := httptest.NewServer(handlerFor(emptyBody))
		defer srv.Close()
		origClient := aurHTTPClient
		testURL, _ := url.Parse(srv.URL)
		aurHTTPClient = &http.Client{Transport: &testServerTransport{target: testURL}}
		defer func() { aurHTTPClient = origClient }()

		if Exists("nonexistent-package-xyz") {
			t.Error("Exists(nonexistent) = true, want false")
		}
	})
}

// --- aurHTTPClient redirect policy ---

// TestAURHTTPClientRedirectPolicy verifies the shared AUR client's
// CheckRedirect: every hop is re-validated (HTTPS-only, nonempty hostname,
// 10-hop cap), so a compromised endpoint cannot bounce an RPC lookup to a
// plaintext or unvalidated URL. The initial request is issued directly with
// aurHTTPClient.Do (not fetchRPC) to avoid the RPC retry/backoff loop.
func TestAURHTTPClientRedirectPolicy(t *testing.T) {
	t.Run("redirect to plain http is refused", func(t *testing.T) {
		var plainSrv *httptest.Server
		redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", plainSrv.URL)
			w.WriteHeader(http.StatusFound)
		}))
		defer redirectSrv.Close()
		plainSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("plain-http redirect target must never be contacted")
		}))
		defer plainSrv.Close()

		req, err := http.NewRequest(http.MethodGet, redirectSrv.URL, nil)
		if err != nil {
			t.Fatalf("request build failed: %v", err)
		}
		resp, err := aurHTTPClient.Do(req)
		if err == nil {
			resp.Body.Close()
			t.Fatal("expected the plain-http redirect to be refused, got nil error")
		}
		if !strings.Contains(err.Error(), "AUR redirect requires HTTPS") {
			t.Errorf("expected HTTPS-only redirect error, got: %v", err)
		}
	})

	t.Run("redirect chain stops after 10 hops", func(t *testing.T) {
		var loopSrv *httptest.Server
		loopSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", loopSrv.URL+"/loop")
			w.WriteHeader(http.StatusFound)
		}))
		defer loopSrv.Close()

		// Route aurHTTPClient through a transport that trusts the test TLS
		// server, keeping the production client (and its CheckRedirect)
		// in place; restore the transport afterwards.
		origClient := aurHTTPClient
		origTransport := aurHTTPClient.Transport
		aurHTTPClient.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test-only server
		}
		defer func() {
			aurHTTPClient = origClient
			aurHTTPClient.Transport = origTransport
		}()

		req, err := http.NewRequest(http.MethodGet, loopSrv.URL+"/loop", nil)
		if err != nil {
			t.Fatalf("request build failed: %v", err)
		}
		resp, err := aurHTTPClient.Do(req)
		if err == nil {
			resp.Body.Close()
			t.Fatal("expected the redirect loop to hit the hop cap, got nil error")
		}
		if !strings.Contains(err.Error(), "stopped after 10 redirects") {
			t.Errorf("expected 10-redirect cap error, got: %v", err)
		}
	})
}

// --- fetchRPC response size cap ---

func TestFetchRPCLimitedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(strings.Repeat("x", maxRPCBody+1)))
	}))
	defer srv.Close()

	origClient := aurHTTPClient
	testURL, _ := url.Parse(srv.URL)
	aurHTTPClient = &http.Client{Transport: &testServerTransport{target: testURL}}
	defer func() { aurHTTPClient = origClient }()

	_, err := fetchRPC(context.Background(), "https://aur.archlinux.org/rpc/v5/info/foo")
	if err == nil {
		t.Fatal("expected error for oversized AUR response, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("expected size-limit error, got: %v", err)
	}
}

// --- announceCommand ---

func TestAnnounceCommandSanitizesTerminalControls(t *testing.T) {
	cfg := config.LoadCached()
	origStyle := cfg.Style
	t.Cleanup(func() { cfg.Style = origStyle })
	cfg.Style.ColorInfo = ""
	cfg.Style.ColorDim = ""
	cfg.Style.ColorReset = ""

	malicious := "\x1b]52;c;cGF5bG9hZA==\x07evil.pkg.tar.zst"
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	announceCommand("install", "pacman", "-U", malicious)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = old
	out, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.ContainsAny(s, "\x1b\x07") {
		t.Errorf("announceCommand emitted terminal control bytes: %q", s)
	}
	if !strings.Contains(s, "evil.pkg.tar.zst") {
		t.Errorf("announceCommand output = %q, want visible package name", s)
	}
}

// --- aurCacheDir path traversal ---

func TestAURCacheDirTraversal(t *testing.T) {
	// Normal names should succeed
	for _, name := range []string{"bash", "foo-bar", "test_pkg"} {
		if _, err := aurCacheDir(name); err != nil {
			t.Errorf("aurCacheDir(%q) unexpected error: %v", name, err)
		}
	}
	// Path traversal attempts should be rejected
	for _, name := range []string{"../etc", "foo/../../bar"} {
		if _, err := aurCacheDir(name); err == nil {
			t.Errorf("aurCacheDir(%q) expected error for traversal attempt, got nil", name)
		}
	}
}
