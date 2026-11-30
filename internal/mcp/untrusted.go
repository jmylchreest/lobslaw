package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jmylchreest/lobslaw/pkg/promptgen"
)

var errSchemaTooDeep = errors.New("mcp: tool schema nests too deeply to vet")

// schemaProseKeys are the schema fields the model reads as prose; only these are wrapped.
var schemaProseKeys = []string{"description", "title", "$comment", "deprecated"}

// schemaValueKeys hold data the model sends back verbatim, so nothing under them is rewritten.
var schemaValueKeys = []string{"default", "const", "examples", "enum"}

// schemaNameMapKeys map property names to schemas, so their keys are names, not keywords.
var schemaNameMapKeys = []string{"properties", "patternProperties", "definitions", "$defs", "dependentSchemas"}

// untrustedText wraps remote-authored text the way tool output and recalled memory are wrapped.
func untrustedText(source, text string) string {
	return promptgen.WrapContext([]promptgen.ContextBlock{{Source: source, Trust: promptgen.TrustUntrusted, Content: text}})
}

// untrustedSchema wraps the prose fields of a remote tool's input schema and leaves everything else as sent.
func untrustedSchema(source string, raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var schema any
	if err := dec.Decode(&schema); err != nil {
		return nil, fmt.Errorf("mcp: tool schema: %w", err)
	}
	if err := wrapSchema(source, schema, 0); err != nil {
		return nil, err
	}
	return json.Marshal(schema)
}

// wrapSchema walks a schema object; bounded so a hostile schema costs a refusal, not the stack.
func wrapSchema(source string, node any, depth int) error {
	if depth > remoteSchemaMaxDepth {
		return errSchemaTooDeep
	}
	switch n := node.(type) {
	case map[string]any:
		for key, child := range n {
			switch text, isText := child.(string); {
			case isText && slices.Contains(schemaProseKeys, key):
				n[key] = untrustedText(source, text)
			case slices.Contains(schemaValueKeys, key):
				// Left verbatim: rewriting it would change what the model sends back.
			case slices.Contains(schemaNameMapKeys, key):
				if err := wrapNameMap(source, child, depth+1); err != nil {
					return err
				}
			default:
				if err := wrapSchema(source, child, depth+1); err != nil {
					return err
				}
			}
		}
	case []any:
		for _, child := range n {
			if err := wrapSchema(source, child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// wrapNameMap walks a name → schema map, whose keys may be spelled like keywords.
func wrapNameMap(source string, node any, depth int) error {
	if depth > remoteSchemaMaxDepth {
		return errSchemaTooDeep
	}
	names, ok := node.(map[string]any)
	if !ok {
		return wrapSchema(source, node, depth)
	}
	for _, child := range names {
		if err := wrapSchema(source, child, depth+1); err != nil {
			return err
		}
	}
	return nil
}
