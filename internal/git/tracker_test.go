package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// runGit runs a git command in dir and fails the test on error.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// initRepo creates an empty git repository with a test identity.
func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test User")
	return dir
}

// commitFile writes name with content and commits everything.
func commitFile(t *testing.T, dir, name, content, message string) {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-q", "-m", message)
}

// threeCommitRepo builds a repo where each commit touches svc/base.txt and
// adds one distinct file:
//
//	c1: svc/base.txt
//	c2: svc/base.txt (modified), svc/two.txt
//	c3: svc/base.txt (modified), svc/three.txt
func threeCommitRepo(t *testing.T) string {
	t.Helper()
	dir := initRepo(t)
	commitFile(t, dir, "svc/base.txt", "one\n", "c1")
	commitFile(t, dir, "svc/base.txt", "one\ntwo\n", "c2")
	commitFile(t, dir, "svc/two.txt", "two\n", "c2b")
	commitFile(t, dir, "svc/base.txt", "one\ntwo\nthree\n", "c3")
	commitFile(t, dir, "svc/three.txt", "three\n", "c3b")
	return dir
}

func contains(files []string, want string) bool {
	for _, f := range files {
		if f == want {
			return true
		}
	}
	return false
}

// writeFile writes name under dir, creating parent directories.
func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// assertFiles compares got and want as sorted sets.
func assertFiles(t *testing.T, got, want []string) {
	t.Helper()
	got = slices.Clone(got)
	want = slices.Clone(want)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

func TestDiffRef(t *testing.T) {
	dir := threeCommitRepo(t)
	t.Chdir(dir)

	root := runGit(t, dir, "rev-list", "--max-parents=0", "HEAD")

	got, err := diffRef(0)
	if err != nil {
		t.Fatalf("diffRef(0): %v", err)
	}
	if got != root {
		t.Errorf("diffRef(0) = %q, want root commit %q", got, root)
	}

	for depth, want := range map[int]string{2: "HEAD~1", 3: "HEAD~2"} {
		got, err := diffRef(depth)
		if err != nil {
			t.Fatalf("diffRef(%d): %v", depth, err)
		}
		if got != want {
			t.Errorf("diffRef(%d) = %q, want %q", depth, got, want)
		}
	}

	if _, err := diffRef(-1); err == nil {
		t.Error("diffRef(-1) expected error")
	}
}

func TestGetCommitChangesDepth(t *testing.T) {
	dir := threeCommitRepo(t)
	t.Chdir(dir)

	tracker := NewTracker()

	full, err := tracker.getCommitChanges("svc", 0)
	if err != nil {
		t.Fatalf("depth 0: %v", err)
	}
	if !contains(full, "svc/two.txt") || !contains(full, "svc/three.txt") {
		t.Errorf("depth 0 should see changes from all commits, got %v", full)
	}

	recent, err := tracker.getCommitChanges("svc", 2)
	if err != nil {
		t.Fatalf("depth 2: %v", err)
	}
	if contains(recent, "svc/two.txt") {
		t.Errorf("depth 2 should only see the latest commit, got %v", recent)
	}
	if !contains(recent, "svc/three.txt") {
		t.Errorf("depth 2 should see svc/three.txt, got %v", recent)
	}
}

func TestGetCommitChangesShortHistory(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "svc/only.txt", "only\n", "initial")
	t.Chdir(dir)

	tracker := NewTracker()
	files, err := tracker.getCommitChanges("svc", 5)
	if err != nil {
		t.Fatalf("depth beyond history should not error: %v", err)
	}
	if !contains(files, "svc/only.txt") {
		t.Errorf("depth beyond history should fall back to the empty tree, got %v", files)
	}
}

