package rbtaddon

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// lcWorld is one machine: a home, the add-on's config directory and state
// directory under it, and a folder for the import's backups.
type lcWorld struct {
	home, cfg, state, backup string
	ctx                      addonsdk.Context
}

func newLCWorld(t *testing.T) *lcWorld {
	t.Helper()
	home := t.TempDir()
	w := &lcWorld{
		home:   home,
		cfg:    filepath.Join(home, ".config", "my-workspace"),
		state:  filepath.Join(home, ".local", "state", "my-workspace"),
		backup: filepath.Join(t.TempDir(), "backups"),
	}
	for _, d := range []string{w.cfg, w.state} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.ctx = addonsdk.Context{Addon: "rbt", AddonConfig: filepath.Join(w.cfg, "rbt.yaml"), ConfigDir: w.cfg, StateDir: w.state}
	return w
}

// paths of the add-on's own files on this machine.
func (w *lcWorld) rbtYAML() string     { return w.ctx.AddonConfig }
func (w *lcWorld) reviewsYAML() string { return filepath.Join(w.cfg, "rbt.reviews.yaml") }
func (w *lcWorld) stateJSON() string   { return statePath(w.state) }
func (w *lcWorld) cookie() string      { return filepath.Join(w.home, ".rbtools-cookies") }

func (w *lcWorld) put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// slurp is the file's text, "" when it does not exist.
func slurp(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const lcBundleRbt = `schema: 1
default: work
profiles:
  - name: work
    server: https://rb.example.com
    repository: main
    extra:
      - --depends-on=12
  - name: other
    server: https://rb2.example.com
links:
  - repo: p72
    profile: work
  - repo: p7*
    profile: other
`

const lcBundleReviews = `schema: 1
bugs:
  - id: JIRA-1
    title: the thing
requests:
  - alias: p72-fix
    server: https://rb.example.com
    id: 4567
    bugs:
      - JIRA-1
`

const lcBundleState = `{
  "version": 1,
  "declined_links": {
    "web": "2026-11-20T10:00:00Z"
  }
}
`

// lcFiles is the payload of a whole export: the three files as stored.
func lcFiles() []protocol.PayloadFile {
	return []protocol.PayloadFile{
		{Path: "rbt.yaml", Mode: 0o600, Data: []byte(lcBundleRbt)},
		{Path: "rbt.reviews.yaml", Mode: 0o600, Data: []byte(lcBundleReviews)},
		{Path: "state.json", Mode: 0o600, Data: []byte(lcBundleState)},
	}
}

func (w *lcWorld) exportReq(extras ...string) protocol.ExportRequest {
	return protocol.ExportRequest{Schema: 1, Home: w.home, Extras: extras}
}

func (w *lcWorld) importReq(files []protocol.PayloadFile, dry bool) protocol.ImportRequest {
	return protocol.ImportRequest{
		Schema: 1, PayloadSchema: payloadSchema,
		Target: protocol.Party{Home: w.home}, DryRun: dry, Yes: true,
		BackupDir: w.backup, Files: files,
	}
}

func (w *lcWorld) mustImport(t *testing.T, files []protocol.PayloadFile, dry bool) protocol.ImportResult {
	t.Helper()
	res, err := Import(w.ctx, w.importReq(files, dry))
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	return res
}

func fileOf(res protocol.ExportResult, path string) (protocol.PayloadFile, bool) {
	for _, f := range res.Files {
		if f.Path == path {
			return f, true
		}
	}
	return protocol.PayloadFile{}, false
}

func changeOf(res protocol.ImportResult, kind, subject string) (protocol.Change, bool) {
	for _, c := range res.Changes {
		if c.Kind == kind && c.Subject == subject {
			return c, true
		}
	}
	return protocol.Change{}, false
}

func wantChange(t *testing.T, res protocol.ImportResult, kind, subject, action, noteHas string) {
	t.Helper()
	c, ok := changeOf(res, kind, subject)
	if !ok {
		t.Errorf("no %s %q change in %+v", kind, subject, res.Changes)
		return
	}
	if c.Action != action || !strings.Contains(c.Note, noteHas) {
		t.Errorf("%s %q: %s %q, want %s with note containing %q", kind, subject, c.Action, c.Note, action, noteHas)
	}
}

func TestExportWithoutExtrasNeverReadsTheCookie(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), lcBundleRbt)
	w.put(t, w.cookie(), "rb.example.com\tFALSE\t/\tFALSE\t0\trbsessionid\tSECRETVALUE\n")
	res, err := Export(w.ctx, w.exportReq())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fileOf(res, cookiePayloadPath); ok {
		t.Errorf("the cookie is in Files without the extra")
	}
	for _, f := range res.Files {
		if strings.Contains(string(f.Data), "SECRETVALUE") {
			t.Errorf("cookie bytes in %s", f.Path)
		}
	}
	for _, s := range res.Secrets {
		if s.Kind == "cookie" {
			t.Errorf("a cookie secret is declared without the extra: %+v", s)
		}
	}
	if strings.Contains(res.Summary, "cookie") {
		t.Errorf("summary %q mentions cookies", res.Summary)
	}
}

func TestExportIgnoresExtrasItDoesNotKnow(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), lcBundleRbt)
	w.put(t, w.cookie(), "cookie-bytes")
	res, err := Export(w.ctx, w.exportReq("kube-contexts", "something-new"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fileOf(res, cookiePayloadPath); ok || len(res.Warnings) != 0 {
		t.Errorf("unknown extras changed the answer: files %d warnings %q", len(res.Files), res.Warnings)
	}
}

func TestExportCookieWithTheExtra(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), lcBundleRbt)
	const jar = "rb.example.com\tFALSE\t/\tFALSE\t0\trbsessionid\tSECRETVALUE\n"
	w.put(t, w.cookie(), jar)
	res, err := Export(w.ctx, w.exportReq(protocol.ExportExtraRbtCookies))
	if err != nil {
		t.Fatal(err)
	}
	f, ok := fileOf(res, cookiePayloadPath)
	if !ok {
		t.Fatalf("no %s in %+v", cookiePayloadPath, res.Files)
	}
	if f.Mode != 0o600 || string(f.Data) != jar {
		t.Errorf("cookie file mode %o data %q, want 0600 and the exact bytes", f.Mode, f.Data)
	}
	var cookies []protocol.SecretRef
	for _, s := range res.Secrets {
		if s.Kind == "cookie" {
			cookies = append(cookies, s)
		}
	}
	want := protocol.SecretRef{File: cookiePayloadPath, Where: "file", Kind: "cookie", Subject: "rbt cookies"}
	if len(cookies) != 1 || cookies[0] != want {
		t.Errorf("cookie secrets = %+v, want exactly %+v", cookies, want)
	}
	if !strings.HasSuffix(res.Summary, ", rbt cookies") {
		t.Errorf("summary %q does not end with \", rbt cookies\"", res.Summary)
	}
	if res.View != nil {
		for _, row := range res.View.Rows {
			if strings.Contains(strings.Join(row, " "), "SECRETVALUE") {
				t.Errorf("the view shows cookie content: %v", row)
			}
		}
	}
}

