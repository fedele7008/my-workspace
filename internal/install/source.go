package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"my-workspace/internal/config"
	"my-workspace/internal/matcher"
)

// EnvInstallSource is the environment variable naming an install source; it
// is the variable install.sh reads too (D-05).
const EnvInstallSource = "MW_INSTALL_SOURCE"

// DefaultSource is the release's built-in install source, set at release time
// with -ldflags -X my-workspace/internal/install.DefaultSource=...; empty in
// dev builds (research Pattern 3).
var DefaultSource string

// ErrNoSource is ResolveSource's answer when no source is configured anywhere.
var ErrNoSource = errors.New("no install source; use --from, MW_INSTALL_SOURCE or core.install_source")

// Download caps (T-04.2-11): one release binary, and checksums.txt or
// manifest.json.
const (
	MaxBinaryBytes = 128 << 20
	MaxMetaBytes   = 1 << 20
)

// VersionPlaceholder in a source is replaced with the wanted version.
const VersionPlaceholder = "{version}"

// Origins ResolveSource reports.
const (
	OriginFlag    = "--from"
	OriginEnv     = EnvInstallSource
	OriginConfig  = "core.install_source"
	OriginDefault = "built-in default"
)

// Source is a base that directly holds one release's files (research
// Pattern 3): an http(s) URL, a folder or a .tar.gz of a release folder, all
// read the same way.
type Source interface {
	// String is the cleaned description (CleanSource) used in output and in
	// installed.yaml; it never carries credentials.
	String() string
	// Open opens the release file name (a release binary name, checksums.txt,
	// manifest.json or install.sh). Reading past max bytes fails.
	Open(ctx context.Context, name string, max int64) (io.ReadCloser, error)
	// Close releases what the source holds (a FILE source's temp folder).
	Close() error
}

// ResolveSource picks the install source spec: the first non-blank of flag
// (--from), env (MW_INSTALL_SOURCE) and cfg (core.install_source), then
// DefaultSource, with origin naming which one won. Values are trimmed and
// never logged. With none it returns ErrNoSource.
func ResolveSource(flag, env, cfg string) (spec, origin string, err error) {
	for _, c := range []struct{ v, origin string }{
		{flag, OriginFlag}, {env, OriginEnv}, {cfg, OriginConfig}, {DefaultSource, OriginDefault},
	} {
		if v := strings.TrimSpace(c.v); v != "" {
			return v, c.origin, nil
		}
	}
	return "", "", ErrNoSource
}

// httpGet fetches rawURL, failing past max bytes (getHTTP). A variable so
// tests can stub the network.
var httpGet = getHTTP

// ParseSource turns a source spec into a Source for version. A {version} in
// spec is replaced with version, which must then match VersionRE (a non-empty
// version must match it anyway). A spec with :// is a URL: https or http (the
// caller warns about http), with a host and no query or fragment; file://
// names a path. Any other spec is a path (dir: and file: prefixes as written by
// CleanSource are accepted), made absolute: a folder is a DIR source, a .tar.gz
// or .tgz file a FILE source. Nothing is fetched or extracted here: a URL is
// first contacted, and a tarball first extracted, by Open. Error messages never
// echo the spec (it may hold a password).
func ParseSource(spec, version string) (Source, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, ErrNoSource
	}
	if strings.ContainsFunc(spec, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, errors.New("the install source has a control character")
	}
	if version != "" || strings.Contains(spec, VersionPlaceholder) {
		if !VersionRE.MatchString(version) {
			return nil, fmt.Errorf("invalid version %q for the install source", matcher.Sanitize(version))
		}
		spec = strings.ReplaceAll(spec, VersionPlaceholder, version)
	}

	path := spec
	switch {
	case strings.HasPrefix(spec, "file://"):
		u, err := url.Parse(spec)
		if err != nil || (u.Host != "" && u.Host != "localhost") || u.Path == "" {
			return nil, errors.New("a file:// install source must be file:///absolute/path")
		}
		path = u.Path
	case strings.Contains(spec, "://"):
		return parseURLSource(spec)
	case strings.HasPrefix(spec, "dir:"):
		path = strings.TrimPrefix(spec, "dir:")
	case strings.HasPrefix(spec, "file:"):
		path = strings.TrimPrefix(spec, "file:")
	}
	return parsePathSource(path)
}

// errPlainHTTP refuses an http:// source on a non-loopback host (A-WR-02): the
// checksums, the manifest and the binary would all come from the one origin, so
// anyone on the path could serve a matching forged set, and an add-on is run as
// soon as it is checked. The text fits 80 columns with the "my-workspace: "
// prefix.
var errPlainHTTP = errors.New("plain http:// is only allowed for localhost; use https://")