// SCENE:   uncommitted work in a service directory counts as changed.
// SEAM:    Tracker.GetChangedFiles -> returned file list (git status path).
// ASSERTS: a staged modification, an unstaged modification and a new
// untracked file inside the service are all reported.
// MUTANT:  delete the getUncommittedChanges parsing (return no status files).
func TestGetChangedFilesReportsDirtyWorktree(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "svc/staged.txt", "one\n", "initial")
	commitFile(t, dir, "svc/modified.txt", "one\n", "initial")

	if err := os.WriteFile(filepath.Join(dir, "svc/staged.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatalf("modify staged file: %v", err)
	}
	runGit(t, dir, "add", "svc/staged.txt")
	if err := os.WriteFile(filepath.Join(dir, "svc/modified.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatalf("modify tracked file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "svc/untracked.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatalf("write untracked file: %v", err)
	}
	t.Chdir(dir)

	tracker := NewTracker()
	files, err := tracker.GetChangedFiles("svc", 0)
	if err != nil {
		t.Fatalf("GetChangedFiles: %v", err)
	}
	for _, want := range []string{"svc/staged.txt", "svc/modified.txt", "svc/untracked.txt"} {
		if !contains(files, want) {
			t.Errorf("GetChangedFiles missing %q, got %v", want, files)
		}
	}
}

func TestPreloadChangesHonorsDepth(t *testing.T) {
	dir := threeCommitRepo(t)
	t.Chdir(dir)

	tracker := NewTracker()
	if err := tracker.PreloadChanges(0); err != nil {
		t.Fatalf("PreloadChanges(0): %v", err)
	}
	if err := tracker.PreloadChanges(2); err != nil {
		t.Fatalf("PreloadChanges(2): %v", err)
	}

	full, err := tracker.GetChangedFiles("svc", 0)
	if err != nil {
		t.Fatalf("GetChangedFiles(0): %v", err)
	}
	recent, err := tracker.GetChangedFiles("svc", 2)
	if err != nil {
		t.Fatalf("GetChangedFiles(2): %v", err)
	}

	if !contains(full, "svc/two.txt") {
		t.Errorf("depth 0 should see svc/two.txt, got %v", full)
	}
	if contains(recent, "svc/two.txt") {
		t.Errorf("depth 2 should not see svc/two.txt, got %v", recent)
	}
}

// SCENE:   a dirty service worktree must count as changed, so a smart build
// does not skip the service.
// SEAM:    Tracker.GetChangedFiles -> git status --porcelain -> service filter
// -> returned path set (depth 0 on a one-commit repo keeps the commit diff empty).
// ASSERTS: the exact sorted set of dirty paths is returned for each porcelain
// shape, including when the first line is an unstaged tracked modification
// (" M path") whose leading space must survive.
// MUTANT:  reintroduce strings.TrimSpace on the whole status output before
// splitting: the first " M path" becomes "M path", line[3:] yields "path"
// without the service prefix, and the path is dropped -> test red.
func TestGetUncommittedChangesPorcelainPaths(t *testing.T) {
	t.Run("unstaged tracked modification first", func(t *testing.T) {
		dir := initRepo(t)
		writeFile(t, dir, "svc/committed.txt", "one\n")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-q", "-m", "initial")
		writeFile(t, dir, "svc/committed.txt", "two\n")
		t.Chdir(dir)

		files, err := NewTracker().GetChangedFiles("svc", 0)
		if err != nil {
			t.Fatalf("GetChangedFiles: %v", err)
		}
		assertFiles(t, files, []string{"svc/committed.txt"})
	})

	t.Run("untracked file only", func(t *testing.T) {
		dir := initRepo(t)
		writeFile(t, dir, "svc/committed.txt", "one\n")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-q", "-m", "initial")
		writeFile(t, dir, "svc/new.txt", "new\n")
		t.Chdir(dir)

		files, err := NewTracker().GetChangedFiles("svc", 0)
		if err != nil {
			t.Fatalf("GetChangedFiles: %v", err)
		}
		assertFiles(t, files, []string{"svc/new.txt"})
	})

	t.Run("staged modification only", func(t *testing.T) {
		dir := initRepo(t)
		writeFile(t, dir, "svc/committed.txt", "one\n")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-q", "-m", "initial")
		writeFile(t, dir, "svc/committed.txt", "two\n")
		runGit(t, dir, "add", "svc/committed.txt")
		t.Chdir(dir)

		files, err := NewTracker().GetChangedFiles("svc", 0)
		if err != nil {
			t.Fatalf("GetChangedFiles: %v", err)
		}
		assertFiles(t, files, []string{"svc/committed.txt"})
	})

	t.Run("mixed with unstaged modification first", func(t *testing.T) {
		dir := initRepo(t)
		writeFile(t, dir, "svc/a-modified.txt", "one\n")
		writeFile(t, dir, "svc/b-staged.txt", "one\n")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-q", "-m", "initial")
		writeFile(t, dir, "svc/a-modified.txt", "two\n")
		writeFile(t, dir, "svc/b-staged.txt", "two\n")
		runGit(t, dir, "add", "svc/b-staged.txt")
		writeFile(t, dir, "svc/c-untracked.txt", "new\n")
		t.Chdir(dir)

		files, err := NewTracker().GetChangedFiles("svc", 0)
		if err != nil {
			t.Fatalf("GetChangedFiles: %v", err)
		}
		assertFiles(t, files, []string{"svc/a-modified.txt", "svc/b-staged.txt", "svc/c-untracked.txt"})
	})

	t.Run("preloaded status keeps first unstaged path", func(t *testing.T) {
		dir := initRepo(t)
		writeFile(t, dir, "svc/committed.txt", "one\n")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-q", "-m", "initial")
		writeFile(t, dir, "svc/committed.txt", "two\n")
		t.Chdir(dir)

		tracker := NewTracker()
		if err := tracker.PreloadChanges(0); err != nil {
			t.Fatalf("PreloadChanges: %v", err)
		}
		files, err := tracker.GetChangedFiles("svc", 0)
		if err != nil {
			t.Fatalf("GetChangedFiles: %v", err)
		}
		assertFiles(t, files, []string{"svc/committed.txt"})
	})
}
