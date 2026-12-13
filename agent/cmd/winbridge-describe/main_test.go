package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/server"
)

type bearerTransport struct {
	base http.RoundTripper
	key  string
}

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.key)
	return t.base.RoundTrip(clone)
}

// The describe image only has the nine tools, so neither its instructions nor its tool descriptions may name an
// optional tool that a client could not call.
func TestDescribeNamesNoOptionalTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	srv := newDescribeServer()
	go func() { _ = srv.Run(ctx, serverTransport) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect describe server: %v", err)
	}
	defer session.Close()

	optional := []string{"Diagnose", "WaitJob", "Processes", "Gateway", "remote-build", "log-debug"}
	inst := session.InitializeResult().Instructions
	for _, word := range optional {
		if strings.Contains(inst, word) {
			t.Errorf("instructions must not name optional feature %q:\n%s", word, inst)
		}
	}

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("describe tools/list: %v", err)
	}
	for _, tl := range tools.Tools {
		for _, word := range []string{"Diagnose", "Processes", "WaitJob"} {
			if strings.Contains(tl.Description, word) {
				t.Errorf("%s description must not name %q: %q", tl.Name, word, tl.Description)
			}
		}
	}
}

func TestDescribeServerMatchesAgentAndRefusesAllToolCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Reference server using server.New with the same profile.
	_, loopNet, _ := net.ParseCIDR("127.0.0.1/32")
	refTS := httptest.NewServer(server.New(server.Options{
		Version:   "test",
		Key:       "test-key",
		Allowlist: []*net.IPNet{loopNet},
		Desktop:   describeDesktop{},
		Tools:     profile.Tools,
	}))
	defer refTS.Close()

	httpClient := refTS.Client()
	httpClient.Transport = bearerTransport{base: httpClient.Transport, key: "test-key"}
	refClient := mcp.NewClient(&mcp.Implementation{Name: "ref-client", Version: "test"}, nil)
	refSession, err := refClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   refTS.URL + "/mcp",
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("connect reference server: %v", err)
	}
	defer refSession.Close()

	refTools, err := refSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("reference tools/list: %v", err)
	}

	// Describe server over in-memory transport.
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	srv := newDescribeServer()
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(ctx, serverTransport)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect describe server: %v", err)
	}

	gotTools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("describe tools/list: %v", err)
	}
	if len(gotTools.Tools) != 9 {
		t.Fatalf("expected 9 tools, got %d", len(gotTools.Tools))
	}
	if len(gotTools.Tools) != len(refTools.Tools) {
		t.Fatalf("tool count mismatch: describe=%d ref=%d", len(gotTools.Tools), len(refTools.Tools))
	}

	refByName := make(map[string]*mcp.Tool, len(refTools.Tools))
	for _, tl := range refTools.Tools {
		refByName[tl.Name] = tl
	}
	for _, tl := range gotTools.Tools {
		ref, ok := refByName[tl.Name]
		if !ok {
			t.Fatalf("unexpected tool %q", tl.Name)
		}
		if tl.Description != ref.Description {
			t.Errorf("tool %q description mismatch:\n got: %q\nwant: %q", tl.Name, tl.Description, ref.Description)
		}
		if !reflect.DeepEqual(tl.Annotations, ref.Annotations) {
			t.Errorf("tool %q annotations mismatch: got %+v, want %+v", tl.Name, tl.Annotations, ref.Annotations)
		}
	}

	prompts, err := session.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("prompts/list: %v", err)
	}
	if len(prompts.Prompts) != 1 || prompts.Prompts[0].Name != "ui-check" {
		t.Fatalf("expected only ui-check prompt, got %+v", prompts.Prompts)
	}

	resources, err := session.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("resources/list: %v", err)
	}
	if len(resources.Resources) != 0 {
		t.Fatalf("expected empty resources/list, got %+v", resources.Resources)
	}

	// Minimal valid arguments for each of the 9 tools.
	toolArgs := map[string]map[string]any{
		"Snapshot":      {},
		"Click":         {"x": 10, "y": 10},
		"Type":          {"text": "hi"},
		"Move":          {"x": 10, "y": 10},
		"Scroll":        {"amount": 1},
		"Shortcut":      {"keys": "ctrl+c"},
		"FocusWindow":   {"title": "Notepad"},
		"Wait":          {"seconds": 0},
		"GetSystemInfo": {},
	}
	for _, tl := range gotTools.Tools {
		args, ok := toolArgs[tl.Name]
		if !ok {
			t.Fatalf("missing test args for tool %q", tl.Name)
		}
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      tl.Name,
			Arguments: args,
		})
		if err != nil {
			t.Fatalf("CallTool(%s) returned transport error: %v", tl.Name, err)
		}
		if tl.Name == "Wait" {
			// Wait does not call desktop.Desktop, so it succeeds without touching the host.
			continue
		}
		if !res.IsError {
			t.Errorf("CallTool(%s) expected IsError=true, got false", tl.Name)
		}
		var text string
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text += tc.Text
			}
		}
		if !strings.Contains(text, describeOnlyMessage) {
			t.Errorf("CallTool(%s) expected error containing %q, got %q", tl.Name, describeOnlyMessage, text)
		}
	}

	// Closing the client session must terminate the server run.
	if err := session.Close(); err != nil {
		t.Fatalf("close client session: %v", err)
	}
	select {
	case err := <-srvDone:
		if err != nil {
			t.Fatalf("server.Run returned error after client close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server.Run did not exit after client closed")
	}
}
