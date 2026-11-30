package install

import "testing"

// TestCompare (D-07): versions compare like semver 2.0 with prereleases; a
// leading v and build metadata are ignored; dev, an empty string and anything
// that is not MAJOR.MINOR.PATCH compare as unknown (ok false).
func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"1.2.3", "1.2.4", -1, true},
		{"1.2.4", "1.2.3", 1, true},
		{"v1.2.3", "1.2.3", 0, true},
		{"1.10.0", "1.9.9", 1, true},
		{"2.0.0", "1.99.99", 1, true},
		{"9.9.8-test", "9.9.9-test", -1, true},
		{"9.9.9-test", "9.9.9", -1, true},
		{"1.0.0-rc1", "1.0.0", -1, true},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1, true},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1, true},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1, true},
		{"1.0.0-beta", "1.0.0-alpha", 1, true},
		{"1.0.0-1", "1.0.0-alpha", -1, true},
		{"0.0.0-SNAPSHOT-abc", "0.0.1", -1, true},
		{"1.0.0+b1", "1.0.0", 0, true},
		{"1.0.0-rc.1+b2", "1.0.0-rc.1+b9", 0, true},
		{"1.0.0-99999999999999999999999", "1.0.0-100000000000000000000000", -1, true},
		{"dev", "1.0.0", 0, false},
		{"1.0.0", "dev", 0, false},
		{"", "1.0.0", 0, false},
		{"1.2", "1.2.0", 0, false},
		{"1.2.3.4", "1.2.3", 0, false},
		{"1.2.x", "1.2.3", 0, false},
		{"1.2.3-", "1.2.3", 0, false},
		{"1.2.3-a..b", "1.2.3", 0, false},
		{"1.2.3+", "1.2.3", 0, false},
		{"vv1.2.3", "1.2.3", 0, false},
		{" 1.2.3", "1.2.3", 0, false},
		{"99999999999999999999999.0.0", "1.0.0", 0, false},
	}
	for _, c := range cases {
		got, ok := Compare(c.a, c.b)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("Compare(%q, %q) = %d, %v; want %d, %v", c.a, c.b, got, ok, c.want, c.ok)
		}
	}
}
