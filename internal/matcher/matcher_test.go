package matcher

import (
	"reflect"
	"slices"
	"testing"
)

func TestFindRuneOffsets(t *testing.T) {
	// "é" is two bytes: sahilm/fuzzy reports bytes [3 4], the matcher runes [2 3].
	got := Find("p7", []string{"é p72"})
	if len(got) != 1 {
		t.Fatalf("got %d matches, want 1: %+v", len(got), got)
	}
	if want := []int{2, 3}; !slices.Equal(got[0].Positions, want) {
		t.Errorf("Positions = %v, want %v (rune offsets)", got[0].Positions, want)
	}

	t.Run("blank query returns every index in order", func(t *testing.T) {
		for _, q := range []string{"", "   ", "\t"} {
			got := Find(q, []string{"b", "a", "c"})
			want := []Match{{Index: 0}, {Index: 1}, {Index: 2}}
			if !reflect.DeepEqual(want, got) {
				t.Errorf("Find(%q) = %+v, want %+v", q, got, want)
			}
		}
	})

	t.Run("equal scores keep input order", func(t *testing.T) {
		got := Find("ab", []string{"xxab", "xxab", "xxab"})
		var idx []int
		for _, m := range got {
			idx = append(idx, m.Index)
		}
		if want := []int{0, 1, 2}; !slices.Equal(idx, want) {
			t.Errorf("order = %v, want %v", idx, want)
		}
	})

	t.Run("better match ranks first", func(t *testing.T) {
		got := Find("prod", []string{"xxproxxd", "prod"})
		if len(got) != 2 || got[0].Index != 1 {
			t.Errorf("got %+v, want index 1 first", got)
		}
	})

	t.Run("non-matching candidates are dropped, case folds", func(t *testing.T) {
		got := Find("PROD", []string{"solo", "prod 7.2"})
		if len(got) != 1 || got[0].Index != 1 {
			t.Errorf("got %+v, want only index 1", got)
		}
	})

	t.Run("control characters in the haystack do not block or shift matches", func(t *testing.T) {
		got := Find("ab", []string{"a\x1bb"})
		if len(got) != 1 || !slices.Equal(got[0].Positions, []int{0, 1}) {
			t.Errorf("got %+v, want positions [0 1] on the sanitised text", got)
		}
	})
}

func TestSanitize(t *testing.T) {
	tests := map[string]struct{ in, want string }{
		"ESC, BEL and C1 stripped":     {"a\x1b[31mb\x07c\u0085d", "a[31mbcd"},
		"DEL and NUL stripped":         {"a\x7fb\x00c", "abc"},
		"tab and newline stripped":     {"a\tb\nc", "abc"},
		"plain text unchanged":         {"prod 7.10 é日本", "prod 7.10 é日本"},
		"invalid UTF-8 becomes U+FFFD": {"a\xffb", "a�b"},
		"empty":                        {"", ""},
		// IN-02: bidi controls and line separators can reorder or break a row.
		"bidi embeddings and overrides stripped": {"a\u202ecod.exe\u202cb", "acod.exeb"},
		"bidi isolates stripped":                 {"a\u2066b\u2067c\u2068d\u2069e", "abcde"},
		"LRM, RLM and ALM stripped":              {"a\u200eb\u200fc\u061cd", "abcd"},
		"line and paragraph separator stripped":  {"a\u2028b\u2029c", "abc"},
		"joiners kept for scripts and emoji":     {"a\u200db\u200cc", "a\u200db\u200cc"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Sanitize(tc.in); got != tc.want {
				t.Errorf("Sanitize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestJoin(t *testing.T) {
	got := Join([]string{"p72", "", "prod\x1b", "7.2"})
	if want := "p72 prod 7.2"; got != want {
		t.Errorf("Join = %q, want %q", got, want)
	}
	if got := Join(nil); got != "" {
		t.Errorf("Join(nil) = %q, want empty", got)
	}
}
