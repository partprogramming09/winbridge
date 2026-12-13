package server_test

import (
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/files"
	"github.com/partprogramming09/winbridge/agent/internal/procs"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/server"
)

// Instructions must describe only what this host registers, so a client never plans around a tool it cannot call.
func TestInstructionsNameOnlyRegisteredFeatures(t *testing.T) {
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
	store, err := files.New(files.Config{ReadRoots: []string{t.TempDir()}, WriteRoots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}

	base := server.Options{
		Version: "0.0.0-test", Upstream: "native-go", Key: testKey, Allowlist: []*net.IPNet{loopback},
		Desktop: &desktop.Fake{}, Tools: profile.Tools, Strict: true,
	}
	every := base
	every.Diag = func(int) map[string]any { return map[string]any{"version": "0.0.0-test"} }
	every.Jobs = stubJobs{}
	every.Files = store
	every.Procs = func() ([]procs.Process, error) { return nil, nil }
	every.Gateway = &fakeGateway{}
	gatewayOnly := base
	gatewayOnly.Gateway = &fakeGateway{}

	cases := []struct {
		name     string
		opts     server.Options
		wantAll  []string
		wantNone []string
	}{
		{
			name:     "minimal host names only the nine tools and ui-check",
			opts:     base,
			wantAll:  []string{"Snapshot", "ui-check", "GetSystemInfo reports the lock state"},
			wantNone: []string{"Diagnose", "WaitJob", "Processes", "Gateway", "remote-build", "log-debug", "Also enabled:"},
		},
		{
			name: "every optional tool is named with its prompts",
			opts: every,
			wantAll: []string{"Diagnose", "WaitJob", "Processes", "Gateway", "remote-build", "log-debug", "Files", "Also enabled:",
				"Diagnose, Jobs, Files, Processes work while the session is locked."},
		},
		{
			// Gateway's child servers may need the desktop, so a Gateway-only host promises nothing about the lock.
			name:     "gateway alone is not said to work while locked",
			opts:     gatewayOnly,
			wantAll:  []string{"Gateway (ListServers"},
			wantNone: []string{"work while the session is locked"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(server.New(tc.opts))
			t.Cleanup(srv.Close)

			cs, err := session(t, srv, testKey)
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()

			inst := cs.InitializeResult().Instructions
			if len(inst) < 1 || len(inst) > 1500 {
				t.Fatalf("instructions length must be 1..1500, got %d", len(inst))
			}
			for _, want := range tc.wantAll {
				if !strings.Contains(inst, want) {
					t.Errorf("instructions missing %q:\n%s", want, inst)
				}
			}
			for _, bad := range tc.wantNone {
				if strings.Contains(inst, bad) {
					t.Errorf("instructions must not name %q:\n%s", bad, inst)
				}
			}
		})
	}
}
