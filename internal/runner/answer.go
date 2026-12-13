package runner

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/modeljson"
)

// An agent's result counts once it calls its submit tool. Small models sometimes write the
// tool's arguments as their answer instead, and keep doing so when reminded. An answer that is
// nothing but those arguments is taken as the call (D115): the runner makes it for the agent,
// on Zunft's MCP server, where the tool checks it like any other call.

// bearer adds the run's token to the runner's own calls to Zunft's MCP server.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// submitAnswer makes the submit call an agent wrote out instead of making it. It reports whether
// the tool took it; problem is what the tool said when it didn't, for the next reminder. An
// answer that isn't the tool's arguments, or that only repeats the reminder's example, is left
// alone.
func (r *runner) submitAnswer(ctx context.Context, b Briefing, answer string) (submitted bool, problem string) {
	if b.SubmitTool == "" {
		return false, ""
	}
	args, ok := modeljson.Arguments(answer, b.SubmitTool)
	if !ok {
		return false, ""
	}
	if example, ok := modeljson.FirstObject(b.Reminder); ok && reflect.DeepEqual(example, args) {
		r.note("The agent answered with the example from the reminder; that isn't its result.")
		return false, ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "zunft-runner", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: r.env.URL + "/run/mcp", HTTPClient: &http.Client{Transport: bearer{r.env.Token}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		r.log.Warn("runner: reach Zunft's tools", "err", err)
		return false, ""
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: b.SubmitTool, Arguments: args})
	switch {
	case err != nil:
		problem = err.Error()
	case res.IsError:
		var parts []string
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				parts = append(parts, t.Text)
			}
		}
		problem = strings.Join(parts, "\n")
	default:
		r.note(fmt.Sprintf("The agent wrote the arguments of %s as its answer instead of calling it. The runner made the call with them, and Zunft took it.", b.SubmitTool))
		return true, ""
	}
	r.note(fmt.Sprintf("The agent wrote the arguments of %s as its answer instead of calling it. The runner made the call with them, and the tool refused it: %s", b.SubmitTool, tail(problem, 1000)))
	return false, problem
}
