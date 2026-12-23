package rigdata

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v4"
)

type oracleNode struct {
	Kind   string `json:"kind"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Anchor string `json:"anchor"`
	Tag    string `json:"tag"`
	Text   string `json:"text"`
}

type oracleYAML struct {
	Nodes []oracleNode `json:"nodes"`
	// Error is empty for a stream that reads to its end, and Line is where it stops.
	Error string `json:"error"`
	Line  int    `json:"line"`
}

func oracleKind(n *yaml.Node) string {
	flow := n.Style&yaml.FlowStyle != 0
	switch n.Kind {
	case yaml.StreamNode, yaml.DocumentNode:
		return "document"
	case yaml.AliasNode:
		return "alias"
	case yaml.SequenceNode:
		if flow {
			return "flow list"
		}
		return "block list"
	case yaml.MappingNode:
		if flow {
			return "flow mapping"
		}
		return "block mapping"
	case yaml.ScalarNode:
		for style, name := range map[yaml.Style]string{
			yaml.DoubleQuotedStyle: "double", yaml.SingleQuotedStyle: "single",
			yaml.LiteralStyle: "literal", yaml.FoldedStyle: "folded",
		} {
			if n.Style&style != 0 {
				return name
			}
		}
	}
	return "plain"
}

func (o *oracleYAML) add(n *yaml.Node) {
	node := oracleNode{Kind: oracleKind(n), Line: n.Line, Column: n.Column, Anchor: n.Anchor, Text: n.Value}
	if n.Tag == "!" || n.Style&yaml.TaggedStyle != 0 {
		node.Tag = n.Tag
	}
	o.Nodes = append(o.Nodes, node)
	for _, child := range n.Content {
		o.add(child)
	}
	if n.Kind == yaml.SequenceNode || n.Kind == yaml.MappingNode {
		o.Nodes = append(o.Nodes, oracleNode{Kind: "end"})
	}
}

func readOracleYAML(data []byte) (answer oracleYAML) {
	loader, err := yaml.NewLoader(bytes.NewReader(data))
	for err == nil {
		var doc yaml.Node
		if err = loader.Load(&doc); err == nil {
			answer.add(&doc)
		}
	}
	if !errors.Is(err, io.EOF) {
		answer.Error = err.Error()
		answer.Line = Line(err)
	}
	return answer
}

// TestOracleYAML reads the files that crates/rig-yaml names, whose events have to match.
func TestOracleYAML(t *testing.T) {
	t.Parallel()
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var files [][]byte
	if err := json.Unmarshal(in, &files); err != nil {
		t.Fatal(err)
	}
	answers := make([]oracleYAML, 0, len(files))
	for _, file := range files {
		answers = append(answers, readOracleYAML(file))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
