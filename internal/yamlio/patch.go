package yamlio

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// ErrUnsupportedLayout is returned by SetScalar for a document layout the
// positional patch does not handle (flow mappings with content on the path, an
// alias or anchor on a path node, a block or multi-line scalar at the target,
// several documents, CRLF line ends, tab indentation, a byte order mark). The
// caller falls back to the node tree; SetScalar never guesses.
var ErrUnsupportedLayout = errors.New("yamlio: layout not handled by the positional patch")

// plainValue is what SetScalar writes verbatim: a plain scalar made of letters,
// digits, underscore and hyphen, a letter first. That covers true, false and the
// function names the core checks before it gets here.
var plainValue = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// SetScalar returns src with the scalar at the mapping path set to value, written
// as a plain scalar (the value is `true`, `false` or a name; anything else is an
// error). Only the bytes that must change change: every comment, blank line, key
// order and the spacing around an inline comment survive. An existing plain
// scalar equal to value returns src byte-identical; a quoted one is replaced by
// the plain value, so `enabled: "false"` becomes a real boolean.
//
// An absent key is inserted as one block line after the last line of its parent
// mapping, at the indentation of that mapping's other keys; absent intermediate
// mappings are inserted the same way; an empty flow mapping `{}` parent becomes a
// block mapping; an absent top-level key is appended at the end of the file.
//
// Before returning, the result is parsed again and compared with the original
// tree plus the intended change; any difference is ErrUnsupportedLayout, so a
// patch that would change anything else is never returned.
func SetScalar(src []byte, path []string, value string) ([]byte, error) {
	if len(path) == 0 {
		return nil, errors.New("yamlio: empty path")
	}
	if !plainValue.MatchString(value) || strings.EqualFold(value, "null") {
		return nil, fmt.Errorf("yamlio: %q cannot be written as a plain scalar", value)
	}
	for _, k := range path {
		if k == "" || k == "<<" {
			return nil, ErrUnsupportedLayout
		}
	}
	if err := checkLayout(src); err != nil {
		return nil, err
	}
	var root Node
	if err := yaml.Unmarshal(src, &root); err != nil {
		return nil, ErrUnsupportedLayout
	}
	out, err := patchScalar(src, &root, path, value)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(out, src) {
		return out, nil
	}
	if !patchMatches(src, out, path, value) {
		return nil, ErrUnsupportedLayout
	}
	return out, nil
}

// checkLayout rejects the byte-level layouts the patch does not handle.
func checkLayout(src []byte) error {
	if bytes.HasPrefix(src, []byte{0xEF, 0xBB, 0xBF}) || bytes.IndexByte(src, '\r') >= 0 {
		return ErrUnsupportedLayout
	}
	for _, line := range bytes.Split(src, []byte{'\n'}) {
		for _, c := range line {
			if c == '\t' {
				return ErrUnsupportedLayout
			}
			if c != ' ' {
				break
			}
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(src))
	docs := 0
	for {
		var n Node
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ErrUnsupportedLayout
		}
		docs++
		if docs > 1 {
			return ErrUnsupportedLayout
		}
	}
	return nil
}

// lineIndex holds the byte offset of the start of every line of a source.
type lineIndex struct {
	src   []byte
	start []int
}

func newLineIndex(src []byte) *lineIndex {
	li := &lineIndex{src: src, start: []int{0}}
	for i, c := range src {
		if c == '\n' {
			li.start = append(li.start, i+1)
		}
	}
	return li
}

// lines is the number of lines; a final newline does not start another one.
func (li *lineIndex) lines() int {
	n := len(li.start)
	if len(li.src) == 0 || li.src[len(li.src)-1] == '\n' {
		n--
	}
	return n
}

// lineText is line n (1-based) without its newline.
func (li *lineIndex) lineText(n int) []byte {
	s := li.start[n-1]
	e := len(li.src)
	if n < len(li.start) {
		e = li.start[n] - 1
	}
	return li.src[s:e]
}

