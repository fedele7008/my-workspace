package repoaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

// typeFromLsRemote works on ls-remote output only, so the ref-typing rules are
// pinned without a git binary (the lane scripts run the same rules against a
// real remote).
func TestTypeFromLsRemote(t *testing.T) {
	const sha = "0123456789012345678901234567890123456789"
	cases := []struct {
		name, out, ref, want string
		err                  error
	}{
		{"branch", sha + "\trefs/heads/release/7.2\n", "release/7.2", "branch", nil},
		{"lightweight tag", sha + "\trefs/tags/v7.2.1\n", "v7.2.1", "tag", nil},
		{"annotated tag with peeled line", sha + "\trefs/tags/rel-7.3\n" + sha + "\trefs/tags/rel-7.3^{}\n", "rel-7.3", "tag", nil},
		{"both: branch wins", sha + "\trefs/heads/dup\n" + sha + "\trefs/tags/dup\n", "dup", "branch", nil},
		{"suffix match is not a match", sha + "\trefs/heads/feature/release/7.2\n", "release/7.2", "", ErrUnknownRef},
		{"nothing", "", "nope", "", ErrUnknownRef},
		{"line without a tab", "garbage\n", "x", "", ErrUnknownRef},
	}
	for _, c := range cases {
		got, err := typeFromLsRemote(c.out, c.ref)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: typeFromLsRemote = %q, %v; want %q, %v", c.name, got, err, c.want, c.err)
		}
	}
}

// TestAbsLocalRemote: a relative local path is made absolute so the clone, which
// runs in another directory than ls-remote, can still find it (WR-01).
func TestAbsLocalRemote(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, in := range []string{"src", "./src", "../" + filepath.Base(dir) + "/src"} {
		got := AbsLocalRemote(in)
		if !filepath.IsAbs(got) || filepath.Base(got) != "src" {
			t.Errorf("AbsLocalRemote(%q) = %q, want an absolute path to src", in, got)
		}
		if _, err := os.Stat(got); err != nil {
			t.Errorf("AbsLocalRemote(%q) = %q does not exist: %v", in, got, err)
		}
	}
	for _, in := range []string{
		"https://host/x.git", "ssh://git@host/x", "git@host:org/x.git", "host:x", "missing", "./missing",
	} {
		if got := AbsLocalRemote(in); got != in {
			t.Errorf("AbsLocalRemote(%q) = %q, want it unchanged", in, got)
		}
	}
}

// refNames lists the names of refs, in order.
func refNames(refs []RemoteRef) []string {
	var out []string
	for _, r := range refs {
		out = append(out, r.Name)
	}
	return out
}

// TestParseLsRemoteSymref (D-09): the default branch from the HEAD symref line,
// then the other branches, then the tags, each natural descending (7.10 before
// 7.9); the peeled ^{} line adds nothing; refs that are not branches or tags are
// ignored; a name that is both stays two entries.
func TestParseLsRemoteSymref(t *testing.T) {
	const sha = "0123456789012345678901234567890123456789"
	out := "ref: refs/heads/main\tHEAD\n" +
		sha + "\tHEAD\n" +
		sha + "\trefs/heads/7.9\n" +
		sha + "\trefs/heads/main\n" +
		sha + "\trefs/heads/7.10\n" +
		sha + "\trefs/heads/release/7.2\n" +
		sha + "\trefs/pull/1/head\n" +
		sha + "\trefs/merge-requests/2/head\n" +
		sha + "\trefs/remotes/origin/x\n" +
		sha + "\trefs/tags/v1.2\n" +
		sha + "\trefs/tags/v1.10\n" +
		sha + "\trefs/tags/v1.10^{}\n" +
		sha + "\trefs/tags/7.9\n"
	rr := parseLsRemoteSymref(out)
	if rr.Default != "main" {
		t.Errorf("Default = %q, want main", rr.Default)
	}
	if rr.Raw != out {
		t.Errorf("Raw is not the input")
	}
	gotNames := refNames(rr.Refs)
	// Each group is natural descending (checked by the invariant below); a digit
	// run sorts after a letter run, so 7.10 and 7.9 come before release/7.2.
	if len(rr.Refs) != 7 {
		t.Fatalf("Refs = %v, want 4 branches and 3 tags", gotNames)
	}
	if rr.Refs[0] != (RemoteRef{"main", "branch"}) {
		t.Errorf("first ref = %+v, want the default branch", rr.Refs[0])
	}
	for i, r := range rr.Refs {
		wantType := "branch"
		if i >= 4 {
			wantType = "tag"
		}
		if r.Type != wantType {
			t.Errorf("Refs[%d] = %+v, want type %s (default, branches, then tags)", i, r, wantType)
		}
	}
	for _, grp := range [][]RemoteRef{rr.Refs[1:4], rr.Refs[4:]} {
		for i := 0; i+1 < len(grp); i++ {
			if !NaturalLess(grp[i+1].Name, grp[i].Name) {
				t.Errorf("%q then %q is not natural descending", grp[i].Name, grp[i+1].Name)
			}
		}
	}
	if i, j := slices.Index(gotNames, "7.10"), slices.Index(gotNames, "7.9"); i < 0 || j < 0 || i > j {
		t.Errorf("7.10 must come before 7.9: %v", gotNames)
	}
	if i, j := slices.Index(gotNames, "v1.10"), slices.Index(gotNames, "v1.2"); i < 0 || j < 0 || i > j {
		t.Errorf("v1.10 must come before v1.2: %v", gotNames)
	}
	for _, n := range gotNames {
		if strings.Contains(n, "pull") || strings.Contains(n, "merge") || strings.Contains(n, "origin") || strings.Contains(n, "^{}") {
			t.Errorf("a ref that is not a branch or tag leaked: %q", n)
		}
	}
	if n := strings.Count(strings.Join(gotNames, "\n"), "v1.10"); n != 1 {
		t.Errorf("v1.10 appears %d times, want 1 (^{} folded)", n)
	}

	t.Run("no HEAD symref", func(t *testing.T) {
		rr := parseLsRemoteSymref(sha + "\trefs/heads/a\n" + sha + "\trefs/heads/b\n")
		if rr.Default != "" || len(rr.Refs) != 2 {
			t.Errorf("got default %q, refs %v", rr.Default, refNames(rr.Refs))
		}
	})
	t.Run("HEAD points at a branch the remote lacks", func(t *testing.T) {
		rr := parseLsRemoteSymref("ref: refs/heads/gone\tHEAD\n" + sha + "\trefs/heads/a\n")
		if rr.Default != "" {
			t.Errorf("Default = %q, want it dropped", rr.Default)
		}
	})
	t.Run("empty", func(t *testing.T) {
		rr := parseLsRemoteSymref("")
		if rr.Default != "" || len(rr.Refs) != 0 {
			t.Errorf("got %+v, want nothing", rr)
		}
	})
}

