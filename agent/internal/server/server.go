// Package server assembles the HTTP surface: /health, /status and the MCP endpoint behind the guards.
package server

import (
	"encoding/json"
	"net"
	"net/http"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/httpx"
	"github.com/partprogramming09/winbridge/agent/internal/procs"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/prompts"
	"github.com/partprogramming09/winbridge/agent/internal/skills"
	"github.com/partprogramming09/winbridge/agent/internal/tools"
)

// Options is everything New needs.
type Options struct {
	Version   string
	Upstream  string
	Key       string
	Allowlist []*net.IPNet
	Desktop   desktop.Desktop
	Tools     []string
	Tasks     tools.TaskRunner                  // nil keeps the nine-tool profile
	Gateway   tools.GatewayRunner               // nil leaves the gateway tools out
	Jobs      tools.JobsRunner                  // nil leaves the job tools out
	Files     tools.FilesRunner                 // nil leaves the file tools out
	FileRoots []string                          // readable folders shown in prompts
	Procs     procs.Lister                      // nil leaves the Processes tool out
	Diag      func(logLines int) map[string]any // nil leaves the Diagnose tool out
	Strict    bool
	Skills    bool // true advertises the MCP Skills extension and serves the embedded skill
}

// maxRequestBytes bounds a request body: the largest legitimate one is a Type call of 100000 characters.
const maxRequestBytes = 4 << 20

// instructions is what server/discover and initialize tell the client: only the tools and prompts this host
// registers, so a client never plans around something it cannot call.
func instructions(o Options) string {
	var b strings.Builder
	b.WriteString("WinBridge MCP Server. Controls a Windows desktop over Tailscale with a reviewed nine-tool " +
		"profile (Snapshot, Click, Type, Move, Scroll, Shortcut, FocusWindow, Wait, GetSystemInfo). Input tools " +
		"fail while the Windows session is locked; Snapshot shows the lock screen and says so, and GetSystemInfo " +
		"reports the lock state.")

	builtin := map[string]bool{}
	for _, name := range o.builtinTools() {
		builtin[name] = true
	}
	var parts []string
	var unlockedOK []string
	if builtin["Diagnose"] {
		parts = append(parts, "Diagnose (agent health and logs; use it instead of screenshots to check the agent)")
		unlockedOK = append(unlockedOK, "Diagnose")
	}
	if builtin[tools.JobToolNames[0]] {
		parts = append(parts, "Jobs (ListJobs, SubmitJob, JobStatus, WaitJob, CancelJob)")
		unlockedOK = append(unlockedOK, "Jobs")
	}
	if builtin[tools.FileToolNames[0]] {
		parts = append(parts, "Files (read/write inside configured roots)")
		unlockedOK = append(unlockedOK, "Files")
	}
	if builtin["Processes"] {
		parts = append(parts, "Processes (running process list)")
		unlockedOK = append(unlockedOK, "Processes")
	}
	if builtin[tools.GatewayToolNames[0]] {
		parts = append(parts, "Gateway (ListServers, ServerTools, CallServerTool for allow-listed child MCP servers)")
	}
	if len(parts) > 0 {
		b.WriteString(" Also enabled: " + strings.Join(parts, "; ") + ".")
		// Gateway is left out: its child servers may need the desktop, so it is not promised to work while locked.
		if len(unlockedOK) > 0 {
			b.WriteString(" " + strings.Join(unlockedOK, ", ") + " work while the session is locked.")
		}
	}

	names := prompts.Names(prompts.Options{Jobs: o.Jobs, Files: o.Files, FileRoots: o.FileRoots})
	b.WriteString(" Prompts (" + strings.Join(names, ", ") + ") provide ready-to-use workflows built from the current host state.")
	return b.String()
}

// builtinTools lists the optional tools this host registers, in the order /status reports them.
func (o Options) builtinTools() []string {
	builtin := []string{}
	if o.Diag != nil {
		builtin = append(builtin, "Diagnose")
	}
	if o.Gateway != nil && len(o.Gateway.Names()) > 0 {
		builtin = append(builtin, tools.GatewayToolNames...)
	}
	if o.Jobs != nil {
		builtin = append(builtin, tools.JobToolNames...)
	}
	if o.Files != nil {
		builtin = append(builtin, tools.FileToolNames...)
	}
	if o.Procs != nil {
		builtin = append(builtin, "Processes")
	}
	return builtin
}

// NewMCPServer builds the MCP server with its tools and prompts.
func NewMCPServer(o Options) *mcp.Server {
	s, _ := newMCPServer(o)
	return s
}

func newMCPServer(o Options) (*mcp.Server, []string) {
	opts := &mcp.ServerOptions{Instructions: instructions(o)}
	if o.Skills {
		opts.Capabilities = skills.Capabilities()
	}
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "winbridge-mcp", Version: o.Version}, opts)
	if o.Skills {
		if err := skills.Register(mcpServer); err != nil {
			panic("skills.Register: " + err.Error())
		}
	}
	env := tools.NewEnv(o.Desktop)
	env.Tasks = o.Tasks
	env.Gateway = o.Gateway
	env.Jobs = o.Jobs
	env.Files = o.Files
	env.Procs = o.Procs
	env.Diag = o.Diag
	tools.Register(mcpServer, env, o.Tools)
	promptNames := prompts.Register(mcpServer, prompts.Options{
		Jobs:      o.Jobs,
		Files:     o.Files,
		FileRoots: o.FileRoots,
	})
	return mcpServer, promptNames
}

// New returns the HTTP handler of the agent.
func New(o Options) http.Handler {
	mcpServer, promptNames := newMCPServer(o)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"status": "ok", "version": o.Version, "upstream": o.Upstream, "profile": o.profileName()})
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		names := append([]string(nil), o.Tools...)
		if o.Tasks != nil && len(o.Tasks.Names()) > 0 {
			names = append(names, "RunTask")
		}
		sort.Strings(names)
		builtin := o.builtinTools()
		writeJSON(w, map[string]any{
			"status": "ok", "version": o.Version, "upstream": o.Upstream, "profile": o.profileName(),
			"strict": o.Strict, "tools": names, "tools_count": len(names), "expected_tools_count": len(profile.Tools),
			"builtin_tools": builtin, "prompts": promptNames,
		})
	})
	// Stateless mode is required for MCP 2026-07-28 (server/discover) while still accepting legacy initialize.
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer },
		&mcp.StreamableHTTPOptions{Stateless: true}))

	// /health needs no key, but it obeys the IP allowlist like every other path: a tailnet device that is not allowed
	// learns nothing, not even the version. The PC's own Tailscale address is in the allowlist, so local checks work.
	public := map[string]bool{"/health": true}
	return http.MaxBytesHandler(httpx.Allowlist(o.Allowlist, nil, httpx.Auth(o.Key, public, mux)), maxRequestBytes)
}

// profileName is what /health and /status report as the profile.
func (o Options) profileName() string {
	if o.Strict {
		return "winbridge"
	}
	return "development"
}

// writeJSON sends a JSON body with status 200.
func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
