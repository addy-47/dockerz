package builder

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/addy-47/dockerz/internal/config"
)

// installFlakyPushDocker installs a fake docker whose `push` fails on the
// first call and succeeds afterwards. The attempt number is persisted in
// $DOCKERZ_PUSH_COUNT so the failure is stateful across processes.
func installFlakyPushDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
n=0
if [ -f "$DOCKERZ_PUSH_COUNT" ]; then
  n=$(cat "$DOCKERZ_PUSH_COUNT")
fi
n=$((n + 1))
echo "$n" > "$DOCKERZ_PUSH_COUNT"
if [ "$n" -lt 2 ]; then
  echo "transient push failure" >&2
  exit 1
fi
echo "push succeeded"
exit 0
`
	path := filepath.Join(dir, "docker")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// SCENE:   a push that fails once and then succeeds is retried, not dropped.
// SEAM:    PushManager.pushWithRetry -> PushResult and docker push invocations.
// ASSERTS: PushResult.Status is success after exactly 2 attempts, and the fake
// docker recorded exactly 2 push runs.
// MUTANT:  remove the retry loop (single attempt) or drop the retry `continue`.
func TestPushWithRetryRecoversFromTransientFailure(t *testing.T) {
	installFlakyPushDocker(t)
	countFile := filepath.Join(t.TempDir(), "push-count")
	t.Setenv("DOCKERZ_PUSH_COUNT", countFile)

	pm := NewPushManager(&config.Config{}, 1)
	pm.retryDelay = time.Millisecond // real default is 5s; tests must not wait.

	result := pm.pushWithRetry(PushTask{ImageName: "repo/api:test"})

	if result.Status != "success" {
		t.Fatalf("Status = %q, want success (output: %q)", result.Status, result.Output)
	}
	if result.RetryCount != 2 {
		t.Fatalf("RetryCount = %d, want 2", result.RetryCount)
	}
	data, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatalf("read push count: %v", err)
	}
	runs, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse push count %q: %v", data, err)
	}
	if runs != 2 {
		t.Fatalf("docker push ran %d times, want 2", runs)
	}
}
