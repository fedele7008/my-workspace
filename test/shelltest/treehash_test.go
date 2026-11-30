package shelltest

import (
	"reflect"
	"testing"
)

// TestTreehashDropsEmulatorCache: the amd64 emulator of an arm64 Docker engine
// (Rosetta) creates <cache home>/rosetta the first time an amd64 binary runs
// in a home, so a treehash before and after a command would differ by it on
// the amd64 pass only. treehash leaves out every .cache/rosetta entry, and
// every .cache folder that holds nothing else; any other .cache content still
// shows.
func TestTreehashDropsEmulatorCache(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "rosetta only, cache folder dropped too",
			in: []string{
				"b 755 dir",
				"b/.cache 755 dir",
				"b/.cache/rosetta 755 dir",
				"b/.cache/rosetta/x.aot 644 abc",
				"b/.config 755 dir",
			},
			want: []string{"b 755 dir", "b/.config 755 dir"},
		},
		{
			name: "other cache content kept",
			in: []string{
				"c 755 dir",
				"c/.cache 755 dir",
				"c/.cache/my-workspace 700 dir",
				"c/.cache/rosetta 755 dir",
			},
			want: []string{"c 755 dir", "c/.cache 755 dir", "c/.cache/my-workspace 700 dir"},
		},
		{
			name: "two roots decided separately",
			in: []string{
				"home 755 dir",
				"home/.cache 755 dir",
				"home/.cache/rosetta 755 dir",
				"xdg/.cache 755 dir",
				"xdg/.cache/f 644 abc",
			},
			want: []string{"home 755 dir", "xdg/.cache 755 dir", "xdg/.cache/f 644 abc"},
		},
		{
			name: "a rosetta name elsewhere is not the emulator's",
			in: []string{
				"d/rosetta 755 dir",
				"d/work/.cache-rosetta 644 abc",
				"d/work/x/.cache/rosettax 644 abc",
			},
			want: []string{"d/rosetta 755 dir", "d/work/.cache-rosetta 644 abc", "d/work/x/.cache/rosettax 644 abc"},
		},
		{
			// before: an empty .cache; after: the emulator wrote into it.
			// Both must read the same.
			name: "empty cache folder reads the same before and after",
			in:   []string{"e 755 dir", "e/.cache 755 dir"},
			want: []string{"e 755 dir"},
		},
		{
			name: "absent dir line untouched",
			in:   []string{"xdg absent"},
			want: []string{"xdg absent"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := dropEmulatorCache(append([]string(nil), c.in...))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("dropEmulatorCache(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
		})
	}
}
