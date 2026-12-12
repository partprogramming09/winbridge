package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveHostPrecedence(t *testing.T) {
	cfg := Config{
		DefaultHost: "pc1",
		Hosts: map[string]Host{
			"pc1": {Address: "100.64.1.1", Port: 8091, User: "alice", KeychainService: "wb-pc1"},
			"pc2": {Address: "100.64.1.2", Port: 8091, User: "alice", KeychainService: "wb-pc2"},
			"pc3": {Address: "100.64.1.3", Port: 8091, User: "alice", KeychainService: "wb-pc3"},
		},
	}

	root := t.TempDir()
	child := filepath.Join(root, "sub", "deep")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// 1. default_host wins when no flag, env or .winbridge.toml is present.
	if err := os.Chdir(child); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WINBRIDGE_HOST", "")
	name, _, err := cfg.resolve("")
	if err != nil || name != "pc1" {
		t.Fatalf("default_host: got (%q, %v), want pc1", name, err)
	}

	// 2. .winbridge.toml in a parent folder overrides default_host.
	if err := os.WriteFile(filepath.Join(root, ".winbridge.toml"), []byte("# project host\nhost = \"pc3\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, _, err = cfg.resolve("")
	if err != nil || name != "pc3" {
		t.Fatalf(".winbridge.toml in parent: got (%q, %v), want pc3", name, err)
	}

	// 3. WINBRIDGE_HOST overrides .winbridge.toml.
	t.Setenv("WINBRIDGE_HOST", "pc2")
	name, _, err = cfg.resolve("")
	if err != nil || name != "pc2" {
		t.Fatalf("WINBRIDGE_HOST: got (%q, %v), want pc2", name, err)
	}

	// 4. Explicit host (--host) overrides WINBRIDGE_HOST.
	name, _, err = cfg.resolve("pc1")
	if err != nil || name != "pc1" {
		t.Fatalf("explicit host: got (%q, %v), want pc1", name, err)
	}
}

func TestFindProjectHostStopsAtGitRootAndParsesQuotedHash(t *testing.T) {
	if got := parseProjectHost(`host = "pc#1" # comment`); got != "pc#1" {
		t.Fatalf("parseProjectHost quoted hash: got %q, want %q", got, "pc#1")
	}

	outer := t.TempDir()
	if err := os.WriteFile(filepath.Join(outer, ".winbridge.toml"), []byte("host = \"outer\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(outer, "repo")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if h, _ := findProjectHost(sub); h != "" {
		t.Fatalf("expected empty host when .git is reached before .winbridge.toml, got %q", h)
	}

	// Verify stderr notice when project host is used.
	tomlPath := filepath.Join(repo, ".winbridge.toml")
	if err := os.WriteFile(tomlPath, []byte("host = \"pc1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv("WINBRIDGE_HOST", "")
	cfg := Config{Hosts: map[string]Host{"pc1": {Address: "100.64.1.1"}}}

	origStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = origStderr }()

	name, _, err := cfg.resolve("")
	_ = w.Close()
	errBytes, _ := io.ReadAll(r)
	if err != nil || name != "pc1" {
		t.Fatalf("got (%q, %v), want pc1", name, err)
	}
	if !strings.Contains(string(errBytes), "winbridge: host pc1 (from ") {
		t.Fatalf("expected stderr notice, got %q", string(errBytes))
	}
}
