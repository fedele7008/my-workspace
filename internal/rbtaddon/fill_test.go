package rbtaddon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// fill runs the __fill handler on file id at path.
func fill(t *testing.T, id, path string) protocol.FillAnswer {
	t.Helper()
	ans, err := Fill(addonsdk.Context{AddonConfig: path}, protocol.FillRequest{Schema: 1, File: id, Path: path})
	if err != nil {
		t.Fatalf("Fill(%s) error %v; the handler answers problems, never errors", id, err)
	}
	return ans
}

// TestRbtFill (D-31, D-32): before `config edit rbt` opens rbt.yaml the add-on
// adds every missing key and comment under the store lock and says whether it
// changed anything; rbt.reviews.yaml is data, not config, and is never filled.
// The answer never carries a value of the file.
func TestRbtFill(t *testing.T) {
	const secret = "tok-s3cret-0001"
	old := "# my profiles\nschema: 1\nprofiles:\n  - name: w\n    server: https://rb.test # the work one\n    api_token: " + secret + "\n    foo: 1\n"
	t.Run("the handler is registered", func(t *testing.T) {
		// The SDK adds protocol.FeatureFill to the served manifest once Fill is
		// set; config_edit.txtar checks the served manifest.
		if Handlers().Fill == nil {
			t.Error("Handlers().Fill is nil")
		}
		if !slices.Contains(Manifest("t").Files, ConfigFiles[0]) {
			t.Errorf("the manifest does not declare %v", ConfigFiles[0])
		}
	})
	t.Run("profiles: an old file gains every key, then nothing changes", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "rbt.yaml")
		if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		ans := fill(t, profilesFileID, path)
		if !ans.Changed || len(ans.Problems) != 0 {
			t.Fatalf("first fill = %+v, want changed and no problems", ans)
		}
		data, _ := os.ReadFile(path)
		want := "# my profiles\nschema: 1\n" + filledDefault + "profiles:\n" +
			strings.Replace(filledEntry("w",
				"    server: https://rb.test # the work one",
				"    api_token: "+secret+" # sent only if rbt accepts --api-token"),
				"    extra: [] # more rbt options, e.g. --depends-on=12\n",
				"    extra: [] # more rbt options, e.g. --depends-on=12\n    foo: 1\n", 1)
		if string(data) != want {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", data, want)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("rbt.yaml mode = %v, %v; want 600 kept", fi.Mode().Perm(), err)
		}
		if ans := fill(t, profilesFileID, path); ans.Changed || len(ans.Problems) != 0 {
			t.Errorf("second fill = %+v, want no change", ans)
		}
		if again, _ := os.ReadFile(path); string(again) != want {
			t.Errorf("the second fill changed rbt.yaml:\n%s", again)
		}
	})
	t.Run("reviews is data and stays as it is", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), recordsFile)
		const text = "schema: 1\nrequests:\n  - alias: fix1\n    server: https://rb.work\n    id: 12\n"
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if ans := fill(t, reviewsFileID, path); ans.Changed || len(ans.Problems) != 0 {
			t.Errorf("fill reviews = %+v, want no change", ans)
		}
		if data, _ := os.ReadFile(path); string(data) != text {
			t.Errorf("rbt.reviews.yaml changed:\n%s", data)
		}
	})
	t.Run("an unknown id is a problem and nothing changes", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "rbt.yaml")
		if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		ans := fill(t, "nosuch\x1b[31m", path)
		if ans.Changed || len(ans.Problems) != 1 || !strings.Contains(ans.Problems[0], "unknown file") || strings.Contains(ans.Problems[0], "\x1b") {
			t.Errorf("fill nosuch = %+v, want one sanitised problem", ans)
		}
		if data, _ := os.ReadFile(path); string(data) != old {
			t.Errorf("rbt.yaml changed:\n%s", data)
		}
	})
	t.Run("a missing file is no change and nothing is created", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cfg")
		path := filepath.Join(dir, "rbt.yaml")
		if ans := fill(t, profilesFileID, path); ans.Changed || len(ans.Problems) != 0 {
			t.Errorf("fill missing = %+v", ans)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("fill created %s: %v", dir, err)
		}
	})
	t.Run("a relative path or a broken file is a problem; no value is in the answer", func(t *testing.T) {
		if ans := fill(t, profilesFileID, "rbt.yaml"); ans.Changed || len(ans.Problems) != 1 {
			t.Errorf("relative path = %+v, want one problem", ans)
		}
		path := filepath.Join(t.TempDir(), "rbt.yaml")
		broken := "schema: 9\nprofiles:\n  - name: w\n    api_token: " + secret + "\n"
		if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		ans := fill(t, profilesFileID, path)
		if ans.Changed || len(ans.Problems) != 1 || !strings.Contains(ans.Problems[0], "line 1") {
			t.Errorf("broken file = %+v, want one problem naming the line", ans)
		}
		if data, _ := os.ReadFile(path); string(data) != broken {
			t.Errorf("a broken rbt.yaml was rewritten:\n%s", data)
		}
		for _, p := range ans.Problems {
			if strings.Contains(p, secret) {
				t.Errorf("the answer carries the token: %q", p)
			}
		}
	})
}
