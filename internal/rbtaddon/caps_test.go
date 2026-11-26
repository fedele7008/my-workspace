package rbtaddon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

// No host test ever asks the developer's real rbt what it accepts: a test that
// wants an answer stubs rbtAcceptsAPIToken, and the caps tests below drive the
// real functions with their own scripts.
func init() { rbtAcceptsAPIToken = func() bool { return false } }

// capsScript writes an executable /bin/sh script with body and returns its path.
func capsScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rbt")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeRbtForCaps links the shipped fake rbt as "rbt" in a temp dir, with its log
// and the real 0.6.3 post help it prints, and returns the link.
func fakeRbtForCaps(t *testing.T) string {
	t.Helper()
	fake, err := filepath.Abs("../../test/fixtures/bin/mw-fake-argv")
	if err != nil {
		t.Fatal(err)
	}
	help, err := filepath.Abs(filepath.Join(real06Dir, "post-help-0.6.3.txt"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rbt := filepath.Join(dir, "rbt")
	if err := os.Symlink(fake, rbt); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MW_FAKE_LOG", filepath.Join(dir, "fake.log"))
	t.Setenv("MW_FAKE_RBT_POST_HELP", help)
	return rbt
}

// TestProbeRbtCaps: the probe asks `rbt post --help` and reads both streams for
// the --api-token option; only a clean exit that lists it counts (D-27, research
// C6). The real 0.6.3 and 0.6 help do not list it, the fake's later-rbt help does.
func TestProbeRbtCaps(t *testing.T) {
	for _, rel := range []string{"0.6.3", "0.6"} {
		t.Run("real "+rel+" post help is not accepted", func(t *testing.T) {
			fixture, err := filepath.Abs(filepath.Join(real06Dir, "post-help-"+rel+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := probeRbtCaps(context.Background(), capsScript(t, "cat '"+fixture+"'"))
			if err != nil || got.APIToken {
				t.Errorf("probe of the real %s help = %+v, %v; want APIToken false, no error", rel, got, err)
			}
		})
	}
	t.Run("the fake plays 0.6.3 by default and a later rbt with the switch", func(t *testing.T) {
		rbt := fakeRbtForCaps(t)
		t.Setenv("MW_FAKE_RBT_API_TOKEN", "")
		if got, err := probeRbtCaps(context.Background(), rbt); err != nil || got.APIToken {
			t.Errorf("default fake = %+v, %v; want not accepted", got, err)
		}
		t.Setenv("MW_FAKE_RBT_API_TOKEN", "1")
		if got, err := probeRbtCaps(context.Background(), rbt); err != nil || !got.APIToken {
			t.Errorf("fake with MW_FAKE_RBT_API_TOKEN=1 = %+v, %v; want accepted", got, err)
		}
	})
	t.Run("the option on stderr only counts", func(t *testing.T) {
		got, err := probeRbtCaps(context.Background(), capsScript(t, "echo '  --api-token TOKEN   The API token.' >&2"))
		if err != nil || !got.APIToken {
			t.Errorf("stderr-only help = %+v, %v; want accepted", got, err)
		}
	})
	t.Run("a longer option of the same stem does not count", func(t *testing.T) {
		got, err := probeRbtCaps(context.Background(), capsScript(t, "echo '  --api-token-file FILE'"))
		if err != nil || got.APIToken {
			t.Errorf("--api-token-file only = %+v, %v; want not accepted", got, err)
		}
	})
	t.Run("a non-zero exit fails closed", func(t *testing.T) {
		got, err := probeRbtCaps(context.Background(), capsScript(t, "echo '  --api-token TOKEN'; exit 1"))
		if err == nil || got.APIToken {
			t.Errorf("exit 1 after listing it = %+v, %v; want not accepted with an error", got, err)
		}
	})
	t.Run("a probe past the timeout fails closed", func(t *testing.T) {
		old := capsProbeTimeout
		capsProbeTimeout = 200 * time.Millisecond
		t.Cleanup(func() { capsProbeTimeout = old })
		start := time.Now()
		got, err := probeRbtCaps(context.Background(), capsScript(t, "echo '  --api-token TOKEN'; sleep 5"))
		if err == nil || got.APIToken {
			t.Errorf("slow rbt = %+v, %v; want not accepted with an error", got, err)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("the probe took %s, want it cut off near the timeout", d)
		}
	})
	t.Run("a missing program fails closed", func(t *testing.T) {
		got, err := probeRbtCaps(context.Background(), filepath.Join(t.TempDir(), "nosuch"))
		if err == nil || got.APIToken {
			t.Errorf("missing rbt = %+v, %v; want not accepted with an error", got, err)
		}
	})
	t.Run("it asks post --help, with the wrapper marker and no input", func(t *testing.T) {
		args := filepath.Join(t.TempDir(), "args")
		t.Setenv(envWrapActive, "")
		body := `printf '%s\n' "$*" > '` + args + `'
if [ "$MW_RBT_WRAP_ACTIVE" = 1 ] && [ ! -t 0 ] && ! IFS= read -r line; then
  echo '  --api-token TOKEN'
fi`
		got, err := probeRbtCaps(context.Background(), capsScript(t, body))
		if err != nil || !got.APIToken {
			t.Errorf("probe = %+v, %v; want accepted (MW_RBT_WRAP_ACTIVE=1, stdin empty and not a terminal)", got, err)
		}
		if b, _ := os.ReadFile(args); string(b) != "post --help\n" {
			t.Errorf("probe arguments = %q, want %q", b, "post --help\n")
		}
	})
}

// stubCapsProbe replaces the probe with one that counts its calls and answers
// accepted (or err), and pins the clock at now. It returns the call counter.
func stubCapsProbe(t *testing.T, now *time.Time, err error) *int {
	t.Helper()
	oldProbe, oldNow := capsProbe, capsNow
	t.Cleanup(func() { capsProbe, capsNow = oldProbe, oldNow })
	calls := 0
	capsProbe = func(context.Context, string) (rbtCaps, error) {
		calls++
		if err != nil {
			return rbtCaps{}, err
		}
		return rbtCaps{APIToken: true}, nil
	}
	capsNow = func() time.Time { return *now }
	return &calls
}

// TestRbtCapsCache: the answer is cached under the cache dir, keyed by the rbt
// path, size and mtime, for 24 hours; anything that does not match, a corrupt file
// or no cache dir means one more probe (D-27, Pitfall 8).
func TestRbtCapsCache(t *testing.T) {
	setup := func(t *testing.T) (rbt, dir string, now *time.Time) {
		rbt = capsScript(t, "exit 0")
		dir = filepath.Join(t.TempDir(), "cache")
		n := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
		return rbt, dir, &n
	}
	ask := func(t *testing.T, rbt, dir string) {
		t.Helper()
		got, err := cachedRbtCaps(rbt, dir)
		if err != nil || !got.APIToken {
			t.Fatalf("cachedRbtCaps = %+v, %v; want accepted", got, err)
		}
	}
	t.Run("a miss probes once and writes the entry", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		ask(t, rbt, dir)
		if *calls != 1 {
			t.Fatalf("probes = %d, want 1", *calls)
		}
		path := filepath.Join(dir, "rbt-caps.json")
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("no cache file: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("cache mode = %v, want 0600", fi.Mode().Perm())
		}
		raw, _ := os.ReadFile(path)
		var c capsCache
		if err := json.Unmarshal(raw, &c); err != nil || len(c.Entries) != 1 {
			t.Fatalf("cache = %s (%v), want one entry", raw, err)
		}
		st, _ := os.Stat(rbt)
		e := c.Entries[0]
		if e.Path != rbt || e.Size != st.Size() || !e.MTime.Equal(st.ModTime()) || !e.Checked.Equal(*now) || !e.APIToken {
			t.Errorf("entry = %+v, want path %s, size %d, mtime %s, checked %s, api_token true", e, rbt, st.Size(), st.ModTime(), now)
		}
		*now = now.Add(23 * time.Hour)
		ask(t, rbt, dir)
		if *calls != 1 {
			t.Errorf("probes after a second call within 24h = %d, want 1", *calls)
		}
	})
	t.Run("a changed mtime probes again", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		ask(t, rbt, dir)
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(rbt, later, later); err != nil {
			t.Fatal(err)
		}
		ask(t, rbt, dir)
		if *calls != 2 {
			t.Errorf("probes = %d, want 2", *calls)
		}
	})
	t.Run("a changed size probes again", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		ask(t, rbt, dir)
		st, _ := os.Stat(rbt)
		if err := os.WriteFile(rbt, []byte("#!/bin/sh\nexit 0 # longer\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(rbt, st.ModTime(), st.ModTime()); err != nil {
			t.Fatal(err)
		}
		ask(t, rbt, dir)
		if *calls != 2 {
			t.Errorf("probes = %d, want 2", *calls)
		}
	})
	t.Run("an expired entry probes again", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		ask(t, rbt, dir)
		*now = now.Add(25 * time.Hour)
		ask(t, rbt, dir)
		if *calls != 2 {
			t.Errorf("probes = %d, want 2", *calls)
		}
	})
	t.Run("an entry checked in the future probes again", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		ask(t, rbt, dir)
		*now = now.Add(-time.Hour)
		ask(t, rbt, dir)
		if *calls != 2 {
			t.Errorf("probes = %d, want 2", *calls)
		}
	})
	t.Run("a corrupt file probes again and is rewritten", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "rbt-caps.json")
		if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		ask(t, rbt, dir)
		if *calls != 1 {
			t.Errorf("probes = %d, want 1", *calls)
		}
		if raw, _ := os.ReadFile(path); !json.Valid(raw) {
			t.Errorf("cache after a corrupt file = %q, want it rewritten", raw)
		}
	})
	t.Run("a different rbt path has its own entry", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		other := capsScript(t, "exit 0")
		ask(t, rbt, dir)
		ask(t, other, dir)
		ask(t, rbt, dir)
		ask(t, other, dir)
		if *calls != 2 {
			t.Errorf("probes = %d, want 2 (one per rbt)", *calls)
		}
	})
	t.Run("no cache dir probes every time and writes nothing", func(t *testing.T) {
		rbt, _, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		ask(t, rbt, "")
		ask(t, rbt, "")
		if *calls != 2 {
			t.Errorf("probes = %d, want 2", *calls)
		}
	})
	t.Run("a failed probe is not accepted and not cached", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, errors.New("timed out after 5s"))
		for range 2 {
			if got, err := cachedRbtCaps(rbt, dir); err == nil || got.APIToken {
				t.Errorf("cachedRbtCaps = %+v, %v; want not accepted with an error", got, err)
			}
		}
		if *calls != 2 {
			t.Errorf("probes = %d, want 2", *calls)
		}
		if _, err := os.Stat(filepath.Join(dir, "rbt-caps.json")); err == nil {
			t.Error("a failed probe wrote the cache")
		}
	})
	t.Run("the wrapper's question resolves rbt and uses the cache dir", func(t *testing.T) {
		rbt, dir, now := setup(t)
		calls := stubCapsProbe(t, now, nil)
		oldLook := lookRbt
		t.Cleanup(func() { lookRbt = oldLook })
		lookRbt = func() (string, error) { return rbt, nil }
		t.Setenv(protocol.EnvCacheDir, dir)
		if !installedRbtAcceptsAPIToken() || !installedRbtAcceptsAPIToken() {
			t.Error("installedRbtAcceptsAPIToken = false, want true")
		}
		if *calls != 1 {
			t.Errorf("probes = %d, want 1", *calls)
		}
		lookRbt = func() (string, error) { return "", errors.New("not found") }
		if installedRbtAcceptsAPIToken() {
			t.Error("no rbt on PATH answered accepted")
		}
		if *calls != 1 {
			t.Errorf("probes = %d after a failed lookup, want still 1", *calls)
		}
	})
}

// TestUserPassedAPIToken: any spelling of --api-token before a bare -- counts,
// down to the prefix --ap; over-detection only means no injection (research C7,
// Pitfall 7).
func TestUserPassedAPIToken(t *testing.T) {
	for _, tc := range []struct {
		words []string
		want  bool
	}{
		{[]string{"--api-token", "x"}, true},
		{[]string{"--api-token=x"}, true},
		{[]string{"HEAD", "--api-tok"}, true},
		{[]string{"--ap", "x"}, true},
		{[]string{"--ap=x"}, true},
		{[]string{"--a"}, false},
		{[]string{"-r", "1"}, false},
		{[]string{"--", "--api-token"}, false},
		{[]string{"--api-tokens"}, false},
		{[]string{"--apx"}, false},
		{nil, false},
	} {
		if got := userPassedAPIToken(tc.words); got != tc.want {
			t.Errorf("userPassedAPIToken(%q) = %v, want %v", tc.words, got, tc.want)
		}
	}
}
