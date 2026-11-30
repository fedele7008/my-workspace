package install

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"my-workspace/internal/matcher"
)

// Caps on a release tarball (T-04.2-11). Variables so a test can lower the
// total; nothing else changes them.
var (
	tarMaxEntries          = 256
	tarMaxEntryBytes int64 = 128 << 20
	tarMaxTotal      int64 = 1 << 30
)

// isReleaseFile reports whether name is a file a release directory holds: a
// release binary (AssetNameRE), checksums.txt, manifest.json or install.sh. No
// such name has a path separator or is "..".
func isReleaseFile(name string) bool {
	return AssetNameRE.MatchString(name) || name == ChecksumsFile || name == ManifestFile || name == InstallScript
}

// sizeText renders a byte count for a message: whole MiB or KiB when exact.
func sizeText(n int64) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<10 && n%(1<<10) == 0:
		return fmt.Sprintf("%d KiB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// tarPlanned is one file extractRelease will write: the entry's index in the
// stream, its header name and size, and the base name it is written as.
type tarPlanned struct {
	index int
	name  string
	size  int64
	out   string
}

// extractRelease extracts the release tarball archive (a .tar.gz of a release
// directory, adopted open question 4) into the existing directory dst
// (T-04.2-10). The archive is read twice. The first pass reads only headers and
// refuses the whole archive when any entry is not a regular file or a folder,
// has an absolute name, a ".." part, a control character, sits deeper than one
// top folder, repeats a name, or when the entries do not share one optional top
// folder; caps bound the entry count, each size and the total. Regular files
// whose base name is not a release file name are skipped. The second pass
// writes the planned files through os.Root on dst with O_EXCL and mode 0600,
// checking that the stream still matches the first pass. Any refusal or error
// removes every file written so far; messages name the entry, sanitised.
func extractRelease(archive, dst string) (err error) {
	plan, err := planRelease(archive)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer root.Close()

	var written []string
	defer func() {
		if err != nil {
			for _, n := range written {
				_ = root.Remove(n)
			}
		}
	}()

	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("release archive: not a gzip file: %s", matcher.Sanitize(err.Error()))
	}
	tr := tar.NewReader(gz)
	next := 0
	for i := 0; next < len(plan); i++ {
		hdr, err := tr.Next()
		if err != nil {
			return fmt.Errorf("release archive changed while it was read: %s", readErr(err))
		}
		p := plan[next]
		if i != p.index {
			continue
		}
		if hdr.Name != p.name || hdr.Size != p.size || hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("release archive changed while it was read (entry %q)", matcher.Sanitize(hdr.Name))
		}
		out, err := root.OpenFile(p.out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("release archive entry %q: %s", matcher.Sanitize(hdr.Name), matcher.Sanitize(err.Error()))
		}
		written = append(written, p.out)
		_, cerr := io.CopyN(out, tr, p.size)
		if err := out.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			return fmt.Errorf("release archive entry %q: %s", matcher.Sanitize(hdr.Name), readErr(cerr))
		}
		next++
	}
	return nil
}

// readErr is a read error's text for a message: EOF reads as a cut-off archive.
func readErr(err error) string {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "the archive is cut off"
	}
	return matcher.Sanitize(err.Error())
}

// planRelease is extractRelease's first pass: it checks every header and
// returns the files to write in stream order.
func planRelease(archive string) ([]tarPlanned, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("release archive: not a gzip file: %s", matcher.Sanitize(err.Error()))
	}
	tr := tar.NewReader(gz)

	var (
		plan  []tarPlanned
		seen  = map[string]bool{}
		total int64
		top   string // the shared top folder, "" while none is known
		flat  bool   // a file sits at the top level
	)
	for i := 0; ; i++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("release archive: %s", readErr(err))
		}
		if i >= tarMaxEntries {
			return nil, fmt.Errorf("release archive has more than %d entries", tarMaxEntries)
		}
		refuse := func(why string) error {
			return fmt.Errorf("release archive entry %q: %s", matcher.Sanitize(hdr.Name), why)
		}
		for k := range hdr.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse") {
				return nil, refuse("a sparse file is not accepted")
			}
		}
		parts, err := entryParts(hdr.Name)
		if err != nil {
			return nil, refuse(err.Error())
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			switch len(parts) {
			case 0: // the archive root, "./"
			case 1:
				if flat || (top != "" && top != parts[0]) {
					return nil, refuse("a release archive holds one folder or loose files, not both")
				}
				top = parts[0]
			default:
				return nil, refuse("folders inside the release folder are not accepted")
			}
			continue
		case tar.TypeReg:
		default:
			return nil, refuse("only regular files are accepted (no links or devices)")
		}

		var base string
		switch len(parts) {
		case 1:
			if top != "" {
				return nil, refuse("a release archive holds one folder or loose files, not both")
			}
			flat, base = true, parts[0]
		case 2:
			if flat || (top != "" && top != parts[0]) {
				return nil, refuse("a release archive holds one folder or loose files, not both")
			}
			top, base = parts[0], parts[1]
		default:
			return nil, refuse("the file sits deeper than one folder")
		}
		if hdr.Size < 0 {
			return nil, refuse("invalid size")
		}
		if hdr.Size > tarMaxEntryBytes {
			return nil, refuse("larger than the " + sizeText(tarMaxEntryBytes) + " cap")
		}
		if total += hdr.Size; total > tarMaxTotal {
			return nil, refuse("the archive's total size passes the " + sizeText(tarMaxTotal) + " cap")
		}
		if seen[base] {
			return nil, refuse(base + " is in the archive twice")
		}
		seen[base] = true
		if isReleaseFile(base) {
			plan = append(plan, tarPlanned{index: i, name: hdr.Name, size: hdr.Size, out: base})
		}
	}
	return plan, nil
}

// entryParts splits a tar entry name into its parts after a leading "./" and
// a trailing "/". It refuses an empty, absolute or control-character name, a
// backslash and any "", "." or ".." part, so no part can leave the target.
func entryParts(name string) ([]string, error) {
	if name == "" {
		return nil, errors.New("empty name")
	}
	if strings.HasPrefix(name, "/") {
		return nil, errors.New("an absolute path is not accepted")
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' }) {
		return nil, errors.New("the name has a control character or a backslash")
	}
	n := strings.TrimSuffix(name, "/")
	for strings.HasPrefix(n, "./") {
		n = n[2:]
	}
	if n == "." || n == "" {
		return nil, nil
	}
	parts := strings.Split(n, "/")
	for _, p := range parts {
		switch p {
		case "..":
			return nil, errors.New("a \"..\" part is not accepted")
		case "", ".":
			return nil, errors.New("an empty or \".\" part is not accepted")
		}
	}
	return parts, nil
}
