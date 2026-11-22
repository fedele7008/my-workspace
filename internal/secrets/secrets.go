// Package secrets finds credentials in text and masks them. It is the core's own
// scanner for the migration bundle (Phase 3, D-07, D-08, D-09): the bundle may
// carry secrets, so export reports which ones travel (kind and place, never the
// value) and inspect shows the bundle with the values masked unless the user asks
// to see them.
//
// The scanner reports and masks; it never strips data out of a bundle. What it
// cannot recognise it does not see, so a clean report means "nothing this scanner
// knows", not "nothing secret".
//
// Three shapes are recognised:
//
//   - URL userinfo in any `scheme://userinfo@host` text: the part after the first
//     colon is a url-credential; a lone name on http or https is one as a whole
//     (a personal access token used as the user name), a lone name on ssh, git or
//     any other scheme is a login and not a secret. net/url is not used, because
//     it rejects the unusual passwords that most need finding.
//   - key/value lines of YAML or JSON text whose key contains token, password,
//     passwd, secret, api_key, api-key, apikey, client-key-data, cookie or
//     credential, case-insensitive, with a non-empty value that is not null, ~,
//     "" or a YAML alias. A value that starts a block scalar (| or >) or a nested
//     structure has no value on its own line and is not seen; PEM blocks inside
//     one are found by the third rule.
//   - PEM private keys, from a `-----BEGIN ... PRIVATE KEY-----` header to its
//     END line: the body between them is the value.
package secrets

import (
	"regexp"
	"sort"
	"strings"
)

// The kinds a Finding can have.
const (
	KindURLCredential = "url-credential"
	KindToken         = "token"
	KindPassword      = "password"
	KindPrivateKey    = "private-key"
)

// Finding is one secret in a file. Line is 1-based (for a PEM block, the line of
// its BEGIN header). Start and End are the byte offsets of the value in the
// scanned data: data[Start:End] is the secret, and nothing around it is.
type Finding struct {
	File       string
	Line       int
	Kind       string
	Start, End int
}

// Scan returns the findings in data in byte order, none overlapping. file is only
// copied into each Finding.
func Scan(file string, data []byte) []Finding {
	text := string(data)
	var all []Finding
	all = append(all, scanURLs(text)...)
	all = append(all, scanKeyValues(text)...)
	all = append(all, scanPEM(text)...)

	// The widest finding wins where two overlap (`token: https://u:p@h/` is one
	// secret, not two), so masking never has to cut through another span.
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Start != all[j].Start {
			return all[i].Start < all[j].Start
		}
		return all[i].End > all[j].End
	})
	var out []Finding
	last := 0
	for _, f := range all {
		if f.Start < last || f.End <= f.Start {
			continue
		}
		last = f.End
		out = append(out, f)
	}

	lines := lineIndex(text)
	for i := range out {
		out[i].File = file
		// For a PEM block the line is the header's, found from its own offset.
		at := out[i].Start
		if out[i].Kind == KindPrivateKey {
			if h := strings.LastIndex(text[:at], "-----BEGIN "); h >= 0 {
				at = h
			}
		}
		out[i].Line = lineOf(lines, at)
	}
	return out
}

// Mask returns text with the value of every finding replaced by `***` and every
// other byte unchanged. A PEM body, whatever its length, becomes one `***`.
func Mask(text string) string {
	fs := Scan("", []byte(text))
	if len(fs) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	at := 0
	for _, f := range fs {
		b.WriteString(text[at:f.Start])
		b.WriteString("***")
		at = f.End
	}
	b.WriteString(text[at:])
	return b.String()
}

// lineIndex lists the offset at which each line after the first begins.
func lineIndex(text string) []int {
	var starts []int
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineOf is the 1-based line that holds byte offset at.
func lineOf(starts []int, at int) int {
	return sort.SearchInts(starts, at+1) + 1
}

// urlEnd are the bytes that end the authority of a URL found in free text.
const urlEnd = "/?# \t\r\n\"'`<>"

// schemeStart finds where the scheme of a URL whose `://` sits at i begins.
func schemeStart(text string, i int) int {
	j := i
	for j > 0 {
		c := text[j-1]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.' {
			j--
			continue
		}
		break
	}
	// A scheme starts with a letter.
	for j < i && !(text[j] >= 'a' && text[j] <= 'z' || text[j] >= 'A' && text[j] <= 'Z') {
		j++
	}
	return j
}

func scanURLs(text string) []Finding {
	var out []Finding
	at := 0
	for {
		i := strings.Index(text[at:], "://")
		if i < 0 {
			return out
		}
		i += at
		at = i + 3
		auth := text[at:]
		if j := strings.IndexAny(auth, urlEnd); j >= 0 {
			auth = auth[:j]
		}
		atSign := strings.LastIndex(auth, "@")
		if atSign < 0 {
			continue
		}
		ui := auth[:atSign]
		if ui == "" {
			continue
		}
		scheme := strings.ToLower(text[schemeStart(text, i):i])
		if scheme == "" {
			continue
		}
		start, end := at, at+len(ui)
		if c := strings.Index(ui, ":"); c >= 0 {
			if c == len(ui)-1 {
				continue // an empty password is no secret
			}
			start = at + c + 1
		} else if scheme != "http" && scheme != "https" {
			continue
		}
		out = append(out, Finding{Kind: KindURLCredential, Start: start, End: end})
		at = end
	}
}

