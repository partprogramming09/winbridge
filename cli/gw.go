package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// gwCommand runs `winbridge gw [--host H] [-timeout SECONDS] <server> <tool> [json]` via CallServerTool.
func gwCommand(c toolCaller, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("gw", flag.ContinueOnError)
	timeout := fs.Int("timeout", 120, "seconds the call may take")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 || len(pos) > 3 {
		return errors.New("usage: winbridge gw [--host H] [-timeout SECONDS] SERVER TOOL [JSON]")
	}
	callArgs := map[string]any{
		"server": pos[0],
		"tool":   pos[1],
	}
	if len(pos) == 3 && strings.TrimSpace(pos[2]) != "" {
		var toolArgs map[string]any
		if err := json.Unmarshal([]byte(pos[2]), &toolArgs); err != nil {
			return fmt.Errorf("arguments are not a JSON object: %w", err)
		}
		callArgs["arguments"] = toolArgs
	}
	text, isErr, err := c.callTool(time.Duration(*timeout)*time.Second, "CallServerTool", callArgs)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, text)
	if isErr {
		return fmt.Errorf("CallServerTool %s/%s reported an error", pos[0], pos[1])
	}
	return nil
}
