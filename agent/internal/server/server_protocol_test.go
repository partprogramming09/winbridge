package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/files"
	"github.com/partprogramming09/winbridge/agent/internal/jobs"
	"github.com/partprogramming09/winbridge/agent/internal/procs"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/server"
	"github.com/partprogramming09/winbridge/agent/internal/tools"
)

func postMCP(t *testing.T, url string, payload map[string]any, headers map[string]string) *http.Response {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url+"/mcp", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func readRPCBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		sc := bufio.NewScanner(resp.Body)
		var last map[string]any
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var msg map[string]any
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &msg); err == nil {
				if msg["id"] != nil {
					return msg
				}
				last = msg
			}
		}
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
		return last
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal %q: %v", string(raw), err)
		}
	}
	return out
}

func meta2026(extra map[string]any) map[string]any {
	m := map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test-cli", "version": "1.0.0"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestStatelessDiscoverAndToolCallWithoutSession(t *testing.T) {
	srv := start(t, &desktop.Fake{})

	resp := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "server/discover",
		"params":  map[string]any{"_meta": meta2026(nil)},
	}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "server/discover"})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("server/discover status %d: %s", resp.StatusCode, string(body))
	}
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		t.Fatalf("stateless server must not set Mcp-Session-Id, got %q", sid)
	}
	msg := readRPCBody(t, resp)
	if msg["error"] != nil {
		t.Fatalf("server/discover error: %v", msg["error"])
	}
	res, _ := msg["result"].(map[string]any)
	inst, _ := res["instructions"].(string)
	if inst == "" || len(inst) > 1500 {
		t.Fatalf("instructions length must be 1..1500, got %d", len(inst))
	}

	// Follow-up tools/call without any session header.
	resp2 := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "Wait", "arguments": map[string]any{"seconds": 0}, "_meta": meta2026(nil)},
	}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": "Wait"})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("tools/call status %d", resp2.StatusCode)
	}
	msg2 := readRPCBody(t, resp2)
	if msg2["error"] != nil {
		t.Fatalf("tools/call error: %v", msg2["error"])
	}
}

func TestLegacyInitialize2025WithoutSessionHeaderWorks(t *testing.T) {
	srv := start(t, &desktop.Fake{})

	resp := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "legacy-cli", "version": "1.0.0"},
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize status %d", resp.StatusCode)
	}
	msg := readRPCBody(t, resp)
	if msg["error"] != nil {
		t.Fatalf("initialize error: %v", msg["error"])
	}

	// notifications/initialized without Mcp-Session-Id must not return 400.
	respNotif := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
		"params":  map[string]any{},
	}, nil)
	_ = respNotif.Body.Close()
	if respNotif.StatusCode >= 300 {
		t.Fatalf("notifications/initialized without session header got %d", respNotif.StatusCode)
	}

	// tools/call without Mcp-Session-Id must succeed.
	respCall := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "GetSystemInfo", "arguments": map[string]any{}},
	}, nil)
	if respCall.StatusCode != http.StatusOK {
		t.Fatalf("tools/call status %d", respCall.StatusCode)
	}
	msgCall := readRPCBody(t, respCall)
	if msgCall["error"] != nil {
		t.Fatalf("tools/call error: %v", msgCall["error"])
	}
}

type stubJobs struct{}

func (stubJobs) List() ([]jobs.Job, error) {
	return []jobs.Job{{Name: "ping", TimeoutS: 10}}, nil
}
func (stubJobs) Submit(string, map[string]any, bool) (string, error) { return "j1", nil }
func (stubJobs) Status(id string, _ int64, _ int) (jobs.Status, error) {
	if id == "running-1" {
		return jobs.Status{ID: id, Job: "ping", State: "running", ExitCode: nil, Log: "working"}, nil
	}
	code := 0
	return jobs.Status{ID: id, Job: "ping", State: "done", ExitCode: &code, Log: "ok"}, nil
}
func (stubJobs) Wait(context.Context, string, time.Duration) (jobs.Status, error) {
	return jobs.Status{ID: "j1", Job: "ping", State: "done"}, nil
}
func (stubJobs) Cancel(string) error          { return nil }
func (stubJobs) Busy() ([]jobs.Status, error) { return nil, nil }
func (stubJobs) Apps() ([]jobs.App, error)    { return nil, nil }
func (stubJobs) LogTail(string, int64) (string, int64, bool, error) {
	return "", 0, false, nil
}

