package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/files"
)

func callReadFile(t *testing.T, store *files.Store, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	registerFiles(srv, &Env{Files: store})

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "ReadFile", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	return res, text
}

func TestReadFileTailBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.log")
	if err := os.WriteFile(path, []byte("0123456789abcdefghij"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := files.New(files.Config{ReadRoots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}

	res, raw := callReadFile(t, store, map[string]any{"path": path, "tail_bytes": 10})
	if res.IsError {
		t.Fatalf("tail_bytes=10 failed: %s", raw)
	}
	var c files.Content
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("decode content: %v (%s)", err, raw)
	}
	if c.Data != "abcdefghij" {
		t.Fatalf("got %q, want %q", c.Data, "abcdefghij")
	}

	res, raw = callReadFile(t, store, map[string]any{"path": path, "tail_bytes": 100})
	if res.IsError {
		t.Fatalf("tail_bytes=100 failed: %s", raw)
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("decode content: %v", err)
	}
	if c.Data != "0123456789abcdefghij" {
		t.Fatalf("got %q, want whole file", c.Data)
	}

	res, raw = callReadFile(t, store, map[string]any{"path": path, "offset": 5, "tail_bytes": 10})
	if !res.IsError || !strings.Contains(raw, "cannot be used together") {
		t.Fatalf("offset+tail_bytes must fail validation, got isErr=%v text=%q", res.IsError, raw)
	}

	res, raw = callReadFile(t, store, map[string]any{"path": path, "tail_bytes": 0})
	if !res.IsError || !strings.Contains(raw, "positive") {
		t.Fatalf("tail_bytes=0 must fail validation, got isErr=%v text=%q", res.IsError, raw)
	}
}

func TestReadFileTailBytesUTF8AndLimit(t *testing.T) {
	dir := t.TempDir()
	utf8Path := filepath.Join(dir, "utf8.txt")
	if err := os.WriteFile(utf8Path, []byte("aéb"), 0o600); err != nil {
		t.Fatal(err)
	}
	largePath := filepath.Join(dir, "large.txt")
	large := strings.Repeat("x", (256<<10)+10) + "TAIL"
	if err := os.WriteFile(largePath, []byte(large), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := files.New(files.Config{ReadRoots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}

	res, raw := callReadFile(t, store, map[string]any{"path": utf8Path, "tail_bytes": 2})
	if res.IsError {
		t.Fatalf("tail_bytes=2 failed: %s", raw)
	}
	var c files.Content
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("decode content: %v", err)
	}
	if c.Data != "b" {
		t.Fatalf("got %q, want %q (must skip partial utf8)", c.Data, "b")
	}

	res, raw = callReadFile(t, store, map[string]any{"path": largePath, "tail_bytes": 300 << 10})
	if res.IsError {
		t.Fatalf("tail_bytes=300KiB failed: %s", raw)
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("decode content: %v", err)
	}
	if !strings.HasSuffix(c.Data, "TAIL") {
		t.Fatalf("tail_bytes > 256KiB did not return the end of the file (len=%d)", len(c.Data))
	}
}
