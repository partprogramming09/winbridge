// Package tools implements the nine reviewed WinBridge tools, and the read-only Diagnose tool, on top of the desktop interface.
package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
	"github.com/partprogramming09/winbridge/agent/internal/fuzzy"
	"github.com/partprogramming09/winbridge/agent/internal/procs"
)

const (
	inputLockWait   = 30 * time.Second
	maxWait         = 300 * time.Second
	maxElements     = 50
	minFocusScore   = 50
	defaultQuality  = 75
	maxTypeChars    = 100_000
	typeSettleDelay = 100 * time.Millisecond
)

// TaskRunner runs the pre-approved tasks; a nil runner means the RunTask tool does not exist.
type TaskRunner interface {
	Names() []string
	Run(ctx context.Context, name string) (string, error)
}

// Env is what the tools run against; Sleep is replaced in tests.
type Env struct {
	Desktop desktop.Desktop
	Tasks   TaskRunner
	Gateway GatewayRunner                     // nil leaves the gateway tools out
	Jobs    JobsRunner                        // nil leaves the job tools out
	Files   FilesRunner                       // nil leaves the file tools out
	Procs   procs.Lister                      // nil leaves the Processes tool out
	Diag    func(logLines int) map[string]any // nil leaves the Diagnose tool out
	Sleep   func(context.Context, time.Duration) error
	input   chan struct{}
}

// NewEnv returns an Env for the given desktop with real sleeping.
func NewEnv(d desktop.Desktop) *Env {
	return &Env{Desktop: d, Sleep: sleep, input: make(chan struct{}, 1)}
}

// sleep waits for d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// result is what one handler produces.
type result struct {
	text       string
	images     [][]byte
	structured any
	failed     bool // the action ran, but a later step failed, so the text must still reach the caller as an error
}

type handler func(ctx context.Context, e *Env, a Args) (result, error)

type spec struct {
	name         string
	title        string
	description  string
	schema       map[string]any
	outputSchema map[string]any
	readOnly     bool
	idempotent   bool // repeating the call with the same arguments changes nothing more; read-only tools are always idempotent
	destructive  bool // the call may trigger irreversible effects in other applications, such as sending input to them
	serialized   bool
	run          handler
}

// maxAfterWaitMs caps the optional post-action pause, so a single call cannot hang the session for long.
const maxAfterWaitMs = 10_000

// withAfter validates waitMs and snapshot before acting, then waits and captures on request.
func withAfter(run handler) handler {
	return func(ctx context.Context, e *Env, a Args) (result, error) {
		if v, ok := a["waitMs"]; ok && v != nil {
			if _, isNumber := v.(float64); !isNumber {
				return result{}, fmt.Errorf("waitMs must be an integer, got %v", v)
			}
		}
		waitMs, err := a.Int("waitMs", 0)
		if err != nil {
			return result{}, err
		}
		if waitMs < 0 || waitMs > maxAfterWaitMs {
			return result{}, fmt.Errorf("waitMs must be between 0 and 10000, got %d", waitMs)
		}
		var wantSnapshot bool
		if v, ok := a["snapshot"]; ok && v != nil {
			switch s := v.(type) {
			case bool:
				wantSnapshot = s
			case string:
				switch strings.ToLower(strings.TrimSpace(s)) {
				case "true", "1", "yes":
					wantSnapshot = true
				case "false", "0", "no":
				default:
					return result{}, fmt.Errorf("snapshot must be a boolean, got %q", s)
				}
			default:
				return result{}, fmt.Errorf("snapshot must be a boolean, got %v", v)
			}
		}
		delete(a, "waitMs")
		delete(a, "snapshot")
		res, err := run(ctx, e, a)
		if err != nil {
			return result{}, err
		}
		if waitMs > 0 {
			if err := e.Sleep(ctx, time.Duration(waitMs)*time.Millisecond); err != nil {
				res.text += "; cancelled while waiting: " + err.Error()
				res.failed = true
				return res, nil
			}
		}
		if wantSnapshot {
			snap, err := snapshot(ctx, e, Args{})
			if err != nil {
				res.text += "; snapshot failed: " + err.Error()
				return res, nil
			}
			res.images = append(res.images, snap.images...)
			res.text += "\n\n" + snap.text
		}
		return res, nil
	}
}

// taskID returns a short random identifier shown in front of every result, as the Python task manager did.
func taskID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// compactJSON encodes v without indentation, so large answers cost fewer tokens.
func compactJSON(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}