func TestExportCookieMissingWithTheExtraWarns(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), lcBundleRbt)
	res, err := Export(w.ctx, w.exportReq(protocol.ExportExtraRbtCookies))
	if err != nil {
		t.Fatalf("a missing cookie file is a warning, got error %v", err)
	}
	if _, ok := fileOf(res, cookiePayloadPath); ok {
		t.Errorf("a cookie file appeared from nothing")
	}
	if !slices.Contains(res.Warnings, "no rbt cookie file at ~/.rbtools-cookies; nothing packed") {
		t.Errorf("warnings = %q, want the missing-cookie warning", res.Warnings)
	}
}

func TestExportSecretLookingExtraIsDeclared(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n"+
		"    extra:\n      - --depends-on=12\n      - --password=hunter22\n")
	res, err := Export(w.ctx, w.exportReq())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Secrets) != 1 || res.Secrets[0].File != "rbt.yaml" || res.Secrets[0].Subject != "work" {
		t.Fatalf("secrets = %+v, want exactly one naming rbt.yaml and profile work", res.Secrets)
	}
	f, _ := fileOf(res, "rbt.yaml")
	var n int
	if _, err := fmt.Sscanf(res.Secrets[0].Where, "line %d", &n); err != nil || n < 1 || !strings.Contains(strings.Split(string(f.Data), "\n")[n-1], "--password") {
		t.Errorf("where %q does not point at the --password line of the payload", res.Secrets[0].Where)
	}
	all := []string{res.Summary, res.Secrets[0].Where, res.Secrets[0].Subject, res.Secrets[0].Kind}
	all = append(all, res.Warnings...)
	if res.View != nil {
		all = append(all, res.View.Header...)
		for _, row := range res.View.Rows {
			all = append(all, row...)
		}
	}
	for _, text := range all {
		if strings.Contains(text, "hunter22") {
			t.Errorf("the password value leaked into %q", text)
		}
	}
}

func TestExportCarriesTheFilesAsStored(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), lcBundleRbt)
	w.put(t, w.reviewsYAML(), lcBundleReviews)
	w.put(t, w.stateJSON(), lcBundleState)
	res, err := Export(w.ctx, w.exportReq())
	if err != nil {
		t.Fatal(err)
	}
	if res.Schema != 1 || res.PayloadSchema != payloadSchema {
		t.Errorf("schema %d payload_schema %d", res.Schema, res.PayloadSchema)
	}
	for path, want := range map[string]string{"rbt.yaml": lcBundleRbt, "rbt.reviews.yaml": lcBundleReviews, "state.json": lcBundleState} {
		f, ok := fileOf(res, path)
		if !ok || string(f.Data) != want || f.Mode != 0o600 {
			t.Errorf("%s: present %v mode %o data differs %v", path, ok, f.Mode, string(f.Data) != want)
		}
	}
	if want := "2 profiles, 2 links, 1 review requests, 1 bugs"; res.Summary != want {
		t.Errorf("summary %q, want %q", res.Summary, want)
	}
	if res.View == nil || !reflect.DeepEqual(res.View.Header, []string{"kind", "name", "server", "detail"}) {
		t.Fatalf("view = %+v, want the header kind name server detail", res.View)
	}
	kinds := map[string]int{}
	for _, row := range res.View.Rows {
		kinds[row[0]]++
	}
	if kinds["profile"] != 2 || kinds["link"] != 2 || kinds["request"] != 1 {
		t.Errorf("view rows by kind = %v, want 2 profiles, 2 links, 1 request", kinds)
	}
}

func TestExportNothingToSend(t *testing.T) {
	w := newLCWorld(t)
	res, err := Export(w.ctx, w.exportReq())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 0 || res.Summary != "0 profiles, 0 links, 0 review requests, 0 bugs" {
		t.Errorf("files %d summary %q, want nothing", len(res.Files), res.Summary)
	}
}

func TestExportRefusesWhatItCannotRead(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), "schema: 1\nprofiles: [unclosed\n")
	if _, err := Export(w.ctx, w.exportReq()); err == nil || !strings.Contains(err.Error(), "rbt.yaml") {
		t.Errorf("an rbt.yaml that does not parse gave %v, want an error naming it", err)
	}
	w2 := newLCWorld(t)
	w2.put(t, w2.rbtYAML(), lcBundleRbt)
	w2.put(t, w2.reviewsYAML(), "schema: 1\nrequests: [unclosed\n")
	if _, err := Export(w2.ctx, w2.exportReq()); err == nil || !strings.Contains(err.Error(), "rbt.reviews.yaml") {
		t.Errorf("a reviews file that does not parse gave %v, want an error naming it", err)
	}
	if _, err := Export(w.ctx, protocol.ExportRequest{Schema: 1, Home: "relative"}); err == nil {
		t.Errorf("a relative home was accepted")
	}
}

func TestWriteCookieIfAbsent(t *testing.T) {
	const jar = "rb.example.com\tFALSE\t/\tFALSE\t0\trbsessionid\tNEWVALUE\n"

	t.Run("absent is written with mode 0600 and the exact bytes", func(t *testing.T) {
		home := t.TempDir()
		written, err := writeCookieIfAbsent(home, []byte(jar))
		if err != nil || !written {
			t.Fatalf("written %v err %v", written, err)
		}
		fi, err := os.Lstat(filepath.Join(home, ".rbtools-cookies"))
		if err != nil || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
			t.Fatalf("file %v err %v, want a regular file with mode 0600", fi, err)
		}
		if got := slurp(t, filepath.Join(home, ".rbtools-cookies")); got != jar {
			t.Errorf("content %q", got)
		}
	})

	t.Run("a regular file is kept", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".rbtools-cookies")
		if err := os.WriteFile(path, []byte("OLDVALUE"), 0o640); err != nil {
			t.Fatal(err)
		}
		written, err := writeCookieIfAbsent(home, []byte(jar))
		if err != nil || written {
			t.Fatalf("written %v err %v, want kept", written, err)
		}
		if got := slurp(t, path); got != "OLDVALUE" {
			t.Errorf("the existing login was changed to %q", got)
		}
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
			t.Errorf("mode changed to %o", fi.Mode().Perm())
		}
	})

	t.Run("a dangling symlink is kept and its target never created", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".rbtools-cookies")
		target := filepath.Join(home, "elsewhere", "jar")
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		written, err := writeCookieIfAbsent(home, []byte(jar))
		if err != nil || written {
			t.Fatalf("written %v err %v, want kept", written, err)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Errorf("the symlink's target was created: %v", err)
		}
		if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the symlink was replaced: %v %v", fi, err)
		}
	})

	t.Run("a symlink to a file leaves that file alone", func(t *testing.T) {
		home := t.TempDir()
		target := filepath.Join(home, "real-jar")
		if err := os.WriteFile(target, []byte("OLDVALUE"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(home, ".rbtools-cookies")); err != nil {
			t.Fatal(err)
		}
		written, err := writeCookieIfAbsent(home, []byte(jar))
		if err != nil || written {
			t.Fatalf("written %v err %v, want kept", written, err)
		}
		if got := slurp(t, target); got != "OLDVALUE" {
			t.Errorf("the symlink target was written through: %q", got)
		}
	})

	t.Run("the legacy cookie file is never created", func(t *testing.T) {
		home := t.TempDir()
		if _, err := writeCookieIfAbsent(home, []byte(jar)); err != nil {
			t.Fatal(err)
		}
		entries, _ := os.ReadDir(home)
		for _, e := range entries {
			if e.Name() != ".rbtools-cookies" {
				t.Errorf("unexpected file %s in home", e.Name())
			}
		}
	})
}

