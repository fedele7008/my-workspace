package rbtaddon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// validate runs Validate on file id with content written to a fresh path ("" is a
// file that does not exist).
func validate(t *testing.T, id, content string) (protocol.ValidateAnswer, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), map[string]string{"profiles": "rbt.yaml", "reviews": "rbt.reviews.yaml"}[id])
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: id, Path: path})
}

// TestValidate (03.2 D-15, D-16): `config edit rbt` checks what the user saved with
// the same decoding the add-on uses at run time. A missing file is fine, a file that
// cannot be used is not ok and names its line, and the notes the loader makes about
// entries it ignores are problems that leave the answer ok.
func TestValidate(t *testing.T) {
	t.Run("the manifest declares both files", func(t *testing.T) {
		var ids, paths []string
		for _, f := range ConfigFiles {
			ids = append(ids, f.ID)
			paths = append(paths, f.Path)
		}
		if !slices.Equal(ids, []string{"profiles", "reviews"}) || !slices.Equal(paths, []string{"rbt.yaml", "rbt.reviews.yaml"}) {
			t.Errorf("ConfigFiles ids %v paths %v", ids, paths)
		}
		if !slices.Equal(Manifest("t").Files, ConfigFiles) {
			t.Errorf("Manifest.Files = %v, want ConfigFiles %v", Manifest("t").Files, ConfigFiles)
		}
		if Handlers().Validate == nil {
			t.Error("Handlers().Validate is nil")
		}
	})

	t.Run("valid files are ok with no problems", func(t *testing.T) {
		for id, text := range map[string]string{
			"profiles": healthyYAML,
			"reviews":  "schema: 1\nrequests:\n  - alias: fix1\n    server: https://rb.work\n    id: 12\n",
		} {
			ans, err := validate(t, id, text)
			if err != nil || !ans.OK || len(ans.Problems) != 0 {
				t.Errorf("%s: %+v, %v", id, ans, err)
			}
		}
	})

	t.Run("a missing file is ok", func(t *testing.T) {
		for _, id := range []string{"profiles", "reviews"} {
			ans, err := validate(t, id, "")
			if err != nil || !ans.OK || len(ans.Problems) != 0 {
				t.Errorf("%s: %+v, %v", id, ans, err)
			}
		}
	})

	t.Run("a file that does not parse is not ok and names its line", func(t *testing.T) {
		for id, text := range map[string]string{
			"profiles": "schema: 1\nprofiles: [a\n",
			"reviews":  "schema: 1\nrequests: [a\n",
		} {
			ans, err := validate(t, id, text)
			if err != nil || ans.OK || len(ans.Problems) != 1 || ans.Problems[0].Line == 0 || ans.Problems[0].Message == "" {
				t.Errorf("%s: %+v, %v", id, ans, err)
				continue
			}
			if strings.Contains(ans.Problems[0].Message, ".yaml line") {
				t.Errorf("%s: the message repeats the file name and line the core adds: %q", id, ans.Problems[0].Message)
			}
		}
	})

	t.Run("a schema from the future is not ok", func(t *testing.T) {
		ans, err := validate(t, "profiles", "schema: 99\nprofiles: []\n")
		if err != nil || ans.OK || len(ans.Problems) != 1 || ans.Problems[0].Line != 1 || !strings.Contains(ans.Problems[0].Message, "newer") {
			t.Errorf("%+v, %v", ans, err)
		}
	})

	t.Run("an entry that cannot be used is a problem with its line, and the answer stays ok", func(t *testing.T) {
		ans, err := validate(t, "profiles", "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.work\nlinks:\n  - repo: a\n")
		if err != nil || !ans.OK || len(ans.Problems) != 1 || ans.Problems[0].Line != 6 || !strings.Contains(ans.Problems[0].Message, "ignored") {
			t.Errorf("%+v, %v", ans, err)
		}
	})

	t.Run("a repeated top-level key is not ok", func(t *testing.T) {
		for id, text := range map[string]string{
			"profiles": "schema: 1\nprofiles: []\nprofiles: []\n",
			"reviews":  "schema: 1\nrequests: []\nrequests: []\n",
		} {
			ans, err := validate(t, id, text)
			if err != nil || ans.OK || len(ans.Problems) != 1 || ans.Problems[0].Line != 3 || !strings.Contains(ans.Problems[0].Message, "duplicate key") {
				t.Errorf("%s: %+v, %v", id, ans, err)
			}
		}
	})

	t.Run("an unknown file id and a relative path are errors", func(t *testing.T) {
		if _, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{File: "nosuch", Path: "/x"}); err == nil {
			t.Error("unknown id: no error")
		}
		if _, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{File: "profiles", Path: "rbt.yaml"}); err == nil {
			t.Error("relative path: no error")
		}
	})

	t.Run("validation never changes the file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "rbt.yaml")
		text := "# keep\nschema: 1\nprofiles: [a\n"
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{File: "profiles", Path: path}); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != text {
			t.Errorf("file changed: %q", got)
		}
	})
}
