package mcpserver

import (
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addTool adds a tool whose input schema accepts arguments the tool doesn't use. Models carry
// habits from one tool to the next (Crush's bash tool requires a "description", and models
// then add one to every call); an unknown argument is ignored, never an error. The SDK decodes
// arguments with encoding/json, which drops unknown fields.
func addTool[In, Out any](srv *mcp.Server, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if t.InputSchema == nil {
		s, err := jsonschema.For[In](nil)
		if err != nil {
			panic(err) // a programming error: the input type has no schema
		}
		s.AdditionalProperties = &jsonschema.Schema{}
		t.InputSchema = s
	}
	mcp.AddTool(srv, t, h)
}