// Register adds the enabled tools to the server in the profile's order.
func Register(s *mcp.Server, e *Env, enabled []string) {
	want := make(map[string]bool, len(enabled))
	for _, name := range enabled {
		want[name] = true
	}
	for _, sp := range specs() {
		if !want[sp.name] {
			continue
		}
		sp := sp
		no := false
		s.AddTool(&mcp.Tool{
			Name:         sp.name,
			Description:  sp.description,
			InputSchema:  sp.schema,
			OutputSchema: outputSchemaField(sp.outputSchema),
			Annotations: &mcp.ToolAnnotations{
				Title:           sp.title,
				ReadOnlyHint:    sp.readOnly,
				IdempotentHint:  sp.readOnly || sp.idempotent,
				OpenWorldHint:   &no,
				DestructiveHint: boolPtr(sp.destructive),
			},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return call(ctx, e, sp, req.Params.Arguments), nil
		})
	}
	if e.Diag != nil {
		sp := diagnoseSpec()
		no := false
		s.AddTool(&mcp.Tool{
			Name:         sp.name,
			Description:  sp.description,
			InputSchema:  sp.schema,
			OutputSchema: outputSchemaField(sp.outputSchema),
			Annotations: &mcp.ToolAnnotations{
				Title:           sp.title,
				ReadOnlyHint:    true,
				IdempotentHint:  true,
				OpenWorldHint:   &no,
				DestructiveHint: boolPtr(false),
			},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return call(ctx, e, sp, req.Params.Arguments), nil
		})
	}
	if e.Gateway != nil && len(e.Gateway.Names()) > 0 {
		registerGateway(s, e)
	}
	if e.Jobs != nil {
		registerJobs(s, e)
	}
	if e.Files != nil {
		registerFiles(s, e)
	}
	if e.Procs != nil {
		registerProcesses(s, e)
	}
	if e.Tasks != nil && len(e.Tasks.Names()) > 0 {
		sp := runTaskSpec(e.Tasks.Names())
		no := false
		s.AddTool(&mcp.Tool{
			Name:        sp.name,
			Description: sp.description,
			InputSchema: sp.schema,
			Annotations: &mcp.ToolAnnotations{Title: sp.title, OpenWorldHint: &no, DestructiveHint: boolPtr(true)},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return call(ctx, e, sp, req.Params.Arguments), nil
		})
	}
}

// diagnoseSpec describes Diagnose: one optional number, nothing else.
func diagnoseSpec() spec {
	return spec{
		name: "Diagnose", title: "Diagnose", readOnly: true, run: diagnose,
		description: "Read-only health report of this WinBridge agent, as JSON text and structured content: version, SHA-256 of its executable, " +
			"process id, uptime, memory, whether the Windows session is locked, the result of the last install, and the last log lines " +
			"of the supervisor and the server (secrets are removed). Call it first when a tool fails or the agent seems wrong, " +
			"instead of a screenshot: it costs no image and works while the session is locked. For CPU, disk and network use GetSystemInfo.",
		schema: object(nil, map[string]any{"log_lines": intProp("Log lines to return from each log file, 0 to 200 (default 20).")}),
		outputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": true,
			"properties": map[string]any{
				"version": strProp("Agent version."),
			},
		},
	}
}

// diagnose returns the report as JSON text and as structured content.
func diagnose(_ context.Context, e *Env, a Args) (result, error) {
	for key := range a {
		if key != "log_lines" {
			return result{}, fmt.Errorf("unexpected parameter %s", key)
		}
	}
	lines, err := a.Int("log_lines", 20)
	if err != nil {
		return result{}, err
	}
	if lines < 0 || lines > 200 {
		return result{}, fmt.Errorf("log_lines must be between 0 and 200, got %d", lines)
	}
	report := e.Diag(lines)
	return result{text: string(compactJSON(report)), structured: report}, nil
}

// needUnlocked fails when the lock screen or a secure desktop is in front, so an input tool never reports success
// for keys and clicks that reached nothing.
func needUnlocked(e *Env) error {
	if s := e.Desktop.SessionState(); s.Locked {
		return fmt.Errorf("the Windows session is locked (input desktop: %s); the user must unlock it before input can be sent", s.Desktop)
	}
	return nil
}

// needInput fails when mouse or keyboard input cannot reach the desktop: the session is locked, or an administrator
// window is in front (Windows drops input from a less privileged process, with no error of its own).
func needInput(e *Env) error {
	if err := needUnlocked(e); err != nil {
		return err
	}
	if s := e.Desktop.SessionState(); s.ElevatedForeground != "" {
		return fmt.Errorf("an administrator window (%q) is in front and Windows blocks input to it from this agent, which does not run as administrator; close it or bring a normal window to the front with FocusWindow", s.ElevatedForeground)
	}
	return nil
}

