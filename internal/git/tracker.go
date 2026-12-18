package git

import (
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/addy-47/dockerz/internal/logging"
)

// NewTracker creates a new git tracker
func NewTracker() *Tracker {
	return &Tracker{
		logger:           nil, // Will be set by caller
		cache:            NewGitCache(),
		allCommitChanges: make(map[int][]string),
		gitCacheTTL:      5 * time.Minute, // Default TTL
	}
}

// diffRef returns the commit ref a depth-limited diff starts from.
//
//   - depth 0 means full history: diff against the oldest root commit.
//   - depth N > 0 means the last N commits: diff against HEAD~(N-1).
//
// A depth larger than the available history falls back to the empty tree, so
// the files of the initial commit still count as changes instead of erroring.
func diffRef(depth int) (string, error) {
	if depth < 0 {
		return "", fmt.Errorf("invalid git depth %d: must not be negative", depth)
	}
	if depth == 0 {
		return rootRef()
	}
	ref := fmt.Sprintf("HEAD~%d", depth-1)
	if err := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}").Run(); err != nil {
		return emptyTreeRef()
	}
	return ref, nil
}

// rootRef returns the oldest root commit of HEAD.
// git rev-list lists commits newest first, so the last line is the oldest root.
// Diffing against it is a safe over-approximation for full history: every file
// that differs from HEAD is reported, including files from other root lineages.
func rootRef() (string, error) {
	out, err := exec.Command("git", "rev-list", "--max-parents=0", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("failed to find root commit: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[len(lines)-1]) == "" {
		return "", fmt.Errorf("no commits found")
	}
	return strings.TrimSpace(lines[len(lines)-1]), nil
}

// emptyTreeRef returns the hash of the empty tree for this repository's
// object format (SHA-1 or SHA-256).
func emptyTreeRef() (string, error) {
	cmd := exec.Command("git", "hash-object", "-t", "tree", "--stdin")
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to resolve empty tree: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// PreloadChanges preloads all uncommitted and commit-based changes for the entire repository
func (t *Tracker) PreloadChanges(depth int) error {
	gitRoot, err := t.getGitRoot()
	if err != nil {
		return fmt.Errorf("PreloadChanges: failed to get git root: %w", err)
	}

	// 1. Preload uncommitted changes
	statusCmd := exec.Command("git", "status", "--porcelain")
	statusCmd.Dir = gitRoot
	statusOutput, err := statusCmd.Output()
	if err != nil {
		return fmt.Errorf("failed to preload git status: %w", err)
	}

	statusFiles := []string{}
	// Do not trim the whole output before splitting: that removes the leading
	// space of a first unstaged entry (" M path") and shifts the path.
	for _, line := range strings.Split(string(statusOutput), "\n") {
		if len(line) >= 4 {
			statusFiles = append(statusFiles, strings.TrimSpace(line[3:]))
		}
	}
	t.allUncommittedChanges = statusFiles

	// 2. Preload commit changes
	fromCommit, err := diffRef(depth)
	if err != nil {
		if t.logger != nil {
			t.logger.Warn(logging.CATEGORY_GIT, fmt.Sprintf("Git history unavailable for depth %d: %v", depth, err))
		}
		t.allCommitChanges[depth] = []string{}
		return nil
	}
	diffCmd := exec.Command("git", "diff", "--name-only", fromCommit, "HEAD")
	diffCmd.Dir = gitRoot
	diffOutput, err := diffCmd.Output()

	if err != nil {
		// Fallback for shallow clones or initial commits
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 128 {
			if t.logger != nil {
				t.logger.Warn(logging.CATEGORY_GIT, "Git history insufficient for depth analysis (shallow clone?). Falling back to HEAD diff.")
			}
			diffCmd = exec.Command("git", "diff", "--name-only", "HEAD")
			diffCmd.Dir = gitRoot
			diffOutput, err = diffCmd.Output()
			if err != nil {
				t.allCommitChanges[depth] = []string{}
				return nil
			}
		} else {
			return fmt.Errorf("failed to preload git diff: %w", err)
		}
	}

	var diffFiles []string
	diffLines := strings.Split(strings.TrimSpace(string(diffOutput)), "\n")
	for _, line := range diffLines {
		line = strings.TrimSpace(line)
		if line != "" {
			diffFiles = append(diffFiles, line)
		}
	}
	t.allCommitChanges[depth] = diffFiles

	if t.logger != nil {
		t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Preloaded %d uncommitted and %d commit changes (depth: %d)", len(statusFiles), len(diffFiles), depth))
	}

	return nil
}

// SetLogger sets the logger for the tracker
func (t *Tracker) SetLogger(logger *logging.Logger) {
	t.logger = logger
	if t.cache != nil {
		t.cache.SetLogger(logger)
	}
}

// getGitRoot finds the root directory of the git repository and caches it
func (t *Tracker) getGitRoot() (string, error) {
	if t.gitRoot != "" {
		return t.gitRoot, nil
	}
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to find git root: %w", err)
	}
	t.gitRoot = strings.TrimSpace(string(output))
	return t.gitRoot, nil
}

// GetChangedFiles returns files changed in the service directory from both git status and recent commits
func (t *Tracker) GetChangedFiles(servicePath string, depth int) ([]string, error) {
	var allChangedFiles []string
	fileSet := make(map[string]bool) // Use map to deduplicate files

	if t.logger != nil {
		t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Analyzing git changes for %s (depth: %d)", servicePath, depth))
	}

	// Check cache first for git status
	if t.cache != nil {
		if cachedStatus, found := t.cache.GetCachedStatus(servicePath, depth); found {
			statusFiles := cachedStatus
			if t.logger != nil {
				t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Using cached git status for %s: %d files", servicePath, len(statusFiles)))
			}

			// Add status files to result
			for _, file := range statusFiles {
				if !fileSet[file] {
					fileSet[file] = true
					allChangedFiles = append(allChangedFiles, file)
				}
			}
		} else {
			// Cache miss - get uncommitted changes (git status --porcelain)
			statusFiles, err := t.getUncommittedChanges(servicePath)
			if err != nil {
				return nil, fmt.Errorf("failed to get uncommitted changes for %s: %w", servicePath, err)
			}

			if t.logger != nil {
				t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Found %d uncommitted changes in %s", len(statusFiles), servicePath))
			}

			// Cache the result with configured TTL
			t.cache.CacheStatus(servicePath, depth, statusFiles, t.gitCacheTTL)

			// Add status files to result
			for _, file := range statusFiles {
				if !fileSet[file] {
					fileSet[file] = true
					allChangedFiles = append(allChangedFiles, file)
				}
			}
		}
	} else {
		// No cache - get uncommitted changes (git status --porcelain)
		statusFiles, err := t.getUncommittedChanges(servicePath)
		if err != nil {
			return nil, fmt.Errorf("failed to get uncommitted changes for %s: %w", servicePath, err)
		}

		if t.logger != nil {
			t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Found %d uncommitted changes in %s", len(statusFiles), servicePath))
		}

		// Add status files to result
		for _, file := range statusFiles {
			if !fileSet[file] {
				fileSet[file] = true
				allChangedFiles = append(allChangedFiles, file)
			}
		}
	}

	// Check cache first for git diff
	if t.cache != nil {
		if cachedDiff, found := t.cache.GetCachedDiff(servicePath, depth); found {
			commitFiles := cachedDiff
			if t.logger != nil {
				t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Using cached git diff for %s: %d files", servicePath, len(commitFiles)))
			}

			// Add commit files to result (deduplicated)
			for _, file := range commitFiles {
				if !fileSet[file] {
					fileSet[file] = true
					allChangedFiles = append(allChangedFiles, file)
				}
			}
		} else {
			// Cache miss - get changes from recent commits (git diff HEAD~N HEAD)
			commitFiles, err := t.getCommitChanges(servicePath, depth)
			if err != nil {
				return nil, fmt.Errorf("failed to get commit changes for %s: %w", servicePath, err)
			}

			if t.logger != nil {
				t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Found %d commit changes in %s", len(commitFiles), servicePath))
			}

			// Cache the result with configured TTL
			t.cache.CacheDiff(servicePath, depth, commitFiles, t.gitCacheTTL)

			// Add commit files to result (deduplicated)
			for _, file := range commitFiles {
				if !fileSet[file] {
					fileSet[file] = true
					allChangedFiles = append(allChangedFiles, file)
				}
			}
		}
	} else {
		// No cache - get changes from recent commits (git diff HEAD~N HEAD)
		commitFiles, err := t.getCommitChanges(servicePath, depth)
		if err != nil {
			return nil, fmt.Errorf("failed to get commit changes for %s: %w", servicePath, err)
		}

		if t.logger != nil {
			t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Found %d commit changes in %s", len(commitFiles), servicePath))
		}

		// Add commit files to result (deduplicated)
		for _, file := range commitFiles {
			if !fileSet[file] {
				fileSet[file] = true
				allChangedFiles = append(allChangedFiles, file)
			}
		}
	}

	if t.logger != nil {
		t.logger.Debug(logging.CATEGORY_GIT, fmt.Sprintf("Total changes in %s: %d (deduplicated)", servicePath, len(allChangedFiles)))
	}

	return allChangedFiles, nil
}

// getUncommittedChanges gets files changed but not committed (git status)
func (t *Tracker) getUncommittedChanges(servicePath string) ([]string, error) {
	// Use preloaded data if available
	if t.allUncommittedChanges != nil {
		var changedFiles []string
		for _, filePath := range t.allUncommittedChanges {
			// Only include files that are within the service path
			if strings.HasPrefix(filePath, servicePath+"/") || filePath == servicePath {
				changedFiles = append(changedFiles, filePath)
			}
		}
		return changedFiles, nil
	}

	// Get git root to run commands from there
	gitRoot, err := t.getGitRoot()
	if err != nil {
		return nil, fmt.Errorf("not a git repository at %s: %w", servicePath, err)
	}

	// Run git status from repository root with service path as filter
	cmd := exec.Command("git", "status", "--porcelain", "--", servicePath)
	cmd.Dir = gitRoot
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to get git status for %s: %w", servicePath, err)
	}

	var changedFiles []string

	// Split the raw output. Trimming it first would drop the leading space of
	// the first unstaged entry (" M path"), so line[3:] would slice into the
	// path and the service filter would silently discard it.
	for _, line := range strings.Split(string(output), "\n") {
		if line == "" {
			continue
		}

		// Parse git status line (format: "XY file")
		// Status codes are 2 characters, then space, then filename
		if len(line) < 4 {
			continue
		}

		filePath := strings.TrimSpace(line[3:]) // Skip status code and space

		// Only include files that are within the service path
		if strings.HasPrefix(filePath, servicePath+"/") || filePath == servicePath {
			changedFiles = append(changedFiles, filePath)
		}
	}

	return changedFiles, nil
}