// secretKeys are the fragments of a key name that make its value a secret.
var secretKeys = []string{"token", "password", "passwd", "secret", "api_key", "api-key", "apikey", "client-key-data", "cookie", "credential"}

// keyRE finds `key:` at the start of a line (after indentation and `- ` list
// markers) or after a `{` or `,` (JSON on one line). Group 1 is the key.
var keyRE = regexp.MustCompile(`(?:^[ \t]*(?:-[ \t]+)*|[{,][ \t]*)["']?([A-Za-z0-9_.\-]+)["']?[ \t]*:`)

func scanKeyValues(text string) []Finding {
	var out []Finding
	offset := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		out = append(out, scanKeyValueLine(line, offset)...)
		offset += len(line)
	}
	return out
}

func scanKeyValueLine(line string, offset int) []Finding {
	body := strings.TrimRight(line, "\r\n")
	var out []Finding
	for _, m := range keyRE.FindAllStringSubmatchIndex(body, -1) {
		key := strings.ToLower(body[m[2]:m[3]])
		kind := ""
		for _, frag := range secretKeys {
			if strings.Contains(key, frag) {
				kind = KindToken
				if frag == "client-key-data" {
					kind = KindPrivateKey
				} else if strings.Contains(key, "pass") {
					kind = KindPassword
				}
				break
			}
		}
		if kind == "" {
			continue
		}
		jsonStyle := body[m[0]] == '{' || body[m[0]] == ','
		s, e, ok := valueSpan(body, m[1], jsonStyle)
		if !ok {
			continue
		}
		out = append(out, Finding{Kind: kind, Start: offset + s, End: offset + e})
	}
	return out
}

// valueSpan finds the value that starts at or after from in line: the text inside
// quotes, or a bare value up to a ` #` comment (or, in JSON, a `,` or `}`).
func valueSpan(line string, from int, jsonStyle bool) (start, end int, ok bool) {
	i := from
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= len(line) {
		return 0, 0, false
	}
	switch line[i] {
	case '"':
		j := i + 1
		for j < len(line) && line[j] != '"' {
			if line[j] == '\\' {
				j++
			}
			j++
		}
		if j > len(line) {
			j = len(line)
		}
		if j == i+1 {
			return 0, 0, false
		}
		return i + 1, j, true
	case '\'':
		j := strings.Index(line[i+1:], "'")
		if j < 0 {
			j = len(line)
		} else {
			j += i + 1
		}
		if j == i+1 {
			return 0, 0, false
		}
		return i + 1, j, true
	case '*', '|', '>', '[', '{', '#':
		return 0, 0, false // an alias, a block scalar, a nested value, a comment
	}
	j := len(line)
	if c := strings.Index(line[i:], " #"); c >= 0 {
		j = i + c
	}
	if jsonStyle {
		if c := strings.IndexAny(line[i:j], ",}"); c >= 0 {
			j = i + c
		}
	}
	val := strings.TrimRight(line[i:j], " \t")
	switch val {
	case "", "null", "~", "Null", "NULL":
		return 0, 0, false
	}
	return i, i + len(val), true
}

func scanPEM(text string) []Finding {
	var out []Finding
	at := 0
	for {
		h := strings.Index(text[at:], "-----BEGIN ")
		if h < 0 {
			return out
		}
		h += at
		lineEnd := strings.IndexByte(text[h:], '\n')
		if lineEnd < 0 {
			lineEnd = len(text) - h
		}
		header := text[h : h+lineEnd]
		p := strings.Index(header, "PRIVATE KEY-----")
		if p < 0 {
			at = h + len("-----BEGIN ")
			continue
		}
		bodyFrom := h + p + len("PRIVATE KEY-----")
		bodyTo := len(text)
		if e := strings.Index(text[bodyFrom:], "-----END "); e >= 0 {
			bodyTo = bodyFrom + e
		}
		// Trim the whitespace around the body, so a multi-line block keeps its
		// newlines and indentation outside the mask.
		s, e := bodyFrom, bodyTo
		for s < e && strings.IndexByte(" \t\r\n", text[s]) >= 0 {
			s++
		}
		for e > s && strings.IndexByte(" \t\r\n", text[e-1]) >= 0 {
			e--
		}
		at = bodyTo
		if e > s {
			out = append(out, Finding{Kind: KindPrivateKey, Start: s, End: e})
		}
		if bodyTo >= len(text) {
			return out
		}
	}
}
