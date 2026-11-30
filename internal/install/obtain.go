package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// ObtainRequest names the add-on wanted and where it may come from.
type ObtainRequest struct {
	// Ctx, when set, ends a download early: a caller that cancels it on
	// SIGINT or SIGTERM gets the deferred cleanups instead of a process killed
	// with a half-written file in the add-on dir (A-WR-01). nil means
	// context.Background().
	Ctx context.Context
	// Name is the add-on; Version the wanted version ("" means the core's).
	Name, Version string
	// CoreVersion is this core's version (cli.Version).
	CoreVersion string
	// Arch is the release arch; "" means runtime.GOARCH.
	Arch string
	// StageDir receives a download (the add-on dir, so nothing crosses a
	// filesystem); "" means os.TempDir().
	StageDir string
	// Source resolves the install source. It is called at most once, and only
	// when the embedded copy is not the wanted version (D-04: no network
	// otherwise).
	Source func() (Source, error)
}

// Origin is where the add-on bytes come from, ready for PlaceRequest.
type Origin struct {
	// Open yields the bytes: the embedded gunzip reader or the verified
	// download.
	Open func() (io.ReadCloser, error)
	// SHA256 is the digest the bytes must have; Version and Protocol are what
	// the release says the add-on is.
	SHA256, Version string
	// Source is SourceEmbedded or the cleaned source description to record.
	Source   string
	Protocol int
	// Cleanup removes the downloaded file; nil for the embedded copy. Call it
	// once the add-on is placed or refused.
	Cleanup func()
}

// isDevVersion reports whether v is not a release version (dev, empty, any
// non-semver text): such a core cannot say which add-on version it goes with.
func isDevVersion(v string) bool {
	_, ok := parseSemver(v)
	return !ok
}

// Obtain decides where add-on r.Name comes from (D-02, D-12, D-13):
//
//   - the copy embedded in this binary whenever it is the wanted version (the
//     requested one, or the core's own when none is requested); the source is
//     never consulted then;
//   - else a dev core with no requested version is refused (it cannot know the
//     version to fetch);
//   - else the source, once: its manifest must list the add-on at exactly the
//     wanted version, with a protocol in protocol.Supported and a min_core not
//     newer than this core (compared only when both parse); only then are
//     checksums.txt read and the asset downloaded into StageDir, its sha256
//     checked against both release files (FetchVerified).
//
// The source is closed before Obtain returns (a FILE source removes its
// temporary folder). Errors from Source (ErrNoSource among them) are returned
// unchanged.
func Obtain(r ObtainRequest) (Origin, error) {
	if r.Version != "" && !VersionRE.MatchString(r.Version) {
		return Origin{}, fmt.Errorf("invalid version %q", matcher.Sanitize(r.Version))
	}
	if e, ok := embeddedEntry(r.Name); ok &&
		(r.Version == e.Version || r.Version == "" && r.CoreVersion == e.Version) {
		return Origin{
			Open:     embeddedOpener(r.Name),
			SHA256:   e.SHA256,
			Version:  e.Version,
			Source:   SourceEmbedded,
			Protocol: e.Protocol,
		}, nil
	}
	want := r.Version
	if want == "" {
		if isDevVersion(r.CoreVersion) {
			return Origin{}, errors.New("development build: name a version")
		}
		want = r.CoreVersion
	}
	if r.Source == nil {
		return Origin{}, ErrNoSource
	}
	src, err := r.Source()
	if err != nil {
		return Origin{}, err
	}
	defer src.Close()
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return obtainFrom(ctx, src, r, want)
}

// obtainFrom is Obtain's download path against an opened source.
func obtainFrom(ctx context.Context, src Source, r ObtainRequest, want string) (Origin, error) {
	if err := ctx.Err(); err != nil {
		return Origin{}, err
	}
	arch := r.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	m, err := FetchManifest(ctx, src)
	if err != nil {
		return Origin{}, err
	}
	a, ok := m.Addons[r.Name]
	if !ok {
		return Origin{}, fmt.Errorf("this source has no add-on %s (%s)", r.Name, src.String())
	}
	if a.Version != want {
		return Origin{}, fmt.Errorf("this source holds %s %s, you asked for %s", r.Name, a.Version, want)
	}
	if !slices.Contains(protocol.Supported, a.Protocol) {
		return Origin{}, fmt.Errorf("add-on %s %s speaks protocol %d; this my-workspace supports %s",
			r.Name, a.Version, a.Protocol, protocolList())
	}
	if a.MinCore != "" {
		if c, ok := Compare(a.MinCore, r.CoreVersion); ok && c > 0 {
			return Origin{}, fmt.Errorf("add-on %s %s needs my-workspace %s or newer; this is %s",
				r.Name, a.Version, a.MinCore, r.CoreVersion)
		}
	}
	asset := AddonAsset(r.Name, a.Version, arch)
	f, ok := a.Files[Platform(arch)]
	if !ok || f.Name != asset {
		return Origin{}, fmt.Errorf("this source has no %s %s for %s", r.Name, a.Version, Platform(arch))
	}
	sums, err := FetchChecksums(ctx, src)
	if err != nil {
		return Origin{}, err
	}
	listed, ok := sums[asset]
	if !ok {
		return Origin{}, fmt.Errorf("%s does not list %s (%s)", ChecksumsFile, asset, src.String())
	}
	stage := r.StageDir
	if stage == "" {
		stage = os.TempDir()
	}
	if err := fsutil.MkdirAllShared(stage, 0o755); err != nil {
		return Origin{}, fmt.Errorf("create %s: %s", stage, pathReason(err))
	}
	if err := ctx.Err(); err != nil {
		return Origin{}, err
	}
	sweepStale(stage)
	path, sum, err := FetchVerified(ctx, src, asset, listed, f.SHA256, stage, MaxBinaryBytes)
	if err != nil {
		return Origin{}, err
	}
	return Origin{
		Open:     func() (io.ReadCloser, error) { return os.Open(path) },
		SHA256:   sum,
		Version:  a.Version,
		Source:   src.String(),
		Protocol: a.Protocol,
		Cleanup:  func() { _ = os.Remove(path) },
	}, nil
}
