package secrets

import (
	"path"
	"regexp"
	"strings"
)

// KindSecretFile is the kind of a finding made from a file's name alone: the file
// is one that usually holds a credential (`.env`, a private key, `.netrc`), so the
// user should know it travels, whether or not its content looks like a secret.
const KindSecretFile = "secret-file"

// MaxTreeFileScan is the largest file of a working tree whose content is read to
// look for secrets (64 KiB). A larger file that is named like a secret file is
// reported by name only.
const MaxTreeFileScan = 64 << 10

// sshKeyRE is the name of an SSH private key: id_ and a key type or label, with no
// dot, so id_ed25519.pub and id_rsa.bak are not private keys.
var sshKeyRE = regexp.MustCompile(`^id_[A-Za-z0-9_-]+$`)

// secretFileName reports whether the base name of a file says it holds a secret.
func secretFileName(base string) bool {
	switch {
	case base == ".env", strings.HasPrefix(base, ".env."):
		return true
	case base == ".netrc", base == ".git-credentials":
		return true
	case strings.HasSuffix(base, ".pem"), strings.HasSuffix(base, ".key"):
		return true
	}
	return sshKeyRE.MatchString(base)
}

// isGitConfig reports whether rel is a repository's .git/config, at the top of a
// tree or inside a nested checkout.
func isGitConfig(rel string) bool {
	return rel == ".git/config" || strings.HasSuffix(rel, "/.git/config")
}

// ScanTreeFile looks at one regular file of a working tree, rel its slash path
// relative to the tree, size its length, and returns what it finds (D-19: report
// only, nothing is stripped). read returns the file's bytes; it is called only
// for the files whose content is worth reading, and only when size is at most
// MaxTreeFileScan.
//
//   - A file named `.env`, `.env.*`, `.netrc`, `.git-credentials`, `*.pem`,
//     `*.key` or like an SSH private key (`id_*` without a dot) is one finding of
//     KindSecretFile with Line 0 (the place is the file name). Below the size
//     limit its content is also scanned, and each credential found is a finding
//     with its line.
//   - A `.git/config` is scanned for credentials in remote URLs
//     (KindURLCredential) and the like, each with its line.
//   - Any other file yields nothing and is never read.
//
// A finding never carries a value: Start and End are 0 here, only File, Line and
// Kind are filled in.
func ScanTreeFile(rel string, size int64, read func() ([]byte, error)) []Finding {
	named := secretFileName(path.Base(rel))
	if !named && !isGitConfig(rel) {
		return nil
	}
	var out []Finding
	if named {
		out = append(out, Finding{File: rel, Kind: KindSecretFile})
	}
	if size > MaxTreeFileScan || read == nil {
		return out
	}
	data, err := read()
	if err != nil || int64(len(data)) > MaxTreeFileScan {
		return out
	}
	for _, f := range Scan(rel, data) {
		out = append(out, Finding{File: rel, Line: f.Line, Kind: f.Kind})
	}
	return out
}
