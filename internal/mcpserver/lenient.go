package mcpserver

import (
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/modeljson"
)

// typeSchemas are the schemas of types whose Go shape doesn't say how they come on the wire,
// for inputs and outputs alike: a line number may arrive as a string ("12", "12-14"), and a
// uuid.UUID marshals as a string while its [16]byte shape would infer an array.
var typeSchemas = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[modeljson.LineNumber](): {Types: []string{"integer", "string"}},
	reflect.TypeFor[uuid.UUID]():            {Type: "string"},
}

// addTool adds a tool whose input schema accepts arguments the tool doesn't use, and whose
// output schema matches what the tool actually reports. Models carry habits from one tool to
// the next (OpenCode's shell tool takes a "command", and models then add one to every call);
// an unknown argument is ignored, never an error. The SDK decodes arguments with
// encoding/json, which drops unknown fields. Its inferred output schema knows no typeSchemas,
// so it is generated here with them, the same way as the input's.
func addTool[In, Out any](srv *mcp.Server, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if t.InputSchema == nil {
		s, err := jsonschema.For[In](&jsonschema.ForOptions{TypeSchemas: typeSchemas})
		if err != nil {
			panic(err) // a programming error: the input type has no schema
		}
		s.AdditionalProperties = &jsonschema.Schema{}
		t.InputSchema = s
	}
	if t.OutputSchema == nil && reflect.TypeFor[Out]() != reflect.TypeFor[any]() {
		if s, err := jsonschema.For[Out](&jsonschema.ForOptions{TypeSchemas: typeSchemas}); err == nil {
			t.OutputSchema = s
		}
	}
	mcp.AddTool(srv, t, h)
}
