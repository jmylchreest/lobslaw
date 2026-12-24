package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/promptgen"
	"github.com/jmylchreest/lobslaw/pkg/textutil"
)

const builtinCatalogName = "tools"

func (c *toolCatalog) kind() string {
	if c == nil {
		return ""
	}
	if c.mcp {
		return "mcp"
	}
	return "builtin"
}

type toolCatalog struct {
	ops   map[string]Tool
	names []string
	mcp   bool
}

func (a *Agent) foldCatalog(ctx context.Context, req *ProcessMessageRequest) {
	// A configured hot list wins; otherwise a lean starting provider folds every builtin.
	hot := a.cfg.BuiltinHotTools
	if hot == nil && (req.leanTools || a.leanStart(ctx)) {
		hot = new([]string)
	}
	req.Tools, req.catalogs = foldToolCatalog(req.Tools, hot, func(name string) bool {
		if a.cfg.Skills != nil && a.cfg.Skills.Has(name) {
			return true
		}
		if a.cfg.Registry != nil {
			_, exists := a.cfg.Registry.Get(name)
			return exists
		}
		return false
	})
}

// calledBuiltinCatalog reports whether any of these messages called the builtin dispatcher.
func calledBuiltinCatalog(messages []Message) bool {
	return slices.ContainsFunc(messages, func(m Message) bool {
		return slices.ContainsFunc(m.ToolCalls, func(tc ToolCall) bool { return tc.CatalogDispatcher == "builtin" })
	})
}

// builtinFolded reports whether the turn can call the builtin name through the builtin dispatcher.
// An MCP catalogue may hold the same dispatcher and operation names, so it never counts.
func builtinFolded(req ProcessMessageRequest, name string) bool {
	catalog := req.catalogs[builtinCatalogName]
	if catalog.kind() != "builtin" {
		return false
	}
	_, ok := catalog.ops[name]
	return ok
}

// leanStart reports whether the turn's starting provider asked for a short tool list.
func (a *Agent) leanStart(ctx context.Context) bool {
	if a.cfg.Providers == nil {
		return false
	}
	entry, ok := a.cfg.Providers.Get(a.chainStart(ctx))
	return ok && entry.LeanTools
}

// foldToolCatalog consumes the admitted list. A colliding group stays flat so
// neither a registered tool nor another dispatcher loses its name.
func foldToolCatalog(admitted []Tool, hot *[]string, nameTaken func(string) bool) ([]Tool, map[string]*toolCatalog) {
	groups := make(map[string]*toolCatalog)
	if hot == nil && !slices.ContainsFunc(admitted, func(t Tool) bool { return t.CatalogServer != "" }) {
		return admitted, nil
	}
	taken := make(map[string]bool, len(admitted))
	builtinCollision := false
	for _, tool := range admitted {
		taken[tool.Name] = true
		builtinCollision = builtinCollision || tool.CatalogServer == builtinCatalogName
	}

	var out []Tool
	for _, tool := range admitted {
		group, op := tool.CatalogServer, tool.Name
		switch {
		case group != "":
			op = strings.TrimPrefix(tool.Name, group+".")
		case tool.Builtin && hot != nil && !builtinCollision && !slices.Contains(*hot, tool.Name):
			group = builtinCatalogName
		}
		if group == "" {
			out = append(out, tool)
			continue
		}
		catalog := groups[group]
		if catalog == nil {
			if taken[group] || (nameTaken != nil && nameTaken(group)) {
				taken[group] = true
				out = append(out, tool)
				continue
			}
			catalog = &toolCatalog{ops: make(map[string]Tool), mcp: tool.CatalogServer != ""}
			groups[group] = catalog
		}
		// Reserve help for catalogue lookup. The escape is independent
		// of what else is admitted, including after an approval pause.
		if op == "help" || strings.HasPrefix(op, "~") {
			op = "~" + op
		}
		catalog.ops[op] = tool
	}
	if len(groups) == 0 {
		return admitted, nil
	}
	for name, catalog := range groups {
		catalog.names = slices.Sorted(maps.Keys(catalog.ops))
		out = append(out, catalog.definition(name))
	}
	slices.SortFunc(out, func(a, b Tool) int { return strings.Compare(a.Name, b.Name) })
	return out, groups
}

