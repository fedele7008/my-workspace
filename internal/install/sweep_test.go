package install

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// age sets the mtime of path to d ago.
func age(t *testing.T, path string, d time.Duration) {
	t.Helper()
	ts := time.Now().Add(-d)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
}

// debris makes the leftovers of an interrupted install in dir, each aged: an
// old and a fresh staging folder, an old and a fresh download file, and files
// and folders of other shapes that must never be touched. It returns the paths
// that must be gone and the ones that must stay.
func debris(t *testing.T, dir string) (gone, kept []string) {
	t.Helper()
	mkdir := func(name string, mode os.FileMode, d time.Duration) string {
		p := filepath.Join(dir, name)
		writeFile(t, filepath.Join(p, "my-workspace-x"), "partial", 0o755)
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		age(t, p, d)
		return p
	}
	mkfile := func(name string, mode os.FileMode, d time.Duration) string {
		p := filepath.Join(dir, name)
		writeFile(t, p, "partial", mode)
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		age(t, p, d)
		return p
	}
	gone = []string{
		mkdir(".mw-stage-123456", 0o700, 3*time.Hour),
		mkfile(".my-workspace-repo_0.1.0_linux_amd64.download-987654", 0o600, 3*time.Hour),
		mkfile(".my-workspace_linux_amd64.download-5", 0o600, 3*time.Hour),
	}
	kept = []string{
		mkdir(".mw-stage-654321", 0o700, time.Minute),                                   // a run in progress
		mkdir(".mw-stage-notdigits", 0o700, 3*time.Hour),                                // not our shape
		mkdir(".mw-stage-777", 0o755, 3*time.Hour),                                      // not our mode
		mkfile(".my-workspace-repo_0.1.0_linux_amd64.download-111", 0o600, time.Minute), // in progress
		mkfile(".my-workspace-repo_0.1.0_linux_amd64.download-abc", 0o600, 3*time.Hour), // not our shape
		mkfile(".my-workspace-repo_0.1.0_linux_amd64.download-222", 0o644, 3*time.Hour), // not our mode
		mkfile("my-workspace-repo", 0o755, 3*time.Hour),                                 // an installed add-on
		mkfile(".other.download-333", 0o600, 3*time.Hour),                               // someone else's
		mkfile(".mw-stage-888", 0o600, 3*time.Hour),                                     // a file, not a folder
	}
	return gone, kept
}

func checkSwept(t *testing.T, gone, kept []string) {
	t.Helper()
	for _, p := range gone {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale %s survived", filepath.Base(p))
		}
	}
	for _, p := range kept {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(p), err)
		}
	}
}

// TestPlaceAddonSweepsStale: an install that was killed leaves a staging folder
// and a download file in the add-on dir; the next PlaceAddon removes the ones
// older than an hour and nothing else (A-WR-01).
func TestPlaceAddonSweepsStale(t *testing.T) {
	l := testLayout(t)
	if err := os.MkdirAll(l.AddonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gone, kept := debris(t, l.AddonDir)
	if _, err := PlaceAddon(placeReq(l, addonBytes, okCheck("repo", "9.9.9-test"))); err != nil {
		t.Fatalf("PlaceAddon: %v", err)
	}
	checkSwept(t, gone, kept)
}

// TestObtainSweepsStaleDownloads: Obtain's download folder is swept before a new
// download starts.
func TestObtainSweepsStaleDownloads(t *testing.T) {
	dir := mkRelease(t, relOpts{name: "repo", version: "9.9.8-test", protocol: 1, body: addonBytes})
	stage := t.TempDir()
	gone, kept := debris(t, stage)
	o, err := Obtain(ObtainRequest{Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: stage, Source: dirSourceFunc(dir, nil)})
	if err != nil {
		t.Fatalf("Obtain: %v", err)
	}
	defer o.Cleanup()
	checkSwept(t, gone, kept)
}

// TestInstallCoreSweepsStaleTemp: the temp file of a killed core install in the
// bin dir goes at the next install; a fresh one and other names stay.
func TestInstallCoreSweepsStaleTemp(t *testing.T) {
	l := testLayout(t)
	if err := os.MkdirAll(l.BinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mk := func(name string, mode os.FileMode, d time.Duration) string {
		p := filepath.Join(l.BinDir, name)
		writeFile(t, p, "half a core", mode)
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		age(t, p, d)
		return p
	}
	gone := []string{mk(".my-workspace.tmp-123456", 0o600, 3*time.Hour), mk(".my-workspace.tmp-654321", 0o755, 3*time.Hour)}
	kept := []string{mk(".my-workspace.tmp-111", 0o600, time.Minute), mk("my-workspace-old", 0o755, 3*time.Hour),
		mk(".my-workspace.tmp-x", 0o600, 3*time.Hour), mk(".other.tmp-5", 0o600, 3*time.Hour)}
	exe := filepath.Join(t.TempDir(), "core")
	writeFile(t, exe, "new core", 0o755)
	if _, err := InstallCore(exe, l); err != nil {
		t.Fatalf("InstallCore: %v", err)
	}
	checkSwept(t, gone, kept)
}

// TestFileSourceSweepsStale: the temporary folder of a killed tar source run in
// $TMPDIR is removed when the next one extracts.
func TestFileSourceSweepsStale(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	old := filepath.Join(tmp, "mw-source-123456")
	writeFile(t, filepath.Join(old, "my-workspace_linux_amd64"), "partial", 0o644)
	if err := os.Chmod(old, 0o700); err != nil {
		t.Fatal(err)
	}
	age(t, old, 3*time.Hour)
	fresh := filepath.Join(tmp, "mw-source-654321")
	if err := os.Mkdir(fresh, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(tmp, "mw-source-notdigits")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	age(t, other, 3*time.Hour)

	tarball := writeTarball(t, reg("checksums.txt", "x\n"))
	src, err := ParseSource(tarball, "")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err := src.Open(context.Background(), ChecksumsFile, MaxMetaBytes); err != nil {
		t.Fatalf("Open: %v", err)
	}
	checkSwept(t, []string{old}, []string{fresh, other})
}

// TestObtainCancelled: a cancelled context ends Obtain at once with the context's
// error and leaves nothing behind, so a SIGINT handler that cancels it gets its
// deferred cleanups (A-WR-01).
func TestObtainCancelled(t *testing.T) {
	dir := mkRelease(t, relOpts{name: "repo", version: "9.9.8-test", protocol: 1, body: addonBytes})
	stage := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Obtain(ObtainRequest{Ctx: ctx, Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: stage, Source: dirSourceFunc(dir, nil)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	dirEmpty(t, stage)
}

// TestObtainCancelMidDownload: cancelling while the download is stuck ends it
// promptly and removes the half-written file.
func TestObtainCancelMidDownload(t *testing.T) {
	good := mkRelease(t, relOpts{name: "repo", version: "9.9.8-test", protocol: 1, body: addonBytes})
	release := make(chan struct{})
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		if name == AddonAsset("repo", "9.9.8-test", runtime.GOARCH) {
			w.Header().Set("Content-Length", "1000000")
			w.Write([]byte("partial"))
			w.(http.Flusher).Flush()
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		http.ServeFile(w, r, filepath.Join(good, name))
	}))
	t.Cleanup(func() { close(release); srv.Close() })

	stage := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := Obtain(ObtainRequest{Ctx: ctx, Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
			Arch: runtime.GOARCH, StageDir: stage, Source: func() (Source, error) { return ParseSource(srv.URL, "") }})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("Obtain ended before the download stalled: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the download never started")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Obtain succeeded after cancel")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Obtain did not stop after cancel")
	}
	dirEmpty(t, stage)
}