// getCommitChanges gets files changed in recent commits (git diff HEAD~N HEAD)
func (t *Tracker) getCommitChanges(servicePath string, depth int) ([]string, error) {
	// Use preloaded data if available
	if files, ok := t.allCommitChanges[depth]; ok {
		var changedFiles []string
		for _, line := range files {
			// Only include files within the service path
			if strings.HasPrefix(line, servicePath+"/") || line == servicePath {
				changedFiles = append(changedFiles, line)
			}
		}
		return changedFiles, nil
	}

	// Get git root to run commands from there
	gitRoot, err := t.getGitRoot()
	if err != nil {
		return nil, fmt.Errorf("not a git repository at %s: %w", servicePath, err)
	}

	// Calculate the comparison range: HEAD~(depth-1) to HEAD, or the oldest
	// root commit for depth 0. Depth beyond the history falls back to the
	// empty tree.
	fromCommit, err := diffRef(depth)
	if err != nil {
		// No comparable history (for example, no commits yet).
		return []string{}, nil
	}

	// git diff --name-only <from> HEAD -- servicePath
	cmd := exec.Command("git", "diff", "--name-only", fromCommit, "HEAD", "--", servicePath)
	cmd.Dir = gitRoot
	output, err := cmd.Output()

	if err != nil {
		// Check if the error is due to insufficient commit history
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 128 {
			// Try with just HEAD (initial commit case or shallow clone)
			// This compares the working tree to HEAD, which is acceptable for initial commits
			cmd = exec.Command("git", "diff", "--name-only", "HEAD", "--", servicePath)
			cmd.Dir = gitRoot
			output, err = cmd.Output()
			if err != nil {
				// If still failing, might be no commits at all - return empty
				return []string{}, nil
			}
		} else {
			return nil, fmt.Errorf("failed to get git diff for %s: %w", servicePath, err)
		}
	}

	var changedFiles []string
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			// Only include files within the service path
			if strings.HasPrefix(line, servicePath+"/") || line == servicePath {
				changedFiles = append(changedFiles, line)
			}
		}
	}

	return changedFiles, nil
}

