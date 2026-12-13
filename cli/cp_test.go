package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCpFromRemoteReconstructsChunkedFile(t *testing.T) {
	payload := []byte("0123456789abcdefghijKLMNO")
	const chunkSize = 10

	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		if name != "ReadFile" {
			return "", true, errors.New("unexpected tool " + name)
		}
		off := args["offset"].(int64)
		end := off + chunkSize
		if end > int64(len(payload)) {
			end = int64(len(payload))
		}
		part := fileContent{
			Data:      base64.StdEncoding.EncodeToString(payload[off:end]),
			Encoding:  "base64",
			Size:      int64(len(payload)),
			Truncated: end < int64(len(payload)),
		}
		raw, _ := json.Marshal(part)
		return string(raw), false, nil
	}}

	dst := filepath.Join(t.TempDir(), "out.bin")
	var out bytes.Buffer
	if err := cpCommand(c, []string{`C:\data\out.bin`, dst}, &out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
	if c.count("ReadFile") != 3 {
		t.Fatalf("expected 3 ReadFile calls, got %d", c.count("ReadFile"))
	}
}

func TestCpRejectedPathLeavesNoPartialFile(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "denied.txt")

	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		return "ReadFile error: path is outside the allowed folders", true, nil
	}}

	var out bytes.Buffer
	err := cpCommand(c, []string{`C:\Windows\secret.txt`, dst}, &out)
	if err == nil {
		t.Fatal("expected error for disallowed path")
	}
	if _, statErr := os.Stat(dst); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination file must not exist after rejection, stat err: %v", statErr)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp file leaked in %s: %v", dir, entries)
	}
}

func TestCpToRemote(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotArgs map[string]any
	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		if name != "WriteFile" {
			return "", true, errors.New("unexpected tool " + name)
		}
		gotArgs = args
		return `wrote 5 bytes to C:\data\notes.txt`, false, nil
	}}
	var out bytes.Buffer
	if err := cpCommand(c, []string{"--overwrite", src, `C:\data\notes.txt`}, &out); err != nil {
		t.Fatal(err)
	}
	if gotArgs["path"] != `C:\data\notes.txt` || gotArgs["encoding"] != "base64" || gotArgs["overwrite"] != true {
		t.Fatalf("unexpected WriteFile args: %#v", gotArgs)
	}
	if gotArgs["content"] != base64.StdEncoding.EncodeToString([]byte("hello")) {
		t.Fatalf("unexpected base64 content: %v", gotArgs["content"])
	}
}

func TestCpToRemoteRejectsOversizedFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "big.txt")
	if err := os.WriteFile(src, make([]byte, 262145), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		t.Fatalf("WriteFile must not be called for oversized file")
		return "", true, nil
	}}
	var out bytes.Buffer
	err := cpCommand(c, []string{src, `C:\data\big.txt`}, &out)
	if err == nil || !strings.Contains(err.Error(), "file is 262145 bytes; WriteFile accepts at most 262144 (256 KiB)") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCpFromRemoteOverwriteDirAndMode(t *testing.T) {
	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		raw, _ := json.Marshal(fileContent{
			Data:     base64.StdEncoding.EncodeToString([]byte("ok")),
			Encoding: "base64",
			Size:     2,
		})
		return string(raw), false, nil
	}}

	dir := t.TempDir()
	existing := filepath.Join(dir, "exists.txt")
	if err := os.WriteFile(existing, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cpCommand(c, []string{`C:\data\exists.txt`, existing}, &out); err == nil {
		t.Fatal("expected error when overwriting existing local file without --overwrite")
	}
	if err := cpCommand(c, []string{"--overwrite", `C:\data\exists.txt`, existing}, &out); err != nil {
		t.Fatalf("--overwrite failed: %v", err)
	}
	info, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("got mode %o, want 0644", info.Mode().Perm())
	}

	subDir := t.TempDir()
	if err := cpCommand(c, []string{`C:\data\report.log`, subDir}, &out); err != nil {
		t.Fatalf("cp into dir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(subDir, "report.log")); err != nil {
		t.Fatalf("expected file inside dir: %v", err)
	}
}
