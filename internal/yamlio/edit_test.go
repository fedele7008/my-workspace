package yamlio

import (
	"strings"
	"testing"
)

// fixture has no blank lines (they do not survive an encode, by design) and holds
// head, line and foot comments, an unquoted 7.10 and an unknown key.
const fixture = `# head of the file
schema: 1 # line comment on schema
profiles:
  # head of entry one
  - alias: one # line comment on alias one
    parent: ~/work
    dir: one
    project: prod
    version: 7.10
    notes: keep me
    # foot of entry one
  # head of entry two
  - alias: two
    parent: ~/work
    dir: two
    project: prod
  # head of entry three
  - alias: three
    parent: ~/work
    dir: three
    project: prod
`

func parseFixture(t *testing.T) (doc, seq *Node) {
	t.Helper()
	doc, err := UnmarshalNode([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	_, seq, idx := MapLookup(doc.Content[0], "profiles")
	if idx < 0 {
		t.Fatal("no profiles key")
	}
	return doc, seq
}

// TestEditPreservesCommentsAndSpelling (CONF-04): after a scalar change on one
// entry, an append and a removal of another entry, every comment of the untouched
// entries, the spelling `version: 7.10` and the unknown key are still in the
// output.
func TestEditPreservesCommentsAndSpelling(t *testing.T) {
	doc, seq := parseFixture(t)

	two := seq.Content[1]
	if !MapSetScalar(two, "project", "other") {
		t.Fatal("MapSetScalar of a differing value reported no change")
	}
	if MapSetScalar(two, "project", "other") {
		t.Error("MapSetScalar of an equal value reported a change")
	}
	extra := NewMapping("alias", "four", "parent", "~/work", "dir", "four", "project", "prod", "version", "7.10")
	SeqAppend(seq, extra)
	SeqRemove(seq, 2)  // entry three
	SeqRemove(seq, 99) // out of range: ignored

	out, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{
		"# head of the file",
		"# line comment on schema",
		"# head of entry one",
		"# line comment on alias one",
		"# foot of entry one",
		"# head of entry two",
		"version: 7.10\n",
		"notes: keep me",
		"project: other",
		`version: "7.10"`, // the new scalar 7.10 is a string, so it is quoted
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"alias: three", "head of entry three"} {
		if strings.Contains(got, gone) {
			t.Errorf("output still has %q:\n%s", gone, got)
		}
	}
	if strings.Count(got, "7.10") != 2 {
		t.Errorf("want the untouched 7.10 and the new quoted one:\n%s", got)
	}
}

// TestEditUntouchedRoundTrip: encoding a parsed file nobody edited keeps every
// comment and line of the fixture (the fixture has no blank lines).
func TestEditUntouchedRoundTrip(t *testing.T) {
	doc, _ := parseFixture(t)
	out, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != fixture {
		t.Errorf("round trip changed the file:\n--- want\n%s--- got\n%s", fixture, out)
	}
}

func TestNewScalarQuotesAmbiguousValues(t *testing.T) {
	for _, v := range []string{"7.10", "true", "null", "123", "~", "a: b", "# x"} {
		out, err := Encode(NewMapping("k", v))
		if err != nil {
			t.Fatal(err)
		}
		back, err := UnmarshalNode(out)
		if err != nil {
			t.Fatalf("%q: %v\n%s", v, err, out)
		}
		_, val, _ := MapLookup(back.Content[0], "k")
		if val.Value != v || val.Tag != "!!str" {
			t.Errorf("%q round-tripped as %q (%s):\n%s", v, val.Value, val.Tag, out)
		}
	}
}

func TestMapDeleteAndLookup(t *testing.T) {
	m := NewMapping("a", "1", "b", "2")
	if MapDelete(m, "zzz") {
		t.Error("deleting an absent key reported a change")
	}
	if !MapDelete(m, "a") {
		t.Error("deleting a present key reported no change")
	}
	if _, _, idx := MapLookup(m, "a"); idx >= 0 {
		t.Error("key a still present")
	}
	if k, v, idx := MapLookup(m, "b"); idx != 0 || k.Value != "b" || v.Value != "2" {
		t.Errorf("lookup b = %v %v %d", k, v, idx)
	}
	if _, _, idx := MapLookup(nil, "a"); idx != -1 {
		t.Error("lookup on nil must report -1")
	}
}