// offset is the byte offset of the 1-based line and character column.
func (li *lineIndex) offset(line, col int) (int, bool) {
	if line < 1 || line > len(li.start) || col < 1 {
		return 0, false
	}
	off := li.start[line-1]
	text := li.lineText(line)
	pos := 0
	for c := 1; c < col; c++ {
		if pos >= len(text) {
			return 0, false
		}
		_, w := utf8.DecodeRune(text[pos:])
		pos += w
	}
	return off + pos, true
}

// indentOf is the number of leading spaces of a line.
func indentOf(text []byte) int {
	n := 0
	for n < len(text) && text[n] == ' ' {
		n++
	}
	return n
}

func blank(text []byte) bool { return len(bytes.TrimSpace(text)) == 0 }

// insertAfter returns src with block lines (each without newline) inserted after
// the 1-based line n; n == 0 inserts before the first line.
func insertAfter(li *lineIndex, n int, lines []string) []byte {
	var off int
	prefix := ""
	switch {
	case n >= len(li.start):
		off = len(li.src)
		if off > 0 && li.src[off-1] != '\n' {
			prefix = "\n"
		}
	default:
		off = li.start[n]
	}
	var b bytes.Buffer
	b.Write(li.src[:off])
	b.WriteString(prefix)
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	b.Write(li.src[off:])
	return b.Bytes()
}

// chainLines renders the mapping chain keys[0]: / keys[1]: / ... / last: value
// as block lines starting at indent.
func chainLines(indent int, keys []string, value string) []string {
	out := make([]string, 0, len(keys))
	for i, k := range keys {
		pad := strings.Repeat(" ", indent+2*i)
		if i == len(keys)-1 {
			out = append(out, pad+k+": "+value)
		} else {
			out = append(out, pad+k+":")
		}
	}
	return out
}

// pathClean reports whether a path node can be edited positionally: no alias,
// anchor or explicit tag on the key or the value.
func pathClean(k, v *Node) bool {
	if k != nil && (k.Anchor != "" || k.Kind == yaml.AliasNode || k.Style&yaml.TaggedStyle != 0) {
		return false
	}
	return v.Anchor == "" && v.Kind != yaml.AliasNode && v.Style&yaml.TaggedStyle == 0
}

func hasMergeKey(m *Node) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "<<" {
			return true
		}
	}
	return false
}

// lastLine is the largest start line of any node below n (n included).
func lastLine(n *Node) int {
	last := n.Line
	for _, c := range n.Content {
		if l := lastLine(c); l > last {
			last = l
		}
	}
	return last
}

// mappingEnd is the last line that belongs to the block mapping m, whose keys sit
// at the 0-based indent childIndent: the line of its last descendant, extended
// over following lines that are indented deeper than the keys (the rest of a
// block scalar, or a comment that belongs to the last entry). Blank lines are
// taken only when a deeper line follows them.
func mappingEnd(li *lineIndex, m *Node, childIndent int) int {
	end := lastLine(m)
	for n := end + 1; n <= li.lines(); n++ {
		text := li.lineText(n)
		switch {
		case blank(text):
		case indentOf(text) > childIndent:
			end = n
		default:
			return end
		}
	}
	return end
}

func patchScalar(src []byte, root *Node, path []string, value string) ([]byte, error) {
	li := newLineIndex(src)
	doc := root
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			doc = &Node{}
		} else {
			doc = doc.Content[0]
		}
	}
	// An empty or comment-only file: the whole chain is appended.
	if doc.Kind == 0 {
		return insertAfter(li, len(li.start), chainLines(0, path, value)), nil
	}
	if doc.Kind != yaml.MappingNode || !pathClean(nil, doc) {
		return nil, ErrUnsupportedLayout
	}

	cur := doc
	curIndent := doc.Column - 1
	for i, key := range path {
		if cur.Style&yaml.FlowStyle != 0 || hasMergeKey(cur) {
			return nil, ErrUnsupportedLayout
		}
		k, v, idx := MapLookup(cur, key)
		last := i == len(path)-1
		if idx < 0 {
			rest := path[i:]
			if cur == doc {
				return insertAfter(li, len(li.start), chainLines(curIndent, rest, value)), nil
			}
			return insertAfter(li, mappingEnd(li, cur, curIndent), chainLines(curIndent, rest, value)), nil
		}
		if !pathClean(k, v) {
			return nil, ErrUnsupportedLayout
		}
		if last {
			return replaceScalar(li, v, value)
		}
		switch {
		case v.Kind == yaml.MappingNode && v.Style&yaml.FlowStyle != 0:
			if len(v.Content) != 0 {
				return nil, ErrUnsupportedLayout
			}
			return expandEmptyFlow(li, k, v, path[i+1:], value)
		case v.Kind == yaml.MappingNode:
			cur = v
			curIndent = v.Column - 1
		case v.Kind == yaml.ScalarNode && v.Tag == "!!null" && v.Value == "" && v.Style == 0:
			// `addons:` with nothing after it: the child goes on the next line.
			return insertAfter(li, k.Line, chainLines(k.Column-1+2, path[i+1:], value)), nil
		default:
			return nil, ErrUnsupportedLayout
		}
	}
	return nil, ErrUnsupportedLayout
}

