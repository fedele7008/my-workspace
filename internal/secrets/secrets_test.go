package secrets

import (
	"reflect"
	"strings"
	"testing"
)

// got is what a test compares: kind, line and the value the span covers.
type got struct {
	Kind  string
	Line  int
	Value string
}

func scan(text string) []got {
	var out []got
	for _, f := range Scan("f.yaml", []byte(text)) {
		out = append(out, got{f.Kind, f.Line, text[f.Start:f.End]})
	}
	return out
}

const pem = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXk\nAAAAAA==\n-----END OPENSSH PRIVATE KEY-----\n"

func TestScan(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []got
	}{
		{"url password", "remote: https://bob:pw@h/x\n", []got{{KindURLCredential, 1, "pw"}}},
		{"token as user name on https", "remote: https://ghp_abc@h/x\n", []got{{KindURLCredential, 1, "ghp_abc"}}},
		{"password with an @ in it", "u: https://bob:p@ss@h/x\n", []got{{KindURLCredential, 1, "p@ss"}}},
		{"password on ssh", "u: ssh://bob:pw@h/x\n", []got{{KindURLCredential, 1, "pw"}}},
		{"lone login on ssh", "u: ssh://git@h/x\n", nil},
		{"scp-like remote", "u: git@h:team/x.git\n", nil},
		{"empty password", "u: https://bob:@h/x\n", nil},
		{"no userinfo", "u: https://h/x\n", nil},
		{"bare token", "token: abc\n", []got{{KindToken, 1, "abc"}}},
		{"quoted password", "password: \"p w\"\n", []got{{KindPassword, 1, "p w"}}},
		{"single quoted", "secret: 'a b'\n", []got{{KindToken, 1, "a b"}}},
		{"list item", "- api_key: k1\n", []got{{KindToken, 1, "k1"}}},
		{"indented under a parent", "a:\n  b:\n    passwd: hunter2   # note\n", []got{{KindPassword, 3, "hunter2"}}},
		{"key case does not matter", "API-Key: k2\n", []got{{KindToken, 1, "k2"}}},
		{"cookie and credential", "cookie: c1\ncredential: c2\n", []got{{KindToken, 1, "c1"}, {KindToken, 2, "c2"}}},
		{"json", `{"name":"x","token":"t-1","n":1}` + "\n", []got{{KindToken, 1, "t-1"}}},
		{"json password without quotes around a number", `{"password": 12345}` + "\n", []got{{KindPassword, 1, "12345"}}},
		{"null tilde empty alias", "api_key: ~\ntoken: \"\"\ntoken: null\ntoken: *ref\ntoken:\n", nil},
		{"block scalar is not a value on its line", "token: |\n  abc\n", nil},
		{"client key data", "client-key-data: QUJD\n", []got{{KindPrivateKey, 1, "QUJD"}}},
		{"pem block", "k: |\n  " + pem, []got{{KindPrivateKey, 2, "b3BlbnNzaC1rZXk\nAAAAAA=="}}},
		{"pem on one line", `{"k":"-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\n"}` + "\n", []got{{KindPrivateKey, 1, `\nMIIE\n`}}},
		{"a public key is not a secret", "-----BEGIN PUBLIC KEY-----\nMIIB\n-----END PUBLIC KEY-----\n", nil},
		{"ordinary keys", "author: me\nname: tokenizer-docs\nproject: p\n", nil},
		{"byte order and lines", "a: 1\ntoken: t1\nremote: https://u:p@h/\npassword: x1\n",
			[]got{{KindToken, 2, "t1"}, {KindURLCredential, 3, "p"}, {KindPassword, 4, "x1"}}},
		{"one secret not two", "token: https://u:pw@h/\n", []got{{KindToken, 1, "https://u:pw@h/"}}},
		{"crlf lines", "token: abc\r\npassword: def\r\n", []got{{KindToken, 1, "abc"}, {KindPassword, 2, "def"}}},
		{"no trailing newline", "token: abc", []got{{KindToken, 1, "abc"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if g := scan(tc.text); !reflect.DeepEqual(g, tc.want) {
				t.Errorf("Scan(%q)\n got  %v\n want %v", tc.text, g, tc.want)
			}
		})
	}
}

func TestScanFileAndOrder(t *testing.T) {
	fs := Scan("repo.yaml", []byte("password: a\nx: https://u:b@h\n"))
	if len(fs) != 2 || fs[0].File != "repo.yaml" || fs[0].Start >= fs[1].Start {
		t.Errorf("findings = %+v, want two for repo.yaml in byte order", fs)
	}
	if Scan("f", nil) != nil || Scan("f", []byte("")) != nil {
		t.Error("empty input has findings")
	}
}

func TestMask(t *testing.T) {
	plain := "schema: 1\nauthor: me\nremote: git@h:x.git\n"
	if m := Mask(plain); m != plain {
		t.Errorf("text without findings changed: %q", m)
	}
	cases := []struct{ in, want string }{
		{"remote: https://bob:pw@h/x\n", "remote: https://bob:***@h/x\n"},
		{"remote: https://ghp_abc@h/x\n", "remote: https://***@h/x\n"},
		{"token: abc  # keep\n", "token: ***  # keep\n"},
		{"password: \"p w\"\n", "password: \"***\"\n"},
		{"k: |\n  " + pem, "k: |\n  -----BEGIN OPENSSH PRIVATE KEY-----\n***\n-----END OPENSSH PRIVATE KEY-----\n"},
		{`{"token":"t-1","n":1}`, `{"token":"***","n":1}`},
	}
	for _, tc := range cases {
		if got := Mask(tc.in); got != tc.want {
			t.Errorf("Mask(%q)\n got  %q\n want %q", tc.in, got, tc.want)
		}
	}
	// No value survives, however many there are.
	many := strings.Repeat("token: sekrit\n", 50)
	if m := Mask(many); strings.Contains(m, "sekrit") || strings.Count(m, "***") != 50 {
		t.Errorf("Mask left a value or lost a mask: %q", m[:60])
	}
}
