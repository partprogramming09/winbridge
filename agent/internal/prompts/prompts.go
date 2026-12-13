// Package prompts registers MCP prompts built from the current host state.
package prompts

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/jobs"
	"github.com/partprogramming09/winbridge/agent/internal/tools"
)

// Options holds the host capabilities used to choose which prompts to expose and to render them on each prompts/get.
type Options struct {
	Jobs      tools.JobsRunner
	Files     tools.FilesRunner
	FileRoots []string
}

// Names lists the prompts supported by the current host configuration, sorted, without registering them.
func Names(o Options) []string {
	var names []string

	names = append(names, "ui-check")

	if o.Jobs != nil {
		if list, err := o.Jobs.List(); err == nil && len(list) > 0 {
			names = append(names, "remote-build")
		}
	}

	if o.Files != nil {
		names = append(names, "log-debug")
	}

	sort.Strings(names)
	return names
}

// Register adds the prompts supported by the current host configuration and returns their sorted names.
func Register(s *mcp.Server, o Options) []string {
	names := Names(o)
	for _, name := range names {
		switch name {
		case "ui-check":
			registerUICheck(s, o)
		case "remote-build":
			registerRemoteBuild(s, o)
		case "log-debug":
			registerLogDebug(s, o)
		}
	}
	return names
}