func (c *toolCatalog) definition(name string) Tool {
	var lines []string
	for _, op := range c.names {
		tool := c.ops[op]
		var schema catalogSchema
		_ = json.Unmarshal(tool.Parameters, &schema)
		var fields []string
		for _, key := range slices.Sorted(maps.Keys(schema.Properties)) {
			if !slices.Contains(schema.Required, key) {
				fields = append(fields, legendName(key)+"?")
			}
		}
		required := slices.Clone(schema.Required)
		slices.Sort(required)
		for i, key := range required {
			required[i] = legendName(key)
		}
		purpose := catalogPurpose(tool.Description)
		lines = append(lines, fmt.Sprintf("%s{%s}: %s", legendName(op), strings.Join(append(required, fields...), ","), purpose))
	}
	description := "Lobslaw's built-in tools."
	legend := strings.Join(lines, "\n")
	if c.mcp {
		description = fmt.Sprintf("Tools provided by the %q MCP server.", name)
		legend = strings.TrimSuffix(promptgen.WrapContext([]promptgen.ContextBlock{{
			Source: "mcp:" + name + ":catalog", Trust: promptgen.TrustUntrusted, Content: legend,
		}}), "\n")
	}
	ops := append(slices.Clone(c.names), "help")
	slices.Sort(ops)
	schema, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"op":   map[string]any{"type": "string", "enum": ops},
			"args": map[string]any{"type": "object"},
		},
		"required": []string{"op", "args"},
	})
	return Tool{
		Name:        name,
		Description: description + " Use help with args.topic for an operation's full schema, or empty args to list operations.\n" + legend,
		Parameters:  schema,
	}
}

func legendName(name string) string {
	if name == "" || strings.IndexFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.')
	}) >= 0 {
		return strconv.Quote(name)
	}
	return name
}

func catalogPurpose(description string) string {
	// MCP remote descriptions have already been wrapped by the loader.
	// Shorten the prose and wrap the entire MCP legend once when rendering.
	if strings.HasPrefix(description, "<untrusted source=") && strings.HasSuffix(description, "\n</untrusted>\n") {
		_, prose, _ := strings.Cut(description, "\n")
		description = strings.TrimSuffix(prose, "\n</untrusted>\n")
	}
	purpose := strings.Join(strings.Fields(description), " ")
	for i := 0; i+1 < len(purpose); i++ {
		if strings.ContainsRune(".!?", rune(purpose[i])) && purpose[i+1] == ' ' {
			purpose = purpose[:i+1]
			break
		}
	}
	return textutil.Truncate(purpose, "…", 79)
}

type catalogReply struct {
	Output, Error string
	exposed       bool
}

func (a *Agent) resolveCatalogCall(req ProcessMessageRequest, call ToolCall) (ToolCall, catalogReply) {
	catalog := req.catalogs[call.Name]
	if catalog == nil || catalog.kind() != call.CatalogDispatcher {
		return call, catalogReply{Error: fmt.Sprintf("%v: %q", ErrToolNotFound, call.Name)}
	}
	return catalog.resolve(call, func(op Tool) bool {
		if a.cfg.Registry == nil {
			return true
		}
		current, ok := a.cfg.Registry.Get(op.Name)
		return ok && !current.SidecarOnly && current.CatalogServer == op.CatalogServer &&
			strings.HasPrefix(current.Path, BuiltinScheme) == op.Builtin &&
			(len(current.ParametersSchema) == 0 || bytes.Equal(current.ParametersSchema, op.Parameters))
	})
}

func (c *toolCatalog) resolve(call ToolCall, available func(Tool) bool) (ToolCall, catalogReply) {
	var input struct {
		Op   string
		Args json.RawMessage
	}
	if call.Arguments == "" || json.Unmarshal([]byte(call.Arguments), &input) != nil {
		return call, catalogReply{Error: "expected an object with op and args"}
	}
	if input.Op == "help" {
		return call, c.help(input.Args, available)
	}
	tool, ok := c.ops[input.Op]
	if !ok || !available(tool) {
		return call, unknownCatalogOp(input.Op)
	}
	call.Name, call.Arguments = tool.Name, string(input.Args)
	args, ok := catalogArgs(input.Args)
	var problem string
	if !ok {
		problem = "args must be an object"
	} else {
		problem = checkCatalogSchema(tool.Parameters, args, "args")
	}
	if problem != "" {
		return call, catalogReply{Error: problem + "\n\nSchema:\n" + string(tool.Parameters), exposed: c.mcp}
	}
	return call, catalogReply{}
}

func unknownCatalogOp(op string) catalogReply {
	return catalogReply{Error: fmt.Sprintf("unknown operation %q", op)}
}