func TestImportAddsEverythingToAFreshHome(t *testing.T) {
	w := newLCWorld(t)
	res := w.mustImport(t, lcFiles(), false)
	wantChange(t, res, "profile", "work", "add", "")
	wantChange(t, res, "profile", "other", "add", "")
	wantChange(t, res, "default", "work", "add", "")
	wantChange(t, res, "link", "p72", "add", "")
	wantChange(t, res, "link", "p7*", "add", "")
	wantChange(t, res, "bug", "JIRA-1", "add", "")
	wantChange(t, res, "alias", "p72-fix", "add", "")
	if c, ok := changeOf(res, "link offers", "declined link offers"); !ok || c.Action != "add" {
		t.Errorf("declined link offers change = %+v %v", c, ok)
	}

	// The data is usable through the same stores the commands use.
	file, _, err := (&ProfileStore{Path: w.rbtYAML()}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if file.Default != "work" || len(file.Profiles) != 2 || len(file.Links) != 2 {
		t.Errorf("rbt.yaml after import: default %q, %d profiles, %d links", file.Default, len(file.Profiles), len(file.Links))
	}
	if p, ok := file.find("work"); !ok || p.Server != "https://rb.example.com" || !slices.Equal(p.Extra, []string{"--depends-on=12"}) {
		t.Errorf("profile work = %+v", p)
	}
	recs, _, err := (&RecordStore{Path: w.reviewsYAML()}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if q, ok := recs.byAlias("p72-fix"); !ok || q.ID != 4567 || !slices.Equal(q.Bugs, []string{"JIRA-1"}) {
		t.Errorf("request p72-fix = %+v", q)
	}
	if b, ok := recs.bug("JIRA-1"); !ok || b.Title != "the thing" {
		t.Errorf("bug JIRA-1 = %+v", b)
	}
	st, err := LoadState(w.state)
	if err != nil || len(st.DeclinedLinks) != 1 {
		t.Errorf("state after import: %+v %v", st, err)
	}
}

func TestImportTwiceChangesNothing(t *testing.T) {
	w := newLCWorld(t)
	w.mustImport(t, lcFiles(), false)
	before := map[string]string{}
	for _, p := range []string{w.rbtYAML(), w.reviewsYAML(), w.stateJSON()} {
		before[p] = slurp(t, p)
	}
	w.backup = filepath.Join(t.TempDir(), "backups2")
	res := w.mustImport(t, lcFiles(), false)
	for _, c := range res.Changes {
		if c.Action != "same" {
			t.Errorf("second import: %+v, want only same", c)
		}
	}
	if len(res.Changes) == 0 {
		t.Errorf("the second import reported nothing at all")
	}
	for p, was := range before {
		if got := slurp(t, p); got != was {
			t.Errorf("%s changed by the second import", filepath.Base(p))
		}
	}
	if len(res.BackedUp) != 0 {
		t.Errorf("backed_up = %q, want none", res.BackedUp)
	}
	if _, err := os.Stat(w.backup); !os.IsNotExist(err) {
		t.Errorf("the second import made a backup folder: %v", err)
	}
}

func TestImportExistingWins(t *testing.T) {
	t.Run("a profile with another server is kept and the field is named", func(t *testing.T) {
		w := newLCWorld(t)
		const mine = "schema: 1\ndefault: other\nprofiles:\n  - name: work\n    server: https://mine.example.com\n    repository: main\n    extra:\n      - --depends-on=12\n  - name: other\n    server: https://rb2.example.com\n"
		w.put(t, w.rbtYAML(), mine)
		res := w.mustImport(t, lcFiles(), false)
		wantChange(t, res, "profile", "work", "keep", "server")
		wantChange(t, res, "profile", "other", "same", "")
		if got := slurp(t, w.rbtYAML()); !strings.Contains(got, "https://mine.example.com") || strings.Contains(got, "https://rb.example.com") {
			t.Errorf("the user's profile was changed:\n%s", got)
		}
		wantChange(t, res, "default", "work", "keep", "other")
		if file, _, _ := (&ProfileStore{Path: w.rbtYAML()}).Load(); file.Default != "other" {
			t.Errorf("default became %q, want the user's other", file.Default)
		}
	})

	t.Run("the default is taken only when there is none", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.rbtYAML(), "schema: 1\nprofiles:\n  - name: other\n    server: https://rb2.example.com\n")
		w.mustImport(t, lcFiles(), false)
		if file, _, _ := (&ProfileStore{Path: w.rbtYAML()}).Load(); file.Default != "work" {
			t.Errorf("default = %q, want work taken from the bundle", file.Default)
		}
	})

	t.Run("a link the user has is kept", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.rbtYAML(), "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n  - name: other\n    server: https://rb2.example.com\nlinks:\n  - repo: p72\n    profile: other\n")
		res := w.mustImport(t, lcFiles(), false)
		wantChange(t, res, "link", "p72", "keep", "work")
		wantChange(t, res, "link", "p7*", "add", "")
		if file, _, _ := (&ProfileStore{Path: w.rbtYAML()}).Load(); !slices.Contains(file.Links, Link{Repo: "p72", Profile: "other"}) || slices.Contains(file.Links, Link{Repo: "p72", Profile: "work"}) {
			t.Errorf("links = %+v, want the user's p72 -> other", file.Links)
		}
	})

	t.Run("an alias the user has on another review request is kept", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reviewsYAML(), "schema: 1\nrequests:\n  - alias: p72-fix\n    server: https://rb.example.com\n    id: 9\n")
		res := w.mustImport(t, lcFiles(), false)
		wantChange(t, res, "alias", "p72-fix", "keep", "bundle had https://rb.example.com #4567")
		recs, _, _ := (&RecordStore{Path: w.reviewsYAML()}).Load()
		if q, _ := recs.byAlias("p72-fix"); q.ID != 9 || len(recs.Requests) != 1 {
			t.Errorf("records after import: %+v, want only the user's p72-fix #9", recs.Requests)
		}
	})

	t.Run("a review request the user has under another alias is kept", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reviewsYAML(), "schema: 1\nrequests:\n  - alias: mine\n    server: https://RB.example.com:443/\n    id: 4567\n")
		res := w.mustImport(t, lcFiles(), false)
		wantChange(t, res, "alias", "p72-fix", "keep", "bundle had https://rb.example.com #4567")
		recs, _, _ := (&RecordStore{Path: w.reviewsYAML()}).Load()
		if _, ok := recs.byAlias("p72-fix"); ok || len(recs.Requests) != 1 {
			t.Errorf("records after import: %+v, want only the user's alias mine", recs.Requests)
		}
	})

	t.Run("a bug the user has is kept", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reviewsYAML(), "schema: 1\nbugs:\n  - id: JIRA-1\n    title: my words\n")
		res := w.mustImport(t, lcFiles(), false)
		wantChange(t, res, "bug", "JIRA-1", "keep", "title")
		recs, _, _ := (&RecordStore{Path: w.reviewsYAML()}).Load()
		if b, _ := recs.bug("JIRA-1"); b.Title != "my words" {
			t.Errorf("bug title = %q, want the user's", b.Title)
		}
	})

	t.Run("declined offers are united and the user's date wins", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.stateJSON(), `{"version":1,"declined_links":{"web":"2026-01-01T00:00:00Z","mine":"2026-02-02T00:00:00Z"}}`)
		w.mustImport(t, lcFiles(), false)
		st, err := LoadState(w.state)
		if err != nil || len(st.DeclinedLinks) != 2 || st.DeclinedLinks["web"].Year() != 2026 || st.DeclinedLinks["web"].Month() != 1 {
			t.Errorf("state = %+v %v, want web (January) and mine", st, err)
		}
	})
}

