package install

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func sha(b string) string {
	s := sha256.Sum256([]byte(b))
	return hex.EncodeToString(s[:])
}

// release serves files under /rel/ and counts the requests it gets.
type release struct {
	files map[string]string
	hits  atomic.Int64
}

func (r *release) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.hits.Add(1)
	name, ok := strings.CutPrefix(req.URL.Path, "/rel/")
	b, found := r.files[name]
	if !ok || !found {
		http.NotFound(w, req)
		return
	}
	io.WriteString(w, b)
}

func serveRelease(t *testing.T, files map[string]string) (*release, Source) {
	t.Helper()
	r := &release{files: files}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	src, err := ParseSource(srv.URL+"/rel", "")
	if err != nil {
		t.Fatalf("ParseSource: %v", err)
	}
	return r, src
}

func dirEmpty(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		var n []string
		for _, e := range ents {
			n = append(n, e.Name())
		}
		t.Errorf("%s holds %v", dir, n)
	}
}

// TestFetchChecksumsHTML (Pitfall 13): a 200 HTML page is not a checksums
// file; a 404 names the status and the private-repository hint.
func TestFetchChecksumsHTML(t *testing.T) {
	_, src := serveRelease(t, map[string]string{ChecksumsFile: "<!DOCTYPE html>\n<html><body>Sign in</body></html>\n"})
	_, err := FetchChecksums(context.Background(), src)
	if err == nil || !strings.Contains(err.Error(), "not a checksums file") {
		t.Fatalf("HTML body: err = %v, want 'not a checksums file'", err)
	}

	_, missing := serveRelease(t, map[string]string{})
	_, err = FetchChecksums(context.Background(), missing)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "private repository?") {
		t.Fatalf("404: err = %v, want the status and 'private repository?'", err)
	}
	if !strings.Contains(err.Error(), "/rel/checksums.txt") {
		t.Errorf("404 error %q does not name the URL", err)
	}

	sums := shaA + "  " + CoreAsset("amd64") + "\n" + shaB + "  " + ManifestFile + "\n"
	_, good := serveRelease(t, map[string]string{ChecksumsFile: sums, ManifestFile: manifestJSON("")})
	got, err := FetchChecksums(context.Background(), good)
	if err != nil || got[CoreAsset("amd64")] != shaA {
		t.Fatalf("FetchChecksums = %v, %v", got, err)
	}
	m, err := FetchManifest(context.Background(), good)
	if err != nil || m.Version != "1.2.0" {
		t.Fatalf("FetchManifest = %+v, %v", m, err)
	}
}

// TestFetchVerifiedOK (D-13): matching bytes land in a temp file in dir.
func TestFetchVerifiedOK(t *testing.T) {
	body := "core binary bytes"
	_, src := serveRelease(t, map[string]string{CoreAsset("amd64"): body})
	dir := t.TempDir()
	want := sha(body)
	path, sum, err := FetchVerified(context.Background(), src, CoreAsset("amd64"), want, strings.ToUpper(want), dir, MaxBinaryBytes)
	if err != nil {
		t.Fatalf("FetchVerified: %v", err)
	}
	if sum != want {
		t.Errorf("sum = %s, want %s", sum, want)
	}
	if !strings.HasPrefix(path, dir+string(os.PathSeparator)) {
		t.Errorf("path %s is not in %s", path, dir)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != body {
		t.Fatalf("temp file = %q, %v", b, err)
	}
}

// TestFetchVerifiedMismatch (D-13): wrong bytes are refused and nothing is
// left in dir.
func TestFetchVerifiedMismatch(t *testing.T) {
	_, src := serveRelease(t, map[string]string{CoreAsset("amd64"): "tampered"})
	dir := t.TempDir()
	want := sha("original")
	_, _, err := FetchVerified(context.Background(), src, CoreAsset("amd64"), want, want, dir, MaxBinaryBytes)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch for "+CoreAsset("amd64")) {
		t.Fatalf("err = %v, want a checksum mismatch", err)
	}
	if !strings.Contains(err.Error(), "nothing was installed") {
		t.Errorf("err %q does not say nothing was installed", err)
	}
	dirEmpty(t, dir)
}

