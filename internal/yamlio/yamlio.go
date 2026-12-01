// Package yamlio is the module's single wrapper around the YAML library. It is
// the only package that imports go.yaml.in/yaml/v3, so a later move to another
// YAML module is a one-file change. It is a leaf codec: it imports nothing else
// from this module and holds no core logic.
package yamlio

import (
	"bytes"
	"errors"
	"io"

	"go.yaml.in/yaml/v3"
)

// Node is a parsed YAML node; keys carry Line and Column.
type Node = yaml.Node

// Node kinds, re-exported so callers never import the YAML module themselves.
const (
	DocumentNode = yaml.DocumentNode
	MappingNode  = yaml.MappingNode
	ScalarNode   = yaml.ScalarNode
	AliasNode    = yaml.AliasNode
)

// TypeError reports decode problems (type mismatch, duplicate key) together
// with the partial result that was still decoded.
type TypeError = yaml.TypeError

// Unmarshal decodes YAML data into v. Unknown keys are not an error.
func Unmarshal(data []byte, v any) error {
	return yaml.Unmarshal(data, v)
}

// UnmarshalNode parses YAML data into its node tree.
func UnmarshalNode(data []byte) (*Node, error) {
	var n Node
	if err := yaml.Unmarshal(data, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

// CountDocuments is the number of YAML documents in data: UnmarshalNode reads
// only the first, so a caller that must see the whole file (a redaction) checks
// that there is no other. An empty or comment-only input counts 0. A document
// that does not parse is an error.
func CountDocuments(data []byte) (int, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	n := 0
	for {
		var node Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		n++
	}
}

// Documents parses every YAML document in data, in order, each as its
// document node (decode one into a struct with its Decode method). An empty or
// comment-only document is left out, as CountDocuments counts it but it holds
// nothing; a document that does not parse is an error, and the documents
// before it are not returned.
func Documents(data []byte) ([]*Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []*Node
	for {
		var node Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		if len(node.Content) == 0 || (node.Content[0].Kind == ScalarNode && node.Content[0].Tag == "!!null") {
			continue
		}
		docs = append(docs, &node)
	}
}

// Marshal encodes v as YAML.
func Marshal(v any) ([]byte, error) {
	return yaml.Marshal(v)
}