func TestImportDryRunWritesNothingAndReportsTheSame(t *testing.T) {
	const mine = "schema: 1\nprofiles:\n  - name: other\n    server: https://rb2.example.com\n"
	real, dry := newLCWorld(t), newLCWorld(t)
	real.put(t, real.rbtYAML(), mine)
	dry.put(t, dry.rbtYAML(), mine)

	want := real.mustImport(t, lcFiles(), false)
	got := dry.mustImport(t, lcFiles(), true)
	if !reflect.DeepEqual(got.Changes, want.Changes) {
		t.Errorf("dry run changes differ from the real run:\n dry  %+v\n real %+v", got.Changes, want.Changes)
	}
	if !reflect.DeepEqual(got.BackedUp, want.BackedUp) {
		t.Errorf("dry run backed_up %q, real %q", got.BackedUp, want.BackedUp)
	}
	if slurp(t, dry.rbtYAML()) != mine {
		t.Errorf("a dry run changed rbt.yaml")
	}
	for _, p := range []string{dry.reviewsYAML(), dry.stateJSON()} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("a dry run created %s", filepath.Base(p))
		}
	}
	if _, err := os.Stat(dry.backup); !os.IsNotExist(err) {
		t.Errorf("a dry run made backups")
	}
}

func TestImportBacksUpOnlyTheFilesItChanges(t *testing.T) {
	w := newLCWorld(t)
	const mine = "schema: 1\ndefault: work\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    repository: main\n    extra:\n      - --depends-on=12\n"
	w.put(t, w.rbtYAML(), mine)
	w.put(t, w.reviewsYAML(), lcBundleReviews)
	res := w.mustImport(t, lcFiles(), false)
	if got := slurp(t, filepath.Join(w.backup, "rbt.yaml")); got != mine {
		t.Errorf("backup of rbt.yaml = %q, want the file as it was", got)
	}
	if _, err := os.Stat(filepath.Join(w.backup, "rbt.reviews.yaml")); !os.IsNotExist(err) {
		t.Errorf("an unchanged reviews file was backed up")
	}
	if !slices.Equal(res.BackedUp, []string{"rbt.yaml"}) {
		t.Errorf("backed_up = %q, want just rbt.yaml", res.BackedUp)
	}
}

func TestImportCookie(t *testing.T) {
	const jar = "rb.example.com\tFALSE\t/\tFALSE\t0\trbsessionid\tNEWVALUE\n"
	files := append(lcFiles(), protocol.PayloadFile{Path: cookiePayloadPath, Mode: 0o600, Data: []byte(jar)})

	t.Run("written when the new machine has none", func(t *testing.T) {
		w := newLCWorld(t)
		res := w.mustImport(t, files, false)
		if got := slurp(t, w.cookie()); got != jar {
			t.Errorf("cookie = %q", got)
		}
		wantChange(t, res, "cookie", "rbt cookies", "add", "")
	})

	t.Run("an existing login is kept and reported as kept", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.cookie(), "OLDVALUE")
		res := w.mustImport(t, files, false)
		if got := slurp(t, w.cookie()); got != "OLDVALUE" {
			t.Errorf("cookie = %q, want the existing one", got)
		}
		wantChange(t, res, "cookie", "rbt cookies", "keep", "")
	})

	t.Run("a dry run reports it and writes nothing", func(t *testing.T) {
		w := newLCWorld(t)
		res := w.mustImport(t, files, true)
		if _, err := os.Lstat(w.cookie()); !os.IsNotExist(err) {
			t.Errorf("a dry run wrote the cookie: %v", err)
		}
		wantChange(t, res, "cookie", "rbt cookies", "add", "")
	})

	t.Run("a bundle without the cookie writes none", func(t *testing.T) {
		w := newLCWorld(t)
		w.mustImport(t, lcFiles(), false)
		if _, err := os.Lstat(w.cookie()); !os.IsNotExist(err) {
			t.Errorf("a cookie appeared without one in the bundle: %v", err)
		}
	})

	t.Run("a cookie under any other path is refused before anything is written", func(t *testing.T) {
		w := newLCWorld(t)
		for _, path := range []string{"cookies/other", "cookies/../x", ".rbtools-cookies", "cookies/rbtools-cookies/x"} {
			bad := append(lcFiles(), protocol.PayloadFile{Path: path, Data: []byte(jar)})
			if _, err := Import(w.ctx, w.importReq(bad, false)); err == nil {
				t.Errorf("path %q was accepted", path)
			}
		}
		for _, p := range []string{w.rbtYAML(), w.reviewsYAML(), w.stateJSON(), w.cookie()} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Errorf("a refused import wrote %s", filepath.Base(p))
			}
		}
	})
}

func TestImportChecksWhatArrivesFromAnotherMachine(t *testing.T) {
	t.Run("a profile that fails the profile checks is not imported", func(t *testing.T) {
		w := newLCWorld(t)
		bundle := "schema: 1\nprofiles:\n  - name: good\n    server: https://rb.example.com\n  - name: bad\n    extra:\n      - --not-an-rbt-option=1\nlinks:\n  - repo: web\n    profile: bad\n"
		res := w.mustImport(t, []protocol.PayloadFile{{Path: "rbt.yaml", Data: []byte(bundle)}}, false)
		wantChange(t, res, "profile", "good", "add", "")
		if _, ok := changeOf(res, "profile", "bad"); ok {
			t.Errorf("the bad profile has a change line")
		}
		wantChange(t, res, "link", "web", "skip", "bad")
		file, _, _ := (&ProfileStore{Path: w.rbtYAML()}).Load()
		if _, ok := file.find("bad"); ok || len(file.Links) != 0 {
			t.Errorf("rbt.yaml holds the bad profile or its link: %+v", file)
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), "not an rbt 0.6 option") {
			t.Errorf("warnings = %q, want the reason", res.Warnings)
		}
	})

	t.Run("a bundle file that does not parse fails the call and writes nothing", func(t *testing.T) {
		w := newLCWorld(t)
		bad := []protocol.PayloadFile{
			{Path: "rbt.yaml", Data: []byte(lcBundleRbt)},
			{Path: "rbt.reviews.yaml", Data: []byte("requests: [unclosed\n")},
		}
		if _, err := Import(w.ctx, w.importReq(bad, false)); err == nil {
			t.Errorf("an unparsable reviews file was accepted")
		}
		if _, err := os.Stat(w.rbtYAML()); !os.IsNotExist(err) {
			t.Errorf("rbt.yaml was written although the import failed")
		}
	})

	t.Run("files this version does not know are skipped with a warning", func(t *testing.T) {
		w := newLCWorld(t)
		files := append(lcFiles(), protocol.PayloadFile{Path: "mystery.txt", Data: []byte("x")})
		res := w.mustImport(t, files, false)
		if !strings.Contains(strings.Join(res.Warnings, "\n"), "mystery.txt") {
			t.Errorf("warnings = %q, want the unknown file named", res.Warnings)
		}
		if _, err := os.Stat(filepath.Join(w.cfg, "mystery.txt")); !os.IsNotExist(err) {
			t.Errorf("an unknown file was written")
		}
	})
}

