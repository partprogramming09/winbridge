package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	protocolVersion2026   = "2026-07-28"
	protocolVersionLegacy = "2025-03-26"
	rpcMethodNotFound     = -32601
	rpcInvalidParams      = -32602
)

// httpStatusError preserves the HTTP status code so dialMCP can fall back on 400/404/405 without masking 401/403.
type httpStatusError struct {
	method string
	status int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("%s answered %d: %s", e.method, e.status, explainHTTPStatus(e.status))
}

// mcpClient is a minimal MCP client over streamable HTTP: tries 2026-07-28 server/discover first,
// falling back to 2025-03-26 initialize only when the server answers -32601 (method not found).
type mcpClient struct {
	http      *http.Client
	url       string
	key       string
	session   string
	stateless bool
	nextID    int
}

// rpcError preserves the JSON-RPC error code so callers can distinguish -32601 from other failures.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// rpcResponse is the part of a JSON-RPC answer the client reads.
type rpcResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func (c *mcpClient) meta2026() map[string]any {
	return map[string]any{
		"io.modelcontextprotocol/protocolVersion":    protocolVersion2026,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "winbridge-cli", "version": version},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
}

func supportsVersion2026(raw json.RawMessage) bool {
	var res struct {
		SupportedVersions []string `json:"supportedVersions"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return false
	}
	for _, v := range res.SupportedVersions {
		if v == protocolVersion2026 {
			return true
		}
	}
	return false
}

func shouldFallbackToInitialize(err error) bool {
	var re *rpcError
	if errors.As(err, &re) {
		return re.Code == rpcMethodNotFound || re.Code == rpcInvalidParams
	}
	var he *httpStatusError
	if errors.As(err, &he) {
		return he.status == http.StatusBadRequest || he.status == http.StatusNotFound || he.status == http.StatusMethodNotAllowed
	}
	return false
}

// dialMCP connects to the host's /mcp endpoint using the key.
func dialMCP(client *http.Client, h Host, key string) (*mcpClient, error) {
	c := &mcpClient{http: client, url: baseURL(h) + "/mcp", key: key, stateless: true}
	discCtx, discCancel := context.WithTimeout(context.Background(), 15*time.Second)
	raw, err := c.rpc(discCtx, "server/discover", map[string]any{}, true)
	discCancel()
	if err == nil && supportsVersion2026(raw) {
		return c, nil
	}
	if err != nil && !shouldFallbackToInitialize(err) {
		return nil, err
	}
	// Older agents do not support 2026-07-28 server/discover; fall back to 2025-03-26 initialize with its own timeout.
	c.stateless = false
	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer initCancel()
	_, err = c.rpc(initCtx, "initialize", map[string]any{
		"protocolVersion": protocolVersionLegacy, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "winbridge-cli", "version": version},
	}, true)
	if err != nil {
		return nil, err
	}
	if _, err := c.rpc(initCtx, "notifications/initialized", map[string]any{}, false); err != nil {
		return nil, err
	}
	return c, nil
}

// rpc sends one JSON-RPC message; with wantReply it returns the matching result.
func (c *mcpClient) rpc(ctx context.Context, method string, params any, wantReply bool) (json.RawMessage, error) {
	mcpName := ""
	if c.stateless {
		m := map[string]any{}
		if pm, ok := params.(map[string]any); ok {
			for k, v := range pm {
				m[k] = v
			}
			// MCP 2026-07-28 routes these methods by the Mcp-Name header; servers reject them without it.
			switch method {
			case "tools/call", "prompts/get":
				mcpName, _ = pm["name"].(string)
			case "resources/read":
				mcpName, _ = pm["uri"].(string)
			}
		}
		if _, hasMeta := m["_meta"]; !hasMeta {
			m["_meta"] = c.meta2026()
		}
		params = m
	}
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	id := 0
	if wantReply {
		c.nextID++
		id = c.nextID
		msg["id"] = id
	}
	body, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.stateless {
		req.Header.Set("MCP-Protocol-Version", protocolVersion2026)
		req.Header.Set("Mcp-Method", method)
		if mcpName != "" {
			req.Header.Set("Mcp-Name", mcpName)
		}
	} else if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if !c.stateless {
		if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
			c.session = s
		}
	}
	if resp.StatusCode >= 300 {
		// Some servers return HTTP 400 with a JSON-RPC error body (e.g. -32601 for unknown method).
		if resp.StatusCode == http.StatusBadRequest && wantReply {
			if _, rpcErr := readReply(resp, id); rpcErr != nil {
				var re *rpcError
				if errors.As(rpcErr, &re) {
					return nil, re
				}
			}
		}
		return nil, &httpStatusError{method: method, status: resp.StatusCode}
	}
	if !wantReply {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil
	}
	return readReply(resp, id)
}

// readReply returns the result of the JSON-RPC answer with the given id, from a JSON body or an event stream.
func readReply(resp *http.Response, id int) (json.RawMessage, error) {
	want := fmt.Sprint(id)
	pick := func(raw []byte) (json.RawMessage, bool, error) {
		var r rpcResponse
		if err := json.Unmarshal(raw, &r); err != nil || string(r.ID) != want {
			return nil, false, nil
		}
		if r.Error != nil {
			return nil, true, r.Error
		}
		return r.Result, true, nil
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, err
		}
		res, ok, err := pick(raw)
		if !ok && err == nil {
			err = errors.New("the answer did not carry the expected id")
		}
		return res, err
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		if res, ok, err := pick([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:")))); ok {
			return res, err
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("the event stream ended without an answer")
}

// callTool runs one tool and returns its text and whether the tool reported an error.
func (c *mcpClient) callTool(timeout time.Duration, name string, args map[string]any) (string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, true)
	if err != nil {
		return "", false, err
	}
	var res struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", false, err
	}
	var b strings.Builder
	for _, part := range res.Content {
		if part.Type == "text" {
			b.WriteString(part.Text)
		}
	}
	return b.String(), res.IsError, nil
}
