package repoaddon

import (
	"encoding/json"
	"fmt"
	"os"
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
	// The payload carries the parents in portable form; the user's own file is
	// never rewritten (D-01, D-11).
	if got := string(res.Files[0].Data); strings.Contains(got, "~/work") || strings.Count(got, "parent: '{work_root}'") != 2 {
		t.Errorf("payload parents are not in work-root form:\n%s", got)
	}
	if got := fileText(t, s.Path); strings.Contains(got, "{work_root}") {
		t.Errorf("the user's repo.yaml was rewritten:\n%s", got)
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

// importReq is an __import request for the bundle's repo.yaml text into home.
func importReq(home, backupDir, repoYAML string) protocol.ImportRequest {
	req := protocol.ImportRequest{
		Schema: 1, PayloadSchema: 1,
		Source:    protocol.Party{Home: "/home/alice", User: "alice", Host: "old"},
		Target:    protocol.Party{Home: home, User: "bob", Host: "new"},
		BackupDir: backupDir,
	}
	if repoYAML != "" {
		req.Files = []protocol.PayloadFile{{Path: "repo.yaml", Data: []byte(repoYAML)}}
	}
	return req
}

const bundledProfile = "schema: 1\nprofiles:\n  - alias: p72\n    parent: ~/work\n    dir: prod-7.2\n    project: prod\n    version: \"7.2\"\n"

// TestRepoImport (MIG-03, MIG-04, D-11, D-16): the bundle's profiles are
// registered under the target home; one that is already registered is unchanged
// and makes no backup; an import that adds backs repo.yaml up first, once.
func TestRepoImport(t *testing.T) {
	t.Run("registered-is-same", func(t *testing.T) {
		s, file := newStore(t, bundledProfile)
		before := fileText(t, file)
		backup := filepath.Join(t.TempDir(), "backup")
		res, err := Import(exportCtx(file), importReq(s.Home, backup, bundledProfile))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Changes) != 1 || res.Changes[0].Action != "same" || res.Changes[0].Subject != "p72" || res.Changes[0].Kind != "profile" {
			t.Errorf("changes = %+v, want one same for p72", res.Changes)
		}
		if _, err := os.Lstat(backup); err == nil || len(res.BackedUp) != 0 {
			t.Errorf("an import that changed nothing made a backup (%v, %v)", res.BackedUp, err)
		}
		if got := fileText(t, file); got != before {
			t.Errorf("repo.yaml changed:\n%s", got)
		}
	})

	t.Run("new-profile-into-existing-store", func(t *testing.T) {
		const mine = "# mine\nschema: 1\nprofiles:\n  - alias: other\n    parent: ~/work\n    dir: other\n"
		s, file := newStore(t, mine)
		backup := filepath.Join(t.TempDir(), "backup")
		res, err := Import(exportCtx(file), importReq(s.Home, backup, bundledProfile))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Changes) != 1 || res.Changes[0].Action != "add" || res.Changes[0].Subject != "p72" {
			t.Fatalf("changes = %+v, want one add for p72", res.Changes)
		}
		if len(res.BackedUp) != 1 || res.BackedUp[0] != "repo.yaml" {
			t.Errorf("backed_up = %v, want [repo.yaml]", res.BackedUp)
		}
		if got := fileText(t, filepath.Join(backup, "repo.yaml")); got != mine {
			t.Errorf("backup = %q, want the original %q", got, mine)
		}
		got := fileText(t, file)
		for _, want := range []string{"# mine", "alias: other", "alias: p72", "parent: ~/work", "dir: prod-7.2"} {
			if !strings.Contains(got, want) {
				t.Errorf("repo.yaml lacks %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "/home/alice") {
			t.Errorf("repo.yaml holds a path of the source home:\n%s", got)
		}
	})

	t.Run("no-store-yet", func(t *testing.T) {
		s, file := newStore(t, "")
		backup := filepath.Join(t.TempDir(), "backup")
		res, err := Import(exportCtx(file), importReq(s.Home, backup, bundledProfile))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Changes) != 1 || res.Changes[0].Action != "add" {
			t.Fatalf("changes = %+v, want one add", res.Changes)
		}
		// There was nothing to back up, so no copy and no folder.
		if _, err := os.Lstat(backup); err == nil || len(res.BackedUp) != 0 {
			t.Errorf("a backup was made of a file that did not exist (%v, %v)", res.BackedUp, err)
		}
		if got := fileText(t, file); !strings.Contains(got, "parent: ~/work") {
			t.Errorf("repo.yaml = %q", got)
		}
	})

	t.Run("absolute-parent-outside-home", func(t *testing.T) {
		s, file := newStore(t, "")
		yaml := "schema: 1\nprofiles:\n  - alias: srv\n    parent: /srv/code\n    dir: tool\n    project: tools\n  - alias: mine\n    parent: ~/work\n    dir: mine\n    project: tools\n"
		res, err := Import(exportCtx(file), importReq(s.Home, filepath.Join(t.TempDir(), "b"), yaml))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("warnings = %v, want none", res.Warnings)
		}
		if len(res.Changes) < 1 || res.Changes[0].Subject != "srv" || res.Changes[0].Note != "absolute path kept: /srv/code/tool" {
			t.Errorf("changes = %+v, want the srv change to carry `absolute path kept: /srv/code/tool`", res.Changes)
		}
		if got := fileText(t, file); !strings.Contains(got, "parent: /srv/code") {
			t.Errorf("the absolute parent was rewritten:\n%s", got)
		}
		if len(res.Changes) != 2 {
			t.Errorf("changes = %+v, want two adds", res.Changes)
		}
	})

	t.Run("empty-backup-dir-fails-without-writing", func(t *testing.T) {
		s, file := newStore(t, "schema: 1\nprofiles: []\n")
		before := fileText(t, file)
		if _, err := Import(exportCtx(file), importReq(s.Home, "", bundledProfile)); err == nil {
			t.Fatalf("an import with a profile to add and no backup folder succeeded")
		}
		if got := fileText(t, file); got != before {
			t.Errorf("repo.yaml changed without a backup folder:\n%s", got)
		}
	})

	t.Run("alias-collision-adds-without-the-alias", func(t *testing.T) {
		s, file := newStore(t, "schema: 1\nprofiles:\n  - alias: p72\n    parent: ~/work\n    dir: somewhere-else\n    project: other\n")
		res, err := Import(exportCtx(file), importReq(s.Home, filepath.Join(t.TempDir(), "b"), bundledProfile))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Changes) != 1 || res.Changes[0].Action != "add" ||
			res.Changes[0].Note != "alias p72 is used by somewhere-else; added without an alias" {
			t.Errorf("changes = %+v, want one add noting the lost alias", res.Changes)
		}
		got := fileText(t, file)
		if strings.Count(got, "alias: p72") != 1 || !strings.Contains(got, "somewhere-else") {
			t.Errorf("repo.yaml:\n%s\nwant the registered profile to keep p72 and the new one to have no alias", got)
		}
	})

	t.Run("no-repo-yaml-in-bundle", func(t *testing.T) {
		s, file := newStore(t, "")
		res, err := Import(exportCtx(file), importReq(s.Home, "", ""))
		if err != nil || len(res.Changes) != 0 {
			t.Errorf("Import = %+v, %v, want an empty result", res, err)
		}
	})

	t.Run("dry-run-writes-nothing", func(t *testing.T) {
		s, file := newStore(t, "")
		req := importReq(s.Home, filepath.Join(t.TempDir(), "b"), bundledProfile)
		req.DryRun = true
		res, err := Import(exportCtx(file), req)
		if err != nil || len(res.Changes) != 1 || res.Changes[0].Action != "add" {
			t.Fatalf("Import = %+v, %v", res, err)
		}
		if _, err := os.Lstat(file); err == nil {
			t.Errorf("a dry run created repo.yaml")
		}
	})

	t.Run("refusals", func(t *testing.T) {
		s, file := newStore(t, "")
		if _, err := Import(exportCtx(file), importReq("", "x", bundledProfile)); err == nil {
			t.Errorf("a request without a target home was served")
		}
		if _, err := Import(exportCtx(""), importReq(s.Home, "x", bundledProfile)); err == nil {
			t.Errorf("an import without MW_ADDON_CONFIG was served")
		}
		if _, err := Import(exportCtx(file), importReq(s.Home, "x", "profiles: [unclosed")); err == nil {
			t.Errorf("a repo.yaml that does not parse was imported")
		}
	})
}