func TestImportLinksWaitForTheirRepo(t *testing.T) {
	w := newLCWorld(t)
	core, _ := countingCore(t, `{"profiles":[{"alias":"p72","dir":"prod-7.2","project":"prod","path":"/x/prod-7.2"}],"truncated":false}`)
	w.ctx.Core = core
	bundle := lcBundleRbt + "  - repo: web\n    profile: work\n"
	res := w.mustImport(t, []protocol.PayloadFile{{Path: "rbt.yaml", Data: []byte(bundle)}}, false)
	wantChange(t, res, "link", "web", "add", "")
	if !slices.Contains(res.Warnings, "links waiting for their repo: web") {
		t.Errorf("warnings = %q, want the waiting link named (p72 exists, p7* is a pattern)", res.Warnings)
	}
}

func TestImportWithoutTheRepoListSaysNothingAboutWaiting(t *testing.T) {
	w := newLCWorld(t)
	res := w.mustImport(t, lcFiles(), false)
	for _, warn := range res.Warnings {
		if strings.Contains(warn, "waiting") {
			t.Errorf("warning %q although the repo list was not available", warn)
		}
	}
}

func TestImportBugProfile(t *testing.T) {
	bundle := func(reviews string) []protocol.PayloadFile {
		return []protocol.PayloadFile{{Path: "rbt.reviews.yaml", Mode: 0o600, Data: []byte(reviews)}}
	}
	const withKey = "schema: 1\nbugs:\n  - id: A-1\n    profile: work\n"

	t.Run("a bundle bug lands with its profile in a fresh home", func(t *testing.T) {
		w := newLCWorld(t)
		res := w.mustImport(t, bundle(withKey), false)
		wantChange(t, res, "bug", "A-1", "add", "")
		recs, _, err := (&RecordStore{Path: w.reviewsYAML()}).Load()
		if err != nil {
			t.Fatal(err)
		}
		if b, ok := recs.bug("A-1"); !ok || b.Profile != "work" {
			t.Errorf("bug A-1 = %+v, want profile work", b)
		}
	})

	t.Run("an existing bug without the key wins and the change names profile", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reviewsYAML(), "schema: 1\nbugs:\n  - id: A-1\n")
		res := w.mustImport(t, bundle(withKey), false)
		wantChange(t, res, "bug", "A-1", "keep", "profile")
		recs, _, _ := (&RecordStore{Path: w.reviewsYAML()}).Load()
		if b, _ := recs.bug("A-1"); b.Profile != "" {
			t.Errorf("bug A-1 = %+v, want the user's entry without a profile", b)
		}
		if got := slurp(t, w.reviewsYAML()); strings.Contains(got, "profile") {
			t.Errorf("the user's bug was changed:\n%s", got)
		}
	})

	t.Run("the same bug imports as same", func(t *testing.T) {
		w := newLCWorld(t)
		w.mustImport(t, bundle(withKey), false)
		w.backup = filepath.Join(t.TempDir(), "backups2")
		res := w.mustImport(t, bundle(withKey), false)
		wantChange(t, res, "bug", "A-1", "same", "")
	})
}

func TestImportBugProfileFields(t *testing.T) {
	bundle := func(rbt string) []protocol.PayloadFile {
		return []protocol.PayloadFile{{Path: "rbt.yaml", Mode: 0o600, Data: []byte(rbt)}}
	}
	const withFields = "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    bug_from_branch: '^([A-Z]+-[0-9]+)'\n    bug_url: https://jira.example.com/browse/{id}\n"

	t.Run("the fields land in a fresh home intact", func(t *testing.T) {
		w := newLCWorld(t)
		res := w.mustImport(t, bundle(withFields), false)
		wantChange(t, res, "profile", "work", "add", "")
		file, _, err := (&ProfileStore{Path: w.rbtYAML()}).Load()
		if err != nil {
			t.Fatal(err)
		}
		p, ok := file.find("work")
		if !ok || p.BugFromBranch != "^([A-Z]+-[0-9]+)" || p.BugURL != "https://jira.example.com/browse/{id}" {
			t.Errorf("profile work = %+v", p)
		}
	})

	t.Run("an existing profile with another bug_url wins and the change lists bug_url", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.rbtYAML(), "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    bug_from_branch: '^([A-Z]+-[0-9]+)'\n    bug_url: https://mine.example.com/{id}\n")
		res := w.mustImport(t, bundle(withFields), false)
		wantChange(t, res, "profile", "work", "keep", "bug_url")
		if c, _ := changeOf(res, "profile", "work"); strings.Contains(c.Note, "bug_from_branch") {
			t.Errorf("note %q names bug_from_branch, which is equal", c.Note)
		}
		file, _, _ := (&ProfileStore{Path: w.rbtYAML()}).Load()
		if p, _ := file.find("work"); p.BugURL != "https://mine.example.com/{id}" {
			t.Errorf("bug_url = %q, want the user's", p.BugURL)
		}
	})
}

// lcTokenRbt has one profile with an api_token (and a comment on it), one with a
// blank one, a blank line, and a secret-looking extra option after the blank line,
// so a re-encode that drops the blank line moves that option up a line.
const lcTokenRbt = `schema: 1
default: work
profiles:
  - name: work
    server: https://rb.example.com
    api_token: s3cret # issued 2026

  - name: other
    server: https://rb2.example.com
    api_token: ""
    extra:
      - --password=hunter22
`

// exportTexts is every text of an export result a user or the core could print,
// payload files included.
func exportTexts(res protocol.ExportResult) []string {
	all := []string{res.Summary}
	all = append(all, res.Warnings...)
	for _, s := range res.Secrets {
		all = append(all, s.File, s.Where, s.Kind, s.Subject)
	}
	for _, f := range res.Files {
		all = append(all, f.Path, string(f.Data))
	}
	if res.View != nil {
		all = append(all, res.View.Header...)
		for _, row := range res.View.Rows {
			all = append(all, row...)
		}
	}
	return all
}