// runTaskSpec describes RunTask: one required name out of a fixed list, nothing else.
func runTaskSpec(names []string) spec {
	return spec{
		name: "RunTask", title: "Run task", serialized: true, run: runTask,
		description: "Run one script the owner pre-approved, by name, and return its output (the first 16 KiB). " +
			"Each script is pinned by SHA-256 and takes no arguments, so it does exactly what the owner reviewed; it may still change the PC, " +
			"so do not repeat it without a reason. Fails if the script changed, exits with an error or runs past 60 seconds. " +
			"For longer work with parameters and a log, use SubmitJob when it exists. Allowed tasks: " + strings.Join(names, ", ") + ".",
		schema: object([]string{"name"}, map[string]any{
			"name": map[string]any{"type": "string", "enum": names, "description": "Name of the pre-approved task to run, one of the listed values."},
		}),
	}
}

// runTask runs the named task and returns its output.
func runTask(ctx context.Context, e *Env, a Args) (result, error) {
	name, err := a.RequireString("name")
	if err != nil {
		return result{}, err
	}
	for key := range a {
		if key != "name" {
			return result{}, fmt.Errorf("unexpected parameter %s: tasks take no arguments", key)
		}
	}
	out, err := e.Tasks.Run(ctx, name)
	if err != nil {
		return result{}, err
	}
	return result{text: fmt.Sprintf("Task %s finished.\n%s", name, out)}, nil
}

func boolPtr(b bool) *bool { return &b }

// call runs one tool, serializing the ones that move the mouse or press keys, and wraps the outcome.
func call(ctx context.Context, e *Env, sp spec, raw []byte) *mcp.CallToolResult {
	id := taskID()
	fail := func(err error) *mcp.CallToolResult {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{
			&mcp.TextContent{Text: fmt.Sprintf("[task:%s] %s", id, err)},
		}}
	}
	args, err := parseArgs(raw)
	if err != nil {
		return fail(fmt.Errorf("%s error: %w", sp.name, err))
	}
	if sp.serialized {
		wait := time.NewTimer(inputLockWait)
		defer wait.Stop()
		select {
		case e.input <- struct{}{}:
			defer func() { <-e.input }()
		case <-wait.C:
			return fail(errors.New("Timeout waiting for input lock (another input task is running)"))
		case <-ctx.Done():
			return fail(ctx.Err())
		}
	}
	res, err := sp.run(ctx, e, args)
	if err != nil {
		return fail(fmt.Errorf("%s error: %w", sp.name, err))
	}
	var content []mcp.Content
	for _, img := range res.images {
		content = append(content, &mcp.ImageContent{Data: img, MIMEType: "image/jpeg"})
	}
	content = append(content, &mcp.TextContent{Text: fmt.Sprintf("[task:%s] %s", id, res.text)})
	return &mcp.CallToolResult{IsError: res.failed, Content: content, StructuredContent: res.structured}
}