// expandEmptyFlow turns `key: {}` into `key:` followed by the block chain on the
// next lines, keeping a trailing comment on the key's line.
func expandEmptyFlow(li *lineIndex, k, v *Node, rest []string, value string) ([]byte, error) {
	if v.Line != k.Line {
		return nil, ErrUnsupportedLayout
	}
	off, ok := li.offset(v.Line, v.Column)
	if !ok || !bytes.HasPrefix(li.src[off:], []byte("{}")) {
		return nil, ErrUnsupportedLayout
	}
	// Drop the spaces between the colon and the brace, and the braces; the spacing
	// before a trailing comment stays.
	from := off
	for from > 0 && li.src[from-1] == ' ' {
		from--
	}
	if from == 0 || li.src[from-1] != ':' {
		return nil, ErrUnsupportedLayout
	}
	to := off + 2
	lineEnd := len(li.src)
	if v.Line < len(li.start) {
		lineEnd = li.start[v.Line] - 1
	}
	tail := li.src[to:lineEnd]
	if blank(tail) {
		to = lineEnd
	} else if t := bytes.TrimLeft(tail, " "); len(t) == 0 || t[0] != '#' {
		return nil, ErrUnsupportedLayout
	}
	patched := append(append([]byte{}, li.src[:from]...), li.src[to:]...)
	return insertAfter(newLineIndex(patched), v.Line, chainLines(k.Column-1+2, rest, value)), nil
}

// replaceScalar replaces the single-line scalar token of v with value.
func replaceScalar(li *lineIndex, v *Node, value string) ([]byte, error) {
	if v.Kind != yaml.ScalarNode || v.Style&(yaml.LiteralStyle|yaml.FoldedStyle|yaml.FlowStyle) != 0 {
		return nil, ErrUnsupportedLayout
	}
	s, ok := li.offset(v.Line, v.Column)
	if !ok || s >= len(li.src) {
		return nil, ErrUnsupportedLayout
	}
	lineEnd := len(li.src)
	if v.Line < len(li.start) {
		lineEnd = li.start[v.Line] - 1
	}
	text := li.src[s:lineEnd]
	if len(text) == 0 {
		return nil, ErrUnsupportedLayout
	}
	var tokLen int
	quoted := false
	switch text[0] {
	case '\'':
		quoted = true
		i := 1
		for {
			if i >= len(text) {
				return nil, ErrUnsupportedLayout
			}
			if text[i] == '\'' {
				if i+1 < len(text) && text[i+1] == '\'' {
					i += 2
					continue
				}
				break
			}
			i++
		}
		tokLen = i + 1
	case '"':
		quoted = true
		i := 1
		for {
			if i >= len(text) {
				return nil, ErrUnsupportedLayout
			}
			if text[i] == '\\' {
				i += 2
				continue
			}
			if text[i] == '"' {
				break
			}
			i++
		}
		tokLen = i + 1
	default:
		end := len(text)
		if j := bytes.Index(text, []byte(" #")); j >= 0 {
			end = j
		}
		tok := bytes.TrimRight(text[:end], " ")
		if len(tok) == 0 || string(tok) != v.Value {
			return nil, ErrUnsupportedLayout
		}
		tokLen = len(tok)
	}
	if quoted {
		rest := bytes.TrimLeft(text[tokLen:], " ")
		if len(rest) != 0 && rest[0] != '#' {
			return nil, ErrUnsupportedLayout
		}
	} else if v.Style == 0 && string(text[:tokLen]) == value {
		return li.src, nil
	}
	var b bytes.Buffer
	b.Write(li.src[:s])
	b.WriteString(value)
	b.Write(li.src[s+tokLen:])
	return b.Bytes(), nil
}

