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

// importProfiles is Import with the checkout lines (Kind "repo", which say what
// became of a missing directory) left out: these tests are about the profiles.
// The clone half has its own tests (clone_import_test.go).
func importProfiles(ctx addonsdk.Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
	res, err := Import(ctx, req)
	kept := res.Changes[:0:0]
	for _, ch := range res.Changes {
		if ch.Kind != "repo" {
			kept = append(kept, ch)
		}
	}
	res.Changes = kept
	return res, err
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
		res, err := importProfiles(exportCtx(file), importReq(s.Home, backup, bundledProfile))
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
		res, err := importProfiles(exportCtx(file), importReq(s.Home, backup, bundledProfile))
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
		res, err := importProfiles(exportCtx(file), importReq(s.Home, backup, bundledProfile))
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
		res, err := importProfiles(exportCtx(file), importReq(s.Home, filepath.Join(t.TempDir(), "b"), yaml))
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
		res, err := importProfiles(exportCtx(file), importReq(s.Home, filepath.Join(t.TempDir(), "b"), bundledProfile))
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
		res, err := importProfiles(exportCtx(file), importReq(s.Home, "", ""))
		if err != nil || len(res.Changes) != 0 {
			t.Errorf("Import = %+v, %v, want an empty result", res, err)
		}
	})

	t.Run("dry-run-writes-nothing", func(t *testing.T) {
		s, file := newStore(t, "")
		req := importReq(s.Home, filepath.Join(t.TempDir(), "b"), bundledProfile)
		req.DryRun = true
		res, err := importProfiles(exportCtx(file), req)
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

// TestRepoImportTrees (D-21): a profile whose working tree travelled in the bundle
// (req.Trees names it) is never cloned and gets no clone or skip line; the add-on
// reports where it lives, whether or not the folder exists, and the core decides.
// A profile that is not named still follows the clone and skip rules.
func TestRepoImportTrees(t *testing.T) {
	const noRemote = "schema: 1\nprofiles:\n  - alias: solo\n    parent: ~/work\n    dir: solo\n    project: solo\n"
	const withRemote = "schema: 1\nprofiles:\n  - alias: solo\n    parent: ~/work\n    dir: solo\n    project: solo\n    remote: file:///nonexistent/solo.git\n    ref: main\n"
	repoChanges := func(res protocol.ImportResult) []protocol.Change {
		var out []protocol.Change
		for _, ch := range res.Changes {
			if ch.Kind == "repo" {
				out = append(out, ch)
			}
		}
		return out
	}

	t.Run("named-and-missing-is-not-cloned-or-skipped", func(t *testing.T) {
		for name, yaml := range map[string]string{"no remote": noRemote, "with remote": withRemote} {
			s, file := newStore(t, "")
			req := importReq(s.Home, filepath.Join(t.TempDir(), "b"), yaml)
			req.Trees = []string{"solo"}
			req.Yes = true // a clone of a missing folder would be tried
			res, err := Import(exportCtx(file), req)
			if err != nil {
				t.Fatalf("%s: Import: %v", name, err)
			}
			if got := repoChanges(res); len(got) != 0 {
				t.Errorf("%s: repo changes = %+v, want none for a restored tree", name, got)
			}
			want := filepath.Join(s.Home, "work", "solo")
			if len(res.Trees) != 1 || res.Trees[0].ID != "solo" || res.Trees[0].Path != want {
				t.Errorf("%s: trees = %+v, want solo at %s", name, res.Trees, want)
			}
			if got := changeFor(res, "solo"); got.Action != "add" {
				t.Errorf("%s: profile change = %+v, want the add line to stay", name, got)
			}
			if _, err := os.Lstat(want); err == nil {
				t.Errorf("%s: the add-on made %s", name, want)
			}
		}
	})

	t.Run("named-and-existing-is-reported-and-left-alone", func(t *testing.T) {
		s, file := newStore(t, "")
		folder := filepath.Join(s.Home, "work", "solo")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		req := importReq(s.Home, filepath.Join(t.TempDir(), "b"), withRemote)
		req.Trees = []string{"solo"}
		res, err := Import(exportCtx(file), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Trees) != 1 || res.Trees[0].Path != folder {
			t.Errorf("trees = %+v, want solo at %s", res.Trees, folder)
		}
		got := repoChanges(res)
		if len(got) != 1 || got[0].Action != "same" || got[0].Note != "directory exists; kept" {
			t.Errorf("repo changes = %+v, want the existing-folder line", got)
		}
	})

	t.Run("dry-run-still-reports-the-target", func(t *testing.T) {
		s, file := newStore(t, "")
		req := importReq(s.Home, filepath.Join(t.TempDir(), "b"), noRemote)
		req.Trees, req.DryRun = []string{"solo"}, true
		res, err := Import(exportCtx(file), req)
		if err != nil || len(res.Trees) != 1 || len(repoChanges(res)) != 0 {
			t.Fatalf("Import = %+v, %v", res, err)
		}
	})

	t.Run("not-named-follows-the-clone-and-skip-rules", func(t *testing.T) {
		s, file := newStore(t, "")
		req := importReq(s.Home, filepath.Join(t.TempDir(), "b"), noRemote)
		req.Trees = []string{"another"}
		res, err := Import(exportCtx(file), req)
		if err != nil {
			t.Fatal(err)
		}
		got := repoChanges(res)
		if len(got) != 1 || got[0].Action != "skip" || got[0].Note != "no remote — copy the folder yourself" {
			t.Errorf("repo changes = %+v, want the no-remote skip", got)
		}
		if len(res.Trees) != 0 {
			t.Errorf("trees = %+v, want none for a tree nobody asked about", res.Trees)
		}
	})

	t.Run("no-trees-requested-changes-nothing", func(t *testing.T) {
		s, file := newStore(t, "")
		res, err := Import(exportCtx(file), importReq(s.Home, filepath.Join(t.TempDir(), "b"), noRemote))
		if err != nil || len(res.Trees) != 0 {
			t.Fatalf("Import = %+v, %v", res, err)
		}
	})
}

// portableCtx is an add-on context with the given addons.repo.settings JSON and a
// state directory.
func portableCtx(file, stateDir, settings string) addonsdk.Context {
	return addonsdk.Context{Addon: "repo", AddonConfig: file, StateDir: stateDir, Settings: json.RawMessage(settings)}
}

// writeFile writes content at path, creating the folders above it.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// payloadOf returns the data of the payload file named name.
func payloadOf(t *testing.T, res protocol.ExportResult, name string) string {
	t.Helper()
	for _, f := range res.Files {
		if f.Path == name {
			return string(f.Data)
		}
	}
	t.Fatalf("the export holds no %s (files: %+v)", name, res.Files)
	return ""
}

// TestRepoPortable (D-11, D-26, D-03, MIG-02, MIG-04): the path and history
// conversions that make a move land in the right folders. Export writes parents
// as {work_root}/..., ~/... or leaves them absolute with a warning and never
// rewrites the user's own files; the secret references name lines of the payload
// that was sent; import decodes against another home and work root; the
// recent-jump history round-trips and the target's own entries win.
func TestRepoPortable(t *testing.T) {
	t.Run("export-parents", func(t *testing.T) {
		s, file := newStore(t, "schema: 1\nprofiles:\n"+
			"  - alias: a\n    parent: ~/src\n    dir: a-dir\n    project: p\n"+
			"  - alias: sub\n    parent: ~/src/deeper\n    dir: sub-dir\n    project: p\n"+
			"  - alias: h\n    parent: ~/other\n    dir: h-dir\n    project: p\n"+
			"  - alias: abs\n    parent: /srv/code\n    dir: abs-dir\n    project: p\n")
		before := fileText(t, file)
		res, err := Export(portableCtx(file, "", `{"work_root":"`+s.Home+`/src"}`), protocol.ExportRequest{Schema: 1, Home: s.Home})
		if err != nil {
			t.Fatal(err)
		}
		payload := payloadOf(t, res, "repo.yaml")
		for _, want := range []string{"parent: '{work_root}'", "parent: '{work_root}/deeper'", "parent: ~/other", "parent: /srv/code"} {
			if !strings.Contains(payload, want) {
				t.Errorf("payload lacks %q:\n%s", want, payload)
			}
		}
		if strings.Contains(payload, s.Home) {
			t.Errorf("payload holds the source home:\n%s", payload)
		}
		if got := fileText(t, file); got != before {
			t.Errorf("export rewrote the user's repo.yaml:\n%s", got)
		}
		warn := "profile abs: /srv/code/abs-dir is outside HOME and the work root; it stays absolute"
		if len(res.Warnings) != 1 || res.Warnings[0] != warn {
			t.Errorf("warnings = %q, want only %q", res.Warnings, warn)
		}
	})

	t.Run("export-untouched-when-nothing-to-rewrite", func(t *testing.T) {
		const mine = "# mine\nschema: 1\n\nprofiles:\n  - alias: abs\n    parent: /srv/code\n    dir: abs-dir\n    project: p\n"
		s, file := newStore(t, mine)
		res, err := Export(portableCtx(file, "", `{}`), protocol.ExportRequest{Schema: 1, Home: s.Home})
		if err != nil {
			t.Fatal(err)
		}
		if got := payloadOf(t, res, "repo.yaml"); got != mine {
			t.Errorf("payload differs from a file with nothing to rewrite:\n%s", got)
		}
	})

	t.Run("secret-refs-name-lines-of-the-payload", func(t *testing.T) {
		// Blank lines and a comment above the credential profile: the encoder drops
		// the blank lines, so the remote sits on another line of the payload than of
		// the user's file.
		s, file := newStore(t, "schema: 1\nprofiles:\n\n\n  # the production checkout\n"+
			"  - alias: cred\n    parent: ~/work\n    dir: cred-dir\n    project: prod\n    remote: "+credentialRemote+"\n"+
			"  - alias: plain\n    parent: ~/work\n    dir: plain-dir\n    project: prod\n    remote: git@example.com:team/p.git\n")
		userLine := lineOf(t, fileText(t, file), credentialRemote)
		res, err := Export(portableCtx(file, "", `{}`), protocol.ExportRequest{Schema: 1, Home: s.Home})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Secrets) != 1 {
			t.Fatalf("secrets = %+v, want exactly one for the one credential", res.Secrets)
		}
		var n int
		if _, err := fmt.Sscanf(res.Secrets[0].Where, "line %d", &n); err != nil {
			t.Fatalf("where %q: %v", res.Secrets[0].Where, err)
		}
		payload := payloadOf(t, res, "repo.yaml")
		if got := lineOf(t, payload, credentialRemote); got != n {
			t.Errorf("where names line %d, the credential is on line %d of the payload", n, got)
		}
		if n == userLine {
			t.Errorf("the fixture is wrong: the credential is on line %d of both files", n)
		}
	})

	t.Run("import-decodes-against-the-target", func(t *testing.T) {
		const bundle = "schema: 1\nprofiles:\n" +
			"  - alias: w\n    parent: '{work_root}'\n    dir: w-dir\n    project: p\n" +
			"  - alias: sub\n    parent: '{work_root}/deeper'\n    dir: sub-dir\n    project: p\n" +
			"  - alias: h\n    parent: ~/other\n    dir: h-dir\n    project: p\n" +
			"  - alias: abs\n    parent: /srv/code\n    dir: abs-dir\n    project: p\n" +
			"  - alias: odd\n    parent: '{other}/x'\n    dir: odd-dir\n    project: p\n" +
			"  - alias: rel\n    parent: relative/x\n    dir: rel-dir\n    project: p\n"
		s, file := newStore(t, "")
		res, err := importProfiles(portableCtx(file, "", `{"work_root":"~/code"}`), importReq(s.Home, filepath.Join(t.TempDir(), "b"), bundle))
		if err != nil {
			t.Fatal(err)
		}
		got := fileText(t, file)
		for _, want := range []string{"parent: ~/code # folder that holds the checkout\n", "parent: ~/code/deeper", "parent: ~/other", "parent: /srv/code"} {
			if !strings.Contains(got, want) {
				t.Errorf("repo.yaml lacks %q:\n%s", want, got)
			}
		}
		for _, bad := range []string{"{work_root}", "{other}", "alias: odd"} {
			if strings.Contains(got, bad) {
				t.Errorf("repo.yaml holds %q:\n%s", bad, got)
			}
		}
		notes := map[string]string{}
		actions := map[string]string{}
		for _, ch := range res.Changes {
			notes[ch.Subject], actions[ch.Subject] = ch.Note, ch.Action
		}
		if actions["odd"] != "skip" || notes["odd"] != "unknown path form {other}/x" {
			t.Errorf("odd: %q %q, want a skip naming the path form", actions["odd"], notes["odd"])
		}
		if notes["abs"] != "absolute path kept: /srv/code/abs-dir" || actions["abs"] != "add" {
			t.Errorf("abs: %q %q, want an add that names the absolute path", actions["abs"], notes["abs"])
		}
		if notes["w"] != "" || actions["w"] != "add" {
			t.Errorf("w: %q %q, want a plain add", actions["w"], notes["w"])
		}
		wantWarn := "profiles from the bundle's work root were placed under ~/code"
		found := false
		for _, w := range res.Warnings {
			if w == wantWarn {
				found = true
			}
		}
		if !found {
			t.Errorf("warnings = %q, want %q", res.Warnings, wantWarn)
		}
	})

	t.Run("import-work-root-override-and-default", func(t *testing.T) {
		const bundle = "schema: 1\nprofiles:\n  - alias: w\n    parent: '{work_root}'\n    dir: w-dir\n    project: p\n"
		for _, c := range []struct {
			name, settings, override, parent string
		}{
			{"setting", `{"work_root":"~/code"}`, "", "~/code"},
			{"default", `{}`, "", "~/work"},
			{"override", `{"work_root":"~/code"}`, "OVERRIDE/elsewhere", "~/elsewhere"},
			{"override-outside-home", `{}`, "/srv/work", "/srv/work"},
		} {
			t.Run(c.name, func(t *testing.T) {
				s, file := newStore(t, "")
				req := importReq(s.Home, filepath.Join(t.TempDir(), "b"), bundle)
				if c.override != "" {
					req.WorkRootOverride = strings.Replace(c.override, "OVERRIDE", s.Home, 1)
				}
				if _, err := Import(portableCtx(file, "", c.settings), req); err != nil {
					t.Fatal(err)
				}
				if got := fileText(t, file); !strings.Contains(got, "parent: "+c.parent+" # folder that holds the checkout\n") {
					t.Errorf("repo.yaml lacks `parent: %s`:\n%s", c.parent, got)
				}
			})
		}
	})

	t.Run("recent-round-trip-and-existing-wins", func(t *testing.T) {
		src, srcFile := newStore(t, "schema: 1\nprofiles:\n  - alias: w\n    parent: ~/src\n    dir: w-dir\n    project: p\n")
		srcState := t.TempDir()
		inWork, inHome, outside := filepath.Join(src.Home, "src", "w-dir"), filepath.Join(src.Home, "notes"), "/srv/code/x"
		writeFile(t, recentPath(srcState), fmt.Sprintf(`{"version":1,"last_used":{%q:"2026-05-01T10:00:00Z",%q:"2026-05-02T10:00:00Z",%q:"2026-05-03T10:00:00Z"}}`, inWork, inHome, outside))
		before := fileText(t, recentPath(srcState))
		res, err := Export(portableCtx(srcFile, srcState, `{"work_root":"`+src.Home+`/src"}`), protocol.ExportRequest{Schema: 1, Home: src.Home})
		if err != nil {
			t.Fatal(err)
		}
		recent := payloadOf(t, res, "recent.json")
		for _, want := range []string{`"{work_root}/w-dir"`, `"~/notes"`, `"/srv/code/x"`} {
			if !strings.Contains(recent, want) {
				t.Errorf("recent.json lacks %s:\n%s", want, recent)
			}
		}
		if strings.Contains(recent, src.Home) {
			t.Errorf("recent.json holds the source home:\n%s", recent)
		}
		if got := fileText(t, recentPath(srcState)); got != before {
			t.Errorf("export rewrote the user's recent.json")
		}

		// The target already has an entry for the work-root checkout (newer than the
		// bundle's) and none of the others.
		dst, dstFile := newStore(t, "")
		dstState := t.TempDir()
		mine := filepath.Join(dst.Home, "code", "w-dir")
		writeFile(t, recentPath(dstState), fmt.Sprintf(`{"version":1,"last_used":{%q:"2030-01-01T00:00:00Z"}}`, mine))
		backup := filepath.Join(t.TempDir(), "b")
		req := importReq(dst.Home, backup, string(res.Files[0].Data))
		req.Files = append(req.Files, protocol.PayloadFile{Path: "recent.json", Data: []byte(recent)})

		// A dry run counts and writes nothing.
		dry := req
		dry.DryRun = true
		dres, err := importProfiles(portableCtx(dstFile, dstState, `{"work_root":"~/code"}`), dry)
		if err != nil {
			t.Fatal(err)
		}
		if got := changeFor(dres, "recent history"); got.Action != "add" || got.Note != "2 entries" {
			t.Errorf("dry run change = %+v, want an add of 2 entries", got)
		}
		if _, err := os.Lstat(backup); err == nil {
			t.Errorf("a dry run made a backup")
		}
		if got := fileText(t, recentPath(dstState)); !strings.Contains(got, "2030-01-01") || strings.Contains(got, "notes") {
			t.Errorf("a dry run changed recent.json:\n%s", got)
		}

		ires, err := importProfiles(portableCtx(dstFile, dstState, `{"work_root":"~/code"}`), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := changeFor(ires, "recent history"); got.Action != "add" || got.Note != "2 entries" {
			t.Errorf("change = %+v, want an add of 2 entries", got)
		}
		got := fileText(t, recentPath(dstState))
		for _, want := range []string{mine, "2030-01-01T00:00:00Z", filepath.Join(dst.Home, "notes"), "/srv/code/x"} {
			if !strings.Contains(got, want) {
				t.Errorf("recent.json lacks %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "2026-05-01") || strings.Contains(got, src.Home) {
			t.Errorf("the bundle's entry replaced the target's, or the source home leaked:\n%s", got)
		}
		if old := fileText(t, filepath.Join(backup, "recent.json")); !strings.Contains(old, "2030-01-01") || strings.Contains(old, "notes") {
			t.Errorf("backup of recent.json = %q, want the file as it was", old)
		}

		// Importing again adds nothing: unchanged, no second backup, no rewrite.
		snapshot := fileText(t, recentPath(dstState))
		_ = os.RemoveAll(backup)
		again, err := importProfiles(portableCtx(dstFile, dstState, `{"work_root":"~/code"}`), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := changeFor(again, "recent history"); got.Action != "same" {
			t.Errorf("second import change = %+v, want same", got)
		}
		if _, err := os.Lstat(backup); err == nil {
			t.Errorf("a second import made a backup")
		}
		if fileText(t, recentPath(dstState)) != snapshot {
			t.Errorf("a second import rewrote recent.json")
		}
	})

	t.Run("dry-run-leaves-repo-yaml-and-folder-as-they-were", func(t *testing.T) {
		const mine = "# mine\nschema: 1\nprofiles:\n  - alias: other\n    parent: ~/work\n    dir: other\n    project: o\n"
		s, file := newStore(t, mine)
		dir := filepath.Dir(file)
		list := func() string {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			return strings.Join(names, ",")
		}
		before := list()
		backup := filepath.Join(t.TempDir(), "b")
		req := importReq(s.Home, backup, bundledProfile)
		req.DryRun = true
		res, err := importProfiles(portableCtx(file, "", `{}`), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Changes) != 1 || res.Changes[0].Action != "add" || res.Changes[0].Subject != "p72" {
			t.Errorf("changes = %+v, want the add of p72", res.Changes)
		}
		if len(res.BackedUp) != 1 || res.BackedUp[0] != "repo.yaml" {
			t.Errorf("backed_up = %v, want repo.yaml named as what a real run would copy", res.BackedUp)
		}
		if got := fileText(t, file); got != mine {
			t.Errorf("repo.yaml changed under a dry run:\n%s", got)
		}
		if after := list(); after != before {
			t.Errorf("the config folder holds %q after a dry run, was %q (a lock file?)", after, before)
		}
		if _, err := os.Lstat(backup); err == nil {
			t.Errorf("a dry run made a backup folder")
		}
	})
}

// lineOf is the 1-based line of text that contains sub.
func lineOf(t *testing.T, text, sub string) int {
	t.Helper()
	for i, l := range strings.Split(text, "\n") {
		if strings.Contains(l, sub) {
			return i + 1
		}
	}
	t.Fatalf("no line holds %q in:\n%s", sub, text)
	return 0
}

// changeFor is the change of res whose subject is subject (zero when absent).
func changeFor(res protocol.ImportResult, subject string) protocol.Change {
	for _, ch := range res.Changes {
		if ch.Subject == subject {
			return ch
		}
	}
	return protocol.Change{}
}
