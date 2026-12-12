package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/partprogramming09/winbridge/agent/internal/desktop"
)

// imageCount counts the image parts of a result.
func imageCount(r *mcp.CallToolResult) int {
	n := 0
	for _, c := range r.Content {
		if _, ok := c.(*mcp.ImageContent); ok {
			n++
		}
	}
	return n
}

func TestAfterWaitsAndCapturesOnRequest(t *testing.T) {
	fake := &desktop.Fake{Image: []byte("jpeg")}
	e := NewEnv(fake)
	var waited time.Duration
	e.Sleep = func(_ context.Context, d time.Duration) error { waited = d; return nil }
	res := call(context.Background(), e, specNamed(t, "Click"), []byte(`{"x":10,"y":10,"waitMs":500,"snapshot":true}`))
	if waited != 500*time.Millisecond {
		t.Fatalf("slept %s, want 500ms", waited)
	}
	if res.IsError {
		t.Fatalf("click failed: %s", textOf(res))
	}
	if got := textOf(res); !strings.Contains(got, "Clicked left at (10,10)") {
		t.Errorf("text misses the action: %q", got)
	}
	if got := imageCount(res); got != 1 {
		t.Errorf("want one image, got %d", got)
	}
	log := strings.Join(fake.Log(), "|")
	if !strings.Contains(log, "click 10,10 left click") || !strings.Contains(log, "screenshot") {
		t.Errorf("want the click and then a capture, got %v", fake.Log())
	}
}

func TestAfterRejectsBadParametersBeforeActing(t *testing.T) {
	cases := []string{
		`{"x":1,"y":2,"waitMs":-1}`,
		`{"x":1,"y":2,"waitMs":20000}`,
		`{"x":1,"y":2,"waitMs":"5"}`,
		`{"x":1,"y":2,"snapshot":"maybe"}`,
	}
	for _, raw := range cases {
		fake := &desktop.Fake{}
		res := call(context.Background(), NewEnv(fake), specNamed(t, "Click"), []byte(raw))
		if !res.IsError {
			t.Errorf("%s: want an error, got %q", raw, textOf(res))
		}
		for _, c := range fake.Log() {
			if strings.HasPrefix(c, "click") {
				t.Errorf("%s acted before validating: %v", raw, fake.Log())
			}
		}
	}
}

func TestAfterWithoutParamsKeepsTheOldAnswer(t *testing.T) {
	fake := &desktop.Fake{}
	res := call(context.Background(), NewEnv(fake), specNamed(t, "Click"), []byte(`{"x":1,"y":2}`))
	if res.IsError || !strings.HasSuffix(textOf(res), "Clicked left at (1,2)") {
		t.Fatalf("click: error=%v %s", res.IsError, textOf(res))
	}
	if got := imageCount(res); got != 0 {
		t.Errorf("want no image, got %d", got)
	}
	if log := fake.Log(); len(log) != 1 || log[0] != "click 1,2 left click" {
		t.Errorf("unexpected desktop calls: %v", log)
	}
}

// shotFails lets the action succeed while the capture fails.
type shotFails struct{ *desktop.Fake }

func (shotFails) Screenshot(desktop.ScreenshotOptions) ([]byte, error) {
	return nil, errors.New("session locked")
}

func TestAfterSnapshotFailureKeepsTheAction(t *testing.T) {
	res := call(context.Background(), NewEnv(shotFails{&desktop.Fake{}}), specNamed(t, "Click"), []byte(`{"x":1,"y":2,"snapshot":true}`))
	if res.IsError {
		t.Fatalf("a failed capture must not fail the action: %s", textOf(res))
	}
	if got := textOf(res); !strings.Contains(got, "Clicked left at (1,2); snapshot failed: session locked") {
		t.Errorf("text should explain the missing capture: %q", got)
	}
}

func TestAfterKeepsTheActionTextWhenCancelledDuringWait(t *testing.T) {
	e := NewEnv(&desktop.Fake{})
	e.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	res := call(context.Background(), e, specNamed(t, "Click"), []byte(`{"x":1,"y":2,"waitMs":500}`))
	if !res.IsError {
		t.Fatalf("a cancelled wait must be an error, got %q", textOf(res))
	}
	got := textOf(res)
	if !strings.Contains(got, "Clicked left at (1,2)") || !strings.Contains(got, "cancel") {
		t.Fatalf("text must say the action ran before the cancellation: %q", got)
	}
}

func TestAfterSchemasOfferWaitAndSnapshot(t *testing.T) {
	for _, name := range []string{"Click", "Type", "Shortcut"} {
		props, _ := specNamed(t, name).schema["properties"].(map[string]any)
		for _, key := range []string{"waitMs", "snapshot"} {
			if _, ok := props[key]; !ok {
				t.Errorf("%s schema misses %s", name, key)
			}
		}
	}
}
