package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func hostFromServer(t *testing.T, srv *httptest.Server) Host {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return Host{Address: u.Hostname(), Port: port}
}

func TestDialMCPUsesDiscoverAndStatelessToolCall(t *testing.T) {
	var methods []string
	var sawSession bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mcp-Session-Id") != "" {
			sawSession = true
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		methods = append(methods, req.Method)
		if r.Header.Get("MCP-Protocol-Version") != protocolVersion2026 {
			t.Errorf("%s missing MCP-Protocol-Version %s, got %q", req.Method, protocolVersion2026, r.Header.Get("MCP-Protocol-Version"))
		}
		if r.Header.Get("Mcp-Method") != req.Method {
			t.Errorf("Mcp-Method = %q, want %q", r.Header.Get("Mcp-Method"), req.Method)
		}
		if req.Params["_meta"] == nil {
			t.Errorf("%s missing _meta", req.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "server/discover":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"supportedVersions":["2026-07-28"]}}`, req.ID)
		case "tools/call":
			if r.Header.Get("Mcp-Name") != "GetSystemInfo" {
				t.Errorf("Mcp-Name = %q, want GetSystemInfo", r.Header.Get("Mcp-Name"))
			}
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"sys ok"}]}}`, req.ID)
		default:
			t.Errorf("unexpected method %s", req.Method)
		}
	}))
	defer srv.Close()

	c, err := dialMCP(srv.Client(), hostFromServer(t, srv), "test-key")
	if err != nil {
		t.Fatalf("dialMCP: %v", err)
	}
	out, isErr, err := c.callTool(5*time.Second, "GetSystemInfo", nil)
	if err != nil || isErr || out != "sys ok" {
		t.Fatalf("callTool: out=%q isErr=%v err=%v", out, isErr, err)
	}
	if sawSession {
		t.Fatal("stateless client must not send Mcp-Session-Id")
	}
	if strings.Join(methods, ",") != "server/discover,tools/call" {
		t.Fatalf("methods = %v, want [server/discover tools/call]", methods)
	}
}

func TestDialMCPFallsBackToInitializeOnMethodNotFound(t *testing.T) {
	var methods []string
	var callSession string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		methods = append(methods, req.Method)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "server/discover":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}`, req.ID)
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "legacy-sess-1")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-03-26"}}`, req.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			callSession = r.Header.Get("Mcp-Session-Id")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"legacy ok"}]}}`, req.ID)
		}
	}))
	defer srv.Close()

	c, err := dialMCP(srv.Client(), hostFromServer(t, srv), "test-key")
	if err != nil {
		t.Fatalf("dialMCP: %v", err)
	}
	out, isErr, err := c.callTool(5*time.Second, "Wait", map[string]any{"seconds": 0})
	if err != nil || isErr || out != "legacy ok" {
		t.Fatalf("callTool: out=%q isErr=%v err=%v", out, isErr, err)
	}
	if callSession != "legacy-sess-1" {
		t.Fatalf("legacy session = %q, want legacy-sess-1", callSession)
	}
	if strings.Join(methods, ",") != "server/discover,initialize,notifications/initialized,tools/call" {
		t.Fatalf("methods = %v", methods)
	}
}

func TestDialMCPDoesNotFallbackOnAuthOrNetworkError(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(status)
		}))
		_, err := dialMCP(srv.Client(), hostFromServer(t, srv), "bad-key")
		srv.Close()
		if err == nil {
			t.Fatalf("status %d must fail", status)
		}
		if calls != 1 {
			t.Fatalf("status %d must not fall back to initialize, got %d calls", status, calls)
		}
		if !strings.Contains(err.Error(), fmt.Sprint(status)) {
			t.Fatalf("error %q must mention %d", err.Error(), status)
		}
	}

	// Network error: closed server.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	h := hostFromServer(t, srv)
	srv.Close()
	if _, err := dialMCP(srv.Client(), h, "test-key"); err == nil {
		t.Fatal("network error must fail")
	}
}

func TestCallToolIgnoresProgressNotificationsInSSEStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "server/discover" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"supportedVersions":["2026-07-28"]}}`, req.ID)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":\"p1\",\"progress\":1,\"total\":2}}\n\n")
		_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":\"p1\",\"progress\":2,\"total\":2}}\n\n")
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"done after progress\"}]}}\n\n", req.ID)
	}))
	defer srv.Close()

	c, err := dialMCP(srv.Client(), hostFromServer(t, srv), "test-key")
	if err != nil {
		t.Fatalf("dialMCP: %v", err)
	}
	out, isErr, err := c.callTool(5*time.Second, "CallServerTool", map[string]any{"server": "box", "tool": "work"})
	if err != nil || isErr || out != "done after progress" {
		t.Fatalf("callTool: out=%q isErr=%v err=%v", out, isErr, err)
	}
}

