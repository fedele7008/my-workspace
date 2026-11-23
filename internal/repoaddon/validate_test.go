package repoaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func validateFile(t *testing.T, content *string) protocol.ValidateAnswer {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "repo.yaml")
	if content != nil {
		if err := os.WriteFile(path, []byte(*content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ans, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: "profiles", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	return ans
}

func str(s string) *string { return &s }

// TestRepoValidate (D-16): the repo add-on checks repo.yaml with the decoder it
// uses at run time and says where a problem is.
func TestRepoValidate(t *testing.T) {
	t.Run("a good file is ok without problems", func(t *testing.T) {
		ans := validateFile(t, str("schema: 1\nprofiles:\n  - parent: ~/work\n    dir: a\n"))
		if !ans.OK || len(ans.Problems) != 0 {
			t.Errorf("answer = %+v", ans)
		}
	})

	t.Run("a missing file is ok", func(t *testing.T) {
		ans := validateFile(t, nil)
		if !ans.OK || len(ans.Problems) != 0 {
			t.Errorf("answer = %+v", ans)
		}
	})

	t.Run("a file that does not parse is not ok and has its line", func(t *testing.T) {
		ans := validateFile(t, str("schema: 1\nprofiles: [\n"))
		if ans.OK || len(ans.Problems) != 1 {
			t.Fatalf("answer = %+v", ans)
		}
		p := ans.Problems[0]
		if p.Line == 0 || strings.Contains(p.Message, "repo.yaml") || p.Message == "" {
			t.Errorf("problem = %+v: want a line and a message without the file name (the core adds it)", p)
		}
	})

	t.Run("a wrong schema value is not ok and has its line", func(t *testing.T) {
		ans := validateFile(t, str("schema: abc\nprofiles: []\n"))
		if ans.OK || len(ans.Problems) != 1 || ans.Problems[0].Line != 1 {
			t.Errorf("answer = %+v", ans)
		}
	})

	t.Run("a repeated top-level key is not ok and has the line of the second", func(t *testing.T) {
		ans := validateFile(t, str("schema: 1\nprofiles: []\nprofiles:\n  - parent: ~/w\n    dir: a\n"))
		if ans.OK || len(ans.Problems) != 1 || ans.Problems[0].Line != 3 || !strings.Contains(ans.Problems[0].Message, "duplicate key profiles") {
			t.Errorf("answer = %+v", ans)
		}
	})

	t.Run("an entry the store ignores is ok with a problem", func(t *testing.T) {
		ans := validateFile(t, str("schema: 1\nprofiles:\n  - parent: ~/w\n    dir: a\n    dir: b\n"))
		if !ans.OK || len(ans.Problems) != 1 {
			t.Fatalf("answer = %+v", ans)
		}
		if p := ans.Problems[0]; p.Line != 5 || !strings.Contains(p.Message, "entry ignored") {
			t.Errorf("problem = %+v", p)
		}
	})

	t.Run("a missing schema is ok with a problem", func(t *testing.T) {
		ans := validateFile(t, str("profiles: []\n"))
		if !ans.OK || len(ans.Problems) != 1 || !strings.Contains(ans.Problems[0].Message, "schema is missing") {
			t.Errorf("answer = %+v", ans)
		}
	})

	t.Run("an unknown file id and a relative path are errors", func(t *testing.T) {
		if _, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: "nosuch", Path: "/x"}); err == nil {
			t.Error("unknown id: want an error")
		}
		if _, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: "profiles", Path: "repo.yaml"}); err == nil {
			t.Error("relative path: want an error")
		}
	})

	t.Run("the manifest declaration is what Validate answers to", func(t *testing.T) {
		if len(ConfigFiles) != 1 || ConfigFiles[0].ID != "profiles" || ConfigFiles[0].Path != "repo.yaml" {
			t.Errorf("ConfigFiles = %+v", ConfigFiles)
		}
	})
}
