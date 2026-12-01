//go:build embedaddons

package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

// stagedRelease is the version the Docker build stage stages before it runs
// `go test -tags embedaddons ./internal/embedded`.
const stagedRelease = "9.9.9-test"

// TestEmbedOn: a release build (embedaddons tag, payload staged at 9.9.9-test)
// lists repo, rbt and kube, and Open yields bytes whose sha256 and size match the
// index entry (D-02, T-04.2-48). Runs only in the Docker build stage.
func TestEmbedOn(t *testing.T) {
	entries, release, ok := Index()
	if !ok {
		t.Fatal("Index() ok = false in an embedaddons build; was the payload staged?")
	}
	if release != stagedRelease {
		t.Fatalf("Index() release %q, want %q", release, stagedRelease)
	}
	byName := map[string]Entry{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	for _, name := range []string{"repo", "rbt", "kube"} {
		want, listed := byName[name]
		if !listed {
			t.Fatalf("Index() lists %v, want repo, rbt and kube", entries)
		}
		if want.Version != stagedRelease {
			t.Errorf("%s: version %q, want %q", name, want.Version, stagedRelease)
		}
		r, e, err := Open(name)
		if err != nil {
			t.Fatalf("Open(%q): %v", name, err)
		}
		h := sha256.New()
		n, err := io.Copy(h, r)
		if cerr := r.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			t.Fatalf("Open(%q) read: %v", name, err)
		}
		got := hex.EncodeToString(h.Sum(nil))
		if e.SHA256 != want.SHA256 || got != e.SHA256 || n != e.Size {
			t.Errorf("Open(%q): sha256 %s size %d, entry %s %d", name, got, n, e.SHA256, e.Size)
		}
	}
	if _, _, err := Open("nope"); !errors.Is(err, ErrNotEmbedded) {
		t.Errorf("Open(\"nope\") err = %v, want ErrNotEmbedded", err)
	}
}