// object builds an input schema; required lists the mandatory parameters.
func object(required []string, props map[string]any) map[string]any {
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

var (
	intProp  = func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	numProp  = func(desc string) map[string]any { return map[string]any{"type": "number", "description": desc} }
	strProp  = func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	boolProp = func(desc string) map[string]any {
		return map[string]any{"type": []string{"boolean", "string"}, "description": desc}
	}
	allowedBt = map[string]bool{"left": true, "right": true, "middle": true}
)

// Parameter descriptions shared by the tools that accept a pause and a screenshot after acting (see withAfter).
const (
	waitMsDesc   = "Milliseconds to wait after the action before answering, 0 to 10000 (default 0). Use it instead of a separate Wait call."
	snapshotDesc = "If true, append a Snapshot (image, windows and elements) taken after waitMs, saving a separate Snapshot call (default false)."
	lockedNote   = " Fails with an error, and sends nothing, while the Windows session is locked or an administrator window is in front."
)

// specs lists the tools in the profile's order.
func specs() []spec {
	return []spec{
		{
			name: "Snapshot", title: "Snapshot", readOnly: true, run: snapshot,
			description: "Look at the Windows desktop: a JPEG screenshot, the visible windows as '[handle] title (WxH at x,y)', " +
				"and up to 50 interactive elements of the foreground window as '[index] label — center (x,y)', plus the system language. " +
				"Call it before Click, Type, Scroll or Move to get real coordinates, and after them to see the result. " +
				"Window and element coordinates are always full-screen pixels, even when region, monitor or max_width crop or " +
				"shrink the image: use those numbers, not positions measured on the picture. Give a window's handle to " +
				"FocusWindow; element indexes are only labels, and the input tools take the center (x,y). " +
				"While the session is locked it still answers: it says 'Session: LOCKED', the image shows the lock screen " +
				"and the window list is stale. A quality outside 1-100 or a malformed region fails with an error and " +
				"captures nothing. For only the lock state GetSystemInfo is cheaper; set use_vision=false when the text " +
				"lists are enough, to save tokens.",
			schema: object(nil, map[string]any{
				"use_vision": boolProp("Include the screenshot image (default true). false returns only the text: windows, elements and language."),
				"quality":    intProp("JPEG quality, 1 to 100 (default 75). Lower values give smaller images."),
				"max_width":  intProp("Largest image width in pixels; wider captures are scaled down, so image pixels then differ from screen coordinates. 0 keeps the native resolution (default); 1280 or 1920 saves tokens."),
				"monitor":    intProp("Monitor to capture: 0 for all monitors (default), 1, 2, 3... for one."),
				"region":     strProp("Capture only this rectangle, as 'x,y,width,height' in screen pixels, for example '0,0,800,600'. Empty captures the whole monitor selection."),
			}),
		},
		{
			name: "Click", title: "Click", serialized: true, destructive: true, run: withAfter(click),
			description: "Press a mouse button at a screen point, double-click, or only hover. The click reaches whatever is under the point, " +
				"so it can trigger any action of that application, and a second call clicks again: it can toggle a checkbox back " +
				"or submit a form twice. Use the center (x,y) from Snapshot's element list or a point inside a window from its " +
				"window list; a point measured on an image scaled with max_width lands elsewhere. button=right opens context menus; " +
				"action=hover only moves the pointer, for tooltips and menus that open on hover. Pass waitMs (about 500 to 1000) " +
				"with snapshot=true to see the effect in the same call. Returns 'Clicked left at (x,y)', 'Double-clicked ...' " +
				"or 'Hovered at (x,y)'; an unknown button or action fails with an error and clicks nothing." + lockedNote +
				" To type into a field use Type with x,y; to drag use Move with drag=true.",
			schema: object([]string{"x", "y"}, map[string]any{
				"x":        intProp("Horizontal screen coordinate in pixels, as Snapshot's window and element lists report it."),
				"y":        intProp("Vertical screen coordinate in pixels, as Snapshot's window and element lists report it."),
				"button":   strProp("Mouse button: 'left' (default), 'right' (context menu) or 'middle'."),
				"action":   strProp("'click' (default), 'double' for a double-click, or 'hover' to move the pointer there without pressing."),
				"waitMs":   intProp(waitMsDesc),
				"snapshot": boolProp(snapshotDesc),
			}),
		},
		{
			name: "Type", title: "Type", serialized: true, destructive: true, run: withAfter(typeText),
			description: "Type text into the focused field, or first left-click at x,y to focus a field. Use it for words and sentences; " +
				"for key combinations such as ctrl+s or a lone Tab, use Shortcut. Not idempotent: repeating it types the text again unless clear=true. " +
				"Applications handle input a moment after this returns, so pass waitMs (about 1000) before reading the screen. " +
				"Returns 'Typed N chars'." + lockedNote,
			schema: object([]string{"text"}, map[string]any{
				"text":        strProp("Text to type, up to 100000 characters. Any Unicode character works with method=paste."),
				"x":           intProp("Screen X to left-click before typing. 0 with y=0 (default) types where the focus already is."),
				"y":           intProp("Screen Y to left-click before typing. 0 with x=0 (default) types where the focus already is."),
				"clear":       boolProp("Select all (Ctrl+A) and delete the current content before typing (default false)."),
				"method":      strProp("'paste' (default): paste through the clipboard, exact for any character; the previous clipboard text is restored. 'keys': one paced key event per character, for fields that block pasting."),
				"press_enter": boolProp("Press Enter after typing, for example to submit a search (default false)."),
				"waitMs":      intProp(waitMsDesc),
				"snapshot":    boolProp(snapshotDesc),
			}),
		},
		{
			name: "Move", title: "Move", serialized: true, destructive: true, run: move,
			description: "Drag with the left button held from a start point to a screen point (drag=true), for example to move a " +
				"file, resize a window by its edge or select text; without drag it only moves the pointer. The drag starts at " +
				"start_x,start_y, or at the current pointer when both are 0, and lasts duration seconds; raise duration to 1 or 2 " +
				"for applications that ignore fast drags. The drop lands on whatever is under the end point, in any application. " +
				"Move takes no waitMs or snapshot: call Snapshot afterwards to check the result. To press a button use Click; " +
				"for a tooltip use Click with action=hover. Returns 'Moved to (x,y)' or 'Dragged to (x,y)'; a duration outside " +
				"0-30 fails with an error and moves nothing." + lockedNote,
			schema: object([]string{"x", "y"}, map[string]any{
				"x":        intProp("Target horizontal screen coordinate in pixels."),
				"y":        intProp("Target vertical screen coordinate in pixels."),
				"drag":     boolProp("If true, hold the left button from (start_x,start_y) to (x,y) and release (default false)."),
				"start_x":  intProp("Drag start X. When start_x and start_y are both 0 (default) the drag starts at the current pointer position."),
				"start_y":  intProp("Drag start Y. When start_x and start_y are both 0 (default) the drag starts at the current pointer position."),
				"duration": numProp("Seconds the movement takes, 0 to 30 (default 0.3). Slower drags help applications that need to see the motion."),
			}),
		},
		{
			name: "Scroll", title: "Scroll", serialized: true, run: scroll,
			description: "Turn the mouse wheel to bring part of a list, page or document into view. Aim x,y at the pane that should move: " +
				"Windows usually sends the wheel to whatever is under the pointer, even when another window has the focus, so a sidebar " +
				"or nested list under the point scrolls instead of the main page. amount goes out as one wheel event, so send the whole " +
				"distance in one call; for about a screen try 360 to 600 and adjust. Scroll takes no waitMs or snapshot: call Snapshot " +
				"afterwards to see what came into view. For keyboard paging in the focused window use Shortcut with pagedown. " +
				"Not idempotent: each call scrolls further. Returns 'Scrolled N vertically' or 'Scrolled N horizontally'." + lockedNote,
			schema: object([]string{"amount"}, map[string]any{
				"amount":     intProp("Raw wheel units: 120 is one notch, about three lines; use hundreds or thousands to move a page. Positive scrolls up or right, negative down or left."),
				"x":          intProp("Screen X to move the pointer to first. 0 with y=0 (default) scrolls where the pointer is."),
				"y":          intProp("Screen Y to move the pointer to first. 0 with x=0 (default) scrolls where the pointer is."),
				"horizontal": boolProp("Scroll horizontally instead of vertically (default false)."),
			}),
		},
		{
			name: "Shortcut", title: "Shortcut", serialized: true, destructive: true, run: withAfter(shortcut),
			description: "Press a key or key combination in the foreground window. Keys go down in the order written and come up in " +
				"reverse, all in one burst, so write modifiers first ('ctrl+shift+t', not 't+ctrl+shift'). Every key name is checked " +
				"before anything is sent: an unknown name fails with nothing pressed. Shortcuts act on whichever application has the " +
				"focus (ctrl+w closes a tab, alt+f4 quits it), so call FocusWindow first when unsure what is in front, rather than " +
				"alt+tab, whose result depends on window order. For text use Type. Pass waitMs and snapshot to see the effect in the " +
				"same call. Not idempotent. Returns 'Executed shortcut: <keys>'." + lockedNote,
			schema: object([]string{"keys"}, map[string]any{
				"keys":     strProp("Keys joined with '+', case-insensitive, for example 'ctrl+c', 'ctrl+shift+esc', 'alt+tab', 'win+r', 'f5', 'enter'."),
				"waitMs":   intProp(waitMsDesc),
				"snapshot": boolProp(snapshotDesc),
			}),
		},
		{
			name: "FocusWindow", title: "FocusWindow", serialized: true, idempotent: true, run: focusWindow,
			description: "Bring a window to the foreground, by its handle from Snapshot or by the closest title. Use it before Type or Shortcut " +
				"so input goes to the right window, and to move away from an administrator window that blocks input. " +
				"Returns 'Focused window handle=H title=...'. When no title matches well enough it answers 'No window matching ...' " +
				"(not an error) and nothing changes; Windows may also refuse, which answers 'Failed to focus: ...'. Fails while the session is locked.",
			schema: object(nil, map[string]any{
				"title":  strProp("Part of the window title, matched loosely (the best match needs a score of 50 out of 100). Ignored when handle is given."),
				"handle": intProp("Exact window handle, the number in brackets in Snapshot's window list. Wins over title."),
			}),
		},
		{
			name: "Wait", title: "Wait", readOnly: true, run: wait,
			description: "Pause for a fixed time and answer 'Waited Ns'. It does not watch the screen or wait for a condition: " +
				"afterwards call Snapshot to check whether the application finished starting or the download ended, and wait again " +
				"if not. Prefer several short waits of 2 to 10 seconds checked with Snapshot over one long wait, because the request " +
				"stays open the whole time; use a fraction such as 0.5 for a menu or animation to settle. If the client cancels the " +
				"request the wait stops early with an error. To pause after Click, Type or Shortcut, pass waitMs (and snapshot) to " +
				"that tool instead, which saves a call. It works while the session is locked.",
			schema: object(nil, map[string]any{"seconds": numProp("Seconds to wait, 0 to 300, fractions allowed (default 1).")}),
		},
		{
			name: "GetSystemInfo", title: "GetSystemInfo", readOnly: true, run: systemInfo,
			description: "Read the Windows PC's CPU, memory, disk, network and uptime, and whether the session is locked, as text and as " +
				"structured content (summary, session.locked). The cheapest way to learn the lock state before input tools; it works while locked.",
			schema: object(nil, map[string]any{}),
			outputSchema: object([]string{"summary", "session"}, map[string]any{
				"summary": strProp("Formatted system summary (CPU, memory, disk, network, uptime)."),
				"session": object([]string{"locked", "state", "desktop"}, map[string]any{
					"locked":  map[string]any{"type": "boolean", "description": "Whether the Windows session is locked."},
					"state":   strProp("Session state: unlocked or LOCKED."),
					"desktop": strProp("Active input desktop name."),
				}),
			}),
		},
	}
}

// parseRegion reads "x,y,width,height"; an empty string means the whole capture area.
func parseRegion(s string) (*desktop.Region, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return nil, fmt.Errorf("region must be x,y,width,height, got %q", s)
	}
	var v [4]int
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil, fmt.Errorf("region must be x,y,width,height, got %q", s)
		}
		v[i] = n
	}
	if v[2] <= 0 || v[3] <= 0 {
		return nil, fmt.Errorf("region width and height must be positive, got %q", s)
	}
	return &desktop.Region{X: v[0], Y: v[1], Width: v[2], Height: v[3]}, nil
}

