// Package yamldoc turns a YAML file into the JSON object that the API takes.
package yamldoc

import (
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

// Read parses the YAML. The name of the file starts every error.
func Read(name string, raw []byte) (*yaml.Node, error) {
	var node yaml.Node
	if err := yaml.Unmarshal(raw, &node); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	visit(&node, func(node *yaml.Node) {
		if node.Kind != yaml.MappingNode {
			return
		}
		// JSON keys are text, so an account ID needs no quotes as a key.
		for index := 0; index < len(node.Content); index += 2 {
			if key := node.Content[index]; key.Kind == yaml.ScalarNode && key.ShortTag() != "!!merge" {
				key.Tag = "!!str"
			}
		}
	})
	return &node, nil
}

// DatesAsText keeps an unquoted date as it is written. YAML would read it as a
// time and give `2026-01-01T00:00:00Z`.
func DatesAsText(node *yaml.Node) {
	visit(node, func(node *yaml.Node) {
		if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!timestamp" {
			node.Tag = "!!str"
		}
	})
}

func visit(node *yaml.Node, apply func(*yaml.Node)) {
	apply(node)
	for _, child := range node.Content {
		visit(child, apply)
	}
}

// Object decodes a file that contains one object.
func Object(name string, node *yaml.Node) (map[string]any, error) {
	var document map[string]any
	if err := node.Decode(&document); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	if document == nil {
		return nil, fmt.Errorf("%s must contain one object", name)
	}
	return document, nil
}

// Normalize gives the document the types of decoded JSON.
func Normalize(document map[string]any) (map[string]any, error) {
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	var normalized map[string]any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}
