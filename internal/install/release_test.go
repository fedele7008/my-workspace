package install

import (
	"bytes"
	"strings"
	"testing"
)

const (
	shaA = "3b0518a5a3f7f0ad0d1c09d5f6c5e8c0b2f0e6a5d1c1b0a99887766554433221"
	shaB = "76e7a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e"
)

// TestParseChecksums (Pitfall 13, T-04.2-06): only GoReleaser-style lines of
// 64 lowercase hex, two spaces and a known file name are accepted.
func TestParseChecksums(t *testing.T) {
	good := shaA + "  my-workspace_linux_amd64\n" +
		shaB + "  my-workspace-rbt_1.2.0_linux_arm64\n" +
		"\n" +
		shaA + "  manifest.json\n" +
		shaB + "  install.sh\n"
	got, err := ParseChecksums([]byte(good))
	if err != nil {
		t.Fatalf("ParseChecksums(good): %v", err)
	}
	want := map[string]string{
		"my-workspace_linux_amd64":           shaA,
		"my-workspace-rbt_1.2.0_linux_arm64": shaB,
		"manifest.json":                      shaA,
		"install.sh":                         shaB,
	}
	if len(got) != len(want) {
		t.Fatalf("ParseChecksums(good) = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("ParseChecksums(good)[%q] = %q, want %q", k, got[k], v)
		}
	}

	html := "<!DOCTYPE html>\n<html><head><title>Not Found</title></head></html>\n"
	_, err = ParseChecksums([]byte(html))
	if err == nil || !strings.Contains(err.Error(), "not a checksums file") {
		t.Fatalf("ParseChecksums(html) err = %v, want one containing %q", err, "not a checksums file")
	}
	for _, word := range []string{"private repository", "wrong URL"} {
		if !strings.Contains(err.Error(), word) {
			t.Errorf("ParseChecksums(html) err %q does not mention %q", err, word)
		}
	}

	bad := map[string]string{
		"one space":       shaA + " my-workspace_linux_amd64\n",
		"uppercase hex":   strings.ToUpper(shaA) + "  my-workspace_linux_amd64\n",
		"short hex":       shaA[:63] + "  my-workspace_linux_amd64\n",
		"slash in name":   shaA + "  dir/my-workspace_linux_amd64\n",
		"dotdot name":     shaA + "  ..\n",
		"traversal name":  shaA + "  ../my-workspace_linux_amd64\n",
		"unknown name":    shaA + "  README.md\n",
		"other platform":  shaA + "  my-workspace_darwin_amd64\n",
		"duplicate name":  shaA + "  my-workspace_linux_amd64\n" + shaB + "  my-workspace_linux_amd64\n",
		"empty body":      "",
		"only blanks":     "\n\n",
		"trailing space":  shaA + "  my-workspace_linux_amd64 \n",
		"binary star":     shaA + " *my-workspace_linux_amd64\n",
		"crlf line":       shaA + "  my-workspace_linux_amd64\r\n",
		"leading garbage": "x" + shaA + "  my-workspace_linux_amd64\n",
	}
	for name, body := range bad {
		if m, err := ParseChecksums([]byte(body)); err == nil {
			t.Errorf("ParseChecksums(%s) = %v, nil; want an error", name, m)
		}
	}
}

// manifestJSON is a schema-1 manifest with core files for both platforms and
// two add-ons; extra is spliced in as additional top-level members.
func manifestJSON(extra string) string {
	return `{
  "schema": 1,
  "version": "1.2.0",
  "released": "2026-11-26T10:00:00Z",
  "protocol": 1,` + extra + `
  "core": {"files": {
    "linux/amd64": {"name": "my-workspace_linux_amd64", "sha256": "` + shaA + `", "size": 10039458},
    "linux/arm64": {"name": "my-workspace_linux_arm64", "sha256": "` + shaB + `", "size": 9306274}
  }},
  "addons": {
    "repo": {"version": "1.2.0", "protocol": 1, "min_core": "1.2.0", "files": {
      "linux/amd64": {"name": "my-workspace-repo_1.2.0_linux_amd64", "sha256": "` + shaA + `", "size": 6426786}
    }},
    "rbt": {"version": "1.2.0-rc.1", "protocol": 1, "min_core": "1.2.0", "files": {
      "linux/arm64": {"name": "my-workspace-rbt_1.2.0-rc.1_linux_arm64", "sha256": "` + shaB + `", "size": 6000000}
    }}
  }
}
`
}

