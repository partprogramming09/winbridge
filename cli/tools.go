package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// toolInfo is one tool as the host lists it.
type toolInfo struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// toolLister is optional because toolCaller lives in jobs.go and test doubles only need callTool;
// commands that want the tool list assert to this instead of widening the shared interface.
type toolLister interface {
	listTools(timeout time.Duration) ([]toolInfo, error)
}

// listTools asks the host for its tools.
func (c *mcpClient) listTools(timeout time.Duration) ([]toolInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	raw, err := c.rpc(ctx, "tools/list", map[string]any{}, true)
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Annotations struct {
				Title string `json:"title"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	tools := make([]toolInfo, 0, len(res.Tools))
	for _, t := range res.Tools {
		tools = append(tools, toolInfo{Name: t.Name, Title: t.Annotations.Title, Description: t.Description})
	}
	return tools, nil
}

// toolsCommand runs `winbridge tools [-json]` against an open session.
func toolsCommand(c toolCaller, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("tools", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the tools as JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return errors.New("usage: winbridge tools [HOST] [-json]")
	}
	lister, ok := c.(toolLister)
	if !ok {
		return errors.New("this client cannot list tools")
	}
	tools, err := lister.listTools(15 * time.Second)
	if err != nil {
		return err
	}
	if *asJSON {
		if tools == nil {
			tools = []toolInfo{}
		}
		return json.NewEncoder(out).Encode(tools)
	}
	for _, t := range tools {
		desc := firstSentence(t.Description)
		if desc == "" {
			fmt.Fprintln(out, t.Name)
			continue
		}
		fmt.Fprintf(out, "%s — %s\n", t.Name, desc)
	}
	return nil
}

// firstSentence keeps a tool's description short enough for one line.
func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	return strings.TrimSpace(s)
}

// aliasHint answers for names people guess from other screencast tools.
func aliasHint(name string) string {
	switch strings.ToLower(name) {
	case "screenshot", "screen", "capture", "screencapture":
		return fmt.Sprintf("unknown tool %q; did you mean Snapshot?", name)
	case "tools", "listtools", "list_tools", "help":
		return fmt.Sprintf("unknown tool %q; run `winbridge tools`", name)
	}
	return ""
}

// unknownToolHint adds the valid names to an unknown-tool error, but never hides the call error.
func unknownToolHint(c toolCaller, name string, callErr error) error {
	if !strings.Contains(strings.ToLower(callErr.Error()), "unknown tool") {
		return callErr
	}
	lister, ok := c.(toolLister)
	if !ok {
		return callErr
	}
	tools, err := lister.listTools(15 * time.Second)
	if err != nil {
		return callErr
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	if len(names) == 0 {
		return callErr
	}
	if best, ok := closest(name, names); ok {
		return fmt.Errorf("%w; did you mean %s?", callErr, best)
	}
	for _, n := range names {
		if n == "CallServerTool" {
			return fmt.Errorf("%w; tools of an MCP server are called with CallServerTool (server name from ListServers); valid tools: %s",
				callErr, strings.Join(names, ", "))
		}
	}
	return fmt.Errorf("%w; valid tools: %s", callErr, strings.Join(names, ", "))
}

// closest returns the name within two edits of the guess, the first one on ties.
func closest(name string, names []string) (string, bool) {
	want := strings.ToLower(name)
	best, found, bestDist := "", false, 0
	for _, n := range names {
		d := levenshtein(want, strings.ToLower(n))
		if d >= 3 {
			continue
		}
		if !found || d < bestDist {
			best, found, bestDist = n, true, d
		}
	}
	return best, found
}

// levenshtein is the usual two-row edit distance.
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}
