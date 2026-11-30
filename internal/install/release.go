package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"my-workspace/internal/config"
)

// Release file names that are not binaries (research Pattern 3).
const (
	ChecksumsFile = "checksums.txt"
	ManifestFile  = "manifest.json"
	InstallScript = "install.sh"
)

// ManifestSchema is the manifest.json schema version this core reads.
const ManifestSchema = 1

// Arches are the release architectures; a manifest platform key is
// Platform(arch) for one of them.
var Arches = []string{"amd64", "arm64"}

// VersionRE is the charset and length of a version that may appear in an asset
// name. It admits no path separator.
var VersionRE = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,64}$`)

// AssetNameRE matches exactly the two release binary names: the core
// my-workspace_linux_<arch> and an add-on my-workspace-<name>_<version>_linux_<arch>
// with arch amd64 or arm64, an add-on name of [a-z][a-z0-9-]{0,31} and a version
// from VersionRE. Nothing taken from a remote file is used as a path component
// without matching it (T-04.2-06).
var AssetNameRE = regexp.MustCompile(`^my-workspace(?:-[a-z][a-z0-9-]{0,31}_[0-9A-Za-z.+-]{1,64})?_linux_(?:amd64|arm64)$`)

// checksumLineRE is one GoReleaser checksums.txt line.
var checksumLineRE = regexp.MustCompile(`^([0-9a-f]{64})  (\S+)$`)

// shaRE is a lowercase hex sha256 digest.
var shaRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Platform is the manifest platform key for arch: linux/<arch>.
func Platform(arch string) string { return "linux/" + arch }

// CoreAsset is the core's release asset name for arch.
func CoreAsset(arch string) string { return "my-workspace_linux_" + arch }

// AddonAsset is add-on name's release asset name at version for arch.
func AddonAsset(name, version, arch string) string {
	return addonPrefix + name + "_" + version + "_linux_" + arch
}

// errNotChecksums is ParseChecksums' refusal of a body that is not a checksums
// file, usually an HTML error page (research Pitfall 13).
const errNotChecksums = "not a checksums file (line %d): a wrong URL or a private repository?"

// ParseChecksums parses a checksums.txt body into asset name -> sha256. Every
// non-empty line must be `<64 lowercase hex><two spaces><name>` where name is a
// release asset name (AssetNameRE), manifest.json or install.sh (GoReleaser
// lists only assets; the other two are allowed for hand-made mirrors). A
// duplicate name or an empty body is refused. Line content is never echoed.
func ParseChecksums(b []byte) (map[string]string, error) {
	out := map[string]string{}
	for i, line := range strings.Split(string(b), "\n") {
		if line == "" {
			continue
		}
		m := checksumLineRE.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf(errNotChecksums, i+1)
		}
		name := m[2]
		if !AssetNameRE.MatchString(name) && name != ManifestFile && name != InstallScript {
			return nil, fmt.Errorf("checksums file line %d: not a release file name", i+1)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("checksums file line %d: %s is listed twice", i+1, name)
		}
		out[name] = m[1]
	}
	if len(out) == 0 {
		return nil, errors.New("checksums file is empty")
	}
	return out, nil
}

// File is one release asset as manifest.json describes it.
type File struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// AddonRelease is one add-on in manifest.json: its version, protocol, the
// oldest core it needs and its files by platform key.
type AddonRelease struct {
	Version  string          `json:"version"`
	Protocol int             `json:"protocol"`
	MinCore  string          `json:"min_core"`
	Files    map[string]File `json:"files"`
}

// Manifest is manifest.json, the release description (D-18, research
// Pattern 6). Unknown fields are ignored on read so a newer release can add
// some without a schema bump; a newer schema is refused.
type Manifest struct {
	Schema   int    `json:"schema"`
	Version  string `json:"version"`
	Released string `json:"released"`
	Protocol int    `json:"protocol"`
	Core     struct {
		Files map[string]File `json:"files"`
	} `json:"core"`
	Addons map[string]AddonRelease `json:"addons"`
}

// ParseManifest parses and checks a manifest.json body. The schema is checked
// first (missing or newer is refused), then the version, protocol, every
// platform key (linux/amd64 or linux/arm64 only), every add-on name
// (config.ValidAddonName), every file name (exactly CoreAsset or AddonAsset
// for its platform), sha256 (lowercase hex) and size (positive).
func ParseManifest(b []byte) (Manifest, error) {
	// The schema is read on its own first, so a newer manifest is refused with
	// a clear message even when the rest of it would not decode as schema 1.
	var head map[string]json.RawMessage
	if err := json.Unmarshal(b, &head); err != nil {
		return Manifest{}, fmt.Errorf("%s: not a manifest: %w", ManifestFile, err)
	}
	var schema int
	if raw, ok := head["schema"]; !ok || json.Unmarshal(raw, &schema) != nil || schema < 1 {
		return Manifest{}, fmt.Errorf("%s: no schema version", ManifestFile)
	}
	if schema > ManifestSchema {
		return Manifest{}, fmt.Errorf("%s: schema %d is newer than this my-workspace understands (%d); update my-workspace first",
			ManifestFile, schema, ManifestSchema)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	if err := m.check(); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	return m, nil
}

// check validates every field ParseManifest promises.
func (m Manifest) check() error {
	if !VersionRE.MatchString(m.Version) {
		return errors.New("invalid version")
	}
	if m.Protocol < 1 {
		return errors.New("invalid protocol")
	}
	if err := checkFiles("core", m.Core.Files, CoreAsset); err != nil {
		return err
	}
	names := make([]string, 0, len(m.Addons))
	for n := range m.Addons {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		a := m.Addons[n]
		if !config.ValidAddonName(n) {
			return fmt.Errorf("invalid add-on name %q", n)
		}
		if !VersionRE.MatchString(a.Version) {
			return fmt.Errorf("add-on %s: invalid version", n)
		}
		if a.Protocol < 1 {
			return fmt.Errorf("add-on %s: invalid protocol", n)
		}
		if a.MinCore != "" && !VersionRE.MatchString(a.MinCore) {
			return fmt.Errorf("add-on %s: invalid min_core", n)
		}
		asset := func(arch string) string { return AddonAsset(n, a.Version, arch) }
		if err := checkFiles("add-on "+n, a.Files, asset); err != nil {
			return err
		}
	}
	return nil
}

// checkFiles checks a platform -> File map: known platform keys only, each name
// exactly asset(arch) (and so matching AssetNameRE), a sha256 and a size.
func checkFiles(what string, files map[string]File, asset func(arch string) string) error {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		arch, ok := platformArch(k)
		if !ok {
			return fmt.Errorf("%s: unsupported platform %q", what, k)
		}
		f := files[k]
		if want := asset(arch); f.Name != want || !AssetNameRE.MatchString(f.Name) {
			return fmt.Errorf("%s %s: file name is not %s", what, k, want)
		}
		if !shaRE.MatchString(f.SHA256) {
			return fmt.Errorf("%s %s: invalid sha256", what, k)
		}
		if f.Size <= 0 {
			return fmt.Errorf("%s %s: invalid size", what, k)
		}
	}
	return nil
}

// platformArch maps a manifest platform key to its arch.
func platformArch(key string) (string, bool) {
	for _, a := range Arches {
		if key == Platform(a) {
			return a, true
		}
	}
	return "", false
}

// MarshalManifest renders m as manifest.json: two-space indented JSON with map
// keys sorted (encoding/json sorts them) and a trailing newline, so the same
// manifest always yields the same bytes.
func MarshalManifest(m Manifest) ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Grow(len(b) + 1)
	buf.Write(b)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}
