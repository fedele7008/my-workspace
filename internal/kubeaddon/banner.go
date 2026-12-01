package kubeaddon

import (
	"net/url"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/internal/shellarg"
)

// The kinds of confirm banner.
const (
	// bannerProduction is a registered production cluster: the user types its
	// name.
	bannerProduction = "production"
	// bannerUnknown is an unknown target, treated as production (D-22): the user
	// types the context name kubectl would use.
	bannerUnknown = "unknown"
)

// confirmBanner is the text of every typed-name confirm (D-13, D-22, D-26),
// written to /dev/tty by ttyio.TypedName; the wording lives here alone. For
// bannerProduction:
//
//	PRODUCTION  <name>  (<server>)
//	<note>...
//	kubectl <argv>
//
//	Type the cluster name to run it, or press Enter to cancel:
//	>
//
// For bannerUnknown (and any other kind, the more cautious reading) the head is
// UNKNOWN TARGET (treated as production), followed by the notes (why it is
// unknown), `context <name>` and `server  <server>`, and the question asks for
// the context name. The server part is left out when server is empty and the
// command line when argv is nil (the kc --global confirm). PRODUCTION and
// UNKNOWN TARGET are red when color is set (the caller clears it for NO_COLOR).
//
// Names, servers and notes come from files, so every one is cleaned of
// terminal controls (matcher.Sanitize), and the server loses any user:password@
// part (Pitfall 9, T-05-28, T-05-55). Each argument is quoted for display with
// shellarg.Quote, which shows an argument holding unprintable characters as a
// placeholder rather than a misleading cleaned word; the argv kubectl runs with
// is never changed.
func confirmBanner(kind, name, server string, argv []string, color bool, notes ...string) string {
	red := func(s string) string {
		if color {
			return "\x1b[1;31m" + s + "\x1b[0m"
		}
		return s
	}
	var b strings.Builder
	b.WriteString("\n")
	ask := "Type the context name to run it, or press Enter to cancel:"
	if kind == bannerProduction {
		b.WriteString("  " + red("PRODUCTION") + "  " + matcher.Sanitize(name))
		if server != "" {
			b.WriteString("  (" + shownServer(server) + ")")
		}
		b.WriteString("\n")
		for _, n := range notes {
			b.WriteString("  " + matcher.Sanitize(n) + "\n")
		}
		ask = "Type the cluster name to run it, or press Enter to cancel:"
	} else {
		b.WriteString("  " + red("UNKNOWN TARGET (treated as production)") + "\n")
		for _, n := range notes {
			b.WriteString("  " + matcher.Sanitize(n) + "\n")
		}
		b.WriteString("  context " + matcher.Sanitize(name) + "\n")
		if server != "" {
			b.WriteString("  server  " + shownServer(server) + "\n")
		}
	}
	if argv != nil {
		words := []string{"kubectl"}
		for _, w := range argv {
			words = append(words, shellarg.Quote(w))
		}
		b.WriteString("  " + strings.Join(words, " ") + "\n")
	}
	b.WriteString("\n  " + ask + "\n  > ")
	return b.String()
}

// shownServer is a server URL for the banner: cleaned of terminal controls and
// without the user:password@ part, which a kubeconfig may carry (T-05-28). A
// URL with a host is parsed with net/url and its User dropped; anything else
// (a bare host:port, text net/url refuses) has everything up to the last @ of
// its authority cut.
func shownServer(server string) string {
	s := matcher.Sanitize(server)
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		if u.User == nil {
			return s
		}
		u.User = nil
		return u.String()
	}
	prefix, rest := "", s
	if scheme, r, ok := strings.Cut(s, "://"); ok {
		prefix, rest = scheme+"://", r
	}
	host, path, hasPath := strings.Cut(rest, "/")
	i := strings.LastIndex(host, "@")
	if i < 0 {
		return s
	}
	s = prefix + host[i+1:]
	if hasPath {
		s += "/" + path
	}
	return s
}
