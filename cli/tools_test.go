package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeToolClient answers tool calls and tool lists from fixed values and records both.
type fakeToolClient struct {
	calls     []string
	listCalls int
	tools     []toolInfo
	listErr   error
	callErr   error
	text      string
	isErr     bool
}

// callTool records the name and answers with the canned result.
func (f *fakeToolClient) callTool(_ time.Duration, name string, _ map[string]any) (string, bool, error) {
	f.calls = append(f.calls, name)
	return f.text, f.isErr, f.callErr
}

// listTools records the request and answers with the canned list.
func (f *fakeToolClient) listTools(_ time.Duration) ([]toolInfo, error) {
	f.listCalls++
	return f.tools, f.listErr
}

func TestCallResolvesTheKnownAliasesWithoutNetwork(t *testing.T) {
	cases := []struct{ guess, want string }{
		{"Screenshot", "did you mean Snapshot?"},
		{"Screen", "did you mean Snapshot?"},
		{"Capture", "did you mean Snapshot?"},
		{"ScreenCapture", "did you mean Snapshot?"},
		{"tools", "run `winbridge tools`"},
		{"ListTools", "run `winbridge tools`"},
		{"list_tools", "run `winbridge tools`"},
		{"help", "run `winbridge tools`"},
	}
	for _, c := range cases {
		t.Run(c.guess, func(t *testing.T) {
			fake := &fakeToolClient{}
			var out bytes.Buffer
			err := callCommand(fake, []string{c.guess}, &out)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("call %s: want %q, got %v", c.guess, c.want, err)
			}
			if len(fake.calls) != 0 || fake.listCalls != 0 {
				t.Fatalf("call %s must stay local, got calls=%v lists=%d", c.guess, fake.calls, fake.listCalls)
			}
		})
	}
}

func TestCallAliasIsResolvedBeforeTheHost(t *testing.T) {
	var out bytes.Buffer
	err := remoteTools("call", []string{"Screenshot"}, Config{}, &fakeSecrets{}, &out)
	if err == nil || !strings.Contains(err.Error(), "did you mean Snapshot?") {
		t.Fatalf("an alias must fail before resolving a host, got %v", err)
	}
}

func TestCallUnknownToolSuggestsOrListsTheValidNames(t *testing.T) {
	cases := []struct {
		name      string
		guess     string
		tools     []toolInfo
		want      []string
		notWanted string
	}{
		{
			name:  "a near miss suggests the closest tool",
			guess: "Snapshott",
			tools: []toolInfo{{Name: "Snapshot"}, {Name: "Click"}},
			want:  []string{`unknown tool "Snapshott"`, "did you mean Snapshot?"},
		},
		{
			name:      "a far miss lists the valid tools",
			guess:     "Xyz",
			tools:     []toolInfo{{Name: "Snapshot"}, {Name: "Click"}},
			want:      []string{`unknown tool "Xyz"`, "valid tools: Snapshot, Click"},
			notWanted: "did you mean",
		},
		{
			name:  "a tool of an MCP server points at CallServerTool",
			guess: "child_tool",
			tools: []toolInfo{{Name: "CallServerTool"}, {Name: "ListServers"}, {Name: "Snapshot"}},
			want:  []string{"unknown tool", "CallServerTool", "server name from ListServers"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &fakeToolClient{
				tools:   c.tools,
				callErr: errors.New(`unknown tool "` + c.guess + `"`),
			}
			var out bytes.Buffer
			err := callCommand(fake, []string{c.guess}, &out)
			if err == nil {
				t.Fatal("an unknown tool must fail")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("want %q in %q", w, err)
				}
			}
			if c.notWanted != "" && strings.Contains(err.Error(), c.notWanted) {
				t.Errorf("did not want %q in %q", c.notWanted, err)
			}
			if fake.listCalls != 1 {
				t.Errorf("an unknown tool must ask for the list once, got %d", fake.listCalls)
			}
		})
	}
}