// patchMatches parses out and compares it with src's tree plus the intended
// change. Positions, styles and comments are ignored; kinds, resolved tags,
// values and structure are compared.
func patchMatches(src, out []byte, path []string, value string) bool {
	var want, got Node
	if err := yaml.Unmarshal(src, &want); err != nil {
		return false
	}
	if err := yaml.Unmarshal(out, &got); err != nil {
		return false
	}
	var leaf Node
	if err := yaml.Unmarshal([]byte(value), &leaf); err != nil || leaf.Kind != yaml.DocumentNode || len(leaf.Content) != 1 {
		return false
	}
	scalar := leaf.Content[0]
	wantDoc := &want
	if want.Kind == 0 || (want.Kind == yaml.DocumentNode && len(want.Content) == 0) {
		wantDoc = &Node{Kind: yaml.DocumentNode, Content: []*Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if wantDoc.Kind != yaml.DocumentNode || len(wantDoc.Content) != 1 {
		return false
	}
	if !setInTree(wantDoc.Content[0], path, scalar) {
		return false
	}
	return sameTree(wantDoc, &got)
}

// setInTree applies the change to a mapping tree, creating mappings that are
// absent (or empty/null) on the way. It reports false for a tree it cannot
// change that way.
func setInTree(m *Node, path []string, scalar *Node) bool {
	if m.Kind != yaml.MappingNode {
		return false
	}
	_, v, idx := MapLookup(m, path[0])
	if len(path) == 1 {
		// The new leaf copies the parsed literal's kind and tag: a scalar for a
		// plain value, "" and false, an empty sequence for [] and an empty mapping
		// for {}.
		nv := &Node{Kind: scalar.Kind, Tag: scalar.Tag, Value: scalar.Value}
		if idx < 0 {
			m.Content = append(m.Content, &Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}, nv)
		} else {
			m.Content[idx+1] = nv
		}
		return true
	}
	if idx < 0 {
		child := &Node{Kind: yaml.MappingNode, Tag: "!!map"}
		m.Content = append(m.Content, &Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}, child)
		return setInTree(child, path[1:], scalar)
	}
	if v.Kind == yaml.ScalarNode && v.ShortTag() == "!!null" {
		child := &Node{Kind: yaml.MappingNode, Tag: "!!map"}
		m.Content[idx+1] = child
		return setInTree(child, path[1:], scalar)
	}
	return setInTree(v, path[1:], scalar)
}

