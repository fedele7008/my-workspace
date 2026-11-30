package main

import (
	"bytes"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func init() { register("installsh", runInstallSh) }

// installShTemplate is the bootstrap script with the two source tokens.
//
//go:embed install.sh
var installShTemplate []byte

// The tokens stampInstallSh replaces. Each sits inside single quotes in the
// template.
const (
	defaultSourceToken = "__MW_DEFAULT_SOURCE__"
	latestSourceToken  = "__MW_LATEST_SOURCE__"
)

// runInstallSh is `installsh --out FILE --default-source S --latest-source L`:
// it writes install.sh with the two built-in sources stamped in, mode 0755.
// Either source may be empty (a dev or snapshot copy); such a copy asks the
// user to set MW_INSTALL_SOURCE.
func runInstallSh(args []string) int {
	fs := flag.NewFlagSet("installsh", flag.ContinueOnError)
	out := fs.String("out", "", "file to write (required)")
	def := fs.String("default-source", "", "source for a chosen MW_VERSION; may contain {version}")
	latest := fs.String("latest-source", "", "source of the latest release")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "release installsh: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *out == "" {
		fmt.Fprintln(os.Stderr, "release installsh: --out is required")
		return 2
	}
	body, err := stampInstallSh(installShTemplate, *def, *latest)
	if err != nil {
		fmt.Fprintf(os.Stderr, "release installsh: %v\n", err)
		return 2
	}
	if err := writeExecutable(*out, body); err != nil {
		fmt.Fprintf(os.Stderr, "release installsh: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "wrote %s\n", *out)
	return 0
}

// stampInstallSh replaces the source tokens in tmpl. Each value becomes shell
// source inside single quotes, so it must be empty or an https URL (http only
// for a loopback host) with a host, no credentials and none of: a quote, '$', a backtick, a backslash,
// whitespace or a control character (T-04.2-13). Each token must occur exactly
// once.
func stampInstallSh(tmpl []byte, defaultSrc, latestSrc string) ([]byte, error) {
	out := tmpl
	for _, s := range []struct{ flag, token, value string }{
		{"--default-source", defaultSourceToken, defaultSrc},
		{"--latest-source", latestSourceToken, latestSrc},
	} {
		if err := checkStampedSource(s.value); err != nil {
			return nil, fmt.Errorf("%s: %w", s.flag, err)
		}
		quoted := []byte("'" + s.token + "'")
		if n := bytes.Count(out, quoted); n != 1 {
			return nil, fmt.Errorf("template holds '%s' %d times, want 1", s.token, n)
		}
		out = bytes.Replace(out, quoted, []byte("'"+s.value+"'"), 1)
	}
	if bytes.Contains(out, []byte("__MW_")) {
		return nil, errors.New("template holds an unknown __MW_ token")
	}
	return out, nil
}

// checkStampedSource accepts "" or a printable https URL that is safe inside
// shell single quotes. A plain http URL is accepted only for a loopback host.
func checkStampedSource(v string) error {
	if v == "" {
		return nil
	}
	for _, r := range v {
		if r <= ' ' || r >= 0x7f {
			return errors.New("whitespace, control or non-ASCII character in the URL")
		}
		if strings.ContainsRune("'\"$`\\", r) {
			return fmt.Errorf("character %q is not allowed in the URL", r)
		}
	}
	if !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") {
		return errors.New("must be an http(s) URL")
	}
	u, err := url.Parse(strings.ReplaceAll(v, "{version}", "0"))
	if err != nil || u.Host == "" {
		return errors.New("not a URL with a host")
	}
	if u.User != nil {
		return errors.New("credentials in the URL would be published in install.sh")
	}
	if strings.HasPrefix(v, "http://") && !loopbackHost(u.Hostname()) {
		return errors.New("plain http is refused: use https (http only for localhost)")
	}
	return nil
}

// loopbackHost reports whether host is localhost, a 127.0.0.0/8 address in
// dotted-quad form or ::1: the only hosts install.sh accepts over plain http
// (C-WR-01). It matches the shell function is_loopback_host in install.sh.
func loopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if strings.Contains(host, ":") {
		return host == "::1"
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// writeExecutable writes body to path through a temp file in the same
// directory, mode 0755.
func writeExecutable(path string, body []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".install-*.sh")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
