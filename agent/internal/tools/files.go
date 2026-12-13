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
			Annotations: &mcp.ToolAnnotations{Title: title, ReadOnlyHint: readOnly, IdempotentHint: readOnly, OpenWorldHint: &no, DestructiveHint: boolPtr(!readOnly)},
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
	pathProp := map[string]any{"type": "string", "description": "Absolute Windows path, for example C:\\data\\report.csv, inside a folder the owner listed in [files]; any other path is refused."}
	add("ListFiles", "List files",
		"List one folder on the Windows PC as JSON: entries with name, dir, size and modified time (UTC), sorted by name, at most 500, and truncated when there were more. Read-only and safe to repeat; works while the session is locked. Use it to find a file before ReadFile; it does not recurse into subfolders. Only folders the owner allowed in [files] are reachable; any other path is refused.",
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
		"Read a file on the Windows PC without the screen: JSON with data, encoding, size (of the whole file) and truncated. Returns at most the owner's limit (256 KiB by default) from offset, or the last tail_bytes bytes; when truncated is true, call again with a larger offset. Read-only and safe to repeat; works while the session is locked. Prefer it to opening the file on screen. Only folders the owner allowed in [files] are reachable.",
		object([]string{"path"}, map[string]any{
			"path":       pathProp,
			"encoding":   map[string]any{"type": "string", "enum": []string{"utf8", "base64"}, "description": "utf8 (default) returns text; base64 returns the raw bytes encoded, for images, PDFs and other binary files."},
			"offset":     map[string]any{"type": "integer", "description": "Byte offset to start reading from (default 0), to read a large file in parts; cannot be combined with tail_bytes."},
			"tail_bytes": map[string]any{"type": "integer", "description": "Read only the last N bytes, for example the end of a log; must be positive, capped at 262144 (256 KiB); cannot be combined with offset."},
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
		"Create or replace a data file on the Windows PC (UTF-8 text, or base64 with encoding=base64) inside a write folder the owner allowed in [files]. Never replaces an existing file unless overwrite=true, so a repeated call fails instead of writing twice; with overwrite=true the old content is lost. Only data extensions are accepted (txt, md, json, csv, log, xml, yaml, yml, toml, ini, html, png, jpg, pdf): no scripts or executables. The parent folder must already exist. Folders that are read-only, and any other path, are refused. Works while the session is locked; to read back, use ReadFile.",
		object([]string{"path", "content"}, map[string]any{
			"path":      pathProp,
			"content":   map[string]any{"type": "string", "description": "The whole file content: UTF-8 text, or base64-encoded bytes when encoding=base64."},
			"encoding":  map[string]any{"type": "string", "enum": []string{"utf8", "base64"}, "description": "How content is given: utf8 (default) for text, base64 for binary files such as png, jpg or pdf."},
			"overwrite": map[string]any{"type": "boolean", "description": "Replace the file if it already exists (default false: an existing file makes the call fail)."},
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
