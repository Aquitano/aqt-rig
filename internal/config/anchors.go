package config

import (
	"go.yaml.in/yaml/v4"
)

// unresolved is an alias or merge key that cannot be resolved, on the line that holds it.
type unresolved struct {
	line    int
	message string
}

// expander replaces aliases with the nodes their anchors name and folds << merge keys into
// their mapping, so the rest of the package reads a plain tree.
type expander struct {
	done map[*yaml.Node]*yaml.Node
	open map[*yaml.Node]bool
}

func expand(node *yaml.Node) (*yaml.Node, *unresolved) {
	x := expander{done: map[*yaml.Node]*yaml.Node{}, open: map[*yaml.Node]bool{}}
	return x.node(node)
}

func (x expander) node(n *yaml.Node) (*yaml.Node, *unresolved) {
	if n.Kind == yaml.AliasNode {
		if n.Alias == nil {
			return nil, &unresolved{n.Line, "no anchor is called " + n.Value}
		}
		return x.node(n.Alias)
	}
	if out, ok := x.done[n]; ok {
		return out, nil
	}
	if x.open[n] {
		return nil, &unresolved{n.Line, "anchor " + n.Anchor + " holds an alias to itself"}
	}
	x.open[n] = true
	defer delete(x.open, n)
	out := n
	var err *unresolved
	switch n.Kind {
	case yaml.MappingNode:
		out, err = x.mapping(n)
	case yaml.DocumentNode, yaml.SequenceNode:
		out, err = x.children(n)
	case yaml.ScalarNode, yaml.AliasNode, yaml.StreamNode:
	}
	if err != nil {
		return nil, err
	}
	x.done[n] = out
	return out, nil
}

func (x expander) children(n *yaml.Node) (*yaml.Node, *unresolved) {
	out := *n
	out.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		expanded, err := x.node(child)
		if err != nil {
			return nil, err
		}
		out.Content[i] = expanded
	}
	return &out, nil
}

// mapping follows YAML 1.1: a key the mapping writes itself wins over a merged one, and of
// several merged mappings the first that has a key wins. Merged keys come first, as PyYAML
// orders them.
func (x expander) mapping(n *yaml.Node) (*yaml.Node, *unresolved) {
	var merged, own []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.Kind == yaml.ScalarNode && key.ShortTag() == "!!merge" {
			sources, err := x.mergeSources(value)
			if err != nil {
				return nil, err
			}
			for _, source := range sources {
				merged = addPairs(merged, source.Content, false)
			}
			continue
		}
		expanded, err := x.node(value)
		if err != nil {
			return nil, err
		}
		own = append(own, key, expanded)
	}
	out := *n
	out.Content = addPairs(merged, own, true)
	return &out, nil
}

func (x expander) mergeSources(value *yaml.Node) ([]*yaml.Node, *unresolved) {
	expanded, err := x.node(value)
	if err != nil {
		return nil, err
	}
	sources := []*yaml.Node{expanded}
	if expanded.Kind == yaml.SequenceNode {
		sources = expanded.Content
	}
	for _, source := range sources {
		if source.Kind != yaml.MappingNode {
			return nil, &unresolved{value.Line, "<< takes a mapping or a list of mappings"}
		}
	}
	return sources, nil
}

// addPairs adds key-value pairs to a mapping's content. A key it holds already keeps its
// place, and only when replace is set takes the new key and value, so a problem with the key
// points at the one the mapping writes.
func addPairs(content, pairs []*yaml.Node, replace bool) []*yaml.Node {
	for i := 0; i+1 < len(pairs); i += 2 {
		key, value := pairs[i], pairs[i+1]
		at := -1
		for j := 0; j+1 < len(content); j += 2 {
			if content[j].Value == key.Value {
				at = j
				break
			}
		}
		switch {
		case at < 0:
			content = append(content, key, value)
		case replace:
			content[at], content[at+1] = key, value
		}
	}
	return content
}