// loadPayload decodes an rbt.yaml payload the way the stores do.
func loadPayload(t *testing.T, data []byte) File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rbt.yaml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	file, _, err := (&ProfileStore{Path: path}).Load()
	if err != nil {
		t.Fatalf("the payload does not load: %v\n%s", err, data)
	}
	return file
}

// lineOfRef is the text of the payload line a `line N` reference points at.
// viewDetail is the detail column of the export view's row for a profile.
func viewDetail(res protocol.ExportResult, name string) string {
	if res.View == nil {
		return ""
	}
	for _, row := range res.View.Rows {
		if row[0] == "profile" && row[1] == name {
			return row[3]
		}
	}
	return ""
}

func lineOfRef(t *testing.T, data []byte, where string) string {
	t.Helper()
	var n int
	if _, err := fmt.Sscanf(where, "line %d", &n); err != nil || n < 1 {
		t.Fatalf("where %q is not a line", where)
	}
	lines := strings.Split(string(data), "\n")
	if n > len(lines) {
		t.Fatalf("where %q is past the %d lines of the payload", where, len(lines))
	}
	return lines[n-1]
}

// TestExportTokenLeftOut: without the rbt-tokens extra the payload carries every
// api_token as "" and says so once per profile (D-28, T-04.4-30).
func TestExportTokenLeftOut(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), lcTokenRbt)
	res, err := Export(w.ctx, w.exportReq())
	if err != nil {
		t.Fatal(err)
	}
	f, ok := fileOf(res, "rbt.yaml")
	if !ok || f.Mode != 0o600 {
		t.Fatalf("rbt.yaml present %v mode %o", ok, f.Mode)
	}
	if !strings.Contains(string(f.Data), `api_token: ""`) || !strings.Contains(string(f.Data), "# issued 2026") {
		t.Errorf("the payload does not blank the token and keep its comment:\n%s", f.Data)
	}
	got, want := loadPayload(t, f.Data), loadPayload(t, []byte(lcTokenRbt))
	if p, _ := got.find("work"); p.APIToken != "" {
		t.Errorf("the payload's profile work still holds a token")
	}
	for i := range want.Profiles {
		want.Profiles[i].APIToken = ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the payload means something else than the file apart from the token:\n got %+v\nwant %+v", got, want)
	}
	const warn = "api_token of rbt profile work left out; export --with-rbt-tokens to include it"
	var left []string
	for _, w := range res.Warnings {
		if strings.Contains(w, "api_token") {
			left = append(left, w)
		}
	}
	if len(left) != 1 || left[0] != warn {
		t.Errorf("token warnings = %q, want exactly %q", left, warn)
	}
	for _, s := range res.Secrets {
		if s.Kind == "token" {
			t.Errorf("a token left out is declared as a secret: %+v", s)
		}
	}
	if d := viewDetail(res, "work"); !strings.Contains(d, "api token left out") {
		t.Errorf("view detail for work = %q, want it to say the api token is left out", d)
	}
	if d := viewDetail(res, "other"); strings.Contains(d, "api token") {
		t.Errorf("view detail for other = %q, which has no token", d)
	}
	// The extra option's reference follows the bytes sent, not the file's lines.
	var pw []protocol.SecretRef
	for _, s := range res.Secrets {
		if s.Kind == "extra-option" {
			pw = append(pw, s)
		}
	}
	if len(pw) != 1 || !strings.Contains(lineOfRef(t, f.Data, pw[0].Where), "--password") {
		t.Errorf("extra-option secrets = %+v, want one pointing at the --password line of the payload", pw)
	}
	for _, text := range exportTexts(res) {
		if strings.Contains(text, "s3cret") {
			t.Errorf("the token leaked into %q", text)
		}
	}
}

// TestExportTokenWithExtra: with the rbt-tokens extra rbt.yaml travels as stored
// and each token is declared at its line of the bytes sent (D-28, T-04.4-31).
func TestExportTokenWithExtra(t *testing.T) {
	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), lcTokenRbt)
	res, err := Export(w.ctx, w.exportReq(protocol.ExportExtraRbtTokens))
	if err != nil {
		t.Fatal(err)
	}
	f, ok := fileOf(res, "rbt.yaml")
	if !ok || string(f.Data) != lcTokenRbt {
		t.Fatalf("rbt.yaml present %v, want the file byte for byte, got:\n%s", ok, f.Data)
	}
	var toks []protocol.SecretRef
	for _, s := range res.Secrets {
		if s.Kind == "token" {
			toks = append(toks, s)
		}
	}
	if len(toks) != 1 {
		t.Fatalf("token secrets = %+v, want exactly one", toks)
	}
	if toks[0].File != "rbt.yaml" || toks[0].Subject != "rbt api_token (profile work)" {
		t.Errorf("token secret = %+v, want file rbt.yaml subject \"rbt api_token (profile work)\"", toks[0])
	}
	if line := lineOfRef(t, f.Data, toks[0].Where); !strings.Contains(line, "api_token:") || !strings.Contains(line, "s3cret") {
		t.Errorf("where %q points at %q, not the token line", toks[0].Where, line)
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "api_token") {
			t.Errorf("a token that travels is warned about: %q", w)
		}
	}
	if d := viewDetail(res, "work"); !strings.Contains(d, "api token") || strings.Contains(d, "left out") {
		t.Errorf("view detail for work = %q, want it to say the api token travels", d)
	}
	// Outside the payload file the token appears nowhere.
	f.Data = nil
	for i := range res.Files {
		if res.Files[i].Path == "rbt.yaml" {
			res.Files[i].Data = nil
		}
	}
	for _, text := range exportTexts(res) {
		if strings.Contains(text, "s3cret") {
			t.Errorf("the token leaked into %q", text)
		}
	}
}

// TestExportTokensManyDocuments: with the rbt-tokens extra only the first YAML
// document is read too, so a token in a later one would travel in the bundle
// without being declared as a secret. A file of more than one document is
// refused on this path as well, with the X-1 wording, and the error never
// quotes the file (X-3).
func TestExportTokensManyDocuments(t *testing.T) {
	for name, in := range map[string]string{
		"a token in the second document": "schema: 1\nprofiles:\n  - name: a\n---\nprofiles:\n  - name: b\n    api_token: sekrit-doc2\n",
		"tokens in both documents":       "schema: 1\nprofiles:\n  - name: a\n    api_token: sekrit-doc1\n---\nprofiles:\n  - name: b\n    api_token: sekrit-doc2\n",
		"a comment-only second document": "schema: 1\nprofiles:\n  - name: a\n---\n# api_token: sekrit-doc2\n",
		"an empty second document":       "schema: 1\nprofiles:\n  - name: a\n    api_token: sekrit-doc1\n---\n",
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			w := newLCWorld(t)
			w.put(t, w.rbtYAML(), in)
			res, err := Export(w.ctx, w.exportReq(protocol.ExportExtraRbtTokens))
			if err == nil {
				t.Fatalf("no error; files %d, secrets %+v", len(res.Files), res.Secrets)
			}
			if err.Error() != errManyDocuments.Error() {
				t.Errorf("err = %v, want the X-1 wording %q", err, errManyDocuments)
			}
			for _, s := range []string{"sekrit-doc1", "sekrit-doc2"} {
				if strings.Contains(err.Error(), s) {
					t.Errorf("the error quotes %q: %v", s, err)
				}
			}
		})
	}
	t.Run("a later document that does not parse is an error", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.rbtYAML(), "schema: 1\nprofiles:\n  - name: a\n---\nprofiles: [sekrit-doc2\n")
		_, err := Export(w.ctx, w.exportReq(protocol.ExportExtraRbtTokens))
		if err == nil {
			t.Fatal("no error")
		}
		if strings.Contains(err.Error(), "sekrit-doc2") {
			t.Errorf("the error quotes the file: %v", err)
		}
	})
	t.Run("a single document with a leading --- travels as stored", func(t *testing.T) {
		in := "---\nschema: 1\nprofiles:\n  - name: a\n    server: https://rb.test\n    api_token: s3cret\n"
		w := newLCWorld(t)
		w.put(t, w.rbtYAML(), in)
		res, err := Export(w.ctx, w.exportReq(protocol.ExportExtraRbtTokens))
		if err != nil {
			t.Fatal(err)
		}
		if f, ok := fileOf(res, "rbt.yaml"); !ok || string(f.Data) != in {
			t.Errorf("rbt.yaml present %v, want the file byte for byte, got:\n%s", ok, f.Data)
		}
		var toks int
		for _, s := range res.Secrets {
			if s.Kind == "token" {
				toks++
			}
		}
		if toks != 1 {
			t.Errorf("token secrets = %d, want 1: %+v", toks, res.Secrets)
		}
	})
}