// TestFetchVerifiedDisagree: checksums.txt and manifest.json naming different
// digests is refused before any request.
func TestFetchVerifiedDisagree(t *testing.T) {
	r, src := serveRelease(t, map[string]string{CoreAsset("amd64"): "x"})
	dir := t.TempDir()
	_, _, err := FetchVerified(context.Background(), src, CoreAsset("amd64"), shaA, shaB, dir, MaxBinaryBytes)
	if err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("err = %v, want a disagreement refusal", err)
	}
	if n := r.hits.Load(); n != 0 {
		t.Errorf("%d request(s) reached the server", n)
	}
	if _, _, err := FetchVerified(context.Background(), src, CoreAsset("amd64"), "nothex", "nothex", dir, MaxBinaryBytes); err == nil {
		t.Error("an invalid digest was accepted")
	}
	if _, _, err := FetchVerified(context.Background(), src, "../x", shaA, shaA, dir, MaxBinaryBytes); err == nil {
		t.Error("a non-release asset name was accepted")
	}
	if n := r.hits.Load(); n != 0 {
		t.Errorf("%d request(s) reached the server", n)
	}
	dirEmpty(t, dir)
}

// TestFetchCaps (T-04.2-11): an asset past max is refused, with and without a
// Content-Length, and nothing is left in dir.
func TestFetchCaps(t *testing.T) {
	body := strings.Repeat("x", 64)
	_, src := serveRelease(t, map[string]string{CoreAsset("amd64"): body})
	dir := t.TempDir()
	_, _, err := FetchVerified(context.Background(), src, CoreAsset("amd64"), sha(body), sha(body), dir, 16)
	if err == nil || !strings.Contains(err.Error(), "16 bytes cap") {
		t.Fatalf("with Content-Length: err = %v, want a refusal naming the cap", err)
	}
	dirEmpty(t, dir)

	// Chunked: no Content-Length, so only the read cap can stop it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < 8; i++ {
			io.WriteString(w, body)
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(srv.Close)
	chunked, err := ParseSource(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = FetchVerified(context.Background(), chunked, CoreAsset("amd64"), shaA, shaA, dir, 100)
	if err == nil || !strings.Contains(err.Error(), "100 bytes cap") {
		t.Fatalf("chunked: err = %v, want a refusal naming the cap", err)
	}
	dirEmpty(t, dir)

	_, err = FetchChecksums(context.Background(), chunked)
	if err != nil && strings.Contains(err.Error(), "cap") {
		t.Fatalf("512 bytes of checksums hit the 1 MiB cap: %v", err)
	}
}

// useTLSClient makes httpClient trust srv's certificate for the test; the
// client keeps its own redirect policy and verification.
func useTLSClient(t *testing.T, srv *httptest.Server) {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	c := newHTTPClient()
	c.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	old := httpClient
	httpClient = c
	t.Cleanup(func() { httpClient = old })
}

// TestFetchRedirectDowngrade: an https URL redirecting to http is refused and
// the http server is never asked; an untrusted certificate is refused too.
func TestFetchRedirectDowngrade(t *testing.T) {
	var plainHits atomic.Int64
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainHits.Add(1)
		io.WriteString(w, "x")
	}))
	t.Cleanup(plain.Close)
	secure := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.Path, http.StatusFound)
	}))
	secure.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshake below
	secure.StartTLS()
	t.Cleanup(secure.Close)

	src, err := ParseSource(secure.URL+"/rel", "")
	if err != nil {
		t.Fatal(err)
	}
	// Without trusting the test certificate the request fails verification.
	if _, err := FetchChecksums(context.Background(), src); err == nil {
		t.Fatal("an untrusted certificate was accepted")
	}

	useTLSClient(t, secure)
	_, err = FetchChecksums(context.Background(), src)
	if err == nil || !strings.Contains(err.Error(), "https to http") {
		t.Fatalf("err = %v, want an https-to-http refusal", err)
	}
	if n := plainHits.Load(); n != 0 {
		t.Errorf("the http server got %d request(s)", n)
	}
}