// sameTree compares two node trees by kind, resolved tag, value and structure.
func sameTree(a, b *Node) bool {
	if a.Kind != b.Kind || len(a.Content) != len(b.Content) {
		return false
	}
	if a.Kind == yaml.ScalarNode && (a.ShortTag() != b.ShortTag() || a.Value != b.Value) {
		return false
	}
	if a.Kind == yaml.MappingNode && a.ShortTag() != b.ShortTag() {
		return false
	}
	for i := range a.Content {
		if !sameTree(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

// ensureLiterals are the only values EnsureKey and EnsurePath write: an empty
// string, false, an empty list and an empty mapping. Nothing an add-on declares
// ever reaches the file as a value (T-Q276-02).
var ensureLiterals = map[string]bool{`""`: true, "false": true, "[]": true, "{}": true}

// ensureKeyRule is what a key on an Ensure path may look like: the add-on names,
// command ids and settings keys the core writes, plus addons, commands and
// settings themselves. Anything else is refused before a byte is built.
var ensureKeyRule = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

func checkEnsure(path []string, literal string) error {
	if len(path) == 0 {
		return errors.New("yamlio: empty path")
	}
	if !ensureLiterals[literal] {
		return fmt.Errorf("yamlio: %q is not an allowed empty value", literal)
	}
	for _, k := range path {
		if !ensureKeyRule.MatchString(k) {
			return fmt.Errorf("yamlio: %q is not a safe key", k)
		}
	}
	return nil
}

// pathExists reports whether every key of path is present, whatever the values
// are. A key under a scalar that is not null is not "present" (the caller then
// fails to insert, as it must).
func pathExists(root *Node, path []string) bool {
	m := root
	if m != nil && m.Kind == yaml.DocumentNode {
		if len(m.Content) == 0 {
			return false
		}
		m = m.Content[0]
	}
	for _, key := range path {
		if m == nil || m.Kind != yaml.MappingNode {
			return false
		}
		_, v, idx := MapLookup(m, key)
		if idx < 0 {
			return false
		}
		m = v
	}
	return true
}

// EnsureKey returns src with the key at the mapping path present. literal is the
// value written when the key is absent and must be exactly one of "" (two double
// quotes), false, [] or {}; anything else is an error. A key that already exists,
// with any value, leaves src byte-identical: this only ever adds, it never
// changes what the user wrote. Every key of path must be a plain name (letters,
// digits, _ and -, a letter first).
//
// An absent key is inserted by the same machinery as SetScalar: absent parents
// are created, an empty flow mapping `{}` parent becomes a block mapping, a null
// parent is filled, comments and blank lines survive. The result is parsed again
// and compared with the original tree plus the one new key; a mismatch is
// ErrUnsupportedLayout, and the caller falls back to EnsurePath.
func EnsureKey(src []byte, path []string, literal string) ([]byte, error) {
	return EnsureKeyComment(src, path, literal, "")
}

// EnsureKeyComment is EnsureKey with a one-line comment on the inserted key's
// own line: `key: "" # comment` (D-30). Only the line of the key being ensured
// carries it; parents created on the way do not. An empty comment writes no
// `#`, so EnsureKey is EnsureKeyComment with "". A present key is left
// byte-identical whatever comment is asked for: the comment is written only
// together with the key it describes.
//
// The comment is refused when it holds a line break, a control character, a
// Unicode line or paragraph separator, a byte order mark or invalid UTF-8, so
// it can never end its line early or smuggle in a key. The positional result
// is verified like EnsureKey's: comments are ignored by the comparison.
func EnsureKeyComment(src []byte, path []string, literal, comment string) ([]byte, error) {
	if err := checkEnsure(path, literal); err != nil {
		return nil, err
	}
	comment, err := checkComment(comment)
	if err != nil {
		return nil, err
	}
	if err := checkLayout(src); err != nil {
		return nil, err
	}
	var root Node
	if err := yaml.Unmarshal(src, &root); err != nil {
		return nil, ErrUnsupportedLayout
	}
	if pathExists(&root, path) {
		return src, nil
	}
	value := literal
	if comment != "" {
		value += " # " + comment
	}
	out, err := patchScalar(src, &root, path, value)
	if err != nil {
		return nil, err
	}
	if !patchMatches(src, out, path, literal) {
		return nil, ErrUnsupportedLayout
	}
	return out, nil
}

// checkComment returns the comment with surrounding spaces trimmed, or an error
// for text that could break the line it is written on.
func checkComment(comment string) (string, error) {
	if !utf8.ValidString(comment) {
		return "", errors.New("yamlio: comment is not valid UTF-8")
	}
	for _, r := range comment {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\ufeff' {
			return "", fmt.Errorf("yamlio: comment holds the character %U", r)
		}
	}
	return strings.TrimSpace(comment), nil
}

// EnsurePath is the node-tree twin of EnsureKey for the fallback: it adds the key
// at path under root (a document or mapping node, or a zero Node for an empty
// file) when it is absent, creating mappings as needed and turning an empty flow
// mapping or a null on the way into a block mapping. A path that exists is left
// alone, styles included. It returns the root to encode.
func EnsurePath(root *Node, path []string, literal string) (*Node, error) {
	return EnsurePathComment(root, path, literal, "")
}

// EnsurePathComment is EnsurePath with a one-line comment for the inserted key:
// it becomes the LineComment of the new value node (where the decoder puts a
// comment read from `key: "" # text`, so it encodes on the key's line). The
// comment rules are EnsureKeyComment's; a present path is left alone and gets
// no comment.
func EnsurePathComment(root *Node, path []string, literal, comment string) (*Node, error) {
	if err := checkEnsure(path, literal); err != nil {
		return nil, err
	}
	comment, err := checkComment(comment)
	if err != nil {
		return nil, err
	}
	if root == nil || root.Kind == 0 || (root.Kind == yaml.DocumentNode && len(root.Content) == 0) {
		root = NewDocument(&Node{Kind: yaml.MappingNode, Tag: "!!map"})
	}
	if pathExists(root, path) {
		return root, nil
	}
	m := root
	if m.Kind == yaml.DocumentNode {
		m = m.Content[0]
	}
	for i, key := range path {
		if m.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("yamlio: %s is not a mapping", strings.Join(path[:i], "."))
		}
		if i == len(path)-1 {
			leaf := literalNode(literal)
			if comment != "" {
				leaf.LineComment = "# " + comment
			}
			m.Content = append(m.Content, NewScalar(key), leaf)
			return root, nil
		}
		_, v, idx := MapLookup(m, key)
		switch {
		case idx < 0:
			child := &Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content = append(m.Content, NewScalar(key), child)
			m = child
		case v.Kind == yaml.ScalarNode && v.ShortTag() == "!!null":
			child := &Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content[idx+1] = child
			m = child
		case v.Kind == yaml.MappingNode:
			v.Style &^= yaml.FlowStyle
			m = v
		default:
			return nil, fmt.Errorf("yamlio: %s is not a mapping", strings.Join(path[:i+1], "."))
		}
	}
	return root, nil
}

// literalNode builds the node of one of the ensureLiterals.
func literalNode(literal string) *Node {
	switch literal {
	case "false":
		return &Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"}
	case "[]":
		return &Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	case "{}":
		return &Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
	}
	return &Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "", Style: yaml.DoubleQuotedStyle}
}