func TestToolHintsAndStructuredOutputKeepTextContent(t *testing.T) {
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
	srv := httptest.NewServer(server.New(server.Options{
		Version: "0.0.0-test", Upstream: "native-go", Key: testKey, Allowlist: []*net.IPNet{loopback},
		Desktop: &desktop.Fake{}, Tools: profile.Tools, Strict: true,
		Diag:    func(int) map[string]any { return map[string]any{"version": "0.0.0-test"} },
		Jobs:    stubJobs{},
		Procs:   func() ([]procs.Process, error) { return nil, nil },
		Gateway: &fakeGateway{},
	}))
	defer srv.Close()

	cs, err := session(t, srv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]*mcp.Tool, len(list.Tools))
	for _, tool := range list.Tools {
		byName[tool.Name] = tool
	}

	for _, name := range []string{"Snapshot", "Wait", "GetSystemInfo", "Diagnose", "ListJobs", "JobStatus", "WaitJob", "CancelJob", "Processes", "ListServers", "ServerTools"} {
		tool := byName[name]
		if tool == nil || tool.Annotations == nil || !tool.Annotations.IdempotentHint {
			t.Errorf("%s must have IdempotentHint=true", name)
		}
	}

	for _, name := range []string{"GetSystemInfo", "Diagnose", "ListJobs", "JobStatus"} {
		tool := byName[name]
		if tool == nil || tool.OutputSchema == nil {
			t.Errorf("%s must define OutputSchema", name)
		}
	}

	// Verify both text Content and StructuredContent are returned and validate against OutputSchema.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"GetSystemInfo", nil},
		{"Diagnose", nil},
		{"ListJobs", nil},
		{"JobStatus", map[string]any{"id": "j1"}},
		{"JobStatus", map[string]any{"id": "running-1"}},
	} {
		res := call(t, cs, tc.name, tc.args)
		if res.IsError {
			t.Fatalf("%s(%v) returned error: %v", tc.name, tc.args, text(t, res))
		}
		if len(res.Content) == 0 || text(t, res) == "" {
			t.Errorf("%s(%v) must keep text Content for 2025-03-26 clients", tc.name, tc.args)
		}
		if res.StructuredContent == nil {
			t.Errorf("%s(%v) must return StructuredContent", tc.name, tc.args)
			continue
		}
		rawSchema, err := json.Marshal(byName[tc.name].OutputSchema)
		if err != nil {
			t.Fatalf("%s marshal schema: %v", tc.name, err)
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(rawSchema, &schema); err != nil {
			t.Fatalf("%s unmarshal schema: %v", tc.name, err)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			t.Fatalf("%s resolve schema: %v", tc.name, err)
		}
		rawContent, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatalf("%s marshal structuredContent: %v", tc.name, err)
		}
		var instance any
		if err := json.Unmarshal(rawContent, &instance); err != nil {
			t.Fatalf("%s unmarshal structuredContent: %v", tc.name, err)
		}
		if err := resolved.Validate(instance); err != nil {
			t.Errorf("%s(%v) structuredContent failed OutputSchema validation: %v (content=%s)", tc.name, tc.args, err, string(rawContent))
		}
	}
}

func TestCallServerToolStreamsProgressOverRawHTTPSSE(t *testing.T) {
	srv, _ := startWithGateway(t, &desktop.Fake{})
	resp := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      9,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "CallServerTool",
			"arguments": map[string]any{"server": "box", "tool": "work", "arguments": map[string]any{"n": 42}},
			"_meta":     meta2026(map[string]any{"progressToken": "p1"}),
		},
	}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": "CallServerTool"})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status %d: %s", resp.StatusCode, string(body))
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", resp.Header.Get("Content-Type"))
	}

	var progressCount int
	var gotResult bool
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &msg); err != nil {
			continue
		}
		if msg["method"] == "notifications/progress" {
			progressCount++
		}
		if msg["id"] != nil && msg["result"] != nil {
			gotResult = true
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if progressCount != 3 || !gotResult {
		t.Fatalf("want 3 progress notifications and final result, got progress=%d result=%v", progressCount, gotResult)
	}
}

