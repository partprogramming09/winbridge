// Command winbridge-describe exposes the WinBridge MCP tool descriptions over stdio without network or desktop access.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/profile"
	"github.com/partprogramming09/winbridge/agent/internal/server"
)

const describeOnlyMessage = "WinBridge controls a Windows desktop: install it on Windows (see https://github.com/partprogramming09/winbridge); this image only describes the tools"

var errDescribeOnly = errors.New(describeOnlyMessage)

// version can be overridden at build time via -ldflags "-X main.version=...".
var version = "describe"

type describeDesktop struct{}

func (describeDesktop) Screenshot(desktop.ScreenshotOptions) ([]byte, error) {
	return nil, errDescribeOnly
}
func (describeDesktop) Windows() ([]desktop.Window, error)   { return nil, errDescribeOnly }
func (describeDesktop) Elements() ([]desktop.Element, error) { return nil, errDescribeOnly }
func (describeDesktop) SystemLanguage() string               { return "" }
func (describeDesktop) Click(int, int, string, string) error { return errDescribeOnly }
func (describeDesktop) MoveTo(int, int, time.Duration) error { return errDescribeOnly }
func (describeDesktop) Drag(int, int, bool, int, int, time.Duration) error {
	return errDescribeOnly
}
func (describeDesktop) Scroll(int, bool) error                  { return errDescribeOnly }
func (describeDesktop) TypeText(string, desktop.TypeMode) error { return errDescribeOnly }
func (describeDesktop) Hotkey([]string) error                   { return errDescribeOnly }
func (describeDesktop) PressKey(string) error                   { return errDescribeOnly }
func (describeDesktop) Focus(int64) (string, error)             { return "", errDescribeOnly }
func (describeDesktop) SystemInfo() (string, error)             { return "", errDescribeOnly }
func (describeDesktop) SessionState() desktop.SessionState      { return desktop.SessionState{} }
func (describeDesktop) HeldModifiers() []string                 { return nil }

func newDescribeServer() *mcp.Server {
	return server.NewMCPServer(server.Options{
		Version: version,
		Desktop: describeDesktop{},
		Tools:   profile.Tools,
	})
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := newDescribeServer().Run(ctx, &mcp.StdioTransport{}); err != nil {
		log.Fatalf("winbridge-describe: %v", err)
	}
}
