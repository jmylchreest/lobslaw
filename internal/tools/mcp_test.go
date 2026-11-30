package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A parameter the model can see is one it will try, so a disabled url must leave no trace.
func TestMCPAddHidesURLWhenRemoteDisabled(t *testing.T) {
	t.Parallel()
	for _, allowRemote := range []bool{false, true} {
		def := mcpAddToolDef(allowRemote)
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(def.ParametersSchema, &schema); err != nil {
			t.Fatalf("allowRemote=%v: schema is not JSON: %v", allowRemote, err)
		}
		_, hasURL := schema.Properties[mcpParamURL]
		mentions := strings.Contains(strings.ToLower(def.Description+string(def.ParametersSchema)), mcpParamURL)
		if allowRemote != hasURL || allowRemote != mentions {
			t.Errorf("allowRemote=%v: url property %v, mentioned %v", allowRemote, hasURL, mentions)
		}
		if needsCommand := slices.Contains(schema.Required, "command"); needsCommand == allowRemote {
			t.Errorf("allowRemote=%v: required = %v", allowRemote, schema.Required)
		}
	}
	if got := MCPManagementToolDefs(false)[1]; got.Name != MCPAddTool || strings.Contains(string(got.ParametersSchema), mcpParamURL) {
		t.Errorf("MCPManagementToolDefs(false) carries %s with %s", got.Name, got.ParametersSchema)
	}
}
