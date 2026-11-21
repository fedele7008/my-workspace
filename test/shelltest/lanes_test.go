package shelltest

import (
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// matchVersion reports whether got satisfies pin. Both are dotted numeric
// versions compared component by component: a pin matches when every pin
// component equals the same component of got, so 5.5 matches 5.5.1 but neither
// 5.50 nor 5.15.
func matchVersion(pin, got string) bool {
	pc := strings.Split(pin, ".")
	gc := strings.Split(got, ".")
	if len(gc) < len(pc) {
		return false
	}
	for i, p := range pc {
		pn, err := strconv.Atoi(p)
		if err != nil {
			return false
		}
		gn, err := strconv.Atoi(gc[i])
		if err != nil {
			return false
		}
		if pn != gn {
			return false
		}
	}
	return true
}

// TestVersionMatch is host-safe: it never calls RequireContainer.
func TestVersionMatch(t *testing.T) {
	for _, tc := range []struct {
		pin, got string
		want     bool
	}{
		{"5.5", "5.5.1", true},
		{"5.5", "5.5", true},
		{"5.5", "5.50", false},
		{"5.5", "5.15", false},
		{"4.9", "4.9.3", true},
		{"4.9", "4.10.0", false},
		{"5.5", "5", false},
		{"5.5", "", false},
		{"5.5", "5.x", false},
		{"4.4", "4.4.20", true},
	} {
		if got := matchVersion(tc.pin, tc.got); got != tc.want {
			t.Errorf("matchVersion(%q, %q) = %v, want %v", tc.pin, tc.got, got, tc.want)
		}
	}
}

// lanePins are the shell versions each lane must carry. The fish31 lane pins only
// fish: its bash and zsh still run every test but are not part of the floor.
var lanePins = map[string]map[Shell]string{
	"min":    {Bash: "4.4", Zsh: "5.5", Fish: "3.3"},
	"fish31": {Fish: "3.1"},
	"latest": {Bash: "5.2", Zsh: "5.9", Fish: "4.9"},
}

var versionRE = map[Shell]*regexp.Regexp{
	Bash: regexp.MustCompile(`^GNU bash, version (\d+(?:\.\d+)*)`),
	Zsh:  regexp.MustCompile(`^zsh (\d+(?:\.\d+)*)`),
	Fish: regexp.MustCompile(`^fish, version (\d+(?:\.\d+)*)`),
}

// TestLaneVersions fails a lane whose shells report a version outside the lane's
// pin, so a silently drifting base image cannot pass as the minimum set.
func TestLaneVersions(t *testing.T) {
	RequireContainer(t)
	lane := Lane()
	pins, ok := lanePins[lane]
	if !ok {
		t.Fatalf("unknown lane %q in %s", lane, laneFile)
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		out, err := exec.Command(string(sh), "--version").CombinedOutput()
		if err != nil {
			t.Fatalf("%s --version: %v\n%s", sh, err, out)
		}
		first, _, _ := strings.Cut(string(out), "\n")
		t.Logf("lane %s: %s", lane, first)
		pin, pinned := pins[sh]
		if !pinned {
			continue
		}
		m := versionRE[sh].FindStringSubmatch(first)
		if m == nil {
			t.Errorf("lane %s: cannot parse %s version from %q", lane, sh, first)
			continue
		}
		if !matchVersion(pin, m[1]) {
			t.Errorf("lane %s: %s version %q (from %q) is outside the pin %s", lane, sh, m[1], first, pin)
		}
	}
}