// snapshot returns the screenshot (once) and the text summary of windows and controls.
func snapshot(ctx context.Context, e *Env, a Args) (result, error) {
	quality, err := a.Int("quality", defaultQuality)
	if err != nil {
		return result{}, err
	}
	maxWidth, err := a.Int("max_width", 0)
	if err != nil {
		return result{}, err
	}
	monitor, err := a.Int("monitor", 0)
	if err != nil {
		return result{}, err
	}
	if quality < 1 || quality > 100 {
		return result{}, fmt.Errorf("quality must be between 1 and 100, got %d", quality)
	}
	region, err := parseRegion(a.String("region", ""))
	if err != nil {
		return result{}, err
	}
	var res result
	if a.Bool("use_vision", true) {
		img, err := e.Desktop.Screenshot(desktop.ScreenshotOptions{Quality: quality, MaxWidth: maxWidth, Monitor: monitor, Region: region})
		if err != nil {
			return result{}, err
		}
		res.images = [][]byte{img}
	}
	windows, err := e.Desktop.Windows()
	if err != nil {
		return result{}, err
	}
	var b strings.Builder
	if s := e.Desktop.SessionState(); s.Locked {
		fmt.Fprintf(&b, "**Session: LOCKED** (input desktop: %s). The image shows the lock screen; the window list below is stale and input tools will fail.\n\n", s.Desktop)
	}
	fmt.Fprintf(&b, "**System Language:** %s\n\n**Windows:**", e.Desktop.SystemLanguage())
	for _, w := range windows {
		fmt.Fprintf(&b, "\n  [%d] %s (%dx%d at %d,%d)", w.Handle, w.Title, w.Width(), w.Height(), w.Left, w.Top)
	}
	elements, err := e.Desktop.Elements()
	if err != nil {
		return result{}, err
	}
	if len(elements) > 0 {
		b.WriteString("\n\n**Interactive Elements (foreground window):**")
		for i, el := range elements {
			if i == maxElements {
				break
			}
			label := el.Text
			if label == "" {
				label = el.Class
			}
			fmt.Fprintf(&b, "\n  [%d] %s — center (%d,%d)", el.Index, label, (el.Left+el.Right)/2, (el.Top+el.Bottom)/2)
		}
	}
	res.text = b.String()
	return res, nil
}

