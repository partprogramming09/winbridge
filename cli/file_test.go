package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
)

func TestFileTailCallsReadFileWithTailBytes(t *testing.T) {
	var gotName string
	var gotArgs map[string]any
	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		gotName = name
		gotArgs = args
		raw, _ := json.Marshal(fileContent{Data: "last10byte", Encoding: "utf8", Size: 100})
		return string(raw), false, nil
	}}

	var out bytes.Buffer
	if err := fileCommand(c, []string{"tail", `C:\logs\app.log`, "-n", "10"}, &out); err != nil {
		t.Fatal(err)
	}
	if gotName != "ReadFile" {
		t.Fatalf("got tool %q, want ReadFile", gotName)
	}
	if gotArgs["path"] != `C:\logs\app.log` || gotArgs["tail_bytes"] != 10 {
		t.Fatalf("unexpected args: %#v", gotArgs)
	}
	if out.String() != "last10byte" {
		t.Fatalf("got %q, want %q", out.String(), "last10byte")
	}
}

func TestFileTailWarnsWhenTruncated(t *testing.T) {
	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		raw, _ := json.Marshal(fileContent{Data: "chunk", Encoding: "utf8", Size: 1000, Truncated: true})
		return string(raw), false, nil
	}}

	origStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = origStderr }()

	var out bytes.Buffer
	err = fileCommand(c, []string{"tail", `C:\logs\app.log`}, &out)
	_ = w.Close()
	errBytes, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(errBytes), "truncated") {
		t.Fatalf("expected truncated warning on stderr, got %q", string(errBytes))
	}
}
