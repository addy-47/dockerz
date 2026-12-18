package display

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"
)

// longImage is a realistic fully-qualified image reference (>= 70 chars).
const longImage = "us-central1-docker.pkg.dev/my-project/my-repo/payments-service:1.2.3-abcdef"

var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;?]*[a-zA-Z]")

func stripANSI(s string) string { return ansiEscape.ReplaceAllString(s, "") }

// renderTTY draws the current state into a fresh buffer and returns it
// without ANSI codes, so assertions read rendered output rather than fields.
func renderTTY(t *testing.T, d *Display) string {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	var buf bytes.Buffer
	old := d.writer
	d.writer = &buf
	d.draw()
	d.writer = old
	return stripANSI(buf.String())
}

// A long image name must appear in full in the non-TTY output, both on the
// queued line and in the final summary.
func TestLongImageNotTruncatedNonTTY(t *testing.T) {
	var buf bytes.Buffer
	d := New(&buf, false)
	d.Start([]ServiceRef{{ID: "svc", Name: longImage}}, 1, "header")
	d.ServiceDone("svc", longImage, time.Second, time.Second)
	d.Stop()

	out := buf.String()
	if n := strings.Count(out, longImage); n < 2 {
		t.Fatalf("long image appears %d times, want >= 2 (queued + summary):\n%s", n, out)
	}
	if strings.Contains(out, "…") {
		t.Fatalf("non-TTY output truncated a name:\n%s", out)
	}
}

// The TTY (ANSI redraw) path must also render the full image name, on the
// service line and in the summary.
func TestLongImageNotTruncatedTTY(t *testing.T) {
	var buf bytes.Buffer
	d := New(&buf, true)
	d.Start([]ServiceRef{{ID: "svc", Name: longImage}}, 1, "header")
	d.ServiceDone("svc", longImage, time.Second, time.Second)
	d.Stop()

	out := stripANSI(buf.String())
	if n := strings.Count(out, longImage); n < 2 {
		t.Fatalf("long image appears %d times, want >= 2 (service line + summary):\n%s", n, out)
	}
	if strings.Contains(out, "…") {
		t.Fatalf("TTY output truncated a name:\n%s", out)
	}
	// Update truncates secondary detail with "...". The image name path must
	// never produce that truncated form.
	if truncated := longImage[:contentWidth-3] + "..."; strings.Contains(out, truncated) {
		t.Fatalf("TTY output truncated the image name to %q:\n%s", truncated, out)
	}
}

// Short names still render and keep the fixed minimum column alignment.
func TestShortNamesStillRender(t *testing.T) {
	var buf bytes.Buffer
	d := New(&buf, false)
	d.Start([]ServiceRef{{ID: "api", Name: "api"}}, 1, "header")
	d.ServiceDone("api", "api:latest", time.Second, 0)
	d.Stop()

	out := buf.String()
	if !strings.Contains(out, "· api  queued") {
		t.Fatalf("short service line missing from output:\n%s", out)
	}
	if !strings.Contains(out, "api:latest") {
		t.Fatalf("short image missing from summary:\n%s", out)
	}
}

// Two services share the display Name but have different IDs (paths).
// Updates and completion for the second must not touch the first row.
func TestSameNameDifferentIDUpdatesSecondOnly(t *testing.T) {
	d := New(&bytes.Buffer{}, true)
	d.Start([]ServiceRef{
		{ID: "a/api", Name: "api"},
		{ID: "b/api", Name: "api"},
	}, 2, "test")
	t.Cleanup(d.Stop)

	d.Update("b/api", "# step 1: building")
	out := renderTTY(t, d)
	if !strings.Contains(out, "queued") {
		t.Fatalf("first row changed by Update (no queued line):\n%s", out)
	}
	if !strings.Contains(out, "# step 1: building") {
		t.Fatalf("second row not updated:\n%s", out)
	}
	if strings.Index(out, "queued") > strings.Index(out, "# step 1: building") {
		t.Fatalf("Update hit the first row, not the second:\n%s", out)
	}

	d.ServiceDone("b/api", "api:latest", time.Second, 0)
	summary := d.BuildSummary()
	if len(summary) != 1 {
		t.Fatalf("summary rows = %d, want 1: %+v", len(summary), summary)
	}
	if summary[0].Name != "api" || summary[0].Image != "api:latest" || summary[0].Status != "success" {
		t.Fatalf("summary row = %+v, want api/api:latest/success", summary[0])
	}
}

// ServicePushStarted and ServiceFailed must also isolate rows by ID, not
// by the shared display Name.
func TestPushStartedAndFailedIsolateByID(t *testing.T) {
	d := New(&bytes.Buffer{}, true)
	d.Start([]ServiceRef{
		{ID: "a/api", Name: "api"},
		{ID: "b/api", Name: "api"},
	}, 2, "test")
	t.Cleanup(d.Stop)

	d.ServicePushStarted("b/api")
	out := renderTTY(t, d)
	if !strings.Contains(out, "queued") {
		t.Fatalf("first row changed by ServicePushStarted (no queued line):\n%s", out)
	}
	if !strings.Contains(out, "pushing image...") {
		t.Fatalf("second row not pushing:\n%s", out)
	}
	if strings.Index(out, "queued") > strings.Index(out, "pushing image...") {
		t.Fatalf("ServicePushStarted hit the first row, not the second:\n%s", out)
	}

	d.ServiceFailed("b/api", "boom")
	out = renderTTY(t, d)
	if !strings.Contains(out, "queued") {
		t.Fatalf("first row changed by ServiceFailed (no queued line):\n%s", out)
	}
	if !strings.Contains(out, "boom") {
		t.Fatalf("second row not failed:\n%s", out)
	}
	if strings.Index(out, "queued") > strings.Index(out, "boom") {
		t.Fatalf("ServiceFailed hit the first row, not the second:\n%s", out)
	}

	summary := d.BuildSummary()
	if len(summary) != 1 || summary[0].Status != "failed" {
		t.Fatalf("summary = %+v, want one failed row", summary)
	}
}
