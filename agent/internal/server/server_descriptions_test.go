package server_test

import (
	"context"
	"net"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/files"
	"github.com/partprogramming09/winbridge/agent/internal/procs"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/server"
)

// Agents pick tools and fill arguments from tools/list alone, so every tool and every parameter must say what it is,
// and the hints must match what the tool does to the desktop.
func TestEveryToolAndParameterIsDescribedAndHinted(t *testing.T) {
	store, err := files.New(files.Config{ReadRoots: []string{t.TempDir()}, WriteRoots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
	srv := httptest.NewServer(server.New(server.Options{
		Version: "0.0.0-test", Upstream: "native-go", Key: testKey, Allowlist: []*net.IPNet{loopback},
		Desktop: &desktop.Fake{}, Tools: profile.Tools, Strict: true,
		Diag:    func(int) map[string]any { return map[string]any{"version": "0.0.0-test"} },
		Jobs:    stubJobs{},
		Files:   store,
		Procs:   func() ([]procs.Process, error) { return nil, nil },
		Gateway: &fakeGateway{},
		Tasks:   fakeRunner{},
	}))
	t.Cleanup(srv.Close)
	cs, err := session(t, srv, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	for _, tool := range list.Tools {
		byName[tool.Name] = tool
		if len(tool.Description) < 80 {
			t.Errorf("%s: description too short to say what it does and when to use it: %q", tool.Name, tool.Description)
		}
		if tool.Annotations == nil || tool.Annotations.Title == "" || tool.Annotations.DestructiveHint == nil || tool.Annotations.OpenWorldHint == nil {
			t.Errorf("%s: annotations must set title, destructiveHint and openWorldHint", tool.Name)
		}
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		for name, raw := range props {
			prop, _ := raw.(map[string]any)
			if desc, _ := prop["description"].(string); desc == "" {
				t.Errorf("%s.%s has no description", tool.Name, name)
			}
		}
	}
	if len(byName) != 23 {
		t.Errorf("expected 23 tools with every group on, got %d", len(byName))
	}

	// Every tool is in this table, so a new tool cannot ship without someone deciding its hints.
	hints := map[string]struct{ readOnly, idempotent, destructive bool }{
		"Snapshot":       {true, true, false},
		"Click":          {false, false, true},
		"Type":           {false, false, true},
		"Move":           {false, false, true},
		"Scroll":         {false, false, false},
		"Shortcut":       {false, false, true},
		"FocusWindow":    {false, true, false},
		"Wait":           {true, true, false},
		"GetSystemInfo":  {true, true, false},
		"Diagnose":       {true, true, false},
		"Processes":      {true, true, false},
		"ListFiles":      {true, true, false},
		"ReadFile":       {true, true, false},
		"WriteFile":      {false, false, true},
		"RunTask":        {false, false, true},
		"ListJobs":       {true, true, false},
		"SubmitJob":      {false, false, true},
		"JobStatus":      {true, true, false},
		"WaitJob":        {true, true, false},
		"CancelJob":      {false, true, true},
		"ListServers":    {true, true, false},
		"ServerTools":    {true, true, false},
		"CallServerTool": {false, false, true},
	}
	for name := range byName {
		if _, ok := hints[name]; !ok {
			t.Errorf("%s: listed but has no expected hints in this test", name)
		}
	}
	for name, want := range hints {
		tool, ok := byName[name]
		if !ok {
			t.Errorf("%s: expected in tools/list, missing", name)
			continue
		}
		a := tool.Annotations
		if a == nil || a.DestructiveHint == nil {
			continue // already reported above
		}
		if a.ReadOnlyHint != want.readOnly || a.IdempotentHint != want.idempotent || *a.DestructiveHint != want.destructive {
			t.Errorf("%s: readOnly=%v idempotent=%v destructive=%v, want %+v", name, a.ReadOnlyHint, a.IdempotentHint, *a.DestructiveHint, want)
		}
	}
}