func registerUICheck(s *mcp.Server, o Options) {
	s.AddPrompt(&mcp.Prompt{
		Name:        "ui-check",
		Title:       "UI check",
		Description: "Focus a window, act with waitMs and snapshot:true, and verify the result on screen.",
		Arguments: []*mcp.PromptArgument{
			{Name: "app", Description: "Window title or substring to focus; put it in quotes if it has spaces.", Required: false},
			{Name: "goal", Description: "Optional goal or state to verify; put it in quotes if it has spaces.", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		app := strings.TrimSpace(req.Params.Arguments["app"])
		goal := oneLine(req.Params.Arguments["goal"])

		var b strings.Builder
		if app != "" {
			fmt.Fprintf(&b, "Check the UI of %q on the Windows host:\n", app)
		} else {
			b.WriteString("Check the UI of a window on the Windows host:\n")
		}
		if goal != "" {
			fmt.Fprintf(&b, "Goal: %s\n", goal)
		}
		b.WriteString("\nSteps:\n")
		if app != "" {
			fmt.Fprintf(&b, "1. Call FocusWindow for %q.\n", app)
			b.WriteString("2. Call Snapshot to inspect the current screen state.\n")
		} else {
			b.WriteString("1. Call Snapshot to see which window is in front.\n")
			b.WriteString("2. Pick the window to check from the snapshot (ask the user if it is unclear), then call FocusWindow.\n")
		}
		b.WriteString("3. Perform the needed Click, Type or Shortcut actions with waitMs and snapshot:true so each action waits and returns a fresh screenshot.\n")
		b.WriteString("4. Verify the expected result in the returned screenshot.\n")
		b.WriteString("5. If Snapshot shows the Windows session is locked or an input tool fails because the session is locked, stop immediately and report that the session is locked.\n")

		if o.Jobs != nil {
			if apps, err := o.Jobs.Apps(); err == nil && len(apps) > 0 {
				b.WriteString("\nHost apps available via SubmitJob job=app-run:\n")
				for _, a := range apps {
					if a.Description != "" {
						fmt.Fprintf(&b, "- %s: %s\n", oneLine(a.Name), oneLine(a.Description))
					} else {
						fmt.Fprintf(&b, "- %s\n", oneLine(a.Name))
					}
				}
			}
		}

		desc := "UI check workflow"
		if app != "" {
			desc += " for " + app
		}
		return userPrompt(desc, b.String()), nil
	})
}

func registerRemoteBuild(s *mcp.Server, o Options) {
	s.AddPrompt(&mcp.Prompt{
		Name:        "remote-build",
		Title:       "Remote build",
		Description: "Run an allowed host job, wait for completion, and inspect its log for the first error.",
		Arguments: []*mcp.PromptArgument{
			{Name: "job", Description: "Allowed job name from ListJobs.", Required: false},
			{Name: "params", Description: "Optional K=V parameters separated by spaces; put them in quotes if they have spaces.", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		jobName := strings.TrimSpace(req.Params.Arguments["job"])
		params := oneLine(req.Params.Arguments["params"])

		list, err := o.Jobs.List()
		if err != nil {
			return nil, fmt.Errorf("list host jobs: %w", err)
		}

		var b strings.Builder
		if jobName == "" {
			b.WriteString("No job given.\n\n")
			b.WriteString("Ask the user which job to run, then follow these steps with it.\n\n")
			writeJobList(&b, list)
			b.WriteString("\nSteps:\n")
			b.WriteString("1. Call SubmitJob with the chosen job name.\n")
			b.WriteString("2. Call WaitJob with the returned id until the job finishes (repeat if still running).\n")
			b.WriteString("3. Call JobStatus or WaitJob with a low limit and find the first error in the log. To see more, read the resource winbridge://jobs/<id>/log (tail of stdout); stderr comes in the Stderr field of JobStatus.\n")
			return userPrompt("Remote build workflow", b.String()), nil
		}

		var matched *jobs.Job
		for i := range list {
			if list[i].Name == jobName {
				matched = &list[i]
				break
			}
		}

		b.Reset()
		if matched == nil {
			fmt.Fprintf(&b, "Job %q does not exist on this host.\n\n", jobName)
			writeJobList(&b, list)
			return userPrompt("Unknown host job "+jobName, b.String()), nil
		}

		fmt.Fprintf(&b, "Run host job %q:\n", matched.Name)
		if matched.Description != "" {
			fmt.Fprintf(&b, "Description: %s\n", oneLine(matched.Description))
		}
		if params != "" {
			fmt.Fprintf(&b, "Requested params: %s\n", params)
		}
		if len(matched.Params) > 0 {
			b.WriteString("Parameters (name: regex the value must match):\n")
			keys := make([]string, 0, len(matched.Params))
			for k := range matched.Params {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "- %s: %s\n", k, matched.Params[k])
			}
		}
		if matched.TimeoutS > 0 {
			fmt.Fprintf(&b, "Time limit: %d s\n", matched.TimeoutS)
		}
		b.WriteString("\nSteps:\n")
		fmt.Fprintf(&b, "1. Call SubmitJob with job=%q", matched.Name)
		if params != "" {
			b.WriteString(" and args as an object by parameter name, built from the requested K=V params")
		}
		b.WriteString(".\n")
		b.WriteString("2. Call WaitJob with the returned id until the job finishes (repeat if still running).\n")
		b.WriteString("3. Call JobStatus or WaitJob with a low limit and find the first error in the log. To see more, read the resource winbridge://jobs/<id>/log (tail of stdout); stderr comes in the Stderr field of JobStatus.\n\n")
		writeJobList(&b, list)

		return userPrompt("Remote build workflow for "+matched.Name, b.String()), nil
	})
}

// registerLogDebug exposes the log recipe. The path argument is optional because
// some clients split command arguments on spaces, so asking for a long path in the
// command fails; a bare file name is looked up in the readable folders instead.
func registerLogDebug(s *mcp.Server, o Options) {
	s.AddPrompt(&mcp.Prompt{
		Name:        "log-debug",
		Title:       "Log debug",
		Description: "Inspect the tail of a log file inside the configured readable folders.",
		Arguments: []*mcp.PromptArgument{
			{Name: "path", Description: "Absolute path, or just a file name to look up in the readable folders; put it in quotes if it has spaces.", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		path := strings.TrimSpace(req.Params.Arguments["path"])

		var b strings.Builder
		switch {
		case path == "":
			b.WriteString("No file given.\n\n")
			if len(o.FileRoots) == 0 {
				b.WriteString("No readable folders are configured.\n")
				return userPrompt("Log inspection workflow", b.String()), nil
			}
			writeReadableFolders(&b, o.FileRoots)
			b.WriteString("\nSteps:\n")
			b.WriteString("1. Call ListFiles on each configured readable folder.\n")
			b.WriteString("2. Pick the most recently modified file (prefer .log).\n")
			b.WriteString("3. Call ReadFile on it with tail_bytes 16384.\n")
			b.WriteString("4. If ReadFile refuses the path, stop and say it is outside the configured readable folders.\n")
			b.WriteString("5. Identify the first error or stack trace and summarize the root cause.\n")
			return userPrompt("Log inspection workflow", b.String()), nil

		case path != "." && path != ".." && !strings.ContainsAny(path, `\/:`):
			fmt.Fprintf(&b, "Look for a file named %q:\n\n", path)
			if len(o.FileRoots) == 0 {
				b.WriteString("No readable folders are configured.\n")
				return userPrompt("Log inspection workflow for "+path, b.String()), nil
			}
			writeReadableFolders(&b, o.FileRoots)
			b.WriteString("\nSteps:\n")
			b.WriteString("1. Call ListFiles on each configured readable folder and find it.\n")
			b.WriteString("2. Call ReadFile on the full path with tail_bytes 16384.\n")
			b.WriteString("3. If ReadFile refuses the path, stop and say it is outside the configured readable folders.\n")
			b.WriteString("4. Identify the first error or stack trace and summarize the root cause.\n")
			return userPrompt("Log inspection workflow for "+path, b.String()), nil

		default:
			fmt.Fprintf(&b, "Inspect log file %q:\n", path)
			if len(o.FileRoots) > 0 {
				b.WriteString("\nConfigured readable folders:\n")
				for _, r := range o.FileRoots {
					fmt.Fprintf(&b, "- %s\n", r)
				}
			}
			b.WriteString("\nSteps:\n")
			fmt.Fprintf(&b, "1. Call ReadFile on %q with tail_bytes (for example 16384) to read the end of the log.\n", path)
			b.WriteString("2. If ReadFile refuses the path, stop and say it is outside the configured readable folders.\n")
			b.WriteString("3. Identify the first error or stack trace and summarize the root cause.\n")
			return userPrompt("Log inspection workflow for "+path, b.String()), nil
		}
	})
}

func writeReadableFolders(b *strings.Builder, roots []string) {
	b.WriteString("Configured readable folders:\n")
	for _, r := range roots {
		fmt.Fprintf(b, "- %s\n", r)
	}
}

// userPrompt flattens desc because clients show or inject it as context, and it may carry an argument.
func userPrompt(desc, text string) *mcp.GetPromptResult {
	return &mcp.GetPromptResult{
		Description: oneLine(desc),
		Messages: []*mcp.PromptMessage{
			{
				Role:    "user",
				Content: &mcp.TextContent{Text: text},
			},
		},
	}
}

func writeJobList(b *strings.Builder, list []jobs.Job) {
	b.WriteString("Available host jobs:\n")
	for _, j := range list {
		if j.Description != "" {
			fmt.Fprintf(b, "- %s (%s)\n", oneLine(j.Name), oneLine(j.Description))
		} else {
			fmt.Fprintf(b, "- %s\n", j.Name)
		}
	}
}

// oneLine collapses line breaks so a value cannot add steps or headings to the recipe text.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
