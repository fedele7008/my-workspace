package install

import (
	"os"
	"regexp"
	"time"

	"my-workspace/internal/fsutil"
)

// staleAfter is how old a leftover must be before a sweep removes it. A run in
// progress never takes this long (a download is cut off after ten minutes), so
// another install that is still working in the same folder is never disturbed.
const staleAfter = time.Hour

// The exact shapes an interrupted install leaves behind (A-WR-01). Only a
// name that matches the whole pattern, with the mode the installer gave it and
// owned by this user, is ever removed, so an unrelated file in a shared folder
// is safe.
var (
	// stageDirRE is PlaceAddon's staging folder (os.MkdirTemp(stagePattern)).
	stageDirRE = regexp.MustCompile(`^\.mw-stage-[0-9]+$`)
	// downloadRE is FetchVerified's temp file ("."+asset+".download-*").
	downloadRE = regexp.MustCompile(`^\.my-workspace[-_].*\.download-[0-9]+$`)
	// coreTmpRE is fsutil.InstallFile's temp file for the core.
	coreTmpRE = regexp.MustCompile(`^\.my-workspace\.tmp-[0-9]+$`)
	// sourceTmpRE is a .tar.gz source's extraction folder.
	sourceTmpRE = regexp.MustCompile(`^mw-source-[0-9]+$`)
)

// sweepStale removes, best effort and silently, the staging folders and
// download files an earlier install left in dir after it was killed (Ctrl-C
// that was not handled, SIGKILL, power loss: no deferred cleanup ran) and that
// are older than staleAfter. A failure is ignored: the sweep never stops an
// install.
func sweepStale(dir string) {
	_, _ = fsutil.GCStaleDirs(dir, stageDirRE, 0o700, staleAfter)
	_, _ = fsutil.GCStaleMatching(dir, downloadRE, 0o600, staleAfter)
}

// sweepStaleCoreTemp removes the temp file of an interrupted core install from
// the bin dir (it is 0600 until the data is written, 0755 after).
func sweepStaleCoreTemp(binDir string) {
	for _, perm := range []os.FileMode{0o600, 0o755} {
		_, _ = fsutil.GCStaleMatching(binDir, coreTmpRE, perm, staleAfter)
	}
}

// sweepStaleSources removes the extraction folders of killed .tar.gz source
// runs from the temp dir (up to 1 GiB each, and /tmp is often RAM).
func sweepStaleSources() {
	_, _ = fsutil.GCStaleDirs(os.TempDir(), sourceTmpRE, 0o700, staleAfter)
}
