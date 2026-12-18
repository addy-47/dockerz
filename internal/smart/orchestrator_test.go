package smart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/addy-47/dockerz/internal/config"
	"github.com/addy-47/dockerz/internal/discovery"
)

// --- Smart-decision harness ---------------------------------------------
// Local git helpers: the smart package cannot import the git package's
// test files, and these tests need a real repository to drive PreloadChanges.

func runSmartGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func initSmartRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runSmartGit(t, dir, "init", "-q")
	runSmartGit(t, dir, "config", "user.email", "test@example.com")
	runSmartGit(t, dir, "config", "user.name", "Test User")
	return dir
}

func commitSmartFile(t *testing.T, dir, name, content, message string) {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	runSmartGit(t, dir, "add", ".")
	runSmartGit(t, dir, "commit", "-q", "-m", message)
}

// installManifestHitDocker puts a fake docker on PATH whose manifest inspect
// always succeeds, i.e. the registry reports the image as present.
func installManifestHitDocker(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func svcService() []discovery.DiscoveredService {
	return []discovery.DiscoveredService{
		{Name: "svc", Path: "svc", ImageName: "svc", Tag: "v1"},
	}
}

// SCENE:   force rebuild and registry presence are resolved in the right order.
// SEAM:    Orchestrator.OrchestrateBuilds -> OrchestrationResult.Decisions.
// ASSERTS: force rebuild yields ForceBuild even when the registry has the
// image; a registry hit yields SkipBuild even when the worktree is dirty.
// MUTANT:  check the registry before ForceRebuild (force case turns Skip), or
// move the registry check after the git check (registry case turns Build).
func TestOrchestrateBuildsForceAndRegistryPriority(t *testing.T) {
	t.Run("force rebuild builds even when registry has the image", func(t *testing.T) {
		repo := initSmartRepo(t)
		commitSmartFile(t, repo, "svc/main.go", "package main\n", "initial")
		t.Chdir(repo)
		installManifestHitDocker(t)

		o := NewOrchestrator(&SmartConfig{
			Enabled: true, GitTracking: true, GitTrackDepth: 2, ForceRebuild: true,
		})
		result, err := o.OrchestrateBuilds(&config.Config{RegistryURL: "reg.example.com"}, svcService())
		if err != nil {
			t.Fatalf("OrchestrateBuilds: %v", err)
		}
		if got := result.Decisions["svc"]; got != ForceBuild {
			t.Fatalf("decision = %v, want ForceBuild", got)
		}
		if result.BuildCount != 1 {
			t.Fatalf("BuildCount = %d, want 1", result.BuildCount)
		}
	})

	t.Run("registry hit skips even with git changes", func(t *testing.T) {
		repo := initSmartRepo(t)
		commitSmartFile(t, repo, "svc/main.go", "package main\n", "initial")
		commitSmartFile(t, repo, "svc/main.go", "package main // changed\n", "change svc")
		t.Chdir(repo)
		installManifestHitDocker(t)

		o := NewOrchestrator(&SmartConfig{Enabled: true, GitTracking: true, GitTrackDepth: 2})
		result, err := o.OrchestrateBuilds(&config.Config{RegistryURL: "reg.example.com"}, svcService())
		if err != nil {
			t.Fatalf("OrchestrateBuilds: %v", err)
		}
		if got := result.Decisions["svc"]; got != SkipBuild {
			t.Fatalf("decision = %v, want SkipBuild", got)
		}
		if result.SkipCount != 1 {
			t.Fatalf("SkipCount = %d, want 1", result.SkipCount)
		}
		if len(result.ServiceStates) != 1 || !result.ServiceStates[0].GARImageExists {
			t.Fatalf("ServiceStates = %+v, want one state with GARImageExists", result.ServiceStates)
		}
	})
}

// SCENE:   with smart enabled, git changes decide build vs skip.
// SEAM:    Orchestrator.OrchestrateBuilds -> OrchestrationResult.Decisions.
// ASSERTS: a dirty service yields ConditionalBuild, a clean service yields
// SkipBuild, and the dirty service carries its changed file.
// MUTANT:  ignore git changes (always return SkipBuild) in analyzeService.
func TestOrchestrateBuildsGitChangeDecides(t *testing.T) {
	t.Run("changed service builds", func(t *testing.T) {
		repo := initSmartRepo(t)
		commitSmartFile(t, repo, "svc/main.go", "package main\n", "initial")
		commitSmartFile(t, repo, "other/main.go", "package other\n", "other")
		commitSmartFile(t, repo, "svc/main.go", "package main // changed\n", "change svc")
		t.Chdir(repo)

		o := NewOrchestrator(&SmartConfig{Enabled: true, GitTracking: true, GitTrackDepth: 2})
		result, err := o.OrchestrateBuilds(&config.Config{}, svcService())
		if err != nil {
			t.Fatalf("OrchestrateBuilds: %v", err)
		}
		if got := result.Decisions["svc"]; got != ConditionalBuild {
			t.Fatalf("decision = %v, want ConditionalBuild", got)
		}
		if result.BuildCount != 1 {
			t.Fatalf("BuildCount = %d, want 1", result.BuildCount)
		}
		if len(result.ServiceStates) != 1 || len(result.ServiceStates[0].ChangedFiles) == 0 {
			t.Fatalf("ServiceStates = %+v, want changed files recorded", result.ServiceStates)
		}
	})

	t.Run("clean service skips", func(t *testing.T) {
		repo := initSmartRepo(t)
		commitSmartFile(t, repo, "svc/main.go", "package main\n", "initial")
		commitSmartFile(t, repo, "other/main.go", "package other\n", "other")
		t.Chdir(repo)

		o := NewOrchestrator(&SmartConfig{Enabled: true, GitTracking: true, GitTrackDepth: 2})
		result, err := o.OrchestrateBuilds(&config.Config{}, svcService())
		if err != nil {
			t.Fatalf("OrchestrateBuilds: %v", err)
		}
		if got := result.Decisions["svc"]; got != SkipBuild {
			t.Fatalf("decision = %v, want SkipBuild", got)
		}
		if result.SkipCount != 1 {
			t.Fatalf("SkipCount = %d, want 1", result.SkipCount)
		}
	})
}

// Two services share Name but have different Paths. Decisions are keyed
// by Path, so both entries survive with len == 2.
func TestDecisionsKeyedByPathNotName(t *testing.T) {
	// Disabled-smart path needs no cache/git collaborators.
	o := &Orchestrator{config: &SmartConfig{Enabled: false}}
	services := []discovery.DiscoveredService{
		{Name: "api", Path: "a/api"},
		{Name: "api", Path: "b/api"},
	}

	result, err := o.OrchestrateBuilds(&config.Config{}, services)
	if err != nil {
		t.Fatalf("OrchestrateBuilds error: %v", err)
	}
	if len(result.Decisions) != 2 {
		t.Fatalf("len(Decisions) = %d, want 2: %v", len(result.Decisions), result.Decisions)
	}
	for _, path := range []string{"a/api", "b/api"} {
		if _, ok := result.Decisions[path]; !ok {
			t.Errorf("Decisions missing key %q: %v", path, result.Decisions)
		}
	}
	if _, ok := result.Decisions["api"]; ok {
		t.Errorf("Decisions keyed by Name %q, want Path keys only", "api")
	}
}

// Fake docker logs start/end around a short sleep and exits 0 only for refs
// containing "exists". checkRegistryImages must dedupe refs, run at most
// registryCheckConcurrency at a time, and map results back per ref.
func TestCheckRegistryImagesParallelDedupe(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "docker.log")
	script := "#!/bin/sh\n" +
		"echo \"start $3\" >> " + logPath + "\n" +
		"sleep 0.1\n" +
		"echo \"end $3\" >> " + logPath + "\n" +
		"case \"$3\" in *exists*) exit 0;; *) exit 1;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var refs []string
	for i := 0; i < 8; i++ {
		tag := "absent"
		if i%2 == 0 {
			tag = "exists"
		}
		refs = append(refs, fmt.Sprintf("reg.example.com/img%d:%s", i, tag))
	}
	// Duplicates of the first two refs must not cause extra inspects.
	refs = append(refs, refs[0], refs[1])

	o := &Orchestrator{config: &SmartConfig{Enabled: true}}
	got := o.checkRegistryImages(refs)

	for _, ref := range refs[:8] {
		want := strings.Contains(ref, "exists")
		if got[ref] != want {
			t.Errorf("result[%q] = %v, want %v", ref, got[ref], want)
		}
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	cur, maxInFlight := 0, 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("malformed docker log line %q", line)
		}
		switch fields[0] {
		case "start":
			counts[fields[1]]++
			cur++
			if cur > maxInFlight {
				maxInFlight = cur
			}
		case "end":
			cur--
		}
	}
	for _, ref := range refs[:8] {
		if counts[ref] != 1 {
			t.Errorf("inspect count for %q = %d, want 1", ref, counts[ref])
		}
	}
	if maxInFlight > registryCheckConcurrency {
		t.Errorf("max in-flight inspects = %d, want <= %d", maxInFlight, registryCheckConcurrency)
	}
	if maxInFlight < 2 {
		t.Errorf("max in-flight inspects = %d, want overlap (>= 2)", maxInFlight)
	}
}
