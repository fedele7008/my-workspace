package addon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/paths"
)

// TestParseManifestPrompt (KUBE-09, T-05-23): a prompt declaration names a
// kind the core has a template for and an index file under the add-on's own
// state directory. Anything else makes the manifest invalid with a message
// naming prompt, because the index path is spliced into the generated shell
// function; an absent prompt stays valid.
func TestParseManifestPrompt(t *testing.T) {
	head := `{"protocol":1,"name":"kube","version":"1","commands":[{"id":"kc","default_name":"kc"}]`
	for _, tc := range []struct {
		name, prompt, want string // want: substring of the error, "" for success
	}{
		{name: "absent", prompt: ""},
		{name: "valid", prompt: `{"kind":"kubeconfig","index":"kube/prompt.tsv"}`},
		{name: "valid nested", prompt: `{"kind":"kubeconfig","index":"kube/a/prompt-1.tsv"}`},
		{name: "unknown kind", prompt: `{"kind":"git","index":"kube/prompt.tsv"}`, want: "prompt.kind"},
		{name: "empty kind", prompt: `{"index":"kube/prompt.tsv"}`, want: "prompt.kind"},
		{name: "empty index", prompt: `{"kind":"kubeconfig"}`, want: "prompt.index"},
		{name: "absolute index", prompt: `{"kind":"kubeconfig","index":"/kube/prompt.tsv"}`, want: "prompt.index"},
		{name: "dot-dot", prompt: `{"kind":"kubeconfig","index":"kube/../repo/x.tsv"}`, want: "prompt.index"},
		{name: "dot-dot at the end", prompt: `{"kind":"kubeconfig","index":"kube/.."}`, want: "prompt.index"},
		{name: "not under the add-on", prompt: `{"kind":"kubeconfig","index":"repo/prompt.tsv"}`, want: "prompt.index"},
		{name: "the add-on dir itself", prompt: `{"kind":"kubeconfig","index":"kube/"}`, want: "prompt.index"},
		{name: "prefix only", prompt: `{"kind":"kubeconfig","index":"kubex/prompt.tsv"}`, want: "prompt.index"},
		{name: "not clean", prompt: `{"kind":"kubeconfig","index":"kube//prompt.tsv"}`, want: "prompt.index"},
		{name: "dot segment", prompt: `{"kind":"kubeconfig","index":"kube/./prompt.tsv"}`, want: "prompt.index"},
		{name: "upper case", prompt: `{"kind":"kubeconfig","index":"kube/Prompt.tsv"}`, want: "prompt.index"},
		{name: "space", prompt: `{"kind":"kubeconfig","index":"kube/a b.tsv"}`, want: "prompt.index"},
		{name: "quote", prompt: `{"kind":"kubeconfig","index":"kube/a'b.tsv"}`, want: "prompt.index"},
		{name: "dollar", prompt: `{"kind":"kubeconfig","index":"kube/$(id).tsv"}`, want: "prompt.index"},
		{name: "newline", prompt: `{"kind":"kubeconfig","index":"kube/a\nb.tsv"}`, want: "prompt.index"},
		{name: "too long", prompt: `{"kind":"kubeconfig","index":"kube/` + strings.Repeat("a", 60) + `.tsv"}`, want: "prompt.index"},
		{name: "wrong shape", prompt: `"kube/prompt.tsv"`, want: "wrong shape"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := head + "}"
			if tc.prompt != "" {
				in = head + `,"prompt":` + tc.prompt + "}"
			}
			m, err := ParseManifest([]byte(in), "kube")
			if tc.want == "" {
				if err != nil {
					t.Fatalf("ParseManifest(%s): %v", in, err)
				}
				if tc.prompt == "" && m.Prompt != nil {
					t.Fatalf("absent prompt parsed as %+v", *m.Prompt)
				}
				if tc.prompt != "" && (m.Prompt == nil || m.Prompt.Kind != "kubeconfig") {
					t.Fatalf("prompt = %+v, want kind kubeconfig", m.Prompt)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseManifest(%s) err = %v, want it to contain %q", in, err, tc.want)
			}
		})
	}
}

// TestManifestCacheGen6Miss: an entry cached under generation 6 predates the
// prompt declaration (and the wraps' fail_closed), which the cache keeps in
// the parsed manifest, so it is a miss and the add-on is asked again.
func TestManifestCacheGen6Miss(t *testing.T) {
	if manifestCacheGen < 7 {
		t.Fatalf("manifestCacheGen = %d, want at least 7 (prompt added)", manifestCacheGen)
	}
	dirs := paths.Dirs{Cache: t.TempDir()}
	log := filepath.Join(t.TempDir(), "log")
	const withPrompt = `{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}],"prompt":{"kind":"kubeconfig","index":"x/prompt.tsv"}}`
	exe := loggedAddon(t, t.TempDir(), log, printfManifest(withPrompt), "gen6")
	cache := filepath.Join(dirs.Cache, "manifests", "x.json")

	if _, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(b), fmt.Sprintf(`"cache":%d`, manifestCacheGen), `"cache":6`, 1)
	old = strings.Replace(old, `,"prompt":{"kind":"kubeconfig","index":"x/prompt.tsv"}`, "", 1)
	if old == string(b) || strings.Contains(old, "prompt") {
		t.Fatalf("could not age the entry to generation 6: %s", old)
	}
	if err := os.WriteFile(cache, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := logLines(t, log); n != 2 {
		t.Fatalf("the add-on ran %d times, want 2: a generation 6 entry must be a miss", n)
	}
	if m.Prompt == nil || m.Prompt.Index != "x/prompt.tsv" {
		t.Errorf("after the re-handshake prompt = %+v, want index x/prompt.tsv", m.Prompt)
	}
}
