// Package skills serves the embedded WinBridge skill over the MCP Skills extension (io.modelcontextprotocol/skills).
package skills

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	ExtensionName = "io.modelcontextprotocol/skills"
	SkillURI      = "skill://winbridge/SKILL.md"

	defaultTTLMs      = 300000
	defaultCacheScope = "public"
)

//go:embed winbridge/SKILL.md
var skillMD []byte

type resourceManifest struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

type skillEntry struct {
	URI         string             `json:"uri"`
	Frontmatter map[string]string  `json:"frontmatter"`
	Resources   []resourceManifest `json:"resources"`
}

type listParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type listResult struct {
	mcp.ResultBase
	ResultType string       `json:"resultType"`
	Skills     []skillEntry `json:"skills"`
	TTLMs      int          `json:"ttlMs"`
	CacheScope string       `json:"cacheScope"`
}

type getParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

type getResult struct {
	mcp.ResultBase
	ResultType string     `json:"resultType"`
	Skill      skillEntry `json:"skill"`
	TTLMs      int        `json:"ttlMs"`
	CacheScope string     `json:"cacheScope"`
}

// Capabilities returns server capabilities advertising logging and the Skills extension.
// Setting ServerOptions.Capabilities disables the SDK's default logging capability, so logging is declared explicitly.
func Capabilities() *mcp.ServerCapabilities {
	caps := &mcp.ServerCapabilities{
		Logging: &mcp.LoggingCapabilities{},
	}
	caps.AddExtension(ExtensionName, nil)
	return caps
}

// Register wires the embedded skill resource and the skills/list and skills/get custom methods on s.
func Register(s *mcp.Server) error {
	entry, err := buildEntry(skillMD)
	if err != nil {
		return err
	}

	s.AddResource(&mcp.Resource{
		URI:      SkillURI,
		Name:     "SKILL.md",
		MIMEType: "text/markdown",
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      SkillURI,
				MIMEType: "text/markdown",
				Text:     string(skillMD),
			}},
		}, nil
	})

	// The Skills spec requires -32602 (Invalid params) for unknown skill URIs instead of the SDK's -32002.
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "resources/read" {
				if rr, ok := req.(*mcp.ReadResourceRequest); ok && strings.HasPrefix(rr.Params.URI, "skill://") && rr.Params.URI != SkillURI {
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown skill resource: " + rr.Params.URI}
				}
			}
			return next(ctx, method, req)
		}
	})

	if err := mcp.AddReceivingCustomMethod(s, "skills/list", func(_ context.Context, _ *mcp.ServerSession, params *listParams) (*listResult, error) {
		if params != nil && params.Cursor != "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "invalid cursor"}
		}
		return &listResult{
			ResultType: "complete",
			Skills:     []skillEntry{entry},
			TTLMs:      defaultTTLMs,
			CacheScope: defaultCacheScope,
		}, nil
	}); err != nil {
		return err
	}

	return mcp.AddReceivingCustomMethod(s, "skills/get", func(_ context.Context, _ *mcp.ServerSession, params *getParams) (*getResult, error) {
		if params == nil || params.URI != SkillURI {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown skill URI"}
		}
		return &getResult{
			ResultType: "complete",
			Skill:      entry,
			TTLMs:      defaultTTLMs,
			CacheScope: defaultCacheScope,
		}, nil
	})
}

func buildEntry(raw []byte) (skillEntry, error) {
	fm, err := parseFrontmatter(string(raw))
	if err != nil {
		return skillEntry{}, err
	}
	sum := sha256.Sum256(raw)
	return skillEntry{
		URI:         SkillURI,
		Frontmatter: fm,
		Resources: []resourceManifest{{
			URI:    SkillURI,
			Digest: "sha256:" + hex.EncodeToString(sum[:]),
			Size:   len(raw),
		}},
	}, nil
}

func parseFrontmatter(content string) (map[string]string, error) {
	text := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return nil, errors.New("missing YAML frontmatter opening delimiter")
	}
	fm := make(map[string]string)
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "---" {
			return fm, nil
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return nil, errors.New("malformed frontmatter line: " + line)
		}
		fm[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return nil, errors.New("missing YAML frontmatter closing delimiter")
}
