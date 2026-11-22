// Package yamlio is the module's single wrapper around the YAML library. It is
// the only package that imports go.yaml.in/yaml/v3, so a later move to another
// YAML module is a one-file change. It is a leaf codec: it imports nothing else
// from this module and holds no core logic.
package yamlio

import (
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

// Marshal encodes v as YAML.
func Marshal(v any) ([]byte, error) {
	return yaml.Marshal(v)
}
