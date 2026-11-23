package repoaddon

import (
	"fmt"
	"regexp"
	"strings"
)

// ProjectFromRemote is the last path segment of a remote URL without ".git":
// `scheme://host/a/b.git`, scp-like `host:a/b.git` and plain paths all give
// "b". A URL with no path, or one whose last segment is `.git`, gives "".
func ProjectFromRemote(remote string) string {
	s := strings.TrimSpace(remote)
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		j := strings.Index(rest, "/")
		if j < 0 {
			return ""
		}
		s = rest[j:]
	}
	s = strings.TrimRight(s, "/")
	// A path that ends in `/.git` names a repository's git directory, not a
	// project: the segment before it is only where the checkout happens to live.
	if last := s[strings.LastIndexAny(s, "/:")+1:]; last == ".git" {
		return ""
	}
	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimRight(s, "/")
	if i := strings.LastIndexAny(s, "/:"); i >= 0 {
		s = s[i+1:]
	}
	if s == "." || s == ".." {
		return ""
	}
	return s
}

// VersionFromRef is the first match of re in ref: capture group 1 when the
// expression has one, else the whole match (A8). No match gives "". A nil re
// uses the default expression.
func VersionFromRef(re *regexp.Regexp, ref string) string {
	if re == nil {
		re = defaultVersionRE
	}
	m := re.FindStringSubmatch(ref)
	switch {
	case m == nil:
		return ""
	case len(m) > 1:
		return m[1]
	default:
		return m[0]
	}
}

// RefSlug turns a ref into one safe path component: every run of characters
// outside [A-Za-z0-9._-] becomes a single "-", and "-" and "." are trimmed from
// both ends (`feature/foo bar` -> `feature-foo-bar`).
func RefSlug(ref string) string {
	var b strings.Builder
	pendingDash := false
	for _, r := range ref {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-'
		if !ok {
			pendingDash = true
			continue
		}
		if pendingDash {
			b.WriteByte('-')
			pendingDash = false
		}
		b.WriteRune(r)
	}
	if pendingDash {
		b.WriteByte('-')
	}
	return strings.Trim(b.String(), "-.")
}

// DirName expands a dir_template. {project} and {version} are substituted as
// given, an empty version becoming RefSlug(ref), and {ref} is always the slug
// (a branch name with a slash is not one path component). The result must be a
// single path component, so a project or version carrying a "/" is an error, as
// is a result starting with "." (never a hidden directory, never "..").
func DirName(template, project, version, ref string) (string, error) {
	slug := RefSlug(ref)
	if version == "" {
		version = slug
	}
	name := strings.NewReplacer("{project}", project, "{version}", version, "{ref}", slug).Replace(template)
	if err := ValidateDir(name); err != nil {
		return "", err
	}
	if strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("invalid directory name %q: it must not start with '.'", name)
	}
	return name, nil
}

// userinfoOf returns the userinfo part of a URL with a scheme, and whether the
// URL has one. scp-like and plain-path remotes have none.
func userinfoOf(remote string) (string, bool) {
	i := strings.Index(remote, "://")
	if i < 0 {
		return "", false
	}
	auth := remote[i+3:]
	if j := strings.IndexAny(auth, "/?#"); j >= 0 {
		auth = auth[:j]
	}
	at := strings.LastIndex(auth, "@")
	if at < 0 {
		return "", false
	}
	return auth[:at], true
}

// isSecretUserinfo reports whether the userinfo of remote is a credential: a
// "user:password" pair on any scheme, or a lone name on http(s), where a
// personal access token is routinely used as the username
// (`https://ghp_xxx@github.com/...`). A lone name on ssh:// or git:// is just the
// login (`ssh://git@host`) and stays visible.
func isSecretUserinfo(remote, ui string) bool {
	if strings.Contains(ui, ":") {
		return true
	}
	return strings.HasPrefix(remote, "http://") || strings.HasPrefix(remote, "https://")
}

// HasPassword reports whether a URL remote carries a secret: a password
// (`scheme://user:password@host/...`) or, on http(s), a token used as the
// username (WR-03). It does not use net/url, whose parse errors on unusual
// passwords would hide the very thing this looks for.
func HasPassword(remote string) bool {
	ui, ok := userinfoOf(remote)
	return ok && isSecretUserinfo(remote, ui)
}

// RedactURL replaces a URL's secret with "***" so a message can name the remote
// without echoing it: `user:***@` for a password, `***@` for an http(s) token.
func RedactURL(remote string) string {
	ui, ok := userinfoOf(remote)
	if !ok || !isSecretUserinfo(remote, ui) {
		return remote
	}
	user, _, hasPw := strings.Cut(ui, ":")
	i := strings.Index(remote, "://") + 3
	if !hasPw {
		return remote[:i] + "***" + remote[i+len(ui):]
	}
	return remote[:i] + user + ":***" + remote[i+len(ui):]
}

// NormalizeRemote is the form of a remote URL that decides whether two remotes
// are "the same" (D-16): a secret userinfo (a password, or any userinfo on
// http(s)) is dropped, then a trailing "/", a trailing ".git" and a further
// trailing "/" are cut. A lone ssh login (`ssh://git@host`, `git@host:team/x`)
// stays. Scheme and host are untouched, so the https and the ssh form of one
// repository stay different on purpose. It does not use net/url, for the reason
// given at HasPassword.
func NormalizeRemote(remote string) string {
	if ui, ok := userinfoOf(remote); ok && isSecretUserinfo(remote, ui) {
		i := strings.Index(remote, "://") + 3
		remote = remote[:i] + remote[i+len(ui)+1:]
	}
	remote = strings.TrimSuffix(remote, "/")
	remote = strings.TrimSuffix(remote, ".git")
	return strings.TrimSuffix(remote, "/")
}
