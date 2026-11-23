package portable

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"my-workspace/internal/bundle"
	"my-workspace/pkg/protocol"
)

// TestInspectChecksumFailed: a bundle whose manifest lists a wrong sha256 is
// shown with `checksums: FAILED <path>`, then Inspect ends with exit 1 and
// extracts nothing.
func TestInspectChecksumFailed(t *testing.T) {
	f := badSumBundle(t)
	var out, errOut bytes.Buffer
	dest := filepath.Join(t.TempDir(), "x")
	err := Inspect(InspectOptions{Path: f, Password: importPassword, Extract: dest, Stdout: &out, Stderr: &errOut})
	if exitCode(err) != 1 {
		t.Fatalf("err = %v, want ExitError{1}", err)
	}
	if !strings.Contains(out.String(), "checksums: FAILED core/config.yaml") {
		t.Errorf("stdout lacks the FAILED line:\n%s", out.String())
	}
	if _, serr := os.Lstat(dest); serr == nil {
		t.Error("files were extracted from a bundle that failed its checksums")
	}
}

func TestInspectRefusals(t *testing.T) {
	f := goodBundle(t, "schema: 1\n", "repo")
	var out, errOut bytes.Buffer
	err := Inspect(InspectOptions{Path: f, Password: "not the password", Stdout: &out, Stderr: &errOut})
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "wrong password") {
		t.Errorf("wrong password: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("a wrong password printed on stdout: %q", out.String())
	}
	err = Inspect(InspectOptions{Path: filepath.Join(t.TempDir(), "missing.mwbundle"), Password: importPassword, Stdout: &out, Stderr: &errOut})
	if exitCode(err) != 1 || out.Len() != 0 {
		t.Errorf("missing file: err %v, stdout %q", err, out.String())
	}
}

