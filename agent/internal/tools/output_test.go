package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/jobs"
	"github.com/partprogramming09/winbridge/agent/internal/procs"
)

func TestCompactJSONHasNoIndentation(t *testing.T) {
	raw := compactJSON(map[string]any{"a": []int{1, 2}, "b": "x"})
	if !json.Valid(raw) {
		t.Fatalf("not JSON: %s", raw)
	}
	if strings.Contains(string(raw), "\n") || string(raw) != `{"a":[1,2],"b":"x"}` {
		t.Errorf("want compact JSON, got %q", raw)
	}
}

// fakeJobs answers with the minimum the job tools need.
type fakeJobs struct{}

func (fakeJobs) List() ([]jobs.Job, error) {
	return []jobs.Job{{Name: "app-run", Params: map[string]string{"App": ".+"}, TimeoutS: 30, Session: 1}}, nil
}
func (fakeJobs) Submit(string, map[string]any, bool) (string, error) { return "id", nil }
func (fakeJobs) Status(string, int64, int) (jobs.Status, error)      { return jobs.Status{}, nil }
func (fakeJobs) Wait(context.Context, string, time.Duration) (jobs.Status, error) {
	return jobs.Status{}, nil
}
func (fakeJobs) Cancel(string) error          { return nil }
func (fakeJobs) Busy() ([]jobs.Status, error) { return nil, nil }
func (fakeJobs) Apps() ([]jobs.App, error)    { return []jobs.App{{Name: "notepad"}}, nil }
func (fakeJobs) LogTail(string, int64) (string, int64, bool, error) {
	return "", 0, false, nil
}

// callRegistered exercises a tool through a real MCP session, as a client would.
func callRegistered(t *testing.T, e *Env, register func(*mcp.Server, *Env), name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx := context.Background()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	register(srv, e)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestListJobsIsCompactJSON(t *testing.T) {
	e := NewEnv(&desktop.Fake{})
	e.Jobs = fakeJobs{}
	res := callRegistered(t, e, registerJobs, "ListJobs", map[string]any{})
	if res.IsError {
		t.Fatalf("ListJobs: %s", textOf(res))
	}
	out := textOf(res)
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("not valid JSON: %v in %q", err, out)
	}
	if strings.Contains(out, "\n") {
		t.Errorf("answer still has indentation: %q", out)
	}
}

func procList(n int) []procs.Process {
	list := make([]procs.Process, n)
	for i := range list {
		list[i] = procs.Process{PID: i + 1, Name: "proc.exe"}
	}
	return list
}

func TestProcessesDefaultLimitAndOmitted(t *testing.T) {
	e := NewEnv(&desktop.Fake{})
	e.Procs = func() ([]procs.Process, error) { return procList(60), nil }
	out, err := processesResult(e, Args{})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := out.(processesOutput)
	if !ok {
		t.Fatalf("got %T", out)
	}
	if len(got.Processes) != 50 || got.Omitted != 10 {
		t.Fatalf("want 50 processes and 10 omitted, got %d and %d", len(got.Processes), got.Omitted)
	}
	if raw := compactJSON(out); !strings.Contains(string(raw), `"omitted":10`) {
		t.Errorf("JSON should say what was left out: %s", raw)
	}
}

func TestProcessesKeepsEverythingUpToTheLimit(t *testing.T) {
	e := NewEnv(&desktop.Fake{})
	e.Procs = func() ([]procs.Process, error) { return procList(50), nil }
	out, err := processesResult(e, Args{})
	if err != nil {
		t.Fatal(err)
	}
	got := out.(processesOutput)
	if len(got.Processes) != 50 || got.Omitted != 0 {
		t.Errorf("want 50 processes and no omission, got %d and %d", len(got.Processes), got.Omitted)
	}
	if raw := compactJSON(out); strings.Contains(string(raw), "omitted") {
		t.Errorf("no omission notice expected: %s", raw)
	}
}

func TestProcessesLimitValidationAndExplicitLimit(t *testing.T) {
	e := NewEnv(&desktop.Fake{})
	e.Procs = func() ([]procs.Process, error) { return procList(60), nil }
	for _, limit := range []int{0, 501} {
		if _, err := processesResult(e, Args{"limit": float64(limit)}); err == nil {
			t.Errorf("limit %d must be rejected", limit)
		}
	}
	out, err := processesResult(e, Args{"limit": float64(1)})
	if err != nil {
		t.Fatal(err)
	}
	got := out.(processesOutput)
	if len(got.Processes) != 1 || got.Omitted != 59 {
		t.Errorf("limit 1: want 1 process and 59 omitted, got %d and %d", len(got.Processes), got.Omitted)
	}
}

func TestProcessesFilterAppliesBeforeTheLimit(t *testing.T) {
	e := NewEnv(&desktop.Fake{})
	e.Procs = func() ([]procs.Process, error) {
		list := make([]procs.Process, 60)
		for i := range list {
			name := "chrome.exe"
			if i%2 == 0 {
				name = "notepad.exe"
			}
			list[i] = procs.Process{PID: i + 1, Name: name}
		}
		return list, nil
	}
	out, err := processesResult(e, Args{"name": "note"})
	if err != nil {
		t.Fatal(err)
	}
	got := out.(processesOutput)
	if len(got.Processes) != 30 || got.Omitted != 0 {
		t.Errorf("want the 30 matches without omission, got %d and %d", len(got.Processes), got.Omitted)
	}
}
