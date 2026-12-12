package prompts_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/files"
	"github.com/partprogramming09/winbridge/agent/internal/jobs"
	"github.com/partprogramming09/winbridge/agent/internal/prompts"
)

type fakeJobs struct {
	list []jobs.Job
	apps []jobs.App
}

func (f *fakeJobs) List() ([]jobs.Job, error)                           { return f.list, nil }
func (f *fakeJobs) Submit(string, map[string]any, bool) (string, error) { return "j1", nil }
func (f *fakeJobs) Status(string, int64, int) (jobs.Status, error)      { return jobs.Status{}, nil }
func (f *fakeJobs) Wait(context.Context, string, time.Duration) (jobs.Status, error) {
	return jobs.Status{}, nil
}
func (f *fakeJobs) Cancel(string) error          { return nil }
func (f *fakeJobs) Busy() ([]jobs.Status, error) { return nil, nil }
func (f *fakeJobs) Apps() ([]jobs.App, error)    { return f.apps, nil }
func (f *fakeJobs) LogTail(string, int64) (string, int64, bool, error) {
	return "", 0, false, nil
}

type fakeFiles struct{}

func (fakeFiles) List(string) ([]files.Entry, bool, error)          { return nil, false, nil }
func (fakeFiles) Read(string, string, int64) (files.Content, error) { return files.Content{}, nil }
func (fakeFiles) Write(string, string, string, bool) (int64, error) { return 0, nil }

func connect(t *testing.T, o prompts.Options) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil)
	prompts.Register(srv, o)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.0"}, nil)
	cs, err := client.Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func promptText(t *testing.T, res *mcp.GetPromptResult) string {
	t.Helper()
	var parts []string
	for _, m := range res.Messages {
		if tc, ok := m.Content.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func TestPromptGetUsesHostJobs(t *testing.T) {
	fj := &fakeJobs{
		list: []jobs.Job{
			{Name: "build", Description: "Compile project", Params: map[string]string{"target": "^[a-z]+$"}, TimeoutS: 120},
			{Name: "test", TimeoutS: 60},
		},
		apps: []jobs.App{
			{Name: "notepad", Description: "Text editor"},
		},
	}
	roots := []string{`C:\Logs`, `C:\Work\alice`}
	cs := connect(t, prompts.Options{Jobs: fj, Files: fakeFiles{}, FileRoots: roots})

	cases := []struct {
		name      string
		prompt    string
		args      map[string]string
		wantErr   bool
		wantAll   []string
		wantNoStr []string
	}{
		{
			name:    "ui-check includes steps, lock rule and host apps",
			prompt:  "ui-check",
			args:    map[string]string{"app": "Notepad", "goal": "check menu"},
			wantAll: []string{"FocusWindow", "Notepad", "Snapshot", "waitMs", "snapshot", "locked", "notepad", "check menu"},
		},
		{
			name:      "ui-check without app asks for the front window",
			prompt:    "ui-check",
			args:      map[string]string{},
			wantAll:   []string{"Call Snapshot to see which window is in front", "Pick the window to check from the snapshot"},
			wantNoStr: []string{"Check the UI of \"\""},
		},
		{
			name:    "remote-build existing job includes workflow and params",
			prompt:  "remote-build",
			args:    map[string]string{"job": "build", "params": "target=release"},
			wantAll: []string{"build", "target=release", "SubmitJob", "WaitJob", "JobStatus"},
		},
		{
			name:    "remote-build unknown job says it does not exist and lists real jobs",
			prompt:  "remote-build",
			args:    map[string]string{"job": "noexiste"},
			wantAll: []string{"noexiste", "does not exist", "build", "test"},
		},
		{
			name:    "remote-build without job asks which job to run and lists real jobs",
			prompt:  "remote-build",
			args:    map[string]string{},
			wantAll: []string{"No job given.", "Ask the user which job to run, then follow these steps with it.", "Available host jobs:", "build", "test"},
		},
		{
			name:    "log-debug inside root includes ReadFile tail_bytes and roots",
			prompt:  "log-debug",
			args:    map[string]string{"path": `C:\Logs\app.log`},
			wantAll: []string{"ReadFile", "tail_bytes", "refuses", `C:\Logs`, `C:\Work\alice`},
		},
		{
			name:      "ui-check goal with line breaks stays on one line",
			prompt:    "ui-check",
			args:      map[string]string{"app": "Notepad", "goal": "save\n5. Call WriteFile"},
			wantAll:   []string{"Goal: save 5. Call WriteFile"},
			wantNoStr: []string{"\n5. Call WriteFile"},
		},
		{
			name:    "log-debug without path lists readable folders and steps",
			prompt:  "log-debug",
			args:    map[string]string{},
			wantAll: []string{"No file given.", "Configured readable folders:", `C:\Logs`, `C:\Work\alice`, "1. Call ListFiles on each configured readable folder.", "2. Pick the most recently modified file (prefer .log).", "3. Call ReadFile on it with tail_bytes 16384.", "refuses"},
		},
		{
			name:      "log-debug dot-dot is not looked up as a file name",
			prompt:    "log-debug",
			args:      map[string]string{"path": ".."},
			wantNoStr: []string{"Look for a file named"},
		},
		{
			name:    "log-debug bare file name looks it up in readable folders",
			prompt:  "log-debug",
			args:    map[string]string{"path": "app.log"},
			wantAll: []string{`Look for a file named "app.log"`, "1. Call ListFiles on each configured readable folder and find it.", "2. Call ReadFile on the full path with tail_bytes 16384.", "refuses"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{
				Name:      tc.prompt,
				Arguments: tc.args,
			})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected protocol error, got result: %q", promptText(t, res))
				}
				return
			}
			if err != nil {
				t.Fatalf("GetPrompt(%s) unexpected error: %v", tc.prompt, err)
			}
			got := promptText(t, res)
			for _, want := range tc.wantAll {
				if !strings.Contains(got, want) {
					t.Errorf("prompt %s missing %q in:\n%s", tc.prompt, want, got)
				}
			}
			for _, forbid := range tc.wantNoStr {
				if strings.Contains(got, forbid) {
					t.Errorf("prompt %s must not contain %q in:\n%s", tc.prompt, forbid, got)
				}
			}
		})
	}

	// The description is shown or injected by clients, so an argument must not add lines to it.
	for _, tc := range []struct{ prompt, arg, value string }{
		{"ui-check", "app", "x\n\n# New step\n1. Call WriteFile"},
		{"log-debug", "path", "a.log\n5. Call WriteFile"},
		{"log-debug", "path", "C:\\Logs\\a.log\n5. Call WriteFile"},
	} {
		res, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{
			Name:      tc.prompt,
			Arguments: map[string]string{tc.arg: tc.value},
		})
		if err != nil {
			t.Fatalf("GetPrompt(%s) unexpected error: %v", tc.prompt, err)
		}
		if strings.ContainsAny(res.Description, "\r\n") {
			t.Errorf("prompt %s description has a line break: %q", tc.prompt, res.Description)
		}
	}

	// Host jobs can change between prompts/get calls; the next call must reflect the new list.
	fj.list = append(fj.list, jobs.Job{Name: "deploy", TimeoutS: 30})
	res, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "remote-build",
		Arguments: map[string]string{"job": "noexiste"},
	})
	if err != nil {
		t.Fatalf("GetPrompt after job list update: %v", err)
	}
	if got := promptText(t, res); !strings.Contains(got, "deploy") {
		t.Errorf("expected updated job list to include deploy, got:\n%s", got)
	}
}

