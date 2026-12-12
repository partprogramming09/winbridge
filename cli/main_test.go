package main

import (
	"os"
	"path/filepath"
	"testing"
)

type panicRunner struct{}

func (panicRunner) Run(string, []string, string) (string, error) {
	panic("help must not invoke external commands")
}

func TestHelpAnyPositionAndHelpSubcommand(t *testing.T) {
	// Point WINBRIDGE_CONFIG at invalid JSON to prove help returns before loading config or touching the network.
	badCfg := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(badCfg, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WINBRIDGE_CONFIG", badCfg)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"flag right after cmd", []string{"call", "--help"}, commandUsage["call"]},
		{"short flag after --host", []string{"call", "--host", "pc1", "-h"}, commandUsage["call"]},
		{"flag after --host", []string{"call", "--host", "pc1", "--help"}, commandUsage["call"]},
		{"flag after tool name", []string{"call", "Snapshot", "--help"}, commandUsage["call"]},
		{"help subcommand call", []string{"help", "call"}, commandUsage["call"]},
		{"help subcommand cp", []string{"help", "cp"}, commandUsage["cp"]},
		{"help subcommand gw", []string{"help", "gw"}, commandUsage["gw"]},
		{"help subcommand file", []string{"help", "file"}, commandUsage["file"]},
		{"flag after cp args", []string{"cp", "--host", "pc1", "--help"}, commandUsage["cp"]},
		{"flag after jobs subcommand", []string{"jobs", "logs", "--help"}, commandUsage["jobs"]},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "out-*")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()

			if err := run(tc.args, panicRunner{}, f); err != nil {
				t.Fatalf("run(%v) failed: %v", tc.args, err)
			}
			got, err := os.ReadFile(f.Name())
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("run(%v) = %q, want %q", tc.args, string(got), tc.want)
			}
		})
	}
}
