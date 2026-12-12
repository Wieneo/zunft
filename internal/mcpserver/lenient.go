package mcpserver

import (
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/modeljson"
)

// lenientTypes are the schemas of argument types that take more than their Go type says. The
// harness checks arguments against a tool's schema before Zunft sees them, so what Zunft repairs
// must be in the schema too: a line number may come as a string ("12", "12-14").
var lenientTypes = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[modeljson.LineNumber](): {Types: []string{"integer", "string"}},
}

// addTool adds a tool whose input schema accepts arguments the tool doesn't use. Models carry
// habits from one tool to the next (Crush's bash tool requires a "description", and models
// then add one to every call); an unknown argument is ignored, never an error. The SDK decodes
// arguments with encoding/json, which drops unknown fields.
func addTool[In, Out any](srv *mcp.Server, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if t.InputSchema == nil {
		s, err := jsonschema.For[In](&jsonschema.ForOptions{TypeSchemas: lenientTypes})
		if err != nil {
			panic(err) // a programming error: the input type has no schema
		}
		s.AdditionalProperties = &jsonschema.Schema{}
		t.InputSchema = s
	}
	mcp.AddTool(srv, t, h)
}
