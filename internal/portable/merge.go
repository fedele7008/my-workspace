package portable

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"my-workspace/internal/yamlio"
)

// MergeReport says what MergeConfig did, by key path (dot-joined) and never by
// value: a setting may hold a token, and the report is printed (T-03-27).
type MergeReport struct {
	// Written is true when the returned bytes differ from the existing ones.
	Written bool
	// Added are the paths of the leaves (or whole sections) the target did not
	// have; Kept are the paths where the target's own value differs and was left
	// alone; Same counts the leaves that were already equal.
	Added, Kept []string
	Same        int
}

// MergeConfig merges the incoming config.yaml into the existing one with
// existing-wins (D-13): a key the target lacks is added, an equal scalar is left
// as it is, and anything that differs (another scalar, another list, a section
// against a plain value) keeps the target's value and is listed in Kept. Nothing the
// target has is overwritten, reordered or removed.
//
// The existing file is edited through its node tree, so its comments and the
// spelling of every scalar it already had (an unquoted 7.10 stays 7.10) survive
// (CONF-04). The encoder does not model blank lines, so they are lost when, and
// only when, something is added; a merge that adds nothing returns the existing
// bytes unchanged. An existing file with no content takes the incoming bytes
// as they are. An incoming schema above 1 is an error.
//
// Since D-30 config files carry every known key, blank when unset, and a blank
// means unset on both sides: an existing blank (an empty string, an empty list
// or an empty mapping, like a null) is filled by the bundle's value and listed in
// Added, with the key's own comment kept; an incoming blank or null never
// overwrites a value and is counted Same, never Kept (T-04.4-20).
func MergeConfig(existing, incoming []byte) ([]byte, MergeReport, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return incoming, MergeReport{Written: true}, nil
	}
	in, err := yamlio.UnmarshalNode(incoming)
	if err != nil {
		return nil, MergeReport{}, fmt.Errorf("bundle config.yaml: %s", firstLine(err.Error()))
	}
	inRoot, err := topMapping(in, "bundle config.yaml")
	if err != nil {
		return nil, MergeReport{}, err
	}
	if _, v, idx := yamlio.MapLookup(inRoot, "schema"); idx >= 0 && v.Kind == yamlio.ScalarNode {
		if n, err := strconv.Atoi(v.Value); err == nil && n > 1 {
			return nil, MergeReport{}, fmt.Errorf("bundle config.yaml has schema %d, newer than this my-workspace", n)
		}
	}
	ex, err := yamlio.UnmarshalNode(existing)
	if err != nil {
		return nil, MergeReport{}, fmt.Errorf("config.yaml: %s", firstLine(err.Error()))
	}
	if ex.Kind == 0 || len(ex.Content) == 0 || isNull(ex.Content[0]) {
		// Only comments (or a bare null): the incoming document goes after them.
		out := append(bytes.TrimRight(existing, "\n"), '\n')
		return append(out, incoming...), MergeReport{Written: true}, nil
	}
	exRoot, err := topMapping(ex, "config.yaml")
	if err != nil {
		return nil, MergeReport{}, err
	}

	var rep MergeReport
	mergeMapping(exRoot, inRoot, "", &rep)
	if len(rep.Added) == 0 {
		return existing, rep, nil
	}
	out, err := yamlio.Encode(ex)
	if err != nil {
		return nil, MergeReport{}, fmt.Errorf("config.yaml: %v", err)
	}
	rep.Written = true
	return out, rep, nil
}