// TestParseManifest (D-18, D-19, T-04.2-06): schema 1 parses, a newer schema is
// refused first, unknown fields are ignored, and every name, platform, sha and
// size is checked.
func TestParseManifest(t *testing.T) {
	m, err := ParseManifest([]byte(manifestJSON("")))
	if err != nil {
		t.Fatalf("ParseManifest(good): %v", err)
	}
	if m.Schema != 1 || m.Version != "1.2.0" || m.Protocol != 1 || m.Released != "2026-11-26T10:00:00Z" {
		t.Errorf("ParseManifest(good) header = %+v", m)
	}
	if f := m.Core.Files["linux/arm64"]; f.Name != "my-workspace_linux_arm64" || f.SHA256 != shaB || f.Size != 9306274 {
		t.Errorf("core linux/arm64 = %+v", f)
	}
	if a := m.Addons["rbt"]; a.Version != "1.2.0-rc.1" || a.MinCore != "1.2.0" || a.Protocol != 1 || a.Files["linux/arm64"].Size != 6000000 {
		t.Errorf("addon rbt = %+v", a)
	}
	if len(m.Addons) != 2 {
		t.Errorf("addons = %d, want 2", len(m.Addons))
	}

	if _, err := ParseManifest([]byte(manifestJSON(`
  "future": {"anything": [1, 2, 3]},`))); err != nil {
		t.Errorf("ParseManifest(unknown field): %v", err)
	}

	newer := strings.Replace(manifestJSON(""), `"schema": 1`, `"schema": 2`, 1)
	// A newer schema is refused even when the rest would not parse as schema 1.
	newer = strings.Replace(newer, `"linux/amd64"`, `"plan9/amd64"`, 1)
	if _, err := ParseManifest([]byte(newer)); err == nil || !strings.Contains(err.Error(), "newer than this my-workspace") {
		t.Errorf("ParseManifest(schema 2) err = %v, want one containing %q", err, "newer than this my-workspace")
	}

	bad := map[string]string{
		"no schema":        strings.Replace(manifestJSON(""), `"schema": 1,`, ``, 1),
		"not json":         "<html>404</html>",
		"darwin platform":  strings.Replace(manifestJSON(""), `"linux/amd64": {"name": "my-workspace_linux_amd64"`, `"darwin/amd64": {"name": "my-workspace_linux_amd64"`, 1),
		"windows platform": strings.Replace(manifestJSON(""), `"linux/arm64": {"name": "my-workspace-rbt`, `"windows/arm64": {"name": "my-workspace-rbt`, 1),
		"bad addon name":   strings.Replace(manifestJSON(""), `"repo": {`, `"Repo": {`, 1),
		"reserved addon":   strings.Replace(manifestJSON(""), `"repo": {`, `"config": {`, 1),
		"bad asset name":   strings.Replace(manifestJSON(""), `"my-workspace_linux_amd64"`, `"../my-workspace_linux_amd64"`, 1),
		"core name arch":   strings.Replace(manifestJSON(""), `"my-workspace_linux_amd64"`, `"my-workspace_linux_arm64"`, 1),
		"addon name drift": strings.Replace(manifestJSON(""), `"my-workspace-repo_1.2.0_linux_amd64"`, `"my-workspace-repo_1.1.0_linux_amd64"`, 1),
		"addon other name": strings.Replace(manifestJSON(""), `"my-workspace-repo_1.2.0_linux_amd64"`, `"my-workspace-kube_1.2.0_linux_amd64"`, 1),
		"bad sha":          strings.Replace(manifestJSON(""), shaA, strings.ToUpper(shaA), 1),
		"short sha":        strings.Replace(manifestJSON(""), shaA, shaA[:10], 1),
		"zero size":        strings.Replace(manifestJSON(""), `"size": 10039458`, `"size": 0`, 1),
		"negative size":    strings.Replace(manifestJSON(""), `"size": 10039458`, `"size": -1`, 1),
		"bad version":      strings.Replace(manifestJSON(""), `"version": "1.2.0",`, `"version": "1.2.0/../x",`, 1),
		"empty version":    strings.Replace(manifestJSON(""), `"version": "1.2.0",`, `"version": "",`, 1),
		"bad min_core":     strings.Replace(manifestJSON(""), `"min_core": "1.2.0"`, `"min_core": "a b"`, 1),
		"zero protocol":    strings.Replace(manifestJSON(""), `"protocol": 1,`+"\n", `"protocol": 0,`+"\n", 1),
	}
	for name, body := range bad {
		if _, err := ParseManifest([]byte(body)); err == nil {
			t.Errorf("ParseManifest(%s) = nil error, want a refusal", name)
		}
	}
}

