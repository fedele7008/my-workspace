package addonsdk

import (
	"testing"

	"my-workspace/pkg/protocol"
)

// TestOriginalName (Plan 04-04 decision item 4): the add-on reads the name of the
// escape hatch the user's init defines from MW_COMMAND_NAMES ("<cmd>.original");
// without it (side-by-side, a dropped hatch, an older core, a hand-started add-on)
// it falls back to "command <cmd>", which reaches the real command from any shell.
func TestOriginalName(t *testing.T) {
	m := protocol.Manifest{Protocol: 1, Name: "rbt", Version: "1",
		Commands: []protocol.Command{{ID: "rbt", DefaultName: "rbt"}}}
	for _, tc := range []struct {
		name, env, cmd, want string
	}{
		{"configured", `{"rbt":"rbt","rbt.original":"rbt-plain"}`, "rbt", "rbt-plain"},
		{"default hatch", `{"rbt":"rbt","rbt.original":"rbt-ordinary"}`, "rbt", "rbt-ordinary"},
		{"absent key", `{"rbt":"rbt"}`, "rbt", "command rbt"},
		{"empty value", `{"rbt.original":""}`, "rbt", "command rbt"},
		{"another command", `{"rbt.original":"rbt-plain"}`, "kubectl", "command kubectl"},
		{"no variable", ``, "rbt", "command rbt"},
		{"not JSON", `not json`, "rbt", "command rbt"},
		{"non-string value", `{"rbt.original":1}`, "rbt", "command rbt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(protocol.EnvCommandNames, tc.env)
			if got := FromEnv().withManifest(m).OriginalName(tc.cmd); got != tc.want {
				t.Errorf("OriginalName(%q) = %q, want %q", tc.cmd, got, tc.want)
			}
		})
	}
}