// mergeMapping merges the incoming mapping into the existing one, depth first.
func mergeMapping(ex, in *yamlio.Node, prefix string, rep *MergeReport) {
	for i := 0; i+1 < len(in.Content); i += 2 {
		k, v := in.Content[i], in.Content[i+1]
		path := k.Value
		if prefix != "" {
			path = prefix + "." + k.Value
		}
		_, exV, idx := yamlio.MapLookup(ex, k.Value)
		switch {
		case idx < 0:
			if len(ex.Content) == 0 {
				// `addons: {}` gains children: write them as a block, not `{...}`.
				ex.Style &^= yamlio.FlowStyle
			}
			ex.Content = append(ex.Content, cloneNode(k), cloneNode(v))
			rep.Added = append(rep.Added, path)
		case exV.Kind == yamlio.MappingNode && v.Kind == yamlio.MappingNode:
			mergeMapping(exV, v, path, rep)
			// `commands: {} # names` that gained children is a block mapping now.
			settleKeyComment(ex.Content[idx], exV)
		case isUnset(v):
			// A blank or null in the bundle is unset: it never blocks or overwrites.
			rep.Same++
		case isUnset(exV):
			// `settings:` with nothing after it, `theme: ""`, `columns: []` hold no
			// value: the bundle's fills it, the key's comment stays.
			keepComments(cloneNode(v), exV)
			settleKeyComment(ex.Content[idx], exV)
			rep.Added = append(rep.Added, path)
		case sameValue(exV, v):
			rep.Same++
		default:
			rep.Kept = append(rep.Kept, path)
		}
	}
}

// sameValue reports whether two nodes hold the same value: equal scalars, or
// lists whose items are pairwise the same value. Comments and styles do not
// count, so `[a, b]` and a block list of a and b are equal.
func sameValue(a, b *yamlio.Node) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case yamlio.ScalarNode:
		return a.Value == b.Value
	case yamlio.SequenceNode:
		if len(a.Content) != len(b.Content) {
			return false
		}
		for i := range a.Content {
			if !sameValue(a.Content[i], b.Content[i]) {
				return false
			}
		}
		return true
	}
	return false
}

// settleKeyComment moves the line comment of `k: v` to the node yaml.v3 writes
// it from after v changed shape: the key when v is a null or a non-empty block
// list or mapping, the value otherwise. A comment left on the other node would
// be dropped or written on the wrong line (B-WR-04; the rbt store's
// settleComment follows the same rule).
func settleKeyComment(k, v *yamlio.Node) {
	if v.Kind == yamlio.AliasNode {
		return
	}
	onKey := false
	switch v.Kind {
	case yamlio.ScalarNode:
		onKey = v.Tag == "!!null"
	case yamlio.SequenceNode, yamlio.MappingNode:
		onKey = v.Style&yamlio.FlowStyle == 0 && len(v.Content) > 0
	}
	switch {
	case onKey && k.LineComment == "" && v.LineComment != "":
		k.LineComment, v.LineComment = v.LineComment, ""
	case !onKey && v.LineComment == "" && k.LineComment != "":
		v.LineComment, k.LineComment = k.LineComment, ""
	}
}

// keepComments replaces *dst with src, keeping dst's own comments.
func keepComments(src, dst *yamlio.Node) {
	head, line, foot := dst.HeadComment, dst.LineComment, dst.FootComment
	*dst = *src
	if head != "" || line != "" || foot != "" {
		dst.HeadComment, dst.LineComment, dst.FootComment = head, line, foot
	}
}

// cloneNode is a deep copy of a node, comments included.
func cloneNode(n *yamlio.Node) *yamlio.Node {
	c := *n
	if n.Content != nil {
		c.Content = make([]*yamlio.Node, len(n.Content))
		for i, child := range n.Content {
			c.Content[i] = cloneNode(child)
		}
	}
	return &c
}

func isNull(n *yamlio.Node) bool {
	return n.Kind == yamlio.ScalarNode && n.Tag == "!!null"
}

// isUnset reports whether a node holds no value (D-30): a null, an empty string
// (quoted either way), an empty list or an empty mapping.
func isUnset(n *yamlio.Node) bool {
	switch n.Kind {
	case yamlio.ScalarNode:
		return isNull(n) || (n.ShortTag() == "!!str" && n.Value == "")
	case yamlio.SequenceNode, yamlio.MappingNode:
		return len(n.Content) == 0
	}
	return false
}

// topMapping is the top-level mapping of a parsed document.
func topMapping(doc *yamlio.Node, what string) (*yamlio.Node, error) {
	if doc.Kind != yamlio.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yamlio.MappingNode {
		return nil, fmt.Errorf("%s: the top level must be a mapping", what)
	}
	return doc.Content[0], nil
}

func firstLine(s string) string {
	s = strings.TrimPrefix(s, "yaml: ")
	return strings.SplitN(s, "\n", 2)[0]
}