// secretBundle is a bundle whose repo add-on carries a credential in its file and
// in the table.
func secretBundle(t *testing.T) string {
	t.Helper()
	repoYAML := "profiles:\n  - alias: a\n    remote: https://bob:s3cr3tpass@h/x.git\n"
	cfg := "schema: 1\naddons:\n  repo:\n    settings:\n      api_token: tok-9\n"
	src := []secretSource{
		{Addon: "core", Files: []bundle.Entry{{Path: "config.yaml", Data: []byte(cfg)}}},
		{Addon: "repo", Files: []bundle.Entry{{Path: "repo.yaml", Data: []byte(repoYAML)}},
			Refs: []protocol.SecretRef{{File: "repo.yaml", Where: "line 3", Kind: "url-credential", Subject: "a"}}},
	}
	m := bundle.Manifest{
		Created: importNow, ToolVersion: "1.2.3", Protocol: 1,
		Source: bundle.Source{User: "alice", Host: "old\x1b[31m", Home: "/home/alice"},
		Addons: []bundle.Addon{{Name: "repo", Version: "0.1.0", PayloadSchema: 1, Summary: "1 profiles", Files: []string{"repo.yaml"},
			View: &protocol.View{Header: []string{"alias", "remote"}, Rows: [][]string{{"a", "https://bob:s3cr3tpass@h/x.git"}, {"wide\u4e16", "x"}}}}},
		Secrets: collectSecrets(src),
	}
	entries := []bundle.Entry{
		{Path: "core/config.yaml", Data: []byte(cfg)},
		{Path: "addons/repo/repo.yaml", Data: []byte(repoYAML)},
	}
	var buf bytes.Buffer
	if err := bundle.Write(&buf, importPassword, m, entries); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "s.mwbundle")
	if err := os.WriteFile(f, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestInspectMasksSecrets(t *testing.T) {
	f := secretBundle(t)
	var out, errOut bytes.Buffer
	if err := Inspect(InspectOptions{Path: f, Password: importPassword, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"s3cr3tpass", "tok-9"} {
		if strings.Contains(out.String(), bad) || strings.Contains(errOut.String(), bad) {
			t.Errorf("%q reached the output:\n%s%s", bad, out.String(), errOut.String())
		}
	}
	for _, want := range []string{
		"https://bob:***@h/x.git", "api_token: ***",
		"secrets:   1 token, 1 url-credential (core: config.yaml line 5; repo: a)",
		"== repo: 1 profiles ==", "checksums: OK (2 files)", "shells:    none recorded",
		"alias", "tool:      my-workspace 1.2.3 (protocol 1), format 1",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Errorf("a control byte of the manifest reached the terminal: %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want nothing without --show-secrets or --extract", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if err := Inspect(InspectOptions{Path: f, Password: importPassword, ShowSecrets: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "s3cr3tpass") || !strings.Contains(out.String(), "tok-9") {
		t.Errorf("--show-secrets hid a value:\n%s", out.String())
	}
	if !strings.Contains(errOut.String(), "inspect: showing secrets in plain text") {
		t.Errorf("stderr = %q, want the plain-text notice", errOut.String())
	}
}

func TestInspectExtract(t *testing.T) {
	f := secretBundle(t)
	dest := filepath.Join(t.TempDir(), "out", "x")
	var out, errOut bytes.Buffer
	if err := Inspect(InspectOptions{Path: f, Password: importPassword, Extract: dest, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"manifest.json", "core/config.yaml", "addons/repo/repo.yaml"} {
		fi, err := os.Stat(filepath.Join(dest, rel))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v mode %v, want a 0600 file", rel, err, fi)
		}
	}
	for _, rel := range []string{".", "core", "addons", "addons/repo"} {
		fi, err := os.Stat(filepath.Join(dest, rel))
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v mode %v, want a 0700 directory", rel, err, fi)
		}
	}
	mdata, _ := os.ReadFile(filepath.Join(dest, "manifest.json"))
	if !strings.Contains(string(mdata), `"format": 1`) || !strings.Contains(string(mdata), `"url-credential": 1`) {
		t.Errorf("extracted manifest.json = %q, want the sealed manifest", mdata)
	}
	data, _ := os.ReadFile(filepath.Join(dest, "addons/repo/repo.yaml"))
	if !strings.Contains(string(data), "s3cr3tpass") {
		t.Errorf("extracted repo.yaml = %q, want the real content", data)
	}
	if !strings.Contains(errOut.String(), "extracted 3 files to "+dest) || !strings.Contains(errOut.String(), "hold secrets in plain text") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if strings.Contains(out.String(), "s3cr3tpass") {
		t.Error("extracting revealed a secret on stdout")
	}

	// A non-empty directory is refused and left alone; an empty one is fine.
	err := Inspect(InspectOptions{Path: f, Password: importPassword, Extract: dest, Stdout: &out, Stderr: &errOut})
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("non-empty directory: %v", err)
	}
	empty := t.TempDir()
	if err := Inspect(InspectOptions{Path: f, Password: importPassword, Extract: empty, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Errorf("empty directory: %v", err)
	}
	file := filepath.Join(t.TempDir(), "a-file")
	_ = os.WriteFile(file, nil, 0o600)
	if err := Inspect(InspectOptions{Path: f, Password: importPassword, Extract: file, Stdout: &out, Stderr: &errOut}); exitCode(err) != 1 {
		t.Errorf("a file as the destination: %v", err)
	}
}

func TestInspectWritesNothingWithoutExtract(t *testing.T) {
	f := secretBundle(t)
	dir := filepath.Dir(f)
	before, _ := filepath.Glob(filepath.Join(dir, "*"))
	var out, errOut bytes.Buffer
	if err := Inspect(InspectOptions{Path: f, Password: importPassword, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatal(err)
	}
	after, _ := filepath.Glob(filepath.Join(dir, "*"))
	if !reflect.DeepEqual(before, after) {
		t.Errorf("inspect changed %s: %v -> %v", dir, before, after)
	}
}

func TestCollectSecrets(t *testing.T) {
	repoFile := "profiles:\n" + // line 1
		"  - alias: a1\n" + // 2
		"    parent: ~/w\n" + // 3
		"    remote: https://bob:pw@h/x.git\n" + // 4: the credential sits here, the profile starts on line 2
		"  - alias: a2\n" + // 5
		"    remote: https://bob:pw@h/y.git\n" + // 6
		"  - alias: a3\n" + // 7
		"    remote: git@h:z.git\n" // 8
	refs := []protocol.SecretRef{
		{File: "repo.yaml", Where: "line 4", Kind: "url-credential", Subject: "a1"},
		{File: "repo.yaml", Where: "line 6", Kind: "url-credential", Subject: "a2"},
	}
	got := collectSecrets([]secretSource{
		{Addon: "repo", Files: []bundle.Entry{{Path: "repo.yaml", Data: []byte(repoFile)}}, Refs: refs},
		{Addon: "core", Files: []bundle.Entry{{Path: "config.yaml", Data: []byte("a: 1\nsettings:\n  api_token: tok\n")}}},
	})
	want := []bundle.SecretItem{
		{Addon: "core", Subject: "config.yaml line 3", Kind: "token", File: "config.yaml", Where: "line 3"},
		{Addon: "repo", Subject: "a1", Kind: "url-credential", File: "repo.yaml", Where: "line 4"},
		{Addon: "repo", Subject: "a2", Kind: "url-credential", File: "repo.yaml", Where: "line 6"},
	}
	if !reflect.DeepEqual(got.Items, want) {
		t.Errorf("items =\n %+v\nwant\n %+v", got.Items, want)
	}
	if !reflect.DeepEqual(got.Kinds, map[string]int{"token": 1, "url-credential": 2}) {
		t.Errorf("kinds = %v", got.Kinds)
	}

	// A reference naming the line where the profile starts (line 2), not the line of
	// the bundled credential, matches nothing: the finding on line 4 is a separate
	// item, so a wrong reference shows up as a doubled count instead of hiding.
	wrong := collectSecrets([]secretSource{{Addon: "repo",
		Files: []bundle.Entry{{Path: "repo.yaml", Data: []byte(repoFile)}},
		Refs:  []protocol.SecretRef{{File: "repo.yaml", Where: "line 2", Kind: "url-credential", Subject: "a1"}}}})
	if len(wrong.Items) != 3 {
		t.Errorf("a reference to the wrong line: %d items, want 3 (1 reference + 2 findings)", len(wrong.Items))
	}

	// Two profiles that share one credential through a YAML alias are two items:
	// both references name the anchor's line, the scanner finds it once.
	shared := "a: &c https://bob:pw@h/\nb: *c\n"
	both := collectSecrets([]secretSource{{Addon: "repo",
		Files: []bundle.Entry{{Path: "repo.yaml", Data: []byte(shared)}},
		Refs: []protocol.SecretRef{
			{File: "repo.yaml", Where: "line 1", Kind: "url-credential", Subject: "p2"},
			{File: "repo.yaml", Where: "line 1", Kind: "url-credential", Subject: "p1"},
		}}})
	if len(both.Items) != 2 || both.Items[0].Subject != "p1" || both.Items[1].Subject != "p2" {
		t.Errorf("shared credential: %+v, want two items p1, p2", both.Items)
	}

	// Equal state, equal report: the order of the inputs does not matter.
	again := collectSecrets([]secretSource{
		{Addon: "core", Files: []bundle.Entry{{Path: "config.yaml", Data: []byte("a: 1\nsettings:\n  api_token: tok\n")}}},
		{Addon: "repo", Files: []bundle.Entry{{Path: "repo.yaml", Data: []byte(repoFile)}}, Refs: []protocol.SecretRef{refs[1], refs[0]}},
	})
	if !reflect.DeepEqual(again, got) {
		t.Errorf("a different input order gave a different report:\n%+v\n%+v", again, got)
	}

	none := collectSecrets([]secretSource{{Addon: "core", Files: []bundle.Entry{{Path: "config.yaml", Data: []byte("schema: 1\n")}}}})
	if len(none.Items) != 0 || none.Kinds == nil || len(none.Kinds) != 0 {
		t.Errorf("no secrets: %+v, want no items and an empty non-nil kinds map", none)
	}
}

// TestSecretsInventoryHasNoValues (MIG-02, D-08): the secrets record that goes
// into manifest.json, and the report on stderr, name kinds, subjects and places
// and never a value, whatever the files hold.
func TestSecretsInventoryHasNoValues(t *testing.T) {
	repoFile := "profiles:\n  - alias: a1\n    remote: https://bob:s3cr3tpass@h/x.git\n"
	cfg := "settings:\n  api_token: tok-123456\n  x: 1\n"
	got := collectSecrets([]secretSource{
		{Addon: "core", Files: []bundle.Entry{{Path: "config.yaml", Data: []byte(cfg)}}},
		{Addon: "repo", Files: []bundle.Entry{{Path: "repo.yaml", Data: []byte(repoFile)}},
			Refs: []protocol.SecretRef{{File: "repo.yaml", Where: "line 3", Kind: "url-credential", Subject: "a1"}}},
	})
	enc, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var rep bytes.Buffer
	reportSecrets(&rep, got)
	for _, value := range []string{"s3cr3tpass", "tok-123456", "bob:"} {
		if bytes.Contains(enc, []byte(value)) || strings.Contains(rep.String(), value) {
			t.Errorf("%q is in the inventory or the report:\n%s\n%s", value, enc, rep.String())
		}
	}
	if len(got.Items) != 2 {
		t.Errorf("items = %+v, want the token and the credential", got.Items)
	}
}

func TestReportSecrets(t *testing.T) {
	var b bytes.Buffer
	reportSecrets(&b, collectSecrets(nil))
	if b.String() != "export: bundle contains no secrets\n" {
		t.Errorf("no secrets: %q", b.String())
	}
	b.Reset()
	reportSecrets(&b, bundle.Secrets{Kinds: map[string]int{"url-credential": 2}, Items: []bundle.SecretItem{
		{Addon: "repo", Subject: "a1", Kind: "url-credential", File: "repo.yaml", Where: "line 4"},
		{Addon: "repo", Subject: "a\x1b[2J2", Kind: "url-credential", File: "repo.yaml", Where: "line 6"},
	}})
	want := "export: bundle contains 2 secrets (repo: a1, a[2J2)\n" +
		"export:   url-credential in repo/repo.yaml line 4 (a1)\n" +
		"export:   url-credential in repo/repo.yaml line 6 (a[2J2)\n"
	if b.String() != want {
		t.Errorf("report =\n%q\nwant\n%q", b.String(), want)
	}
}
