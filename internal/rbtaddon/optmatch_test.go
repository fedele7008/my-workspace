package rbtaddon

import (
	"slices"
	"testing"
)

// kinds renders a scan as "index:kind[:dest]" strings for compact comparison.
func kinds(sc []scanned) []string {
	names := map[tokenKind]string{tokOption: "opt", tokValue: "val", tokPositional: "pos", tokTerminator: "term", tokError: "err"}
	out := make([]string, 0, len(sc))
	for _, s := range sc {
		e := names[s.Kind]
		if s.Dest != "" {
			e += ":" + s.Dest
		}
		out = append(out, e)
	}
	return out
}

// TestPassed pins the user-facing contract of RBT-04 (D-20): the wrapper injects
// an option only when the user has not already passed it in any spelling.
func TestPassed(t *testing.T) {
	cases := []struct {
		name string
		args []string
		dest string
		want bool
	}{
		{"unique prefix with =", []string{"--target-gr=x"}, "target_groups", true},
		{"ambiguous prefix is not ours", []string{"--target", "x"}, "target_groups", false},
		{"exact long", []string{"--target-groups", "x"}, "target_groups", true},
		{"exact long with =", []string{"--target-groups=x"}, "target_groups", true},
		{"spaced value after =", []string{"--target-groups=a b"}, "target_groups", true},
		{"bundled short with attached value", []string{"-pr5"}, "rid", true},
		{"bundled short flag side", []string{"-pr5"}, "publish", true},
		{"bundled short, value next", []string{"-pr", "5"}, "rid", true},
		{"bundled flags", []string{"-po"}, "open_browser", true},
		{"short with attached value", []string{"-r42"}, "rid", true},
		{"short with = value", []string{"-r=42"}, "rid", true},
		{"after the first positional (conservative)", []string{"HEAD", "--target-groups", "x"}, "target_groups", true},
		{"after a terminator is never an option", []string{"--", "--target-groups=x"}, "target_groups", false},
		{"before a terminator still counts", []string{"--target-groups=x", "--", "HEAD"}, "target_groups", true},
		{"a spaced token is never an option", []string{"--target-groups x"}, "target_groups", false},
		{"an attached value is not an option", []string{"--summary=--target-groups"}, "target_groups", false},
		{"a different option", []string{"--summary", "x"}, "target_groups", false},
		{"empty line", nil, "target_groups", false},
		{"optional value flag alone", []string{"-g"}, "guess_fields", true},
		{"unique prefix, value next", []string{"--target-gr", "x"}, "target_groups", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := passed("post", tc.args, tc.dest); got != tc.want {
				t.Errorf("passed(post, %q, %q) = %v, want %v", tc.args, tc.dest, got, tc.want)
			}
		})
	}
	if passed("status", []string{"--target-groups=x"}, "target_groups") {
		t.Errorf("status has no --target-groups, so it cannot have been passed")
	}
}

func TestScan(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"optional value takes a valid choice", []string{"-g", "yes"}, []string{"opt:guess_fields", "val:guess_fields"}},
		{"-g's optional value is constrained to auto|yes|no", []string{"-g", "HEAD"}, []string{"opt:guess_fields", "err"}},
		{"options end at the first positional", []string{"--summary", "s", "HEAD", "--target-groups", "x"},
			[]string{"opt:summary", "val:summary", "pos", "pos", "pos"}},
		{"a bare -- starts the free arguments", []string{"-p", "--", "-r", "5"},
			[]string{"opt:publish", "term", "pos", "pos"}},
		{"bundled short flags", []string{"-po"}, []string{"opt:publish", "opt:open_browser"}},
		{"cluster that ends in a value option", []string{"-pr", "5"}, []string{"opt:publish", "opt:rid", "val:rid"}},
		{"attached value", []string{"-r5"}, []string{"opt:rid"}},
		{"ambiguous prefix stops the scan", []string{"--target", "x"}, []string{"err"}},
		{"unknown option", []string{"--bogus"}, []string{"err"}},
		{"missing value", []string{"--summary"}, []string{"opt:summary", "err"}},
		{"nothing", nil, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := kinds(scan("post", tc.args))
			if !slices.Equal(got, tc.want) {
				t.Errorf("scan(post, %q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestScanErrorIndexAndClass(t *testing.T) {
	cases := []struct {
		args  []string
		class string
		index int
	}{
		{[]string{"--target", "x"}, "ambiguous", 0},
		{[]string{"-p", "--tar"}, "ambiguous", 1},
		{[]string{"HEAD", "--target"}, "ambiguous", 1}, // classified before argparse stops parsing options
		{[]string{"--bogus"}, "unrecognized", 0},
		{[]string{"-p", "-Z"}, "unrecognized", 1},
		{[]string{"-g", "HEAD"}, "invalid-choice", 1},
		{[]string{"--summary"}, "expected-argument", 0},
		{[]string{"--publish=x"}, "ignored-explicit", 0},
	}
	for _, tc := range cases {
		sc, class := parseArgs("post", tc.args)
		if class != tc.class {
			t.Errorf("parseArgs(post, %q) class = %q, want %q", tc.args, class, tc.class)
		}
		last := scanned{Index: -1}
		for _, s := range sc {
			if s.Kind == tokError {
				last = s
			}
		}
		if last.Index != tc.index {
			t.Errorf("parseArgs(post, %q): tokError at %d, want %d (scan %v)", tc.args, last.Index, tc.index, kinds(sc))
		}
	}
}

func TestOptionHelpers(t *testing.T) {
	if !isRbtVerb("post") || isRbtVerb("update") || isRbtVerb("") {
		t.Errorf("isRbtVerb: post/update/empty = %v/%v/%v", isRbtVerb("post"), isRbtVerb("update"), isRbtVerb(""))
	}
	o, ok := optionByLong("post", "--target-groups")
	if !ok || o.Dest != "target_groups" || o.Takes != takesValue {
		t.Errorf("optionByLong(post, --target-groups) = %+v, %v", o, ok)
	}
	if _, ok := optionByLong("post", "--target"); ok {
		t.Errorf("optionByLong must match a full spelling, not a prefix")
	}
	if _, ok := optionByLong("status", "--target-groups"); ok {
		t.Errorf("status has no --target-groups")
	}
	if len(optionsOf("post")) == 0 || len(optionsOf("nosuch")) != 0 {
		t.Errorf("optionsOf: post %d, nosuch %d", len(optionsOf("post")), len(optionsOf("nosuch")))
	}
}