func TestDialMCPFallsBackOnHTTP400PlainTextAndUnsupportedVersion(t *testing.T) {
	cases := []struct {
		name     string
		discover func(w http.ResponseWriter, id json.RawMessage)
	}{
		{
			name: "400 text/plain",
			discover: func(w http.ResponseWriter, _ json.RawMessage) {
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, "bad request")
			},
		},
		{
			name: "discover without 2026-07-28",
			discover: func(w http.ResponseWriter, id json.RawMessage) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"supportedVersions":["2025-03-26"]}}`, id)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				methods = append(methods, req.Method)
				switch req.Method {
				case "server/discover":
					tc.discover(w, req.ID)
				case "initialize":
					w.Header().Set("Mcp-Session-Id", "legacy-sess")
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-03-26"}}`, req.ID)
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
				case "tools/call":
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}]}}`, req.ID)
				}
			}))
			defer srv.Close()

			c, err := dialMCP(srv.Client(), hostFromServer(t, srv), "test-key")
			if err != nil {
				t.Fatalf("dialMCP: %v", err)
			}
			out, isErr, err := c.callTool(5*time.Second, "Wait", nil)
			if err != nil || isErr || out != "ok" {
				t.Fatalf("callTool: out=%q isErr=%v err=%v", out, isErr, err)
			}
			if strings.Join(methods, ",") != "server/discover,initialize,notifications/initialized,tools/call" {
				t.Fatalf("methods = %v", methods)
			}
		})
	}
}

func TestCallToolKeepsTextWhenResultAlsoHasResourceLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "server/discover" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"supportedVersions":["2026-07-28"]}}`, req.ID)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"{\"state\":\"done\"}"},{"type":"resource_link","uri":"winbridge://jobs/j1/log","name":"job-j1-log","mimeType":"text/plain"}]}}`, req.ID)
	}))
	defer srv.Close()

	c, err := dialMCP(srv.Client(), hostFromServer(t, srv), "test-key")
	if err != nil {
		t.Fatalf("dialMCP: %v", err)
	}
	out, isErr, err := c.callTool(5*time.Second, "JobStatus", map[string]any{"id": "j1"})
	if err != nil || isErr || out != `{"state":"done"}` {
		t.Fatalf("callTool: out=%q isErr=%v err=%v", out, isErr, err)
	}
}

func TestStatelessRPCSendsMcpNameForNamedMethods(t *testing.T) {
	cases := []struct {
		method string
		params map[string]any
		want   string
	}{
		{"tools/call", map[string]any{"name": "GetSystemInfo"}, "GetSystemInfo"},
		{"prompts/get", map[string]any{"name": "ui-check"}, "ui-check"},
		{"resources/read", map[string]any{"uri": "winbridge://jobs/j1/log"}, "winbridge://jobs/j1/log"},
		{"tools/list", map[string]any{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID json.RawMessage `json:"id"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				got = r.Header.Get("Mcp-Name")
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, req.ID)
			}))
			defer srv.Close()
			c := &mcpClient{http: srv.Client(), url: srv.URL, key: "test-key", stateless: true}
			if _, err := c.rpc(t.Context(), tc.method, tc.params, true); err != nil {
				t.Fatalf("rpc: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Mcp-Name = %q, want %q", got, tc.want)
			}
		})
	}
}