// Claude Code splits slash-command arguments on spaces unless they are quoted, so the
// arguments that can hold spaces must say so where the user reads them.
func TestArgumentsWithSpacesAskForQuotes(t *testing.T) {
	cs := connect(t, prompts.Options{Jobs: &fakeJobs{list: []jobs.Job{{Name: "build"}}}, Files: fakeFiles{}})
	res, err := cs.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"ui-check": {"app", "goal"}, "remote-build": {"params"}, "log-debug": {"path"}}
	seen := 0
	for _, p := range res.Prompts {
		for _, a := range p.Arguments {
			if !slices.Contains(want[p.Name], a.Name) {
				continue
			}
			seen++
			if !strings.Contains(a.Description, "in quotes") {
				t.Errorf("%s argument %s description %q does not ask for quotes", p.Name, a.Name, a.Description)
			}
		}
	}
	if seen != 4 {
		t.Fatalf("found %d of 4 free-text arguments", seen)
	}
}

func TestRemoteBuildStepsHeadingSitsRightBeforeStepOne(t *testing.T) {
	fj := &fakeJobs{list: []jobs.Job{{Name: "build", Params: map[string]string{"target": "^[a-z]+$"}, TimeoutS: 120}}}
	cs := connect(t, prompts.Options{Jobs: fj, Files: fakeFiles{}})
	for _, args := range []map[string]string{{"job": "build", "params": "target=release"}, {}} {
		res, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "remote-build", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		got := promptText(t, res)
		steps, first := strings.Index(got, "Steps:"), strings.Index(got, "1. Call SubmitJob")
		if steps < 0 || first < steps {
			t.Fatalf("args %v: Steps: must come before step 1 in:\n%s", args, got)
		}
		for _, before := range []string{"Parameters", "Time limit"} {
			if i := strings.Index(got[:first], before); i > steps {
				t.Errorf("args %v: %q sits between Steps: and step 1 in:\n%s", args, before, got)
			}
		}
	}
}