// parseURLSource builds a URL source. The request base drops any user:password
// so no Authorization header is ever sent (T-04.2-12); a private mirror is
// reached by downloading into a folder first (adopted choice).
func parseURLSource(spec string) (Source, error) {
	u, err := url.Parse(spec)
	if err != nil {
		return nil, errors.New("the install source is not a valid URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
	default:
		return nil, fmt.Errorf("install source scheme %q is not supported: use https://, http://, a folder or a .tar.gz",
			matcher.Sanitize(u.Scheme))
	}
	if u.Host == "" || u.Opaque != "" {
		return nil, errors.New("the install source URL has no host")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(spec, "#") {
		return nil, errors.New("an install source URL takes no ?query or #fragment")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme == "http" && !config.LoopbackHost(u.Hostname()) {
		return nil, errPlainHTTP
	}
	u.User = nil
	base := strings.TrimRight(u.String(), "/")
	return &urlSource{base: base, shown: CleanSource(base)}, nil
}

// urlSource reads release files over HTTP(S) from base/<name>.
type urlSource struct {
	base  string // scheme://host/path, no userinfo, no trailing slash
	shown string
}

func (s *urlSource) String() string { return s.shown }
func (s *urlSource) Close() error   { return nil }

func (s *urlSource) Open(ctx context.Context, name string, max int64) (io.ReadCloser, error) {
	if !isReleaseFile(name) {
		return nil, notReleaseFile(name)
	}
	return httpGet(ctx, s.base+"/"+name, max)
}

// parsePathSource builds a DIR or FILE source from a local path.
func parsePathSource(path string) (Source, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("install source: %s", matcher.Sanitize(err.Error()))
	}
	abs = filepath.Clean(abs)
	fi, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("install source %s: %s", matcher.Sanitize(abs), pathReason(err))
	}
	switch {
	case fi.IsDir():
		return newDirSource(abs, CleanSource(abs))
	case fi.Mode().IsRegular() && (strings.HasSuffix(abs, ".tar.gz") || strings.HasSuffix(abs, ".tgz")):
		return &fileSource{path: abs, shown: CleanSource(abs)}, nil
	}
	return nil, fmt.Errorf("install source %s is neither a folder nor a .tar.gz", matcher.Sanitize(abs))
}

// pathReason is the short reason of a file error, without the path os adds.
func pathReason(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	if errors.Is(err, os.ErrNotExist) {
		return "does not exist"
	}
	return matcher.Sanitize(err.Error())
}

func notReleaseFile(name string) error {
	return fmt.Errorf("%q is not a release file name", matcher.Sanitize(name))
}

// dirSource reads release files from a folder through os.Root, so no name or
// symlink can reach outside it; only regular files are opened.
type dirSource struct {
	root  *os.Root
	shown string
}

func newDirSource(dir, shown string) (*dirSource, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("install source %s: %s", matcher.Sanitize(dir), pathReason(err))
	}
	return &dirSource{root: root, shown: shown}, nil
}

func (s *dirSource) String() string { return s.shown }
func (s *dirSource) Close() error   { return s.root.Close() }

// Open Lstat's name through the root and requires a regular file (a symlink,
// a FIFO or a device is refused before it is opened, so a FIFO cannot block),
// then checks the opened file is the one that was checked.
func (s *dirSource) Open(ctx context.Context, name string, max int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !isReleaseFile(name) {
		return nil, notReleaseFile(name)
	}
	fi, err := s.root.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("%s in %s: %s", name, s.shown, pathReason(err))
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s in %s is not a regular file", name, s.shown)
	}
	if fi.Size() > max {
		return nil, tooLarge(name, max)
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%s in %s: %s", name, s.shown, pathReason(err))
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(fi, st) {
		f.Close()
		return nil, fmt.Errorf("%s in %s changed while it was opened", name, s.shown)
	}
	return newCapReader(f, name, max), nil
}

// fileSource is a .tar.gz of a release folder. The first Open extracts it into
// a private temp folder (os.MkdirTemp, mode 0700) read as a DIR source; Close
// removes that folder.
type fileSource struct {
	path  string
	shown string

	mu  sync.Mutex
	tmp string // the extracted folder, "" until the first successful Open
	dir *dirSource
	err error // a failed extraction, returned again by later Opens
}

func (s *fileSource) String() string { return s.shown }

func (s *fileSource) Open(ctx context.Context, name string, max int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.dir == nil && s.err == nil {
		s.err = s.extract()
	}
	dir, err := s.dir, s.err
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return dir.Open(ctx, name, max)
}

// extract unpacks the archive; on failure nothing is left behind.
func (s *fileSource) extract() error {
	sweepStaleSources()
	tmp, err := os.MkdirTemp("", "mw-source-*")
	if err != nil {
		return fmt.Errorf("create a temporary folder: %s", pathReason(err))
	}
	err = os.Chmod(tmp, 0o700)
	if err == nil {
		err = extractRelease(s.path, tmp)
	}
	var d *dirSource
	if err == nil {
		d, err = newDirSource(tmp, s.shown)
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("%s: %w", s.shown, err)
	}
	s.tmp, s.dir = tmp, d
	return nil
}

func (s *fileSource) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.dir != nil {
		err = s.dir.Close()
		s.dir = nil
	}
	if s.tmp != "" {
		if rerr := os.RemoveAll(s.tmp); err == nil {
			err = rerr
		}
		s.tmp = ""
	}
	return err
}

// capError is the refusal of a file past its cap.
type capError struct {
	name string
	max  int64
}

func (e *capError) Error() string {
	return fmt.Sprintf("%s is larger than the %s cap", e.name, sizeText(e.max))
}

func tooLarge(name string, max int64) error { return &capError{name: name, max: max} }

// capReader fails a read once more than max bytes came through.
type capReader struct {
	r    io.Reader
	c    io.Closer
	name string
	max  int64
	n    int64
}

func newCapReader(rc io.ReadCloser, name string, max int64) io.ReadCloser {
	return &capReader{r: io.LimitReader(rc, max+1), c: rc, name: name, max: max}
}

func (c *capReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		return n - int(c.n-c.max), tooLarge(c.name, c.max)
	}
	return n, err
}

func (c *capReader) Close() error { return c.c.Close() }
