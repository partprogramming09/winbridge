package tools

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/procs"
)

const maxProcessLimit = 500

// processesOutput names the list explicitly now that it can be cut short and report how many were left out.
type processesOutput struct {
	Processes []procs.Process `json:"processes"`
	Omitted   int             `json:"omitted,omitempty"`
}

// registerProcesses adds the read-only Processes tool. It does not touch the desktop, so a locked session does not stop it.
func registerProcesses(s *mcp.Server, e *Env) {
	no := false
	s.AddTool(&mcp.Tool{
		Name: "Processes",
		Description: "List the running processes (pid, parent pid, name, Windows session, executable path when readable), " +
			"sorted by pid, as JSON; omitted says how many were left out by limit. Pass name to keep only processes whose name contains it (case-insensitive). Read-only and safe to repeat; works while the session is locked. Use it to check whether a program is running before a Snapshot; it cannot start or stop processes.",
		InputSchema: object(nil, map[string]any{
			"name":  map[string]any{"type": "string", "description": "Part of the process name, case-insensitive, for example notepad. Empty lists all processes."},
			"limit": map[string]any{"type": "integer", "description": "Most processes to return, 1 to 500 (default 50); omitted in the answer counts the rest."},
		}),
		Annotations: &mcp.ToolAnnotations{Title: "Processes", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &no, DestructiveHint: boolPtr(false)},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a, err := parseArgs(req.Params.Arguments)
		if err != nil {
			return text("Processes error: "+err.Error(), true), nil
		}
		out, err := processesResult(e, a)
		if err != nil {
			return text("Processes error: "+err.Error(), true), nil
		}
		return text(string(compactJSON(out)), false), nil
	})
}

// processesResult validates the arguments, filters the list and reports what the limit left out.
func processesResult(e *Env, a Args) (any, error) {
	for key := range a {
		if key != "name" && key != "limit" {
			return nil, errors.New("unexpected parameter " + key)
		}
	}
	limit, err := a.Int("limit", procs.DefaultLimit)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > maxProcessLimit {
		return nil, errors.New("limit must be between 1 and 500")
	}
	list, err := e.Procs()
	if err != nil {
		return nil, err
	}
	all := procs.Filter(list, a.String("name", ""), len(list))
	out := processesOutput{Processes: all}
	if len(all) > limit {
		out.Omitted = len(all) - limit
		out.Processes = all[:limit]
	}
	return out, nil
}
