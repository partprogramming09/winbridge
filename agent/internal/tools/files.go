package tools

import (
	"context"
	"encoding/base64"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/files"
)

// FilesRunner lists, reads and writes files inside the folders the owner allowed; a nil runner means the file tools do
// not exist. Writing is refused unless the path is in a write folder.
type FilesRunner interface {
	List(path string) ([]files.Entry, bool, error)
	Read(path, encoding string, offset int64) (files.Content, error)
	Write(path, data, encoding string, overwrite bool) (int64, error)
}

// FileToolNames are the tools registered when the owner configures [files].
var FileToolNames = []string{"ListFiles", "ReadFile", "WriteFile"}

// registerFiles adds the file tools. They never touch the desktop, so a locked session does not stop them.
func registerFiles(s *mcp.Server, e *Env) {
	no := false
	add := func(name, title, desc string, schema map[string]any, readOnly bool, run func(a Args) (any, error)) {
		s.AddTool(&mcp.Tool{
			Name: name, Description: desc, InputSchema: schema,
			Annotations: &mcp.ToolAnnotations{Title: title, ReadOnlyHint: readOnly, OpenWorldHint: &no, DestructiveHint: boolPtr(!readOnly)},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			a, err := parseArgs(req.Params.Arguments)
			if err == nil {
				var out any
				if out, err = run(a); err == nil {
					if msg, ok := out.(string); ok { // a plain sentence, not JSON: Windows paths would show doubled backslashes
						return text(msg, false), nil
					}
					return text(string(compactJSON(out)), false), nil
				}
			}
			return text(name+" error: "+err.Error(), true), nil
		})
	}
	pathProp := map[string]any{"type": "string", "description": "Absolute path inside a folder the owner allowed."}
	add("ListFiles", "List files",
		"List a folder (name, kind, size, modified time; at most 500 entries, sorted by name). Only folders the owner allowed in [files] are reachable; any other path is refused.",
		object([]string{"path"}, map[string]any{"path": pathProp}),
		true, func(a Args) (any, error) {
			if err := only(a, "path"); err != nil {
				return nil, err
			}
			path, err := a.RequireString("path")
			if err != nil {
				return nil, err
			}
			entries, truncated, err := e.Files.List(path)
			if err != nil {
				return nil, err
			}
			return map[string]any{"entries": entries, "truncated": truncated}, nil
		})
	add("ReadFile", "Read file",
		"Read a file as UTF-8 text, or as base64 with encoding=base64 for binary files. Returns at most the owner's limit (256 KiB by default) from offset, or the last tail_bytes bytes; truncated says there is more. Only folders the owner allowed in [files] are reachable.",
		object([]string{"path"}, map[string]any{
			"path":       pathProp,
			"encoding":   map[string]any{"type": "string", "enum": []string{"utf8", "base64"}, "description": "utf8 (default) or base64."},
			"offset":     map[string]any{"type": "integer", "description": "Byte offset to start from (default 0); cannot be combined with tail_bytes."},
			"tail_bytes": map[string]any{"type": "integer", "description": "Read the last N bytes of the file; cannot be combined with offset."},
		}),
		true, func(a Args) (any, error) {
			if err := only(a, "path", "encoding", "offset", "tail_bytes"); err != nil {
				return nil, err
			}
			path, err := a.RequireString("path")
			if err != nil {
				return nil, err
			}
			_, hasOffset := a["offset"]
			_, hasTail := a["tail_bytes"]
			if hasOffset && hasTail {
				return nil, fmt.Errorf("offset and tail_bytes cannot be used together")
			}
			enc := a.String("encoding", "")
			if hasTail {
				tailBytes, err := a.Int("tail_bytes", 0)
				if err != nil {
					return nil, err
				}
				if tailBytes <= 0 {
					return nil, fmt.Errorf("tail_bytes must be positive")
				}
				const maxReadBytes = 256 << 10
				if tailBytes > maxReadBytes {
					tailBytes = maxReadBytes
				}
				first, err := e.Files.Read(path, enc, 0)
				if err != nil {
					return nil, err
				}
				if first.Size <= int64(tailBytes) {
					return first, nil
				}
				offset := first.Size - int64(tailBytes)
				if enc == "" || enc == "utf8" {
					// size - N may land inside a multi-byte UTF-8 rune; skip continuation bytes.
					raw, err := e.Files.Read(path, "base64", offset)
					if err != nil {
						return nil, err
					}
					if b, err := base64.StdEncoding.DecodeString(raw.Data); err == nil {
						for skip := 0; skip < 3 && skip < len(b) && (b[skip]&0xc0) == 0x80; skip++ {
							offset++
						}
					}
				}
				return e.Files.Read(path, enc, offset)
			}
			offset, err := a.Int("offset", 0)
			if err != nil {
				return nil, err
			}
			return e.Files.Read(path, enc, int64(offset))
		})
	add("WriteFile", "Write file",
		"Write a data file (UTF-8 text, or base64 with encoding=base64) inside a write folder the owner allowed in [files]. Never replaces an existing file unless overwrite=true. Only data extensions are accepted (txt, md, json, csv, log, xml, yaml, yml, toml, ini, html, png, jpg, pdf): no scripts or executables. The parent folder must already exist. Folders that are read-only, and any other path, are refused.",
		object([]string{"path", "content"}, map[string]any{
			"path":      pathProp,
			"content":   map[string]any{"type": "string", "description": "The file content: UTF-8 text, or base64 when encoding=base64."},
			"encoding":  map[string]any{"type": "string", "enum": []string{"utf8", "base64"}, "description": "utf8 (default) or base64."},
			"overwrite": map[string]any{"type": "boolean", "description": "Replace the file if it exists (default false)."},
		}),
		false, func(a Args) (any, error) {
			if err := only(a, "path", "content", "encoding", "overwrite"); err != nil {
				return nil, err
			}
			path, err := a.RequireString("path")
			if err != nil {
				return nil, err
			}
			content, err := a.RequireString("content")
			if err != nil {
				return nil, err
			}
			n, err := e.Files.Write(path, content, a.String("encoding", ""), a.Bool("overwrite", false))
			if err != nil {
				return nil, err
			}
			return fmt.Sprintf("wrote %d bytes to %s", n, path), nil
		})
}
