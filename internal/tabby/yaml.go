package tabby

import (
	"bytes"
	"io"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Parse consumes one complete UTF-8 document before projecting any sessions.
// Never return decoder diagnostics, which can include private source text.
func Parse(raw []byte) ([]Record, error) {
	if len(raw) > Limit || !utf8.Valid(raw) {
		return nil, ErrInvalid
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	err := decoder.Decode(&doc)
	if err == io.EOF {
		return nil, ErrEmpty
	}
	if err != nil || len(doc.Content) != 1 || decoder.Decode(new(yaml.Node)) != io.EOF {
		return nil, ErrInvalid
	}
	budget := 100000
	value, ok := unpack(doc.Content[0], 0, &budget)
	if !ok {
		return nil, ErrInvalid
	}
	if value == nil {
		return nil, ErrEmpty
	}
	return project(value)
}

// Use the node representation to reject ambiguities (including aliases,
// merges and duplicate fields) and preserve numeric-looking logins verbatim.
func unpack(n *yaml.Node, depth int, budget *int) (any, bool) {
	*budget--
	if *budget < 0 || depth > 64 || n.Anchor != "" {
		return nil, false
	}
	switch n.Kind {
	case yaml.MappingNode:
		m := make(object, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.Anchor != "" || k.Tag == "!!merge" {
				return nil, false
			}
			if _, exists := m[k.Value]; exists {
				return nil, false
			}
			v, ok := unpack(n.Content[i+1], depth+1, budget)
			if !ok {
				return nil, false
			}
			m[k.Value] = v
		}
		return m, true
	case yaml.SequenceNode:
		items := make([]any, len(n.Content))
		for i, child := range n.Content {
			item, ok := unpack(child, depth+1, budget)
			if !ok {
				return nil, false
			}
			items[i] = item
		}
		return items, true
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!null":
			return nil, true
		case "!!bool":
			var flag bool
			err := n.Decode(&flag)
			return flag, err == nil
		default:
			return n.Value, true
		}
	}
	return nil, false
}
