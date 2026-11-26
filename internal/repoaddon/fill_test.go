package repoaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// TestRepoFill (D-32): `__fill` for the profiles file fills an old-format
// repo.yaml once and answers changed truthfully; an unknown file id, a relative
// path and a broken file are problems that change nothing, and a missing file is
// no change and is not created.
func TestRepoFill(t *testing.T) {
	ctx := addonsdk.Context{Addon: "repo"}
	fill := func(t *testing.T, file, path string) protocol.FillAnswer {
		t.Helper()
		ans, err := Fill(ctx, protocol.FillRequest{Schema: 1, File: file, Path: path})
		if err != nil {
			t.Fatalf("Fill: %v", err)
		}
		return ans
	}

	t.Run("old format is filled once", func(t *testing.T) {
		s, file := newStore(t, oldFormat)
		t.Setenv("HOME", s.Home)
		ctx.AddonConfig = file
		if ans := fill(t, profilesFileID, file); !ans.Changed || len(ans.Problems) != 0 {
			t.Errorf("first answer = %+v, want changed and no problems", ans)
		}
		if got := fileText(t, file); got != oldFormatFilled {
			t.Errorf("repo.yaml after __fill:\n%s\nwant:\n%s", got, oldFormatFilled)
		}
		mtime := setOldMtime(t, file)
		if ans := fill(t, profilesFileID, file); ans.Changed || len(ans.Problems) != 0 {
			t.Errorf("second answer = %+v, want no change", ans)
		}
		wantUnchanged(t, "second __fill", file, oldFormatFilled, mtime)
	})

	t.Run("unknown file id", func(t *testing.T) {
		s, file := newStore(t, oldFormat)
		t.Setenv("HOME", s.Home)
		mtime := setOldMtime(t, file)
		ans := fill(t, "settings", file)
		if ans.Changed || len(ans.Problems) != 1 || ans.Problems[0] != "unknown file settings" {
			t.Errorf("answer = %+v, want the problem `unknown file settings`", ans)
		}
		wantUnchanged(t, "__fill of an unknown id", file, oldFormat, mtime)
	})

	t.Run("relative path", func(t *testing.T) {
		ans := fill(t, profilesFileID, "repo.yaml")
		if ans.Changed || len(ans.Problems) != 1 || !strings.Contains(ans.Problems[0], "absolute") {
			t.Errorf("answer = %+v, want one problem about the path", ans)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		s, file := newStore(t, "")
		t.Setenv("HOME", s.Home)
		if ans := fill(t, profilesFileID, file); ans.Changed || len(ans.Problems) != 0 {
			t.Errorf("answer = %+v, want no change and no problems", ans)
		}
		if _, err := os.Stat(filepath.Dir(file)); !os.IsNotExist(err) {
			t.Errorf("__fill created %s (err %v)", filepath.Dir(file), err)
		}
	})

	t.Run("broken file", func(t *testing.T) {
		const broken = "schema: 1\nprofiles: [unclosed\n"
		s, file := newStore(t, broken)
		t.Setenv("HOME", s.Home)
		mtime := setOldMtime(t, file)
		ans := fill(t, profilesFileID, file)
		if ans.Changed || len(ans.Problems) != 1 || !strings.Contains(ans.Problems[0], "repo.yaml line") || !strings.Contains(ans.Problems[0], "left as it is") {
			t.Errorf("answer = %+v, want one problem naming the line and saying the file is left alone", ans)
		}
		wantUnchanged(t, "__fill of a broken file", file, broken, mtime)
	})
}
