package install

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/matcher"
)

// Download timeouts (T-04.2-11, research Pattern 3).
const (
	dialTimeout   = 10 * time.Second
	tlsTimeout    = 10 * time.Second
	headerTimeout = 30 * time.Second
	metaTimeout   = 30 * time.Second // checksums.txt, manifest.json
	assetTimeout  = 10 * time.Minute // one release binary
	maxRedirects  = 10
)

// httpClient is the one client every download uses. A variable so a test can
// make it trust a test server's certificate.
var httpClient = newHTTPClient()

// newHTTPClient builds the download client over a clone of
// http.DefaultTransport, which keeps ProxyFromEnvironment: HTTP_PROXY,
// HTTPS_PROXY and NO_PROXY are honoured and loopback is never proxied. TLS
// certificates are always verified. Redirects stop after maxRedirects and
// never step down from https to http. No Authorization header is ever set
// (T-04.2-12); Go drops caller headers on a cross-domain redirect anyway.
func newHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = http.ProxyFromEnvironment
	t.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = tlsTimeout
	t.ResponseHeaderTimeout = headerTimeout
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: t, CheckRedirect: checkRedirect}
}

// errDowngrade refuses an https to http redirect.
var errDowngrade = errors.New("refusing a redirect from https to http")

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if req.URL.Scheme != "https" {
		for _, v := range via {
			if v.URL.Scheme == "https" {
				return errDowngrade
			}
		}
	}
	// Plain http stays for loopback only, whoever redirected to it (A-WR-02).
	if req.URL.Scheme == "http" && !config.LoopbackHost(req.URL.Hostname()) {
		return errPlainHTTP
	}
	return nil
}

// getHTTP is the URL source's getter: GET rawURL with ctx, refuse any status
// but 200 and fail a read past max bytes. Messages show the URL through
// CleanSource only; a redirect target (often a signed URL) is never shown.
func getHTTP(ctx context.Context, rawURL string, max int64) (io.ReadCloser, error) {
	shown := CleanSource(rawURL)
	name := rawURL[strings.LastIndexByte(rawURL, '/')+1:]
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", shown, matcher.Sanitize(unwrapURLError(err).Error()))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", shown, transportReason(err))
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		msg := fmt.Sprintf("%s: HTTP %d", shown, resp.StatusCode)
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			msg += " (private repository? see the install docs)"
		}
		return nil, errors.New(msg)
	}
	if resp.ContentLength > max {
		resp.Body.Close()
		return nil, tooLarge(name, max)
	}
	return newCapReader(resp.Body, name, max), nil
}

// unwrapURLError drops net/url's `Get "<url>":` wrapper, whose URL may be a
// redirect target with a signed query.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// transportReason is a client error's text for a message.
func transportReason(err error) string {
	err = unwrapURLError(err)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return matcher.Sanitize(err.Error())
}

// fetchMeta reads one release metadata file under the metadata timeout and
// the 1 MiB cap.
func fetchMeta(ctx context.Context, src Source, name string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, metaTimeout)
	defer cancel()
	rc, err := src.Open(ctx, name, MaxMetaBytes)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return nil, readFailed(name, src, err)
	}
	return b, nil
}

// readFailed wraps a failed read of name from src; a cap refusal already
// names the file and is returned as it is.
func readFailed(name string, src Source, err error) error {
	var ce *capError
	if errors.As(err, &ce) {
		return err
	}
	return fmt.Errorf("read %s from %s: %s", name, src.String(), transportReason(err))
}

// FetchChecksums reads and parses checksums.txt from src (Pitfall 13: an
// HTML page or an empty body is refused by ParseChecksums).
func FetchChecksums(ctx context.Context, src Source) (map[string]string, error) {
	b, err := fetchMeta(ctx, src, ChecksumsFile)
	if err != nil {
		return nil, err
	}
	sums, err := ParseChecksums(b)
	if err != nil {
		return nil, fmt.Errorf("%s from %s: %w", ChecksumsFile, src.String(), err)
	}
	return sums, nil
}

// FetchManifest reads and parses manifest.json from src.
func FetchManifest(ctx context.Context, src Source) (Manifest, error) {
	b, err := fetchMeta(ctx, src, ManifestFile)
	if err != nil {
		return Manifest{}, err
	}
	m, err := ParseManifest(b)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w (from %s)", err, src.String())
	}
	return m, nil
}

// FetchVerified downloads asset from src into a new temp file in dir (the
// destination's directory, so the caller can rename it into place) and checks
// its sha256 while writing (D-13). wantChecksums (from checksums.txt) and
// wantManifest (from manifest.json) must be the same digest, else the download
// is refused before any request (a half-copied mirror). On any error,
// including a digest mismatch, the temp file is removed. The returned file has
// mode 0600; the caller sets the final mode and renames it.
func FetchVerified(ctx context.Context, src Source, asset, wantChecksums, wantManifest, dir string, max int64) (path, sum string, err error) {
	if !isReleaseFile(asset) {
		return "", "", notReleaseFile(asset)
	}
	want, alt := strings.ToLower(wantChecksums), strings.ToLower(wantManifest)
	if !shaRE.MatchString(want) || !shaRE.MatchString(alt) {
		return "", "", fmt.Errorf("no valid sha256 for %s in the release files", asset)
	}
	if want != alt {
		return "", "", fmt.Errorf("checksums.txt and manifest.json disagree about %s: a half-copied mirror?", asset)
	}

	ctx, cancel := context.WithTimeout(ctx, assetTimeout)
	defer cancel()
	rc, err := src.Open(ctx, asset, max)
	if err != nil {
		return "", "", err
	}
	defer rc.Close()

	f, err := os.CreateTemp(dir, "."+asset+".download-*")
	if err != nil {
		return "", "", fmt.Errorf("create a temporary file for %s: %s", asset, pathReason(err))
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	h := sha256.New()
	if _, err = io.Copy(io.MultiWriter(f, h), rc); err != nil {
		return "", "", readFailed(asset, src, err)
	}
	if err = f.Sync(); err == nil {
		err = f.Close()
	}
	if err != nil {
		return "", "", fmt.Errorf("write %s: %s", asset, pathReason(err))
	}
	sum = hex.EncodeToString(h.Sum(nil))
	if sum != want {
		err = fmt.Errorf("checksum mismatch for %s (wanted %s, got %s); nothing was installed", asset, want, sum)
		return "", "", err
	}
	return f.Name(), sum, nil
}
