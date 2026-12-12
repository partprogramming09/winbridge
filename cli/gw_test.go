package main

import (
	"bytes"
	"reflect"
	"testing"
)

func TestGwCallsCallServerTool(t *testing.T) {
	var gotName string
	var gotArgs map[string]any
	c := &scriptedCaller{fn: func(name string, args map[string]any) (string, bool, error) {
		gotName = name
		gotArgs = args
		return `{"ok":true}`, false, nil
	}}

	var out bytes.Buffer
	if err := gwCommand(c, []string{"srv", "tool", `{"a":1}`}, &out); err != nil {
		t.Fatal(err)
	}
	if gotName != "CallServerTool" {
		t.Fatalf("got tool %q, want CallServerTool", gotName)
	}
	want := map[string]any{
		"server":    "srv",
		"tool":      "tool",
		"arguments": map[string]any{"a": float64(1)},
	}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("got args %#v, want %#v", gotArgs, want)
	}
	if out.String() != "{\"ok\":true}\n" {
		t.Fatalf("got output %q", out.String())
	}
}
