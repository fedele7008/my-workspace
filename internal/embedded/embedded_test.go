//go:build !embedaddons

package embedded

import (
	"errors"
	"testing"
)

// TestEmbedOff: a dev build (no embedaddons tag) carries nothing. Index reports
// ok=false and Open returns ErrNotEmbedded for every name (D-02).
func TestEmbedOff(t *testing.T) {
	entries, release, ok := Index()
	if ok || len(entries) != 0 || release != "" {
		t.Fatalf("Index() = %v, %q, %v; want nil, \"\", false", entries, release, ok)
	}
	for _, name := range []string{"repo", "rbt", "kube", "nope"} {
		r, e, err := Open(name)
		if !errors.Is(err, ErrNotEmbedded) {
			t.Errorf("Open(%q) err = %v, want ErrNotEmbedded", name, err)
		}
		if r != nil || e.Name != "" || e.SHA256 != "" || e.Size != 0 {
			t.Errorf("Open(%q) = %v, %+v; want nil reader and zero entry", name, r, e)
		}
	}
}
