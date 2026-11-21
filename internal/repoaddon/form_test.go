package repoaddon

import (
	"errors"
	"testing"
)

func fullProfile() Profile {
	return Profile{
		Alias: "p72", Project: "prod", Version: "7.2",
		Remote: "git@example.com:team/prod.git", Ref: "release/7.2", RefType: "branch",
	}
}

func TestFormFields(t *testing.T) {
	p := fullProfile()
	specs := formSpecs(&p, allFields, false)
	want := []struct {
		name, title string
		ptr         *string
	}{
		{"alias", "Alias", &p.Alias},
		{"project", "Project", &p.Project},
		{"version", "Version", &p.Version},
		{"remote", "Remote URL", &p.Remote},
		{"ref", "Branch or tag", &p.Ref},
		{"ref_type", "Ref type (branch, tag or commit)", &p.RefType},
	}
	if len(specs) != len(want) {
		t.Fatalf("%d specs, want %d", len(specs), len(want))
	}
	for i, w := range want {
		s := specs[i]
		if s.Name != w.name || s.Title != w.title || s.Value != w.ptr {
			t.Errorf("spec %d = {%s %q}, want {%s %q} bound to the profile field", i, s.Name, s.Title, w.name, w.title)
		}
	}

	// The list limits the fields, keeping their order.
	sub := formSpecs(&p, []string{"version", "alias", "project"}, false)
	if len(sub) != 3 || sub[0].Name != "alias" || sub[1].Name != "project" || sub[2].Name != "version" {
		t.Errorf("subset = %+v", sub)
	}
}

func TestFormValidators(t *testing.T) {
	p := fullProfile()
	by := map[string]fieldSpec{}
	for _, s := range formSpecs(&p, allFields, false) {
		by[s.Name] = s
	}
	for _, c := range []struct {
		field, in string
		ok        bool
	}{
		{"alias", "", true},
		{"alias", "p72", true},
		{"alias", "ls", false},   // reserved
		{"alias", "a b", false},  // not one shell word
		{"project", "", false},   // required
		{"project", "  ", false}, // required
		{"project", "prod", true},
		{"version", "", true},
		{"version", "7\x1b[2J", false},
		{"remote", "", false},
		{"ref", "", false},
		{"ref", "release/7.2", true},
		{"ref_type", "branch", true},
		{"ref_type", "tag", true},
		{"ref_type", "svn", false},
		{"ref_type", "", false},
	} {
		err := by[c.field].Validate(c.in)
		if (err == nil) != c.ok {
			t.Errorf("%s %q: err = %v, want ok=%v", c.field, c.in, err, c.ok)
		}
	}
}

// In line mode huh validates the raw line before an empty one becomes the
// default, so there an empty answer is judged as the value it will become.
func TestFormValidatorsAccessible(t *testing.T) {
	p := Profile{Project: "prod"}
	by := map[string]fieldSpec{}
	for _, s := range formSpecs(&p, allFields, true) {
		by[s.Name] = s
	}
	if err := by["project"].Validate(""); err != nil {
		t.Errorf("empty line over a prefilled project: %v", err)
	}
	if err := by["remote"].Validate(""); err == nil {
		t.Error("empty line over an empty required remote was accepted")
	}
	if err := by["alias"].Validate("ls"); err == nil {
		t.Error("reserved alias accepted in line mode")
	}
}

func TestInferInto(t *testing.T) {
	defer func(old func(string) (Checkout, error)) { inspectFn = old }(inspectFn)
	var st Settings
	co := Checkout{Remote: "git@example.com:team/prod.git", Ref: "release/7.2", RefType: "branch"}
	inspectFn = func(dir string) (Checkout, error) { return co, nil }

	var p Profile
	if err := inferInto(&p, "/w/prod-7.2", st); err != nil {
		t.Fatal(err)
	}
	want := Profile{Project: "prod", Version: "7.2", Remote: co.Remote, Ref: "release/7.2", RefType: "branch"}
	if p != want {
		t.Errorf("inferred %+v, want %+v", p, want)
	}

	// Given fields are never replaced.
	p = Profile{Project: "mine", Version: "9", Remote: "x", Ref: "release/7.2", RefType: "tag"}
	if err := inferInto(&p, "/w/prod-7.2", st); err != nil {
		t.Fatal(err)
	}
	if p.Project != "mine" || p.Version != "9" || p.Remote != "x" || p.RefType != "tag" {
		t.Errorf("a given field was replaced: %+v", p)
	}

	// A ref given by hand that is not the checkout's says nothing about its type.
	p = Profile{Ref: "v7.3"}
	if err := inferInto(&p, "/w/prod-7.2", st); err != nil {
		t.Fatal(err)
	}
	if p.RefType != "" || p.Version != "7.3" {
		t.Errorf("ref %q: ref_type %q version %q, want empty and 7.3", p.Ref, p.RefType, p.Version)
	}

	// No origin: the project is the directory name.
	co = Checkout{Ref: "main", RefType: "branch"}
	p = Profile{}
	if err := inferInto(&p, "/w/scratch", st); err != nil {
		t.Fatal(err)
	}
	if p.Project != "scratch" || p.Remote != "" || p.Version != "" {
		t.Errorf("no origin: %+v", p)
	}

	// An unreadable checkout leaves everything as it was.
	inspectFn = func(string) (Checkout, error) { return Checkout{}, errors.New("not a git repository") }
	p = Profile{Ref: "r"}
	if err := inferInto(&p, "/w/x", st); err == nil {
		t.Error("an Inspect error was swallowed")
	}
	if p != (Profile{Ref: "r"}) {
		t.Errorf("profile changed on error: %+v", p)
	}
}
