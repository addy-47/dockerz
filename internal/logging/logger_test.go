package logging

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
)

// newTestLogger builds a logger through the public constructor to keep its
// default levels, then swaps the output writers for buffers.
func newTestLogger(t *testing.T) (*Logger, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	l, err := NewLogger("")
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	console := &bytes.Buffer{}
	file := &bytes.Buffer{}
	l.consoleLogger = log.New(console, "", 0)
	l.fileLogger = log.New(file, "", 0)
	return l, console, file
}

func TestDefaultLevelsDebugFileOnly(t *testing.T) {
	l, console, file := newTestLogger(t)

	l.Debug(CATEGORY_GIT, "debug-detail")

	if strings.Contains(console.String(), "debug-detail") {
		t.Fatalf("debug leaked to console: %q", console.String())
	}
	if !strings.Contains(file.String(), "DEBUG: GIT: debug-detail") {
		t.Fatalf("debug missing from file: %q", file.String())
	}

	l.Warn(CATEGORY_GIT, "warn-detail")

	if !strings.Contains(console.String(), "warn-detail") {
		t.Fatalf("warn missing from console: %q", console.String())
	}
	if !strings.Contains(file.String(), "WARN: GIT: warn-detail") {
		t.Fatalf("warn missing from file: %q", file.String())
	}
}

func TestSetMinLevelRaisesConsole(t *testing.T) {
	l, console, file := newTestLogger(t)

	l.SetMinLevel(DEBUG)
	l.Debug(CATEGORY_GIT, "debug-now-visible")

	if !strings.Contains(console.String(), "debug-now-visible") {
		t.Fatalf("debug missing from console after SetMinLevel(DEBUG): %q", console.String())
	}
	if !strings.Contains(file.String(), "DEBUG: GIT: debug-now-visible") {
		t.Fatalf("debug missing from file: %q", file.String())
	}
}

func TestSetFileMinLevelFiltersFile(t *testing.T) {
	l, _, file := newTestLogger(t)

	l.SetFileMinLevel(INFO)
	l.Debug(CATEGORY_GIT, "debug-file-hidden")

	if strings.Contains(file.String(), "debug-file-hidden") {
		t.Fatalf("debug leaked to file after SetFileMinLevel(INFO): %q", file.String())
	}
}

func TestDisabledCategoryDropsBothOutputs(t *testing.T) {
	l, console, file := newTestLogger(t)

	l.DisableCategory(CATEGORY_GIT)
	l.Warn(CATEGORY_GIT, "git-disabled")

	if console.Len() != 0 || file.Len() != 0 {
		t.Fatalf("disabled category wrote output: console=%q file=%q", console.String(), file.String())
	}
}

func TestEnabled(t *testing.T) {
	l, _, _ := newTestLogger(t)
	if !l.Enabled(CATEGORY_GIT, DEBUG) {
		t.Fatal("Enabled(DEBUG) = false with a file logger at DEBUG")
	}
	if !l.Enabled(CATEGORY_GIT, INFO) {
		t.Fatal("Enabled(INFO) = false")
	}
	l.DisableCategory(CATEGORY_GIT)
	if l.Enabled(CATEGORY_GIT, ERROR) {
		t.Fatal("Enabled(ERROR) = true for a disabled category")
	}

	noFile, err := NewLogger("")
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	if noFile.Enabled(CATEGORY_GIT, DEBUG) {
		t.Fatal("Enabled(DEBUG) = true without a file logger and console at INFO")
	}
	noFile.SetMinLevel(DEBUG)
	if !noFile.Enabled(CATEGORY_GIT, DEBUG) {
		t.Fatal("Enabled(DEBUG) = false after SetMinLevel(DEBUG)")
	}
}

// Concurrent writers to one logger must produce complete, non-interleaved
// lines. Run with -race to also catch unsynchronised writer swaps.
func TestConcurrentLoggingProducesCompleteLines(t *testing.T) {
	l, _, file := newTestLogger(t)

	const workers = 8
	const perWorker = 50
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				l.Info(CATEGORY_BUILD, fmt.Sprintf("worker-%d-line-%d", w, i))
			}
		}(w)
	}
	wg.Wait()

	lines := strings.Split(strings.TrimRight(file.String(), "\n"), "\n")
	if len(lines) != workers*perWorker {
		t.Fatalf("lines = %d, want %d", len(lines), workers*perWorker)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "[") || !strings.Contains(line, "INFO: BUILD: worker-") {
			t.Fatalf("interleaved or malformed line: %q", line)
		}
	}
}

// MuteConsole/UnmuteConsole replace the console writer. Logging concurrently
// must not race with that swap (run with -race), and muting must actually drop
// console output while the file sink keeps it.
func TestConcurrentMuteAndLog(t *testing.T) {
	l, console, file := newTestLogger(t)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			// DEBUG is file-only, so muting changes no visible output.
			l.Debug(CATEGORY_BUILD, "concurrent")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			l.MuteConsole()
			l.UnmuteConsole()
		}
	}()
	wg.Wait()

	if got := strings.Count(file.String(), "concurrent"); got != 100 {
		t.Fatalf("file lines = %d, want 100 (mute must not drop file output)", got)
	}

	// Deterministic suppression check: after MuteConsole a console-visible
	// line is dropped but still reaches the file.
	l.consoleLogger = log.New(console, "", 0)
	l.MuteConsole()
	l.Info(CATEGORY_BUILD, "muted-line")
	if strings.Contains(console.String(), "muted-line") {
		t.Fatalf("muted console received the line: %q", console.String())
	}
	if !strings.Contains(file.String(), "muted-line") {
		t.Fatal("muted console also dropped the file line")
	}

	// UnmuteConsole restores output to os.Stdout; capture it to prove that.
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatalf("temp stdout: %v", err)
	}
	defer stdout.Close()
	oldStdout := os.Stdout
	os.Stdout = stdout
	l.UnmuteConsole()
	l.Info(CATEGORY_BUILD, "unmuted-line")
	os.Stdout = oldStdout

	if _, err := stdout.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek stdout: %v", err)
	}
	data, err := io.ReadAll(stdout)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if !strings.Contains(string(data), "unmuted-line") {
		t.Fatalf("unmuted output = %q, want the line", string(data))
	}
}