// TestMarshalManifestStable: marshal -> parse -> marshal is byte-identical, ends
// with a newline and lists map keys in sorted order.
func TestMarshalManifestStable(t *testing.T) {
	m, err := ParseManifest([]byte(manifestJSON("")))
	if err != nil {
		t.Fatal(err)
	}
	first, err := MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := ParseManifest(first)
	if err != nil {
		t.Fatalf("ParseManifest(MarshalManifest(m)): %v\n%s", err, first)
	}
	second, err := MarshalManifest(m2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("marshal is not stable:\n%s\n---\n%s", first, second)
	}
	if !bytes.HasSuffix(first, []byte("}\n")) {
		t.Errorf("marshal does not end with a newline: %q", first[len(first)-5:])
	}
	if !bytes.Contains(first, []byte("\n  \"schema\": 1,")) {
		t.Errorf("marshal is not indented with two spaces:\n%s", first)
	}
	s := string(first)
	if !(strings.Index(s, `"rbt"`) < strings.Index(s, `"repo"`)) {
		t.Errorf("add-on keys not sorted:\n%s", s)
	}
	if !(strings.Index(s, `"linux/amd64"`) < strings.Index(s, `"linux/arm64"`)) {
		t.Errorf("platform keys not sorted:\n%s", s)
	}
}

// TestAssetNames: the release asset name scheme (research Pattern 3).
func TestAssetNames(t *testing.T) {
	if got := CoreAsset("arm64"); got != "my-workspace_linux_arm64" {
		t.Errorf("CoreAsset(arm64) = %q", got)
	}
	if got := AddonAsset("rbt", "1.2.0", "amd64"); got != "my-workspace-rbt_1.2.0_linux_amd64" {
		t.Errorf("AddonAsset(rbt, 1.2.0, amd64) = %q", got)
	}
	if got := Platform("amd64"); got != "linux/amd64" {
		t.Errorf("Platform(amd64) = %q", got)
	}
	match := []string{
		CoreAsset("arm64"),
		CoreAsset("amd64"),
		AddonAsset("rbt", "1.2.0", "amd64"),
		"my-workspace-example_1.0.0_linux_amd64",
		"my-workspace-repo_0.0.0-SNAPSHOT-abc1234_linux_arm64",
		"my-workspace-kube-x_1.0.0+b1_linux_amd64",
	}
	for _, n := range match {
		if !AssetNameRE.MatchString(n) {
			t.Errorf("AssetNameRE does not match %q", n)
		}
	}
	noMatch := []string{
		"../x",
		"my-workspace",
		"my-workspace_linux_386",
		"my-workspace_darwin_amd64",
		"my-workspace-Rbt_1.2.0_linux_amd64",
		"my-workspace-rbt_linux_amd64",
		"my-workspace-rbt_1.2.0_linux_amd64/x",
		"my-workspace-rbt_1/2_linux_amd64",
		"x/my-workspace_linux_amd64",
		"my-workspace_linux_amd64\n",
		"manifest.json",
	}
	for _, n := range noMatch {
		if AssetNameRE.MatchString(n) {
			t.Errorf("AssetNameRE matches %q", n)
		}
	}
	for _, v := range []string{"1.2.0", "0.0.0-SNAPSHOT-abc", "1.0.0+b1"} {
		if !VersionRE.MatchString(v) {
			t.Errorf("VersionRE does not match %q", v)
		}
	}
	for _, v := range []string{"", "1/2", "1 2", "1_2", strings.Repeat("1", 65)} {
		if VersionRE.MatchString(v) {
			t.Errorf("VersionRE matches %q", v)
		}
	}
}
