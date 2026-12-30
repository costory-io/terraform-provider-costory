package virtualdimension

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/costory-io/costory-terraform/internal/provider/yamldoc"
)

const columnPrefix = "virtual_"

var notInColumn = regexp.MustCompile(`[^a-z0-9]+`)

// parseContent reads the YAML and returns the document and its name. The API
// checks the rest.
func parseContent(content string) (map[string]any, string, error) {
	node, err := yamldoc.Read("content", []byte(content))
	if err != nil {
		return nil, "", err
	}
	yamldoc.DatesAsText(node)
	document, err := yamldoc.Object("content", node)
	if err != nil {
		return nil, "", err
	}
	name, _ := document["name"].(string)
	if strings.TrimSpace(name) == "" {
		return nil, "", errors.New("name is required and must be text, in quotes if needed")
	}
	document, err = yamldoc.Normalize(document)
	return document, name, err
}

// columnForName gives the column of a new dimension. It must follow the rule of
// the API, because the plan shows it before the dimension exists.
func columnForName(name string) (string, error) {
	slug := notInColumn.ReplaceAllString(strings.ToLower(name), "")
	if slug == "" {
		return "", fmt.Errorf("name: %q has no letter (a to z) or digit, so it gives no column name", name)
	}
	return columnPrefix + slug, nil
}

func hashContent(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}