// TestRedactTokens pins the redaction pass on its own: no token, no re-encode.
func TestRedactTokens(t *testing.T) {
	for name, in := range map[string]string{
		"no token key":   lcBundleRbt,
		"blank tokens":   "schema: 1\nprofiles:\n  - name: a\n    api_token: \"\"\n\n  - name: b\n    api_token:\n  - name: c\n    api_token: ~\n",
		"empty file":     "",
		"comments only":  "# nothing yet\n",
		"no profiles":    "schema: 1\ndefault: a\n",
		"blank by alias": "schema: 1\nx-none: &n \"\"\nprofiles:\n  - name: a\n    api_token: *n\n",
	} {
		t.Run(name, func(t *testing.T) {
			out, names, err := redactTokens([]byte(in))
			if err != nil || string(out) != in || len(names) != 0 {
				t.Errorf("redactTokens = %q %v %v, want the input unchanged", out, names, err)
			}
		})
	}
	t.Run("every non-blank token is blanked, broken entries too", func(t *testing.T) {
		in := "schema: 1\nprofiles:\n  - name: a\n    api_token: one\n  - name: a\n    api_token: two\n  - api_token: [x, y]\n  - name: b\n    api_token: |\n      three\n"
		out, names, err := redactTokens([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"one", "two", "x, y", "three"} {
			if strings.Contains(string(out), s) {
				t.Errorf("%q survived:\n%s", s, out)
			}
		}
		if want := []string{"a", "a", "profiles[2]", "b"}; !slices.Equal(names, want) {
			t.Errorf("names = %q, want %q", names, want)
		}
	})
	// B-WR-02: every api_token in the tree is blanked, not only those under the
	// first profiles list, and a token reached through an alias is blanked where
	// the anchor holds it.
	for _, c := range []struct {
		name, in, secret string
		names            []string
	}{
		{"a token anchored elsewhere", "schema: 1\nx-tok: &t sekrit-anchor\nprofiles:\n  - name: w\n    api_token: *t\n", "sekrit-anchor", []string{"w"}},
		{"a duplicate profiles key", "schema: 1\nprofiles:\n  - name: a\nprofiles:\n  - name: b\n    api_token: sekrit-dup\n", "sekrit-dup", []string{"b"}},
		{"an anchored token used elsewhere", "schema: 1\nprofiles:\n  - name: a\n    api_token: &t sekrit-own\n  - name: b\n    server: *t\n", "sekrit-own", []string{"a"}},
		{"a token at the top level", "schema: 1\napi_token: sekrit-top\nprofiles: []\n", "sekrit-top", []string{"(top level)"}},
		{"a token at any depth", "schema: 1\nprofiles:\n  - name: a\n    more:\n      - deep:\n          api_token: sekrit-deep\n", "sekrit-deep", []string{"profiles[0].more[0].deep"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, names, err := redactTokens([]byte(c.in))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(out), c.secret) {
				t.Errorf("the token survived:\n%s", out)
			}
			if !slices.Equal(names, c.names) {
				t.Errorf("names = %q, want %q", names, c.names)
			}
			if _, err := yamlio.UnmarshalNode(out); err != nil {
				t.Errorf("the redacted bytes do not parse: %v\n%s", err, out)
			}
		})
	}
	// B-WR-02: what is sent is scanned again; a token still in it (a copy in a
	// comment or in another value) refuses the export, without quoting it.
	for name, in := range map[string]string{
		"a copy in a comment":     "schema: 1\nprofiles:\n  - name: a\n    api_token: sekrit-copy # was sekrit-copy\n",
		"a copy in another value": "schema: 1\nprofiles:\n  - name: a\n    api_token: sekrit-copy\n    submit_as: sekrit-copy\n",
		"an alias inside a list":  "schema: 1\nx: &t sekrit-copy\nprofiles:\n  - name: a\n    api_token: [*t]\n",
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			out, _, err := redactTokens([]byte(in))
			if err == nil {
				t.Fatalf("no error; sent:\n%s", out)
			}
			if strings.Contains(err.Error(), "sekrit-copy") {
				t.Errorf("the error quotes the token: %v", err)
			}
			if !strings.Contains(err.Error(), "--with-rbt-tokens") {
				t.Errorf("err = %v, want it to name --with-rbt-tokens", err)
			}
		})
	}
	t.Run("a file that does not parse is an error", func(t *testing.T) {
		if _, _, err := redactTokens([]byte("profiles: [unclosed\n")); err == nil {
			t.Errorf("no error")
		}
	})
	// X-1: only the first YAML document is read, so a token in a later one could
	// neither be found nor left out. A file of more than one document is refused,
	// whatever the later ones hold, and the error never quotes a token.
	for name, in := range map[string]string{
		"a token in the second document": "schema: 1\nprofiles:\n  - name: a\n---\nprofiles:\n  - name: b\n    api_token: sekrit-doc2\n",
		"tokens in both documents":       "schema: 1\nprofiles:\n  - name: a\n    api_token: sekrit-doc1\n---\nprofiles:\n  - name: b\n    api_token: sekrit-doc2\n",
		"a comment-only second document": "schema: 1\nprofiles:\n  - name: a\n---\n# api_token: sekrit-doc2\n",
		"an empty second document":       "schema: 1\nprofiles:\n  - name: a\n    api_token: sekrit-doc1\n---\n",
		"a scalar third document":        "schema: 1\n---\nx: 1\n---\nsekrit-doc3\n",
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			out, names, err := redactTokens([]byte(in))
			if err == nil {
				t.Fatalf("no error; names %v, sent:\n%s", names, out)
			}
			if out != nil || names != nil {
				t.Errorf("refusal returned bytes %q, names %v", out, names)
			}
			for _, s := range []string{"sekrit-doc1", "sekrit-doc2", "sekrit-doc3"} {
				if strings.Contains(err.Error(), s) {
					t.Errorf("the error quotes %q: %v", s, err)
				}
			}
			if !strings.Contains(err.Error(), "more than one YAML document") {
				t.Errorf("err = %v, want it to say the file has more than one YAML document", err)
			}
		})
	}
	t.Run("a single document with a leading --- is read as before", func(t *testing.T) {
		in := "---\nschema: 1\nprofiles:\n  - name: a\n    server: https://rb.test\n"
		if out, names, err := redactTokens([]byte(in)); err != nil || string(out) != in || len(names) != 0 {
			t.Errorf("redactTokens = %q %v %v, want the input unchanged", out, names, err)
		}
	})
}