// TestFetchLoopbackNoProxy: with HTTP(S)_PROXY set, a 127.0.0.1 server is
// still reached directly, while another host goes through the proxy. It runs
// in a child process because net/http reads the proxy variables only once.
func TestFetchLoopbackNoProxy(t *testing.T) {
	sums := shaA + "  " + CoreAsset("amd64") + "\n"
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, sums)
	}))
	t.Cleanup(direct.Close)
	var proxied atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		if r.Host != "mirror.invalid" {
			http.Error(w, "unexpected", http.StatusBadGateway)
			return
		}
		io.WriteString(w, sums)
	}))
	t.Cleanup(proxy.Close)

	argv := []string{os.Args[0], "-test.run=^TestFetchLoopbackChild$", "-test.v"}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(),
		"MW_TEST_FETCH_CHILD=1",
		"MW_TEST_DIRECT_URL="+direct.URL,
		"HTTP_PROXY="+proxy.URL, "http_proxy="+proxy.URL,
		"HTTPS_PROXY="+proxy.URL, "https_proxy="+proxy.URL,
		"NO_PROXY=", "no_proxy=",
	)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestFetchLoopbackChild") {
		t.Fatalf("child %v: %v\n%s", argv, err, out)
	}
	if n := proxied.Load(); n != 1 {
		t.Errorf("the proxy got %d request(s), want 1 (mirror.invalid only)", n)
	}
}

// TestFetchLoopbackChild is TestFetchLoopbackNoProxy's child half.
func TestFetchLoopbackChild(t *testing.T) {
	if os.Getenv("MW_TEST_FETCH_CHILD") != "1" {
		t.Skip("run by TestFetchLoopbackNoProxy")
	}
	ctx := context.Background()
	for _, base := range []string{os.Getenv("MW_TEST_DIRECT_URL"), "http://mirror.invalid/rel"} {
		src, err := ParseSource(base, "")
		if err != nil {
			// ParseSource refuses plain http to a non-loopback host; this
			// test still needs the proxy path, so it builds the source itself.
			src = &urlSource{base: base, shown: CleanSource(base)}
		}
		got, err := FetchChecksums(ctx, src)
		if err != nil || got[CoreAsset("amd64")] != shaA {
			t.Fatalf("%s: FetchChecksums = %v, %v", base, got, err)
		}
		fmt.Println("fetched", CleanSource(base))
	}
}

// TestRedirectToPlainHTTP: a redirect may not lead to plain http on a
// non-loopback host, whatever it came from (A-WR-02), while loopback http and
// https targets pass.
func TestRedirectToPlainHTTP(t *testing.T) {
	via := func(u string) []*http.Request {
		r, _ := http.NewRequest("GET", u, nil)
		return []*http.Request{r}
	}
	for _, tc := range []struct {
		from, to string
		ok       bool
	}{
		{"http://127.0.0.1:1/a", "http://127.0.0.1:2/b", true},
		{"http://127.0.0.1:1/a", "https://mirror.example/b", true},
		{"http://127.0.0.1:1/a", "http://mirror.example/b", false},
		{"https://mirror.example/a", "http://127.0.0.1:2/b", false},
		{"https://mirror.example/a", "https://other.example/b", true},
	} {
		req, _ := http.NewRequest("GET", tc.to, nil)
		err := checkRedirect(req, via(tc.from))
		if (err == nil) != tc.ok {
			t.Errorf("%s -> %s: err = %v, want ok=%v", tc.from, tc.to, err, tc.ok)
		}
	}
}