// GetLastCommit gets the last commit hash for a service
func (t *Tracker) GetLastCommit(servicePath string) (string, error) {
	gitRoot, err := t.getGitRoot()
	if err != nil {
		return "", fmt.Errorf("not a git repository at %s: %w", servicePath, err)
	}

	cmd := exec.Command("git", "log", "-1", "--format=%H", "--", servicePath)
	cmd.Dir = gitRoot
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to get last commit for %s: %w", servicePath, err)
	}

	return strings.TrimSpace(string(output)), nil
}

// IsGitRepository checks if the current directory is within a git repository
func (t *Tracker) IsGitRepository(path string) bool {
	if t.gitRoot != "" {
		return true
	}
	cmd := exec.Command("git", "rev-parse", "--git-dir")
	cmd.Dir = path
	return cmd.Run() == nil
}

// GetServiceChanges gets changes specific to a service directory
func (t *Tracker) GetServiceChanges(servicePath string) (*DiffResult, error) {
	gitRoot, err := t.getGitRoot()
	if err != nil {
		return nil, fmt.Errorf("not a git repository at %s", servicePath)
	}

	// Verify we're in a git repository
	if !t.IsGitRepository(gitRoot) {
		return nil, fmt.Errorf("not a git repository at %s", servicePath)
	}

	// Get uncommitted changes for the service
	return GetUncommittedChanges()
}
