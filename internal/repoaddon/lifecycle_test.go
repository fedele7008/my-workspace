package repoaddon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func exportCtx(file string) addonsdk.Context {
	return addonsdk.Context{Addon: "repo", AddonConfig: file, Settings: json.RawMessage("{}")}
}

const credentialRemote = "https://bob:s3cr3tpass@example.com/x.git"

// TestRepoExportSecretRefs (MIG-01): one profile whose remote carries a password
// gives one url-credential reference named after the profile, and nothing the
// add-on says back holds the password.
func TestRepoExportSecretRefs(t *testing.T) {
	s, _ := newStore(t, "schema: 1\nprofiles:\n"+
		"  - alias: plain\n    parent: ~/work\n    dir: plain-dir\n    project: prod\n    remote: git@example.com:team/prod.git\n"+
		"  - alias: cred\n    parent: ~/work\n    dir: cred-dir\n    project: prod\n    remote: "+credentialRemote+"\n")
	res, err := Export(exportCtx(s.Path), protocol.ExportRequest{Schema: 1, Home: s.Home})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Secrets) != 1 {
		t.Fatalf("secrets = %+v, want exactly one", res.Secrets)
	}
	ref := res.Secrets[0]
	if ref.Kind != "url-credential" || ref.Subject != "cred" || ref.File != "repo.yaml" {
		t.Errorf("ref = %+v, want url-credential for cred in repo.yaml", ref)
	}
	if res.Summary != "2 profiles" || res.PayloadSchema != 1 || res.Schema != 1 {
		t.Errorf("summary %q payload_schema %d schema %d, want 2 profiles, 1, 1", res.Summary, res.PayloadSchema, res.Schema)
	}
	if len(res.Files) != 1 || res.Files[0].Path != "repo.yaml" || res.Files[0].Mode != 0o600 {
		t.Fatalf("files = %+v, want repo.yaml with mode 0600", res.Files)
	}
	if got := fileText(t, s.Path); string(res.Files[0].Data) != got {
		t.Errorf("payload differs from repo.yaml:\n%s\n--- file\n%s", res.Files[0].Data, got)
	}
	for _, text := range append([]string{res.Summary, ref.Where, ref.Subject}, res.Warnings...) {
		if strings.Contains(text, "s3cr3tpass") {
			t.Errorf("the password leaked into %q", text)
		}
	}
	if res.WorkRoot != "~/work" {
		t.Errorf("work_root = %q, want the default ~/work", res.WorkRoot)
	}
	if res.View == nil || len(res.View.Rows) != 2 || res.View.Header[len(res.View.Header)-1] != "remote" {
		t.Fatalf("view = %+v, want two rows and a trailing remote column", res.View)
	}
	if last := res.View.Rows[1]; last[len(last)-1] != credentialRemote {
		t.Errorf("the view carries the raw remote %q, want %q (the core masks it)", last[len(last)-1], credentialRemote)
	}
}

// TestRepoExportSecretRefLine: the reference names the line of the payload that
// holds the credential, not the line where the profile starts, even when remote
// is written after alias, parent and dir.
func TestRepoExportSecretRefLine(t *testing.T) {
	s, _ := newStore(t, "schema: 1\nprofiles:\n"+
		"  - alias: cred\n    parent: ~/work\n    dir: cred-dir\n    project: prod\n    remote: "+credentialRemote+"\n    ref: main\n")
	res, err := Export(exportCtx(s.Path), protocol.ExportRequest{Schema: 1, Home: s.Home})
	if err != nil {
		t.Fatal(err)
	}
	profiles, _, err := s.Load()
	if err != nil || len(profiles) != 1 {
		t.Fatalf("load: %v %v", profiles, err)
	}
	if len(res.Secrets) != 1 {
		t.Fatalf("secrets = %+v", res.Secrets)
	}
	var n int
	if _, err := fmt.Sscanf(res.Secrets[0].Where, "line %d", &n); err != nil {
		t.Fatalf("where %q: %v", res.Secrets[0].Where, err)
	}
	lines := strings.Split(string(res.Files[0].Data), "\n")
	if n < 1 || n > len(lines) || !strings.Contains(lines[n-1], credentialRemote) {
		t.Errorf("where %q points at %q, want the line holding the remote", res.Secrets[0].Where, lines[min(max(n, 1), len(lines))-1])
	}
	if n == profiles[0].Line {
		t.Errorf("where names line %d, the line the profile starts on", n)
	}
}

// TestRepoExportRewrittenPayload: payloadSecretRefs takes its lines from the bytes
// it is given, so a payload rewritten before sending (Plan 03-08) still matches.
func TestRepoExportRewrittenPayload(t *testing.T) {
	data := []byte("# a comment line that shifts everything\n# and another\nschema: 1\nprofiles:\n" +
		"  - dir: only-dir\n    parent: ~/work\n    remote: " + credentialRemote + "\n")
	refs, err := payloadSecretRefs(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0].Subject != "only-dir" || refs[0].Where != "line 7" {
		t.Errorf("refs = %+v, want one for only-dir at line 7", refs)
	}
	if _, err := payloadSecretRefs([]byte("profiles: [unclosed")); err == nil {
		t.Errorf("a file that does not parse gave references")
	}
}

// TestRepoExportNoFile: a home without repo.yaml exports no files and 0 profiles.
func TestRepoExportNoFile(t *testing.T) {
	s, _ := newStore(t, "")
	res, err := Export(exportCtx(s.Path), protocol.ExportRequest{Schema: 1, Home: s.Home})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 0 || res.Summary != "0 profiles" || len(res.Secrets) != 0 {
		t.Errorf("result = %+v, want no files, no secrets, summary 0 profiles", res)
	}
}

// TestRepoExportRefusals: a broken repo.yaml and a missing home fail the call, so
// a bundle never looks complete without the profiles.
func TestRepoExportRefusals(t *testing.T) {
	s, _ := newStore(t, "profiles: [unclosed")
	if _, err := Export(exportCtx(s.Path), protocol.ExportRequest{Schema: 1, Home: s.Home}); err == nil {
		t.Errorf("a repo.yaml that does not parse was exported")
	}
	if _, err := Export(exportCtx(s.Path), protocol.ExportRequest{Schema: 1}); err == nil {
		t.Errorf("an export request without a home was served")
	}
	if _, err := Export(exportCtx(""), protocol.ExportRequest{Schema: 1, Home: filepath.Dir(s.Path)}); err == nil {
		t.Errorf("an export without MW_ADDON_CONFIG was served")
	}
}