// Clients validate tools/list strictly: Claude Code rejects the whole list when a tool carries "outputSchema": null.
func TestToolsListOmitsOutputSchemaInsteadOfNull(t *testing.T) {
	store, err := files.New(files.Config{ReadRoots: []string{t.TempDir()}, WriteRoots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
	// Every optional tool group is on: each AddTool site must keep a missing schema out of the list.
	srv := httptest.NewServer(server.New(server.Options{
		Version: "0.0.0-test", Upstream: "native-go", Key: testKey, Allowlist: []*net.IPNet{loopback},
		Desktop: &desktop.Fake{}, Tools: profile.Tools, Strict: true,
		Diag:    func(int) map[string]any { return map[string]any{"version": "0.0.0-test"} },
		Jobs:    stubJobs{},
		Files:   store,
		Procs:   func() ([]procs.Process, error) { return nil, nil },
		Gateway: &fakeGateway{},
	}))
	t.Cleanup(srv.Close)
	resp := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
		"params":  map[string]any{"_meta": meta2026(nil)},
	}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/list"})
	msg := readRPCBody(t, resp)
	res, _ := msg["result"].(map[string]any)
	tools, _ := res["tools"].([]any)
	if len(tools) == 0 {
		t.Fatalf("tools/list returned no tools: %v", msg)
	}
	for _, name := range []string{"SubmitJob", "ReadFile", "Diagnose"} {
		if !hasTool(tools, name) {
			t.Fatalf("tools/list is missing %s, so the test does not cover its group", name)
		}
	}
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		if path := findNull(tool, ""); path != "" {
			t.Errorf("%v: %s is null; strict clients reject the whole list", tool["name"], path)
		}
	}
}

func hasTool(tools []any, name string) bool {
	for _, raw := range tools {
		if tool, _ := raw.(map[string]any); tool["name"] == name {
			return true
		}
	}
	return false
}

// findNull returns the path of the first null value inside v, or "" when there is none.
func findNull(v any, path string) string {
	switch x := v.(type) {
	case nil:
		return path
	case map[string]any:
		for k, child := range x {
			if p := findNull(child, path+"."+k); p != "" {
				return p
			}
		}
	case []any:
		for i, child := range x {
			if p := findNull(child, fmt.Sprintf("%s[%d]", path, i)); p != "" {
				return p
			}
		}
	}
	return ""
}

type emptyJobs struct{ stubJobs }

func (emptyJobs) List() ([]jobs.Job, error) { return nil, nil }

func TestPromptsListDependsOnConfig(t *testing.T) {
	store, err := files.New(files.Config{ReadRoots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")

	cases := []struct {
		name      string
		jobs      tools.JobsRunner
		files     tools.FilesRunner
		wantNames []string
	}{
		{
			name:      "no jobs and no files exposes only ui-check",
			wantNames: []string{"ui-check"},
		},
		{
			name:      "jobs with empty list omits remote-build",
			jobs:      emptyJobs{},
			wantNames: []string{"ui-check"},
		},
		{
			name:      "jobs with entries and files exposes all three",
			jobs:      stubJobs{},
			files:     store,
			wantNames: []string{"log-debug", "remote-build", "ui-check"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(server.New(server.Options{
				Version: "0.0.0-test", Upstream: "native-go", Key: testKey, Allowlist: []*net.IPNet{loopback},
				Desktop: &desktop.Fake{}, Tools: profile.Tools, Strict: true,
				Jobs:  tc.jobs,
				Files: tc.files,
			}))
			t.Cleanup(srv.Close)

			cs, err := session(t, srv, testKey)
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()

			res, err := cs.ListPrompts(context.Background(), nil)
			if err != nil {
				t.Fatalf("ListPrompts: %v", err)
			}
			var got []string
			for _, p := range res.Prompts {
				got = append(got, p.Name)
			}
			if len(got) != len(tc.wantNames) {
				t.Fatalf("prompts/list = %v, want %v", got, tc.wantNames)
			}
			for i := range tc.wantNames {
				if got[i] != tc.wantNames[i] {
					t.Errorf("prompts/list[%d] = %q, want %q (full=%v)", i, got[i], tc.wantNames[i], got)
				}
			}

			// /status must report the same active prompts.
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/status", nil)
			req.Header.Set("Authorization", "Bearer "+testKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var status struct {
				Prompts []string `json:"prompts"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
				t.Fatal(err)
			}
			if len(status.Prompts) != len(tc.wantNames) {
				t.Fatalf("/status prompts = %v, want %v", status.Prompts, tc.wantNames)
			}
		})
	}
}
