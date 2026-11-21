package yamlio

import (
	"bytes"

	"go.yaml.in/yaml/v3"
)

// SequenceNode is the kind of a YAML sequence node.
const SequenceNode = yaml.SequenceNode

// FlowStyle is the Node.Style bit of a flow collection such as `[]`; clearing it
// makes the encoder write the collection in block style.
const FlowStyle = yaml.FlowStyle

// Encode renders a node tree with two-space indentation. Head, line and foot
// comments on the nodes are written back; blank lines and the spacing before an
// inline comment are not modelled by the encoder and do not survive.
func Encode(n *Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		_ = enc.Close()
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// NewScalar returns a string scalar node. Its explicit !!str tag makes the
// encoder quote values such as 7.10 or true that would otherwise read back as
// another type.
func NewScalar(value string) *Node {
	return &Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

// NewMapping returns a block mapping from alternating key and value strings. A
// trailing key without a value is ignored.
func NewMapping(kv ...string) *Node {
	m := &Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(kv); i += 2 {
		m.Content = append(m.Content, NewScalar(kv[i]), NewScalar(kv[i+1]))
	}
	return m
}

// NewDocument wraps content in a document node.
func NewDocument(content *Node) *Node {
	return &Node{Kind: yaml.DocumentNode, Content: []*Node{content}}
}

// MapLookup finds key in a mapping node. idx is the index of the key node in
// m.Content (the value is at idx+1), or -1 when the key is absent or m is not a
// mapping.
func MapLookup(m *Node, key string) (k, v *Node, idx int) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil, -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1], i
		}
	}
	return nil, nil, -1
}

// MapSetScalar sets key to the string value in a mapping node and reports
// whether the mapping changed. An existing key whose value already equals value
// is left alone, spelling and all. A differing value is replaced in place as a
// string (its head, line and foot comments are kept; a plain style is kept plain
// so the encoder decides whether quoting is needed). An absent key is appended
// at the end of the mapping.
func MapSetScalar(m *Node, key, value string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	if _, v, idx := MapLookup(m, key); idx >= 0 {
		if v.Kind == yaml.ScalarNode && v.Value == value {
			return false
		}
		v.Kind = yaml.ScalarNode
		v.Content = nil
		v.Alias = nil
		v.Anchor = ""
		v.Value = value
		v.Tag = "!!str"
		v.Style &^= yaml.TaggedStyle
		return true
	}
	m.Content = append(m.Content, NewScalar(key), NewScalar(value))
	return true
}

// MapDelete removes key from a mapping node and reports whether it was there.
func MapDelete(m *Node, key string) bool {
	_, _, idx := MapLookup(m, key)
	if idx < 0 {
		return false
	}
	m.Content = append(m.Content[:idx], m.Content[idx+2:]...)
	return true
}

// SeqAppend appends item to a sequence node.
func SeqAppend(seq, item *Node) {
	seq.Content = append(seq.Content, item)
}

// SeqRemove removes the i-th item of a sequence node; an out-of-range index is
// ignored.
func SeqRemove(seq *Node, i int) {
	if i < 0 || i >= len(seq.Content) {
		return
	}
	seq.Content = append(seq.Content[:i], seq.Content[i+1:]...)
}
