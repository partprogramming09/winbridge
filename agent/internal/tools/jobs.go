package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/jobs"
)

const (
	defaultWaitJob = 60
	maxWaitJob     = 120
)

// JobsRunner reaches the elevated job runner through its folder; a nil runner means the job tools do not exist.
type JobsRunner interface {
	List() ([]jobs.Job, error)
	Submit(job string, args map[string]any, queue bool) (string, error)
	Status(id string, offset int64, limit int) (jobs.Status, error)
	Wait(ctx context.Context, id string, timeout time.Duration) (jobs.Status, error)
	Cancel(id string) error
	Busy() ([]jobs.Status, error)
	Apps() ([]jobs.App, error)
	LogTail(id string, max int64) (text string, size int64, truncated bool, err error)
}

const (
	logURIPrefix = "winbridge://jobs/"
	logURISuffix = "/log"
	maxLogTail   = 256 << 10
)

func logURI(id string) string { return logURIPrefix + id + logURISuffix }

// readJobLog serves winbridge://jobs/{id}/log. The id is cut out of the URI by hand and validated by the store.
func readJobLog(e *Env) mcp.ResourceHandler {
	return func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		if !strings.HasPrefix(uri, logURIPrefix) || !strings.HasSuffix(uri, logURISuffix) || len(uri) < len(logURIPrefix)+len(logURISuffix) {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		id := uri[len(logURIPrefix) : len(uri)-len(logURISuffix)]
		body, size, truncated, err := e.Jobs.LogTail(id, maxLogTail)
		if err != nil {
			return nil, fmt.Errorf("job log: %w", err)
		}
		if truncated {
			body = fmt.Sprintf("[truncated: showing last %d of %d bytes]\n%s", len(body), size, body)
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "text/plain", Text: body}}}, nil
	}
}

// JobToolNames are the tools registered when the jobs folder is configured.
var JobToolNames = []string{"ListJobs", "SubmitJob", "JobStatus", "WaitJob", "CancelJob"}

