package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// takeHost removes `-host NAME` (or `--host NAME`) from args and returns NAME.
func takeHost(args []string) (string, []string) {
	var host string
	var rest []string
	for i := 0; i < len(args); i++ {
		if (args[i] == "-host" || args[i] == "--host") && i+1 < len(args) {
			host = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	return host, rest
}

// remoteTools runs `call`, `jobs` and `tools`: it resolves the host, reads its key from the Keychain and opens an MCP session.
func remoteTools(cmd string, args []string, cfg Config, s Secrets, out io.Writer) error {
	hostName, rest := takeHost(args)
	if cmd == "call" {
		opts, err := parseCallArgs(rest)
		if err != nil {
			return err
		}
		if hint := aliasHint(opts.name); hint != "" {
			return errors.New(hint)
		}
	}
	if cmd == "tools" && hostName == "" {
		for i, a := range rest {
			if strings.HasPrefix(a, "-") {
				continue
			}
			hostName = a
			rest = append(rest[:i:i], rest[i+1:]...)
			break
		}
	}
	name, host, err := cfg.resolve(hostName)
	if err != nil {
		return err
	}
	if err := host.validate(); err != nil {
		return fmt.Errorf("host %s: %w", name, err)
	}
	key, err := s.Get(host.KeychainService)
	if err != nil {
		return err
	}
	c, err := dialMCP(newHTTPClientNoTimeout(), host, key)
	if err != nil {
		return fmt.Errorf("host %s: %w", name, err)
	}
	if cmd == "jobs" {
		return jobsCommand(c, rest, out)
	}
	if cmd == "tools" {
		return toolsCommand(c, rest, out)
	}
	return callCommand(c, rest, out)
}

// callOptions is one parsed `winbridge call` command line.
type callOptions struct {
	name    string
	raw     string
	file    string
	timeout int
}

// parseCallArgs reads the `call` flags and the tool name; aliases are checked before any host is contacted.
func parseCallArgs(args []string) (callOptions, error) {
	fs := flag.NewFlagSet("call", flag.ContinueOnError)
	var opts callOptions
	fs.StringVar(&opts.raw, "args", "", "tool arguments as JSON")
	fs.StringVar(&opts.file, "args-file", "", "read the tool arguments from a JSON file")
	fs.IntVar(&opts.timeout, "timeout", 120, "seconds the call may take")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return opts, err
	}
	if len(pos) != 1 {
		return opts, errors.New("usage: winbridge call TOOL [-args JSON | -args-file FILE] [-timeout SECONDS]")
	}
	opts.name = pos[0]
	return opts, nil
}

// callCommand runs `winbridge call TOOL [-args JSON | -args-file FILE]` and prints the tool's text.
func callCommand(c toolCaller, args []string, out io.Writer) error {
	opts, err := parseCallArgs(args)
	if err != nil {
		return err
	}
	if hint := aliasHint(opts.name); hint != "" {
		return errors.New(hint)
	}
	if opts.file != "" {
		data, err := os.ReadFile(opts.file)
		if err != nil {
			return err
		}
		opts.raw = string(data)
	}
	var toolArgs map[string]any
	if strings.TrimSpace(opts.raw) != "" {
		if err := json.Unmarshal([]byte(opts.raw), &toolArgs); err != nil {
			return fmt.Errorf("arguments are not a JSON object: %w", err)
		}
	}
	text, isErr, err := c.callTool(time.Duration(opts.timeout)*time.Second, opts.name, toolArgs)
	if err != nil {
		return unknownToolHint(c, opts.name, err)
	}
	fmt.Fprintln(out, text)
	if isErr {
		return fmt.Errorf("%s reported an error", opts.name)
	}
	return nil
}