// TestRefPickRequest (D-09, T-03.1-10, T-03.1-12): ids, cells and search of the
// ref picker; hostile ref names are never offered; a huge ref list is cut from
// the end under the core's caps.
func TestRefPickRequest(t *testing.T) {
	rr := RemoteRefs{Default: "main", Refs: []RemoteRef{
		{"main", "branch"}, {"-x", "branch"}, {"esc\x1b[31m", "branch"}, {"7.10", "branch"},
		{"v1.0", "tag"}, {"dup", "branch"}, {"dup", "tag"},
	}}
	req, dropped := refPickRequest(rr)
	if dropped != 0 {
		t.Errorf("dropped = %d, want 0", dropped)
	}
	if !slices.Equal(req.Header, []string{"ref", "type"}) {
		t.Errorf("Header = %v", req.Header)
	}
	if req.Query != "" {
		t.Errorf("Query = %q, want empty so Enter takes the default branch", req.Query)
	}
	type row struct{ id, name, typ string }
	var got []row
	for _, it := range req.Items {
		if len(it.Cells) != 2 || !slices.Equal(it.Search, []string{it.Cells[0]}) {
			t.Fatalf("item %+v: want two cells and Search [name]", it)
		}
		got = append(got, row{it.ID, it.Cells[0], it.Cells[1]})
	}
	want := []row{
		{"refs/heads/main", "main", "branch (default)"},
		{"refs/heads/7.10", "7.10", "branch"},
		{"refs/tags/v1.0", "v1.0", "tag"},
		{"refs/heads/dup", "dup", "branch"},
		{"refs/tags/dup", "dup", "tag"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}

	t.Run("capped", func(t *testing.T) {
		big := RemoteRefs{Default: "main", Refs: []RemoteRef{{"main", "branch"}, {"dev", "branch"}}}
		for i := 0; i < 12000; i++ {
			big.Refs = append(big.Refs, RemoteRef{fmt.Sprintf("v%05d", i), "tag"})
		}
		req, dropped := refPickRequest(big)
		if len(req.Items) > protocol.PickMaxItems {
			t.Errorf("%d items, want at most %d", len(req.Items), protocol.PickMaxItems)
		}
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > protocol.PickMaxBytes {
			t.Errorf("request is %d bytes, want at most %d", len(b), protocol.PickMaxBytes)
		}
		if len(req.Items)+dropped != len(big.Refs) {
			t.Errorf("%d shown + %d dropped != %d refs", len(req.Items), dropped, len(big.Refs))
		}
		if dropped == 0 {
			t.Errorf("nothing dropped from 12002 refs")
		}
		if req.Items[0].ID != "refs/heads/main" || req.Items[1].ID != "refs/heads/dev" {
			t.Errorf("branches must stay first, got %q, %q", req.Items[0].ID, req.Items[1].ID)
		}
	})
	t.Run("long names stay under the byte cap", func(t *testing.T) {
		big := RemoteRefs{}
		long := strings.Repeat("x", 1000)
		for i := 0; i < 8000; i++ {
			big.Refs = append(big.Refs, RemoteRef{fmt.Sprintf("%s%05d", long, i), "tag"})
		}
		req, dropped := refPickRequest(big)
		b, _ := json.Marshal(req)
		if len(b) > protocol.PickMaxBytes {
			t.Errorf("request is %d bytes, want at most %d", len(b), protocol.PickMaxBytes)
		}
		if dropped == 0 || len(req.Items)+dropped != len(big.Refs) {
			t.Errorf("%d shown + %d dropped, want %d refs with some dropped", len(req.Items), dropped, len(big.Refs))
		}
	})
}
