package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/jobs"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/server"
)

// startWithJobs runs the agent over a real job folder with one job "state" and returns the server and the folder.
func startWithJobs(t *testing.T, d desktop.Desktop) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	for _, sub := range []string{"inbox", "out", "cancel"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"jobs":{"state":{"script":"s.ps1","sha256":"aa","timeout_s":30,"params":{"Mode":"^(fast|full)$"}}}}`
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := jobs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
	srv := httptest.NewServer(server.New(server.Options{
		Version: "0.0.0-test", Upstream: "native-go", Key: testKey, Allowlist: []*net.IPNet{loopback},
		Desktop: d, Tools: profile.Tools, Jobs: store, Strict: true,
	}))
	t.Cleanup(srv.Close)
	return srv, root
}

// callTool calls one tool and returns its text and whether it was an error.
func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func TestJobToolsExistOnlyWithJobsAndKeepTheNineToolCount(t *testing.T) {
	plain := start(t, &desktop.Fake{})
	s, err := session(t, plain, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains([]string{"ListJobs", "SubmitJob", "JobStatus", "WaitJob", "CancelJob"}, tool.Name) {
			t.Fatalf("%s must not exist without [jobs]", tool.Name)
		}
	}
	srv, _ := startWithJobs(t, &desktop.Fake{})
	_, status := get(t, srv.URL+"/status", testKey)
	if status["tools_count"] != float64(9) || !strings.Contains(fmt.Sprint(status["builtin_tools"]), "SubmitJob") {
		t.Fatalf("tools_count must stay 9 and the job tools be built-in: %v", status)
	}
}

func TestJobLifecycleThroughMCPWorksWhileLocked(t *testing.T) {
	srv, root := startWithJobs(t, &desktop.Fake{Session: desktop.SessionState{Locked: true, Desktop: "Winlogon"}})
	s, err := session(t, srv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	out, isErr := callTool(t, s, "ListJobs", nil)
	if isErr || !strings.Contains(out, `"state"`) || !strings.Contains(out, "^(fast|full)$") {
		t.Fatalf("ListJobs: %v %s", isErr, out)
	}
	out, isErr = callTool(t, s, "SubmitJob", map[string]any{"job": "state", "args": map[string]any{"Mode": "fast"}})
	if isErr {
		t.Fatalf("SubmitJob: %s", out)
	}
	var sub struct{ ID string }
	if err := json.Unmarshal([]byte(strings.ReplaceAll(out, `"id"`, `"ID"`)), &sub); err != nil || sub.ID == "" {
		t.Fatalf("no id in %s", out)
	}
	if _, err := os.Stat(filepath.Join(root, "inbox", sub.ID+".json")); err != nil {
		t.Fatal("request not in the inbox")
	}
	if out, isErr = callTool(t, s, "SubmitJob", map[string]any{"job": "state"}); !isErr || !strings.Contains(out, "busy") || !strings.Contains(out, sub.ID) {
		t.Fatalf("a second submit must be busy and name %s: %v %s", sub.ID, isErr, out)
	}
	if out, isErr = callTool(t, s, "JobStatus", map[string]any{"id": sub.ID}); isErr || !strings.Contains(out, "queued") {
		t.Fatalf("JobStatus: %v %s", isErr, out)
	}
	if out, isErr = callTool(t, s, "CancelJob", map[string]any{"id": sub.ID}); isErr {
		t.Fatalf("CancelJob: %s", out)
	}
	if _, err := os.Stat(filepath.Join(root, "cancel", sub.ID)); err != nil {
		t.Fatal("cancel marker missing")
	}
}

func TestJobToolsRejectBadInput(t *testing.T) {
	srv, root := startWithJobs(t, &desktop.Fake{})
	s, err := session(t, srv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	bad := []struct {
		tool string
		args map[string]any
	}{
		{"SubmitJob", map[string]any{"job": "state", "args": map[string]any{"Mode": "x; calc.exe"}}},
		{"SubmitJob", map[string]any{"job": "state", "args": map[string]any{"Cmd": "calc.exe"}}},
		{"SubmitJob", map[string]any{"job": "calc"}},
		{"SubmitJob", map[string]any{"job": "state", "command": "calc.exe"}},
		{"SubmitJob", map[string]any{"job": "state", "args": "calc.exe"}},
		{"JobStatus", map[string]any{"id": `..\manifest`}},
		{"WaitJob", map[string]any{"id": "x", "timeout_s": 9999}},
		{"CancelJob", map[string]any{"id": "ghost"}},
	}
	for _, c := range bad {
		if out, isErr := callTool(t, s, c.tool, c.args); !isErr {
			t.Errorf("%s %v must fail, got %s", c.tool, c.args, out)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(root, "inbox", "*")); len(files) != 0 {
		t.Fatalf("rejected requests left files: %v", files)
	}
}

// linkOf returns the resource_link block of a result, or nil.
func linkOf(res *mcp.CallToolResult) *mcp.ResourceLink {
	for _, c := range res.Content {
		if l, ok := c.(*mcp.ResourceLink); ok {
			return l
		}
	}
	return nil
}

func writeJobFiles(t *testing.T, root, id, state, log string) {
	t.Helper()
	status := fmt.Sprintf(`{"id":%q,"job":"state","state":%q}`, id, state)
	for name, body := range map[string]string{id + ".status.json": status, id + ".log": log} {
		if err := os.WriteFile(filepath.Join(root, "out", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJobStatusLinksLog(t *testing.T) {
	srv, root := startWithJobs(t, &desktop.Fake{})
	s, err := session(t, srv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	writeJobFiles(t, root, "j1", "done", "hello")
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "JobStatus", Arguments: map[string]any{"id": "j1"}})
	if err != nil || res.IsError {
		t.Fatalf("JobStatus: %v %+v", err, res)
	}
	if tc, ok := res.Content[0].(*mcp.TextContent); !ok || !strings.Contains(tc.Text, `"log":"hello"`) {
		t.Fatalf("first block must stay the JSON text: %+v", res.Content[0])
	}
	l := linkOf(res)
	if len(res.Content) != 2 || l == nil || l.URI != "winbridge://jobs/j1/log" || l.MIMEType != "text/plain" {
		t.Fatalf("want text then a log link, got %+v", res.Content)
	}
	if _, isErr := callTool(t, s, "JobStatus", map[string]any{"id": "ghost"}); !isErr {
		t.Fatal("an error result must not carry a link")
	}
}

func TestWaitJobLinksLog(t *testing.T) {
	srv, root := startWithJobs(t, &desktop.Fake{})
	s, err := session(t, srv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, state := range []string{"done", "running"} {
		id := "w-" + state
		writeJobFiles(t, root, id, state, "x")
		res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "WaitJob", Arguments: map[string]any{"id": id, "timeout_s": 1}})
		if err != nil || res.IsError {
			t.Fatalf("WaitJob %s: %v %+v", state, err, res)
		}
		if l := linkOf(res); l == nil || l.URI != "winbridge://jobs/"+id+"/log" {
			t.Errorf("WaitJob %s: missing log link in %+v", state, res.Content)
		}
	}
}

func TestJobLogResource(t *testing.T) {
	srv, root := startWithJobs(t, &desktop.Fake{})
	s, err := session(t, srv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	read := func(uri string) (string, error) {
		res, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			return "", err
		}
		if res.Contents[0].MIMEType != "text/plain" {
			t.Errorf("%s: mime %q", uri, res.Contents[0].MIMEType)
		}
		return res.Contents[0].Text, nil
	}
	writeJobFiles(t, root, "j1", "done", "hello")
	if got, err := read("winbridge://jobs/j1/log"); err != nil || got != "hello" {
		t.Fatalf("read = %q, %v", got, err)
	}
	// a queued job has only its request in inbox: no log yet, no error
	if err := os.WriteFile(filepath.Join(root, "inbox", "q1.json"), []byte(`{"job":"state"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := read("winbridge://jobs/q1/log"); err != nil || got != "" {
		t.Fatalf("queued job: read = %q, %v; want empty text", got, err)
	}
	bad := []string{
		"winbridge://jobs/../x/log", "winbridge://jobs//log", "winbridge://jobs/a/b/log", `winbridge://jobs/a\b/log`,
		"winbridge://jobs/%2f/log", "winbridge://jobs/%5c/log", "winbridge://jobs/%2e%2e/log", "winbridge://jobs/a%00b/log",
		"winbridge://jobs/CON/log", "winbridge://jobs/NUL/log", "winbridge://jobs/AUX/log",
		"winbridge://jobs/" + strings.Repeat("a", 41) + "/log", "winbridge://jobs/ghost/log",
		"other://jobs/j1/log", "winbridge://jobs/j1/log/extra", "winbridge://jobs/j1",
	}
	for _, uri := range bad {
		if got, err := read(uri); err == nil {
			t.Errorf("%q must fail, got %q", uri, got)
		}
	}

	// odd total size over 256 KiB of 2-byte characters: the cut lands on a continuation byte
	writeJobFiles(t, root, "big", "done", "b"+strings.Repeat("\u00f3", 150<<10))
	got, err := read("winbridge://jobs/big/log")
	if err != nil || !strings.HasPrefix(got, "[truncated: showing last ") {
		t.Fatalf("want truncation header, got %.60q %v", got, err)
	}
	body := got[strings.Index(got, "\n")+1:]
	if !utf8.ValidString(body) || len(body) > 256<<10 {
		t.Errorf("tail must be valid UTF-8 and within the cap, len=%d", len(body))
	}
}

func TestJobLogTemplateOnlyWithJobs(t *testing.T) {
	list := func(srv *httptest.Server) int {
		s, err := session(t, srv, testKey)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		n := 0
		for _, err := range s.ResourceTemplates(context.Background(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			n++
		}
		return n
	}
	if n := list(start(t, &desktop.Fake{})); n != 0 {
		t.Errorf("no jobs: want 0 templates, got %d", n)
	}
	srv, _ := startWithJobs(t, &desktop.Fake{})
	if n := list(srv); n != 1 {
		t.Errorf("with jobs: want 1 template, got %d", n)
	}
}