// TestImportTokenRoundTrip: a bundled token lands like any other profile field; a
// blanked one never clears the token this machine has.
func TestImportTokenRoundTrip(t *testing.T) {
	bundle := func(rbt string) []protocol.PayloadFile {
		return []protocol.PayloadFile{{Path: "rbt.yaml", Mode: 0o600, Data: []byte(rbt)}}
	}
	const withToken = "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    api_token: s3cret\n"
	const blanked = "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    api_token: \"\"\n"
	mode := func(t *testing.T, path string) os.FileMode {
		t.Helper()
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}

	t.Run("a token lands in a fresh home, private", func(t *testing.T) {
		w := newLCWorld(t)
		res := w.mustImport(t, bundle(withToken), false)
		wantChange(t, res, "profile", "work", "add", "")
		file, _, err := (&ProfileStore{Path: w.rbtYAML()}).Load()
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := file.find("work"); p.APIToken != "s3cret" {
			t.Errorf("profile work token restored %v", p.APIToken == "s3cret")
		}
		if m := mode(t, w.rbtYAML()); m != 0o600 {
			t.Errorf("rbt.yaml mode %o, want 600", m)
		}
		for _, c := range res.Changes {
			if strings.Contains(c.Note+c.Subject, "s3cret") {
				t.Errorf("the token leaked into change %+v", c)
			}
		}
	})

	t.Run("a token added to a file others can read makes it private", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.rbtYAML(), "schema: 1\nprofiles:\n  - name: other\n    server: https://rb2.example.com\n")
		if err := os.Chmod(w.rbtYAML(), 0o644); err != nil {
			t.Fatal(err)
		}
		w.mustImport(t, bundle(withToken), false)
		if m := mode(t, w.rbtYAML()); m != 0o600 {
			t.Errorf("rbt.yaml mode %o, want 600", m)
		}
	})

	t.Run("a blanked token keeps the token here", func(t *testing.T) {
		w := newLCWorld(t)
		const mine = "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    api_token: mine\n"
		w.put(t, w.rbtYAML(), mine)
		res := w.mustImport(t, bundle(blanked), false)
		wantChange(t, res, "profile", "work", "same", "")
		if got := slurp(t, w.rbtYAML()); got != mine {
			t.Errorf("rbt.yaml changed:\n%s", got)
		}
	})

	t.Run("a blanked token adds a profile without one", func(t *testing.T) {
		w := newLCWorld(t)
		w.mustImport(t, bundle(blanked), false)
		// The key is there, blank (D-31): a blank token is no token.
		if got := slurp(t, w.rbtYAML()); strings.Count(got, "api_token") != 1 || !strings.Contains(got, "\n    api_token: \"\" # sent only if rbt accepts --api-token\n") {
			t.Errorf("an unset token was written:\n%s", got)
		}
	})
}

// TestImportExportFilled: a filled rbt.yaml (every key, blank when unset, each
// with a comment) travels like the bare one: its blank keys are unset on import,
// so a bundle made from it is "same" against the bare profile and a fresh home
// gets the same profile; and the export redaction leaves a file with only blank
// tokens byte-identical (D-30, Plans 07 and 17).
func TestImportExportFilled(t *testing.T) {
	filled := "schema: 1\n" + filledDefault + "profiles:\n" +
		filledEntry("work", "    server: https://rb.example.com # Review Board server URL")
	bundle := []protocol.PayloadFile{{Path: "rbt.yaml", Mode: 0o600, Data: []byte(filled)}}
	t.Run("a filled bundle is the same as the bare profile here", func(t *testing.T) {
		w := newLCWorld(t)
		const bare = "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n"
		w.put(t, w.rbtYAML(), bare)
		res := w.mustImport(t, bundle, false)
		wantChange(t, res, "profile", "work", "same", "")
		if got := slurp(t, w.rbtYAML()); got != bare {
			t.Errorf("rbt.yaml changed:\n%s", got)
		}
	})
	t.Run("a filled bundle lands as the same profile in a fresh home", func(t *testing.T) {
		w := newLCWorld(t)
		res := w.mustImport(t, bundle, false)
		wantChange(t, res, "profile", "work", "add", "")
		if got := slurp(t, w.rbtYAML()); got != filled {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, filled)
		}
	})
	t.Run("redaction leaves blank tokens as they are", func(t *testing.T) {
		out, _, err := redactTokens([]byte(filled))
		if err != nil || string(out) != filled {
			t.Errorf("redactTokens = %v:\n%s", err, out)
		}
	})
}

// TestImportDiffBugPatterns (B-WR-03): a bundle profile that differs only in its
// bug patterns is reported as kept and different in bug_patterns, not as the
// same profile; the old bug_from_branch X and bug_patterns [X] mean the same
// patterns (D-22), so they are not a difference.
func TestImportDiffBugPatterns(t *testing.T) {
	base := named("work")
	withPatterns := base
	withPatterns.BugPatterns = []BugPattern{{Match: "[Bb]ug[ _-]?([0-9]+)"}}
	if got := profileDiff(base, withPatterns); !slices.Equal(got, []string{"bug_patterns"}) {
		t.Errorf("profileDiff = %q, want [bug_patterns]", got)
	}
	old := base
	old.BugFromBranch = "[A-Z]+-[0-9]+"
	moved := base
	moved.BugPatterns = []BugPattern{{Match: "[A-Z]+-[0-9]+"}}
	if got := profileDiff(old, moved); len(got) != 0 {
		t.Errorf("bug_from_branch X vs bug_patterns [X]: profileDiff = %q, want none", got)
	}
	templated := base
	templated.BugPatterns = []BugPattern{{Match: "[A-Z]+-[0-9]+", ID: "{0}"}}
	if got := profileDiff(moved, templated); !slices.Equal(got, []string{"bug_patterns"}) {
		t.Errorf("another template: profileDiff = %q, want [bug_patterns]", got)
	}

	w := newLCWorld(t)
	w.put(t, w.rbtYAML(), "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n")
	bundle := "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    bug_patterns:\n      - '[Bb]ug[ _-]?([0-9]+)'\n"
	res := w.mustImport(t, []protocol.PayloadFile{{Path: "rbt.yaml", Mode: 0o600, Data: []byte(bundle)}}, false)
	wantChange(t, res, "profile", "work", "keep", "differs in bug_patterns")
}