// click presses a mouse button at a point, or only hovers.
func click(_ context.Context, e *Env, a Args) (result, error) {
	if err := needInput(e); err != nil {
		return result{}, err
	}
	x, err := a.RequireInt("x")
	if err != nil {
		return result{}, err
	}
	y, err := a.RequireInt("y")
	if err != nil {
		return result{}, err
	}
	button, action := a.String("button", "left"), a.String("action", "click")
	if !allowedBt[button] {
		return result{}, fmt.Errorf("button must be left, right or middle, got %q", button)
	}
	switch action {
	case "click", "double", "hover":
	default:
		return result{}, fmt.Errorf("action must be click, double or hover, got %q", action)
	}
	if err := e.Desktop.Click(x, y, button, action); err != nil {
		return result{}, err
	}
	switch action {
	case "hover":
		return result{text: fmt.Sprintf("Hovered at (%d,%d)", x, y)}, nil
	case "double":
		return result{text: fmt.Sprintf("Double-clicked %s at (%d,%d)", button, x, y)}, nil
	}
	return result{text: fmt.Sprintf("Clicked %s at (%d,%d)", button, x, y)}, nil
}

// typeText types text, optionally after clicking and clearing the field.
func typeText(ctx context.Context, e *Env, a Args) (result, error) {
	if err := needInput(e); err != nil {
		return result{}, err
	}
	text, err := a.RequireString("text")
	if err != nil {
		return result{}, err
	}
	x, err := a.Int("x", 0)
	if err != nil {
		return result{}, err
	}
	y, err := a.Int("y", 0)
	if err != nil {
		return result{}, err
	}
	method := a.String("method", string(desktop.TypePaste))
	if method != string(desktop.TypePaste) && method != string(desktop.TypeKeys) {
		return result{}, fmt.Errorf("method must be paste or keys, got %q", method)
	}
	if n := utf8.RuneCountInString(text); n > maxTypeChars {
		return result{}, fmt.Errorf("text is %d characters; the limit is %d", n, maxTypeChars)
	}
	if x != 0 || y != 0 {
		if err := e.Desktop.Click(x, y, "left", "click"); err != nil {
			return result{}, err
		}
		if err := e.Sleep(ctx, typeSettleDelay); err != nil {
			return result{}, err
		}
	}
	if a.Bool("clear", false) {
		if err := e.Desktop.Hotkey([]string{"ctrl", "a"}); err != nil {
			return result{}, err
		}
		if err := e.Desktop.PressKey("delete"); err != nil {
			return result{}, err
		}
		if err := e.Sleep(ctx, 50*time.Millisecond); err != nil {
			return result{}, err
		}
	}
	if err := e.Desktop.TypeText(text, desktop.TypeMode(method)); err != nil {
		return result{}, err
	}
	if a.Bool("press_enter", false) {
		if err := e.Desktop.PressKey("enter"); err != nil {
			return result{}, err
		}
	}
	return result{text: fmt.Sprintf("Typed %d chars", utf8.RuneCountInString(text))}, nil
}