func TestCallValidToolMakesOneTrip(t *testing.T) {
	fake := &fakeToolClient{text: "ok", tools: []toolInfo{{Name: "Snapshot"}}}
	var out bytes.Buffer
	if err := callCommand(fake, []string{"Snapshot"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "Snapshot" {
		t.Fatalf("a valid call must be one tools/call, got %v", fake.calls)
	}
	if fake.listCalls != 0 {
		t.Fatalf("a valid call must not list tools, got %d lists", fake.listCalls)
	}
	if strings.TrimSpace(out.String()) != "ok" {
		t.Fatalf("want the tool text, got %q", out.String())
	}
}

func TestCallKeepsTheOriginalErrorWhenListingFails(t *testing.T) {
	original := errors.New(`unknown tool "Xyz"`)
	fake := &fakeToolClient{callErr: original, listErr: errors.New("host blocked")}
	var out bytes.Buffer
	err := callCommand(fake, []string{"Xyz"}, &out)
	if err == nil || err.Error() != original.Error() {
		t.Fatalf("a failed list must not hide the call error, got %v", err)
	}
}

func TestCallOtherErrorsDoNotAskForTheList(t *testing.T) {
	original := errors.New("connection reset")
	fake := &fakeToolClient{callErr: original}
	var out bytes.Buffer
	err := callCommand(fake, []string{"Snapshot"}, &out)
	if err == nil || err.Error() != original.Error() {
		t.Fatalf("want the original error, got %v", err)
	}
	if fake.listCalls != 0 {
		t.Fatalf("only an unknown-tool error may list tools, got %d", fake.listCalls)
	}
}

func TestToolsPrintsOneLinePerTool(t *testing.T) {
	fake := &fakeToolClient{tools: []toolInfo{
		{Name: "Snapshot", Title: "Snapshot", Description: "Capture a screenshot. Supports windows."},
		{Name: "CallServerTool", Description: "Call a tool of an MCP server.\nServer name from ListServers."},
		{Name: "Ping"},
	}}
	var out bytes.Buffer
	if err := toolsCommand(fake, nil, &out); err != nil {
		t.Fatal(err)
	}
	want := "Snapshot — Capture a screenshot.\n" +
		"CallServerTool — Call a tool of an MCP server.\n" +
		"Ping\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestToolsJSONCarriesNameTitleAndDescription(t *testing.T) {
	fake := &fakeToolClient{tools: []toolInfo{
		{Name: "Snapshot", Title: "Snapshot", Description: "Capture a screenshot."},
	}}
	var out bytes.Buffer
	if err := toolsCommand(fake, []string{"-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got []toolInfo
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("tools -json must print JSON: %v in %q", err, out.String())
	}
	if len(got) != 1 || got[0].Name != "Snapshot" || got[0].Title != "Snapshot" || got[0].Description != "Capture a screenshot." {
		t.Fatalf("got %+v", got)
	}
}

func TestToolsJSONOnAnEmptyListIsAnArray(t *testing.T) {
	var out bytes.Buffer
	if err := toolsCommand(&fakeToolClient{}, []string{"-json"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("want an empty array, got %q", out.String())
	}
}

func TestSubcommandHelpNeedsNoConfigOrNetwork(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"call", "--help"}, "usage: winbridge call"},
		{[]string{"jobs", "--help"}, "usage: winbridge jobs"},
		{[]string{"hosts", "-h"}, "usage: winbridge hosts"},
		{[]string{"tools", "--help"}, "usage: winbridge tools"},
		{[]string{"status", "-h"}, "usage: winbridge status"},
		{[]string{"logs", "--help"}, "usage: winbridge logs"},
	}
	for _, c := range cases {
		text, err := runCapture(t, Config{}, &callLog{}, c.args...)
		if err != nil {
			t.Fatalf("%v must succeed without a config: %v", c.args, err)
		}
		if !strings.Contains(text, c.want) {
			t.Errorf("%v: want %q in %q", c.args, c.want, text)
		}
	}
}
