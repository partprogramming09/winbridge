package server_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"

	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/server"
	"github.com/partprogramming09/winbridge/agent/internal/skills"
)

func startWithSkills(t *testing.T, enabled bool) *httptest.Server {
	t.Helper()
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
	srv := httptest.NewServer(server.New(server.Options{
		Version: "0.0.0-test", Upstream: "native-go", Key: testKey, Allowlist: []*net.IPNet{loopback},
		Desktop: &desktop.Fake{}, Tools: profile.Tools, Strict: true, Skills: enabled,
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSkillsCapabilitiesOnInitializeAndDiscover(t *testing.T) {
	srv := startWithSkills(t, true)

	cases := []struct {
		name    string
		payload map[string]any
		headers map[string]string
	}{
		{
			name: "initialize",
			payload: map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "initialize",
				"params": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{},
					"clientInfo":      map[string]any{"name": "test-cli", "version": "1.0.0"},
				},
			},
		},
		{
			name: "server/discover",
			payload: map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"method":  "server/discover",
				"params":  map[string]any{"_meta": meta2026(nil)},
			},
			headers: map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "server/discover"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := postMCP(t, srv.URL, tc.payload, tc.headers)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s status %d", tc.name, resp.StatusCode)
			}
			msg := readRPCBody(t, resp)
			if msg["error"] != nil {
				t.Fatalf("%s error: %v", tc.name, msg["error"])
			}
			res := msg["result"].(map[string]any)
			caps := res["capabilities"].(map[string]any)

			for _, key := range []string{"tools", "prompts", "resources", "logging"} {
				if caps[key] == nil {
					t.Errorf("%s capabilities missing %q: %v", tc.name, key, caps)
				}
			}
			exts, ok := caps["extensions"].(map[string]any)
			if !ok {
				t.Fatalf("%s capabilities missing extensions: %v", tc.name, caps)
			}
			extVal, present := exts[skills.ExtensionName]
			if !present {
				t.Fatalf("%s extensions missing %q: %v", tc.name, skills.ExtensionName, exts)
			}
			if extMap, ok := extVal.(map[string]any); !ok || len(extMap) != 0 {
				t.Fatalf("%s extension value = %#v, want empty object", tc.name, extVal)
			}
		})
	}
}

func TestSkillsDisabledOmitsExtensionAndMethod(t *testing.T) {
	srv := startWithSkills(t, false)

	resp := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "server/discover",
		"params":  map[string]any{"_meta": meta2026(nil)},
	}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "server/discover"})
	msg := readRPCBody(t, resp)
	caps := msg["result"].(map[string]any)["capabilities"].(map[string]any)
	if exts, ok := caps["extensions"].(map[string]any); ok {
		if _, present := exts[skills.ExtensionName]; present {
			t.Fatalf("skills extension must not be advertised when Options.Skills is false")
		}
	}

	resp2 := postMCP(t, srv.URL, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "skills/list",
		"params":  map[string]any{"_meta": meta2026(nil)},
	}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "skills/list"})
	msg2 := readRPCBody(t, resp2)
	errObj, ok := msg2["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error for skills/list when disabled, got %v", msg2)
	}
	if errObj["code"] != float64(-32601) {
		t.Fatalf("expected method not found (-32601), got %v", errObj)
	}
}

func TestSkillsDoesNotChangeToolsList(t *testing.T) {
	listTools := func(enabled bool) []string {
		srv := startWithSkills(t, enabled)
		resp := postMCP(t, srv.URL, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/list",
			"params":  map[string]any{"_meta": meta2026(nil)},
		}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/list"})
		msg := readRPCBody(t, resp)
		if msg["error"] != nil {
			t.Fatalf("tools/list error: %v", msg["error"])
		}
		rawTools := msg["result"].(map[string]any)["tools"].([]any)
		names := make([]string, 0, len(rawTools))
		for _, item := range rawTools {
			names = append(names, item.(map[string]any)["name"].(string))
		}
		sort.Strings(names)
		return names
	}

	without := listTools(false)
	with := listTools(true)
	if !reflect.DeepEqual(without, with) {
		t.Fatalf("tools/list changed with Skills enabled:\nwithout: %v\nwith:    %v", without, with)
	}
}
