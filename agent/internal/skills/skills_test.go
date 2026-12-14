package skills_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/skills"
)

type customParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
	URI    string `json:"uri,omitempty"`
}

type rawResult struct {
	mcp.ResultBase
	data map[string]any
}

func (r *rawResult) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, &r.data)
}

func connectInMemory(t *testing.T) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test-srv", Version: "0.0.0"}, &mcp.ServerOptions{
		Capabilities: skills.Capabilities(),
	})
	if err := skills.Register(srv); err != nil {
		t.Fatalf("skills.Register: %v", err)
	}
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-cli", Version: "0.0.0"}, nil)
	for _, m := range []string{"skills/list", "skills/get"} {
		if err := mcp.AddSendingCustomMethod[*customParams, *rawResult](client, m); err != nil {
			t.Fatalf("AddSendingCustomMethod %s: %v", m, err)
		}
	}
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callCustom(t *testing.T, cs *mcp.ClientSession, method string, params *customParams) (map[string]any, error) {
	t.Helper()
	res, err := mcp.CallCustomMethod[*customParams, *rawResult](context.Background(), cs, method, params)
	if err != nil {
		return nil, err
	}
	return res.data, nil
}

func assertRPCErrorCode(t *testing.T, err error, want int64) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected JSON-RPC error %d, got nil", want)
	}
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) {
		t.Fatalf("expected *jsonrpc.Error, got %T: %v", err, err)
	}
	if rpcErr.Code != want {
		t.Fatalf("expected JSON-RPC code %d, got %d (%s)", want, rpcErr.Code, rpcErr.Message)
	}
}

func TestSkillsListGetAndRead(t *testing.T) {
	cs := connectInMemory(t)
	ctx := context.Background()

	// resources/list must include the skill URI with text/markdown.
	resList, err := cs.ListResources(ctx, &mcp.ListResourcesParams{})
	if err != nil {
		t.Fatalf("resources/list: %v", err)
	}
	var found *mcp.Resource
	for _, r := range resList.Resources {
		if r.URI == skills.SkillURI {
			found = r
			break
		}
	}
	if found == nil {
		t.Fatalf("resources/list missing %q", skills.SkillURI)
	}
	if found.MIMEType != "text/markdown" {
		t.Fatalf("resources/list mimeType = %q, want text/markdown", found.MIMEType)
	}

	// resources/read returns the embedded bytes.
	readRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: skills.SkillURI})
	if err != nil {
		t.Fatalf("resources/read: %v", err)
	}
	if len(readRes.Contents) != 1 {
		t.Fatalf("resources/read contents = %d, want 1", len(readRes.Contents))
	}
	body := []byte(readRes.Contents[0].Text)
	sum := sha256.Sum256(body)
	wantDigest := "sha256:" + hex.EncodeToString(sum[:])

	// skills/list returns 1 entry with digest and size matching resources/read.
	listRes, err := callCustom(t, cs, "skills/list", &customParams{})
	if err != nil {
		t.Fatalf("skills/list: %v", err)
	}
	if listRes["resultType"] != "complete" || listRes["cacheScope"] != "public" || listRes["ttlMs"] != float64(300000) {
		t.Fatalf("unexpected cache/result metadata: %v", listRes)
	}
	if _, hasCursor := listRes["nextCursor"]; hasCursor {
		t.Fatalf("skills/list must not include nextCursor, got %v", listRes["nextCursor"])
	}
	entries, ok := listRes["skills"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("skills/list skills = %v, want 1 entry", listRes["skills"])
	}
	entry := entries[0].(map[string]any)
	if entry["uri"] != skills.SkillURI {
		t.Fatalf("entry uri = %v, want %q", entry["uri"], skills.SkillURI)
	}

	fm, ok := entry["frontmatter"].(map[string]any)
	if !ok {
		t.Fatalf("frontmatter missing or wrong type: %T", entry["frontmatter"])
	}
	if fm["name"] != "winbridge" {
		t.Fatalf("frontmatter.name = %v, want winbridge", fm["name"])
	}
	if desc, _ := fm["description"].(string); desc == "" {
		t.Fatalf("frontmatter.description must be non-empty")
	}

	manifest, ok := entry["resources"].([]any)
	if !ok || len(manifest) != 1 {
		t.Fatalf("manifest resources = %v, want 1 item", entry["resources"])
	}
	item := manifest[0].(map[string]any)
	if item["uri"] != skills.SkillURI {
		t.Fatalf("manifest uri = %v, want %q", item["uri"], skills.SkillURI)
	}
	if item["digest"] != wantDigest {
		t.Fatalf("manifest digest = %v, want %q", item["digest"], wantDigest)
	}
	if item["size"] != float64(len(body)) {
		t.Fatalf("manifest size = %v, want %d", item["size"], len(body))
	}

	// skills/list with _meta in params succeeds identically.
	metaParams := &customParams{}
	metaParams.Meta = mcp.Meta{"progressToken": "tok-1"}
	metaRes, err := callCustom(t, cs, "skills/list", metaParams)
	if err != nil {
		t.Fatalf("skills/list with _meta: %v", err)
	}
	if !reflect.DeepEqual(metaRes, listRes) {
		t.Fatalf("skills/list with _meta differs from plain skills/list")
	}

	// skills/get returns the same entry.
	getRes, err := callCustom(t, cs, "skills/get", &customParams{URI: skills.SkillURI})
	if err != nil {
		t.Fatalf("skills/get: %v", err)
	}
	if getRes["resultType"] != "complete" || getRes["cacheScope"] != "public" || getRes["ttlMs"] != float64(300000) {
		t.Fatalf("skills/get metadata = %v", getRes)
	}
	if !reflect.DeepEqual(getRes["skill"], entry) {
		t.Fatalf("skills/get skill differs from skills/list entry:\ngot:  %#v\nwant: %#v", getRes["skill"], entry)
	}
}

func TestSkillsInvalidParams(t *testing.T) {
	cs := connectInMemory(t)
	ctx := context.Background()

	cases := []struct {
		name   string
		method string
		params *customParams
	}{
		{"skills/get empty uri", "skills/get", &customParams{URI: ""}},
		{"skills/get missing uri", "skills/get", &customParams{}},
		{"skills/get unknown uri", "skills/get", &customParams{URI: "skill://other/SKILL.md"}},
		{"skills/list with cursor", "skills/list", &customParams{Cursor: "page-2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := callCustom(t, cs, tc.method, tc.params)
			assertRPCErrorCode(t, err, jsonrpc.CodeInvalidParams)
		})
	}

	t.Run("resources/read unknown skill uri", func(t *testing.T) {
		_, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://unknown/SKILL.md"})
		assertRPCErrorCode(t, err, jsonrpc.CodeInvalidParams)
	})
}

func TestEmbeddedSkillInSyncWithSource(t *testing.T) {
	srcPath := filepath.Join("..", "..", "..", "skill", "claude", "winbridge", "SKILL.md")
	src, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read source SKILL.md: %v", err)
	}
	embedded, err := os.ReadFile(filepath.Join("winbridge", "SKILL.md"))
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}
	if !bytes.Equal(src, embedded) {
		t.Fatalf("agent/internal/skills/winbridge/SKILL.md differs from skill/claude/winbridge/SKILL.md")
	}
}