// registerJobs adds the five job tools. They never touch the desktop, so a locked session does not stop them.
func registerJobs(s *mcp.Server, e *Env) {
	no := false
	s.AddResourceTemplate(&mcp.ResourceTemplate{
		Name: "job-log", Title: "Job log", MIMEType: "text/plain", URITemplate: logURIPrefix + "{id}" + logURISuffix,
		Description: "Last 256 KiB of a job's stdout log (stderr is in the Stderr field of JobStatus); the first line says when it was cut.",
	}, readJobLog(e))
	linksLog := map[string]bool{"JobStatus": true, "WaitJob": true}
	add := func(name, title, desc string, readOnly bool, schema, outputSchema map[string]any, run func(ctx context.Context, a Args) (any, error)) {
		s.AddTool(&mcp.Tool{
			Name: name, Description: desc, InputSchema: schema, OutputSchema: outputSchemaField(outputSchema),
			Annotations: &mcp.ToolAnnotations{
				Title: title, ReadOnlyHint: readOnly, IdempotentHint: readOnly || name == "CancelJob", OpenWorldHint: &no, DestructiveHint: boolPtr(!readOnly), // starting or cancelling a job cannot be undone
			},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			a, err := parseArgs(req.Params.Arguments)
			if err == nil {
				var out any
				if out, err = run(ctx, a); err == nil {
					res := text(string(compactJSON(out)), false)
					if outputSchema != nil {
						res.StructuredContent = out
					}
					if id, ok := a["id"].(string); ok && linksLog[name] {
						res.Content = append(res.Content, &mcp.ResourceLink{URI: logURI(id), Name: "job-" + id + "-log", MIMEType: "text/plain"})
					}
					return res, nil
				}
			}
			return text(name+" error: "+err.Error(), true), nil
		})
	}
	idSchema := func(extra map[string]any) map[string]any {
		props := map[string]any{"id": map[string]any{"type": "string", "description": "Job id returned by SubmitJob (also listed under active by ListJobs)."}}
		for k, v := range extra {
			props[k] = v
		}
		return object([]string{"id"}, props)
	}
	listJobsOutput := object([]string{"jobs", "active", "apps"}, map[string]any{
		"jobs":   map[string]any{"type": "array", "description": "Allowed job definitions."},
		"active": map[string]any{"type": "array", "description": "Currently queued or running jobs."},
		"apps":   map[string]any{"type": "array", "description": "Allowed applications for app-run."},
	})
	add("ListJobs", "List jobs",
		"List the jobs the owner allows on the Windows PC, with each parameter's regex, the time limit in seconds and the session (1 desktop, 0 service), the jobs now queued or running, and the applications the app-run job may start (use SubmitJob job=app-run with App and optional AppArgs). Read-only and safe to repeat; works while the session is locked. Call it before SubmitJob: only these jobs and parameters are accepted.",
		true, object(nil, map[string]any{}), listJobsOutput,
		func(ctx context.Context, a Args) (any, error) {
			if err := only(a); err != nil {
				return nil, err
			}
			list, err := e.Jobs.List()
			if err != nil {
				return nil, err
			}
			busy, err := e.Jobs.Busy()
			if err != nil {
				return nil, err
			}
			apps, err := e.Jobs.Apps()
			if list == nil {
				list = []jobs.Job{}
			}
			if busy == nil {
				busy = []jobs.Status{}
			}
			if apps == nil {
				apps = []jobs.App{}
			}
			return map[string]any{"jobs": list, "active": busy, "apps": apps}, err
		})
	add("SubmitJob", "Submit job",
		"Start an allowed job on the Windows PC, such as a build or a test run, and return its id with state queued. Use it for work that takes long or needs no screen; works while the session is locked. Parameters are values for the job's named parameters (see ListJobs), never a command line. Not idempotent: each call starts a new run. If another job is queued or running the call fails with busy and the ids, unless queue is true. Follow it with WaitJob or JobStatus; stop it with CancelJob.",
		false, object([]string{"job"}, map[string]any{
			"job":   map[string]any{"type": "string", "description": "Job name from ListJobs."},
			"args":  map[string]any{"type": "object", "description": "Values for the job's named parameters, for example {\"Config\": \"Release\"}; each must match the regex ListJobs shows. Omit for a job without parameters."},
			"queue": map[string]any{"type": "boolean", "description": "true queues the job behind the active one; false (default) fails with busy while another job is queued or running."},
		}), nil,
		func(ctx context.Context, a Args) (any, error) {
			if err := only(a, "job", "args", "queue"); err != nil {
				return nil, err
			}
			job, err := a.RequireString("job")
			if err != nil {
				return nil, err
			}
			var args map[string]any
			if raw, ok := a["args"]; ok && raw != nil {
				if args, ok = raw.(map[string]any); !ok {
					return nil, errors.New("args must be an object")
				}
			}
			id, err := e.Jobs.Submit(job, args, a.Bool("queue", false))
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": id, "job": job, "state": "queued"}, nil
		})
	jobStatusOutput := map[string]any{
		"type":                 "object",
		"additionalProperties": true,
		"required":             []string{"id", "state"},
		"properties": map[string]any{
			"id":          strProp("Job identifier."),
			"job":         strProp("Job name."),
			"state":       strProp("Job state."),
			"exit_code":   map[string]any{"type": []string{"integer", "null"}, "description": "Process exit code when finished."},
			"error":       strProp("Error message, if any."),
			"log":         strProp("Slice of job output."),
			"next_offset": intProp("Byte offset for the next log slice."),
		},
	}
	add("JobStatus", "Job status",
		"Return at once the state of one job (queued, running, done, failed, timeout, rejected, cancelled), exit code, error and a slice of its log, as JSON and structured content. Read-only and safe to repeat. Read a long log in parts: pass next_offset from the previous answer as offset. To block until the job ends, use WaitJob instead of calling this in a loop. The result links winbridge://jobs/<id>/log, the tail of stdout; stderr is in the Stderr field.",
		true, idSchema(map[string]any{
			"offset": map[string]any{"type": "integer", "description": "Byte offset in the log to start from (default 0); pass the previous next_offset to continue."},
			"limit":  map[string]any{"type": "integer", "description": "Most log bytes to return, up to 40000 (default 8000)."},
		}), jobStatusOutput,
		func(ctx context.Context, a Args) (any, error) {
			if err := only(a, "id", "offset", "limit"); err != nil {
				return nil, err
			}
			id, err := a.RequireString("id")
			if err != nil {
				return nil, err
			}
			offset, err := a.Int("offset", 0)
			if err != nil {
				return nil, err
			}
			limit, err := a.Int("limit", 0)
			if err != nil {
				return nil, err
			}
			return e.Jobs.Status(id, int64(offset), limit)
		})
	add("WaitJob", "Wait for job",
		"Block until a job ends or timeout_s passes, then return the same fields as JobStatus (log from offset 0). If the state is still queued or running, call WaitJob again. Read-only: waiting changes nothing, and a cancelled wait leaves the job running. The result links winbridge://jobs/<id>/log, the tail of stdout; stderr is in the Stderr field.",
		true, idSchema(map[string]any{
			"timeout_s": map[string]any{"type": "integer", "description": "Most seconds to wait, 1 to 120 (default 60)."},
		}), nil,
		func(ctx context.Context, a Args) (any, error) {
			if err := only(a, "id", "timeout_s"); err != nil {
				return nil, err
			}
			id, err := a.RequireString("id")
			if err != nil {
				return nil, err
			}
			secs, err := a.Int("timeout_s", defaultWaitJob)
			if err != nil {
				return nil, err
			}
			if secs < 1 || secs > maxWaitJob {
				return nil, errors.New("timeout_s must be between 1 and 120")
			}
			if _, err := e.Jobs.Wait(ctx, id, time.Duration(secs)*time.Second); err != nil {
				return nil, err
			}
			return e.Jobs.Status(id, 0, 0)
		})
	add("CancelJob", "Cancel job",
		"Stop a queued or running job and every process it started; its partial work is not undone. Repeating it on the same id changes nothing more. The state becomes cancelled; confirm it with JobStatus. To wait for a normal end instead, use WaitJob.",
		false, idSchema(nil), nil,
		func(ctx context.Context, a Args) (any, error) {
			if err := only(a, "id"); err != nil {
				return nil, err
			}
			id, err := a.RequireString("id")
			if err != nil {
				return nil, err
			}
			if err := e.Jobs.Cancel(id); err != nil {
				return nil, err
			}
			return map[string]any{"id": id, "requested": "cancel"}, nil
		})
}