// move moves the pointer or drags to a point.
func move(_ context.Context, e *Env, a Args) (result, error) {
	if err := needInput(e); err != nil {
		return result{}, err
	}
	x, err := a.RequireInt("x")
	if err != nil {
		return result{}, err
	}
	y, err := a.RequireInt("y")
	if err != nil {
		return result{}, err
	}
	startX, err := a.Int("start_x", 0)
	if err != nil {
		return result{}, err
	}
	startY, err := a.Int("start_y", 0)
	if err != nil {
		return result{}, err
	}
	seconds, err := a.Float("duration", 0.3)
	if err != nil {
		return result{}, err
	}
	if seconds < 0 || seconds > 30 {
		return result{}, fmt.Errorf("duration must be between 0 and 30 seconds, got %v", seconds)
	}
	d := time.Duration(seconds * float64(time.Second))
	if a.Bool("drag", false) {
		if err := e.Desktop.Drag(startX, startY, startX != 0 || startY != 0, x, y, d); err != nil {
			return result{}, err
		}
		return result{text: fmt.Sprintf("Dragged to (%d,%d)", x, y)}, nil
	}
	if err := e.Desktop.MoveTo(x, y, d); err != nil {
		return result{}, err
	}
	return result{text: fmt.Sprintf("Moved to (%d,%d)", x, y)}, nil
}

