package secrets

import (
	"errors"
	"strings"
	"testing"
)

// content returns a read func and a counter of how often it was called.
func content(s string) (func() ([]byte, error), *int) {
	n := 0
	return func() ([]byte, error) { n++; return []byte(s), nil }, &n
}

// TestScanTreeFile (D-19): files named like secret files are reported by name,
// their small content is scanned too, .git/config is scanned for credentials in
// remote URLs, and every other file yields nothing and is never read.
func TestScanTreeFile(t *testing.T) {
	for _, name := range []string{".env", ".env.local", "id_rsa", "id_ed25519", "id_rsa_work", "server.pem", "tls.key", ".netrc", ".git-credentials", "deploy/prod/.env", "keys/server.pem"} {
		read, calls := content("harmless text\n")
		got := ScanTreeFile(name, 14, read)
		if len(got) != 1 || got[0].Kind != KindSecretFile || got[0].File != name || got[0].Line != 0 {
			t.Errorf("%s: findings %+v, want one secret-file with no line", name, got)
		}
		if *calls != 1 {
			t.Errorf("%s: read called %d times, want 1 (small named files are content-scanned)", name, *calls)
		}
	}

	for _, name := range []string{"id_ed25519.pub", "id_rsa.bak", "README.md", "main.go", "environment", "env.go", "keyboard.txt", "my.pem.txt", "src/id.go", ".envrc"} {
		read, calls := content("token: abc123\n")
		if got := ScanTreeFile(name, 14, read); len(got) != 0 {
			t.Errorf("%s: findings %+v, want none", name, got)
		}
		if *calls != 0 {
			t.Errorf("%s: an ordinary file was read", name)
		}
	}

	// .git/config: the credential in a remote URL, with its line.
	cfg := "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://u:p4ssw0rd@host.example/r.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
	read, _ := content(cfg)
	got := ScanTreeFile(".git/config", int64(len(cfg)), read)
	if len(got) != 1 || got[0].Kind != KindURLCredential || got[0].Line != 4 || got[0].File != ".git/config" {
		t.Errorf(".git/config: %+v, want one url-credential on line 4", got)
	}
	// A nested checkout's config counts too, a clean one yields nothing.
	read, _ = content(cfg)
	if got := ScanTreeFile("vendor/lib/.git/config", int64(len(cfg)), read); len(got) != 1 || got[0].Line != 4 {
		t.Errorf("nested .git/config: %+v", got)
	}
	clean := "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = git@host.example:team/r.git\n"
	read, _ = content(clean)
	if got := ScanTreeFile(".git/config", int64(len(clean)), read); len(got) != 0 {
		t.Errorf("a clean .git/config: %+v, want none", got)
	}
	read, calls := content(cfg)
	if got := ScanTreeFile("docs/config", int64(len(cfg)), read); len(got) != 0 || *calls != 0 {
		t.Errorf("a file called config outside .git: %+v, read %d", got, *calls)
	}

	// Content of a named file: a PEM key body is a finding of its own, with its line.
	pem := "# key\n-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXk=\n-----END OPENSSH PRIVATE KEY-----\n"
	read, _ = content(pem)
	got = ScanTreeFile("id_ed25519", int64(len(pem)), read)
	if len(got) != 2 || got[0].Kind != KindSecretFile || got[1].Kind != KindPrivateKey || got[1].Line != 2 {
		t.Errorf("id_ed25519: %+v, want secret-file then private-key on line 2", got)
	}

	// Over the size limit a named file is reported by name only and never read.
	read, calls = content(pem)
	got = ScanTreeFile("big.pem", MaxTreeFileScan+1, read)
	if len(got) != 1 || got[0].Kind != KindSecretFile || *calls != 0 {
		t.Errorf("a large named file: %+v, read %d times; want the name only", got, *calls)
	}
	// A .git/config over the limit is not read either.
	read, calls = content(cfg)
	if got := ScanTreeFile(".git/config", MaxTreeFileScan+1, read); len(got) != 0 || *calls != 0 {
		t.Errorf("a large .git/config: %+v, read %d times", got, *calls)
	}

	// A read error leaves the name finding and nothing else; a nil read is allowed.
	fail := func() ([]byte, error) { return nil, errors.New("denied") }
	if got := ScanTreeFile(".env", 5, fail); len(got) != 1 || got[0].Kind != KindSecretFile {
		t.Errorf("unreadable .env: %+v", got)
	}
	if got := ScanTreeFile(".env", 5, nil); len(got) != 1 {
		t.Errorf(".env with no reader: %+v", got)
	}

	// No finding carries the value.
	read, _ = content("password: hunter2hunter2\n")
	for _, f := range ScanTreeFile(".env", 25, read) {
		if f.Start != 0 || f.End != 0 || strings.Contains(f.File, "hunter2") {
			t.Errorf("a finding carries a value: %+v", f)
		}
	}
}