// MapSetTagged sets key to value with an explicit tag (!!bool for true and
// false, !!str for names) in a mapping node and reports whether the mapping
// changed. It is MapSetScalar for values that must not become strings: an
// existing key whose resolved tag and value already match is left alone, a
// differing one is replaced in place (comments kept, plain style so the encoder
// decides whether quoting is needed), an absent key is appended.
func MapSetTagged(m *Node, key, value, tag string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	if _, v, idx := MapLookup(m, key); idx >= 0 {
		if v.Kind == yaml.ScalarNode && v.Value == value && v.ShortTag() == tag {
			return false
		}
		v.Kind = yaml.ScalarNode
		v.Content = nil
		v.Alias = nil
		v.Anchor = ""
		v.Value = value
		v.Tag = tag
		v.Style = 0
		return true
	}
	m.Content = append(m.Content,
		&Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
	return true
}

// SetPathTagged is the node-tree twin of SetScalar for the fallback: it sets the
// scalar at path under root (a document or mapping node, or a zero Node for an
// empty file), creating mappings as needed and turning an empty flow mapping or
// a null into a block mapping. It returns the root to encode.
func SetPathTagged(root *Node, path []string, value, tag string) (*Node, error) {
	if len(path) == 0 {
		return nil, errors.New("yamlio: empty path")
	}
	if root == nil || root.Kind == 0 || (root.Kind == yaml.DocumentNode && len(root.Content) == 0) {
		root = NewDocument(&Node{Kind: yaml.MappingNode, Tag: "!!map"})
	}
	m := root
	if m.Kind == yaml.DocumentNode {
		m = m.Content[0]
	}
	for i, key := range path {
		if m.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("yamlio: %s is not a mapping", strings.Join(path[:i], "."))
		}
		if i == len(path)-1 {
			MapSetTagged(m, key, value, tag)
			return root, nil
		}
		_, v, idx := MapLookup(m, key)
		switch {
		case idx < 0:
			child := &Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content = append(m.Content, &Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, child)
			m = child
		case v.Kind == yaml.ScalarNode && v.ShortTag() == "!!null":
			child := &Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content[idx+1] = child
			m = child
		case v.Kind == yaml.MappingNode:
			v.Style &^= yaml.FlowStyle
			m = v
		default:
			return nil, fmt.Errorf("yamlio: %s is not a mapping", strings.Join(path[:i+1], "."))
		}
	}
	return root, nil
}