func (c *toolCatalog) help(raw json.RawMessage, available func(Tool) bool) catalogReply {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	args, ok := catalogArgs(raw)
	if !ok {
		return catalogReply{Error: "help args must be an object"}
	}
	value, hasTopic := args["topic"]
	if !hasTopic {
		return catalogReply{Output: strings.Join(c.names, ", "), exposed: c.mcp}
	}
	topic, ok := value.(string)
	if !ok {
		return catalogReply{Error: "help args.topic must be a string"}
	}
	tool, known := c.ops[topic]
	if !known || !available(tool) {
		return unknownCatalogOp(topic)
	}
	return catalogReply{Output: tool.Description + "\n\n" + string(tool.Parameters), exposed: c.mcp}
}

func catalogArgs(raw json.RawMessage) (map[string]any, bool) {
	var args map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&args)
	return args, err == nil && args != nil
}

type catalogSchema struct {
	Type                 json.RawMessage            `json:"type"`
	Required             []string                   `json:"required"`
	Properties           map[string]json.RawMessage `json:"properties"`
	PatternProperties    map[string]json.RawMessage `json:"patternProperties"`
	AdditionalProperties json.RawMessage            `json:"additionalProperties"`
	Items                json.RawMessage            `json:"items"`
}

// checkCatalogSchema checks the types and required fields specified by the
// operation, including nested object properties and array items.
func checkCatalogSchema(raw json.RawMessage, value any, path string) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("true")) {
		return ""
	}
	if bytes.Equal(raw, []byte("false")) {
		return path + " is not allowed"
	}
	var schema catalogSchema
	if json.Unmarshal(raw, &schema) != nil {
		// The legacy array form of items describes different schemas by position.
		var tuple []json.RawMessage
		if array, ok := value.([]any); ok && json.Unmarshal(raw, &tuple) == nil {
			for i, item := range array[:min(len(array), len(tuple))] {
				if issue := checkCatalogSchema(tuple[i], item, fmt.Sprintf("%s[%d]", path, i)); issue != "" {
					return issue
				}
			}
		}
		return ""
	}
	if len(schema.Type) > 0 {
		var allowed []string
		var single string
		if json.Unmarshal(schema.Type, &single) == nil && single != "" {
			allowed = []string{single}
		} else {
			_ = json.Unmarshal(schema.Type, &allowed)
		}
		if len(allowed) > 0 && !slices.ContainsFunc(allowed, func(typ string) bool { return catalogType(typ, value) }) {
			return fmt.Sprintf("%s must have type %s", path, strings.Join(allowed, " or "))
		}
	}
	switch v := value.(type) {
	case map[string]any:
		for _, name := range schema.Required {
			if _, ok := v[name]; !ok {
				return fmt.Sprintf("%s requires %q", path, name)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(v)) {
			if issue := checkCatalogProperty(schema, name, v[name], path+"."+legendName(name)); issue != "" {
				return issue
			}
		}
	case []any:
		if len(schema.Items) == 0 {
			break
		}
		if schema.Items[0] == '[' {
			return checkCatalogSchema(schema.Items, v, path)
		}
		for i, item := range v {
			if issue := checkCatalogSchema(schema.Items, item, fmt.Sprintf("%s[%d]", path, i)); issue != "" {
				return issue
			}
		}
	}
	return ""
}

// checkCatalogProperty checks one object key. A declared property is
// checked against its schema. An undeclared key meets additionalProperties,
// unless the object has patternProperties: whether a key matches a
// JSON Schema (ECMA-262) pattern is not something Go's regexp can answer
// reliably, so those keys are left to the tool rather than checked
// against a schema that may not apply. Declared keys are not checked
// against patterns for the same reason.
func checkCatalogProperty(schema catalogSchema, name string, value any, path string) string {
	if property, declared := schema.Properties[name]; declared {
		return checkCatalogSchema(property, value, path)
	}
	if len(schema.PatternProperties) > 0 {
		return ""
	}
	return checkCatalogSchema(schema.AdditionalProperties, value, path)
}

func catalogType(typ string, value any) bool {
	switch v := value.(type) {
	case nil:
		return typ == "null"
	case map[string]any:
		return typ == "object"
	case []any:
		return typ == "array"
	case string:
		return typ == "string"
	case bool:
		return typ == "boolean"
	case json.Number:
		return typ == "number" || typ == "integer" && catalogInteger(string(v))
	}
	return false
}

func catalogInteger(number string) bool {
	// Work from the decimal digits so rounding and overflow cannot turn a
	// fractional number into an integer or reject a large integer.
	exponent := 0
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		exponent, _ = strconv.Atoi(number[i+1:])
		number = number[:i]
	}
	whole, fraction, _ := strings.Cut(strings.TrimPrefix(number, "-"), ".")
	digits := whole + fraction
	nonzero := strings.TrimRight(digits, "0")
	return nonzero == "" || exponent >= len(fraction)-(len(digits)-len(nonzero))
}