// scroll turns the wheel, first moving to a point when one is given.
func scroll(_ context.Context, e *Env, a Args) (result, error) {
	if err := needInput(e); err != nil {
		return result{}, err
	}
	amount, err := a.RequireInt("amount")
	if err != nil {
		return result{}, err
	}
	x, err := a.Int("x", 0)
	if err != nil {
		return result{}, err
	}
	y, err := a.Int("y", 0)
	if err != nil {
		return result{}, err
	}
	if x != 0 || y != 0 {
		if err := e.Desktop.MoveTo(x, y, 0); err != nil {
			return result{}, err
		}
	}
	horizontal := a.Bool("horizontal", false)
	if err := e.Desktop.Scroll(amount, horizontal); err != nil {
		return result{}, err
	}
	direction := "vertically"
	if horizontal {
		direction = "horizontally"
	}
	return result{text: fmt.Sprintf("Scrolled %d %s", amount, direction)}, nil
}

// shortcut presses a key combination such as ctrl+c.
func shortcut(_ context.Context, e *Env, a Args) (result, error) {
	if err := needInput(e); err != nil {
		return result{}, err
	}
	keys, err := a.RequireString("keys")
	if err != nil {
		return result{}, err
	}
	var parts []string
	for _, k := range strings.Split(strings.ToLower(keys), "+") {
		if k = strings.TrimSpace(k); k != "" {
			parts = append(parts, k)
		}
	}
	if len(parts) == 0 {
		return result{}, errors.New("keys is empty")
	}
	if err := e.Desktop.Hotkey(parts); err != nil {
		return result{}, err
	}
	return result{text: "Executed shortcut: " + keys}, nil
}

// focusWindow brings a window to the front by handle, or by the best fuzzy title match.
func focusWindow(_ context.Context, e *Env, a Args) (result, error) {
	if err := needUnlocked(e); err != nil {
		return result{}, err
	}
	title := a.String("title", "")
	handle, err := a.Int("handle", 0)
	if err != nil {
		return result{}, err
	}
	target := int64(handle)
	if target == 0 && title != "" {
		windows, err := e.Desktop.Windows()
		if err != nil {
			return result{}, err
		}
		best := 0
		for _, w := range windows {
			if score := fuzzy.PartialRatio(title, w.Title); score > best {
				best, target = score, w.Handle
			}
		}
		if best < minFocusScore {
			return result{text: fmt.Sprintf("No window matching '%s' (best score %d)", title, best)}, nil
		}
	}
	if target == 0 {
		return result{text: "No window found"}, nil
	}
	got, err := e.Desktop.Focus(target)
	if err != nil {
		return result{text: fmt.Sprintf("Failed to focus: %v", err)}, nil
	}
	return result{text: fmt.Sprintf("Focused window handle=%d title='%s'", target, got)}, nil
}

// wait pauses for the given seconds, up to a cap.
func wait(ctx context.Context, e *Env, a Args) (result, error) {
	seconds, err := a.Float("seconds", 1.0)
	if err != nil {
		return result{}, err
	}
	if seconds < 0 || time.Duration(seconds*float64(time.Second)) > maxWait {
		return result{}, fmt.Errorf("seconds must be between 0 and %d, got %v", int(maxWait.Seconds()), seconds)
	}
	if err := e.Sleep(ctx, time.Duration(seconds*float64(time.Second))); err != nil {
		return result{}, err
	}
	return result{text: fmt.Sprintf("Waited %gs", seconds)}, nil
}

// systemInfo reports CPU, memory, disk, network and uptime.
func systemInfo(_ context.Context, e *Env, _ Args) (result, error) {
	text, err := e.Desktop.SystemInfo()
	if err != nil {
		return result{}, err
	}
	s := e.Desktop.SessionState()
	state := "unlocked"
	if s.Locked {
		state = "LOCKED"
	}
	structured := map[string]any{
		"summary": text,
		"session": map[string]any{
			"locked":  s.Locked,
			"state":   state,
			"desktop": s.Desktop,
		},
	}
	return result{
		text:       fmt.Sprintf("%s\n**Session:** %s (input desktop: %s)", text, state, s.Desktop),
		structured: structured,
	}, nil
}

// outputSchemaField keeps a missing schema out of tools/list: a nil map stored in the SDK's any field is sent as
// "outputSchema": null, and strict clients (Claude Code) then reject the whole list.
func outputSchemaField(schema map[string]any) any {
	if schema == nil {
		return nil
	}
	return schema
}
