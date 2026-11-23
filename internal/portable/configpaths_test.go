package portable

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// TestConfigPaths (W-3, D-11): the work_root setting travels in `~` form and no
// absolute path of the source home reaches the target's config.yaml. The export
// side rewrites only `addons.<name>.settings.work_root` under HOME; the import side
// re-roots every string value that is a path of the old home, notes
// an absolute work_root outside the new home, and never puts a value in a note.
func TestConfigPaths(t *testing.T) {
	t.Run("encode", func(t *testing.T) {
		const head = "# my config\nschema: 1\naddons:\n  repo:\n    enabled: true\n    settings:\n      dir_template: \"{project}\"\n"
		for _, c := range []struct {
			name, in    string
			wantChanged bool
			want        []string // lines the result must hold
			lacks       []string
		}{
			{"below home", head + "      work_root: /home/alice/src # mine\n", true,
				[]string{"work_root: ~/src # mine", "# my config", `dir_template: "{project}"`}, []string{"/home/alice"}},
			{"home itself", head + "      work_root: /home/alice\n", true, []string{`work_root: "~"`}, []string{"/home/alice"}},
			{"tilde form stays", head + "      work_root: ~/src\n", false, nil, nil},
			{"outside home stays", head + "      work_root: /srv/work\n", false, nil, nil},
			{"sibling with the same prefix stays", head + "      work_root: /home/alicex/w\n", false, nil, nil},
			{"relative stays", head + "      work_root: src\n", false, nil, nil},
			{"no work_root", head, false, nil, nil},
			{"other settings keys are never touched",
				head + "      api_dir: /home/alice/api\n", false, nil, nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				out, err := EncodeConfigPaths([]byte(c.in), "/home/alice")
				if err != nil {
					t.Fatal(err)
				}
				if changed := !bytes.Equal(out, []byte(c.in)); changed != c.wantChanged {
					t.Fatalf("changed = %v, want %v:\n%s", changed, c.wantChanged, out)
				}
				for _, want := range c.want {
					if !strings.Contains(string(out), want) {
						t.Errorf("result lacks %q:\n%s", want, out)
					}
				}
				for _, bad := range c.lacks {
					if strings.Contains(string(out), bad) {
						t.Errorf("result holds %q:\n%s", bad, out)
					}
				}
			})
		}
		if out, err := EncodeConfigPaths([]byte(head+"      work_root: /home/alice/src\n"), ""); err != nil || !strings.Contains(string(out), "/home/alice/src") {
			t.Errorf("without a home nothing is rewritten: %q, %v", out, err)
		}
		if _, err := EncodeConfigPaths([]byte("a: [unclosed"), "/home/alice"); err == nil {
			t.Errorf("a config that does not parse was accepted")
		}
	})

	t.Run("reroot", func(t *testing.T) {
		const in = "schema: 1\naddons:\n" +
			"  notes:\n    enabled: false\n    settings:\n      dir: /home/alice/notes\n      other: /home/alicex/n\n      tilde: ~/src\n      list:\n        - /home/alice/x\n        - /elsewhere\n" +
			"  repo:\n    enabled: true\n    settings:\n      work_root: /srv/work\n"
		out, notes, err := RerootConfigPaths([]byte(in), "/home/alice", "/home/bob")
		if err != nil {
			t.Fatal(err)
		}
		got := string(out)
		for _, want := range []string{"dir: /home/bob/notes", "- /home/bob/x", "other: /home/alicex/n", "tilde: ~/src", "- /elsewhere", "work_root: /srv/work"} {
			if !strings.Contains(got, want) {
				t.Errorf("result lacks %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "/home/alice/") {
			t.Errorf("a path of the old home is left:\n%s", got)
		}
		want := []ConfigPathNote{
			{Key: "addons.notes.settings.dir", Kind: "moved"},
			{Key: "addons.notes.settings.list[0]", Kind: "moved"},
			{Key: "addons.repo.settings.work_root", Kind: "outside"},
		}
		if !reflect.DeepEqual(notes, want) {
			t.Errorf("notes = %+v, want %+v", notes, want)
		}
		for _, n := range notes {
			if strings.Contains(n.Key, "/") {
				t.Errorf("a note holds a value: %+v", n)
			}
		}

		// The same home on both sides moves nothing, and a work_root inside the target
		// home is not outside.
		same, sameNotes, err := RerootConfigPaths([]byte(in), "/home/alice", "/home/alice")
		if err != nil || !bytes.Equal(same, []byte(in)) {
			t.Errorf("equal homes changed the bytes (err %v):\n%s", err, same)
		}
		for _, n := range sameNotes {
			if n.Kind == "moved" {
				t.Errorf("equal homes moved %+v", n)
			}
		}
		inside, insideNotes, err := RerootConfigPaths([]byte("addons:\n  repo:\n    settings:\n      work_root: /home/alice/src\n"), "/home/alice", "/home/bob")
		if err != nil || !strings.Contains(string(inside), "work_root: /home/bob/src") {
			t.Fatalf("work_root not moved: %q, %v", inside, err)
		}
		if len(insideNotes) != 1 || insideNotes[0].Kind != "moved" {
			t.Errorf("notes = %+v, want only the moved note (the new path is inside the new home)", insideNotes)
		}
		// A relative source home is no home: nothing moves.
		rel, _, err := RerootConfigPaths([]byte(in), "alice", "/home/bob")
		if err != nil || !bytes.Equal(rel, []byte(in)) {
			t.Errorf("a relative source home changed the bytes (err %v)", err)
		}
		if _, _, err := RerootConfigPaths([]byte("a: [unclosed"), "/home/alice", "/home/bob"); err == nil {
			t.Errorf("a config that does not parse was accepted")
		}
	})

	t.Run("export then import gives the target no path of the source home", func(t *testing.T) {
		const src = "schema: 1\naddons:\n  repo:\n    enabled: true\n    settings:\n      work_root: /home/alice/src\n  notes:\n    enabled: false\n    settings:\n      dir: /home/alice/notes\n"
		enc, err := EncodeConfigPaths([]byte(src), "/home/alice")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(enc), "work_root: ~/src") {
			t.Fatalf("work_root not in ~ form:\n%s", enc)
		}
		out, _, err := RerootConfigPaths(enc, "/home/alice", "/home/bob")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), "/home/alice") || !strings.Contains(string(out), "work_root: ~/src") || !strings.Contains(string(out), "dir: /home/bob/notes") {
			t.Errorf("target config:\n%s", out)
		}
	})
}
