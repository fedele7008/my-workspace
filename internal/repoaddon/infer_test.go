package repoaddon

import (
	"regexp"
	"strings"
	"testing"
)

func TestProjectFromRemote(t *testing.T) {
	for in, want := range map[string]string{
		"git@example.com:team/prod.git":   "prod",
		"https://h/a/b/prod.git/":         "prod",
		"/srv/git/prod.git":               "prod",
		"ssh://h:22/x/prod":               "prod",
		"file:///srv/git/prod.git":        "prod",
		"host:prod.git":                   "prod",
		"https://user:pw@h/team/prod.git": "prod",
		"https://example.com":             "",
		"/srv/x/.git":                     "", // a git directory, not a project
		"/srv/x/.git/":                    "",
		"host:.git":                       "",
		"/srv/x/.gitx":                    ".gitx",
		"":                                "",
		"..":                              "",
	} {
		if got := ProjectFromRemote(in); got != want {
			t.Errorf("ProjectFromRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVersionFromRef(t *testing.T) {
	for ref, want := range map[string]string{
		"release/7.2":  "7.2",
		"release/7.10": "7.10",
		"7.2.x":        "7.2",
		"v7.2.1":       "7.2.1",
		"main":         "",
		"rel-7":        "",
	} {
		if got := VersionFromRef(nil, ref); got != want {
			t.Errorf("VersionFromRef(default, %q) = %q, want %q", ref, got, want)
		}
	}
	// A8: capture group 1 when the expression has one.
	re := regexp.MustCompile(`rel-(\d+)`)
	if got := VersionFromRef(re, "rel-42"); got != "42" {
		t.Errorf("VersionFromRef(rel-(\\d+), rel-42) = %q, want 42", got)
	}
	if got := VersionFromRef(re, "main"); got != "" {
		t.Errorf("no match = %q, want empty", got)
	}
}

func TestRefSlugAndDirName(t *testing.T) {
	for in, want := range map[string]string{
		"feature/foo bar": "feature-foo-bar",
		"feature/foo":     "feature-foo",
		"release/7.10":    "release-7.10",
		"a//b":            "a-b",
		"/lead/":          "lead",
		"..":              "",
		"v1_2+3":          "v1_2-3",
		"keep.dots-ok":    "keep.dots-ok",
	} {
		if got := RefSlug(in); got != want {
			t.Errorf("RefSlug(%q) = %q, want %q", in, got, want)
		}
	}

	ok := []struct{ tmpl, project, version, ref, want string }{
		{"{project}-{version}", "prod", "", "main", "prod-main"},
		{"{project}-{version}", "prod", "7.10", "release/7.10", "prod-7.10"},
		{"{project}-{version}", "prod", "", "feature/foo", "prod-feature-foo"},
		{"{project}@{ref}", "prod", "7", "release/7.2", "prod@release-7.2"},
	}
	for _, c := range ok {
		got, err := DirName(c.tmpl, c.project, c.version, c.ref)
		if err != nil || got != c.want {
			t.Errorf("DirName(%q, %q, %q, %q) = %q, %v; want %q", c.tmpl, c.project, c.version, c.ref, got, err, c.want)
		}
	}
	bad := []struct{ tmpl, project, version, ref string }{
		{".x", "p", "1", "r"},
		{"a/b", "p", "1", "r"},
		{"..", "p", "1", "r"},
		{"{project}", ".hidden", "1", "r"},
		{"{project}-{version}", "a/b", "1", "r"},
		{"{project}-{version}", "p", "x/y", "r"},
		{"", "p", "1", "r"},
	}
	for _, c := range bad {
		if got, err := DirName(c.tmpl, c.project, c.version, c.ref); err == nil {
			t.Errorf("DirName(%q, %q, %q, %q) = %q, want an error", c.tmpl, c.project, c.version, c.ref, got)
		}
	}
}

func TestHasPassword(t *testing.T) {
	for in, want := range map[string]bool{
		"https://u:p@h/x":          true,
		"https://u:p%@h/x":         true, // net/url would reject this one
		"https://u@h/x":            true, // a lone name on http(s) may be a token (WR-03)
		"https://ghp_abc@h/o/r":    true,
		"http://tok@h/x":           true,
		"https://h:8443/x":         false,
		"ssh://git@h:22/x":         false,
		"git@h:x":                  false,
		"/srv/git/prod.git":        false,
		"https://h/x?a=b:c@d":      false,
		"https://u:p@h:8443/x.git": true,
	} {
		if got := HasPassword(in); got != want {
			t.Errorf("HasPassword(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestRedactURL(t *testing.T) {
	if got := RedactURL("https://u:hunter2@h:9/x.git"); got != "https://u:***@h:9/x.git" || strings.Contains(got, "hunter2") {
		t.Errorf("RedactURL = %q", got)
	}
	if got := RedactURL("https://ghp_abc123@github.com/o/r.git"); got != "https://***@github.com/o/r.git" || strings.Contains(got, "ghp_abc123") {
		t.Errorf("RedactURL(token) = %q", got)
	}
	for _, in := range []string{"ssh://git@h/x", "git@h:x", "/srv/x.git", "https://h/x?a=b@c"} {
		if got := RedactURL(in); got != in {
			t.Errorf("RedactURL(%q) = %q, want unchanged", in, got)
		}
	}
}

// TestNormalizeRemote (D-16): what makes two remote URLs "the same".
func TestNormalizeRemote(t *testing.T) {
	for in, want := range map[string]string{
		"https://ghp_x@github.com/a/b.git":  "https://github.com/a/b",
		"https://u:pw@h/a/b.git/":           "https://h/a/b",
		"ssh://git@h/a/b.git":               "ssh://git@h/a/b",
		"git@h:a/b.git":                     "git@h:a/b",
		"/srv/x.git/":                       "/srv/x",
		"https://h/a/b":                     "https://h/a/b",
		"https://h/a/b.git":                 "https://h/a/b",
		"ssh://u:pw@h:22/a/b.git":           "ssh://h:22/a/b",
		"git@h:a/b":                         "git@h:a/b",
		"":                                  "",
		"file:///srv/git/prod.git":          "file:///srv/git/prod",
		"https://h/a/b.git.git":             "https://h/a/b.git",
		"https://ghp_x@github.com/a/b.git/": "https://github.com/a/b",
	} {
		got := NormalizeRemote(in)
		if got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(got, "pw") || strings.Contains(got, "ghp_x") {
			t.Errorf("NormalizeRemote(%q) = %q keeps a secret", in, got)
		}
	}
	// https and ssh forms of one repository stay different on purpose.
	if NormalizeRemote("https://h/a/b") == NormalizeRemote("git@h:a/b") {
		t.Error("https and scp-like forms normalise to the same string")
	}
	// A secret and a non-secret spelling of the same URL are the same.
	if NormalizeRemote("https://tok@h/a/b.git") != NormalizeRemote("https://h/a/b/") {
		t.Error("credentials make two otherwise equal URLs differ")
	}
}
