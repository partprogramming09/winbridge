package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

// fileCommand runs `winbridge file [--host H] tail <path> [-n BYTES]`.
func fileCommand(c toolCaller, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("file", flag.ContinueOnError)
	n := fs.Int("n", 4096, "number of trailing bytes to read")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 || pos[0] != "tail" {
		return errors.New("usage: winbridge file [--host H] tail PATH [-n BYTES]")
	}
	if len(pos) != 2 {
		return errors.New("usage: winbridge file [--host H] tail PATH [-n BYTES]")
	}
	text, err := call(c, 30*time.Second, "ReadFile", map[string]any{
		"path":       pos[1],
		"tail_bytes": *n,
	}, true)
	if err != nil {
		return err
	}
	var part fileContent
	if err := json.Unmarshal([]byte(text), &part); err != nil {
		return fmt.Errorf("ReadFile returned invalid JSON: %w", err)
	}
	fmt.Fprint(out, part.Data)
	if part.Truncated {
		fmt.Fprintln(os.Stderr, "winbridge: output truncated (read limit reached)")
	}
	return nil
}
