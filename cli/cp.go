package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// fileContent is the JSON returned by ReadFile.
type fileContent struct {
	Data      string `json:"data"`
	Encoding  string `json:"encoding"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

// isRemotePath reports whether p points to a Windows host path (drive letter, UNC or explicit remote: prefix).
func isRemotePath(p string) (string, bool) {
	if strings.HasPrefix(p, "remote:") {
		return strings.TrimPrefix(p, "remote:"), true
	}
	if len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' {
		return p, true
	}
	if strings.HasPrefix(p, `\\`) {
		return p, true
	}
	return p, false
}

// cpCommand runs `winbridge cp [--overwrite] <src> <dst>` over ReadFile/WriteFile.
func cpCommand(c toolCaller, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("cp", flag.ContinueOnError)
	overwrite := fs.Bool("overwrite", false, "replace an existing remote file")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: winbridge cp [--host H] [--overwrite] <src> <dst>")
	}
	src, srcRemote := isRemotePath(pos[0])
	dst, dstRemote := isRemotePath(pos[1])
	if srcRemote == dstRemote {
		return errors.New("cp needs one remote path (e.g. C:\\...) and one local path")
	}
	if srcRemote {
		return cpFromRemote(c, src, dst, *overwrite, out)
	}
	return cpToRemote(c, src, dst, *overwrite, out)
}

// remoteBase returns the final path segment of a Windows or POSIX remote path.
func remoteBase(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	return filepath.Base(p)
}

// cpFromRemote downloads a remote file in chunks with offset, writing to a temp file first so a failed read never leaves
// a partial file at dst.
func cpFromRemote(c toolCaller, remotePath, localPath string, overwrite bool, out io.Writer) error {
	if info, err := os.Stat(localPath); err == nil && info.IsDir() {
		localPath = filepath.Join(localPath, remoteBase(remotePath))
	}
	if _, err := os.Stat(localPath); err == nil && !overwrite {
		return fmt.Errorf("%s already exists; pass --overwrite to replace it", localPath)
	}
	dir := filepath.Dir(localPath)
	tmp, err := os.CreateTemp(dir, ".winbridge-cp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	var offset int64
	for {
		text, err := call(c, 60*time.Second, "ReadFile", map[string]any{
			"path":     remotePath,
			"encoding": "base64",
			"offset":   offset,
		}, true)
		if err != nil {
			return err
		}
		var part fileContent
		if err := json.Unmarshal([]byte(text), &part); err != nil {
			return fmt.Errorf("ReadFile returned invalid JSON: %w", err)
		}
		chunk, err := base64.StdEncoding.DecodeString(part.Data)
		if err != nil {
			return fmt.Errorf("ReadFile returned invalid base64: %w", err)
		}
		if len(chunk) > 0 {
			if _, err := tmp.Write(chunk); err != nil {
				return err
			}
			offset += int64(len(chunk))
		}
		if !part.Truncated || len(chunk) == 0 {
			break
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpName, localPath); err != nil {
		return err
	}
	committed = true
	fmt.Fprintf(out, "copied %d bytes to %s\n", offset, localPath)
	return nil
}

// cpToRemote uploads a local file via WriteFile with base64 encoding.
func cpToRemote(c toolCaller, localPath, remotePath string, overwrite bool, out io.Writer) error {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	const maxWriteBytes = 256 << 10
	if len(data) > maxWriteBytes {
		return fmt.Errorf("file is %d bytes; WriteFile accepts at most %d (256 KiB)", len(data), maxWriteBytes)
	}
	text, err := call(c, 60*time.Second, "WriteFile", map[string]any{
		"path":      remotePath,
		"content":   base64.StdEncoding.EncodeToString(data),
		"encoding":  "base64",
		"overwrite": overwrite,
	}, false)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, text)
	return nil
}
