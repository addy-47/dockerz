package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const subprocessEnv = "DOCKERZ_TEST_SUBPROCESS"

// TestMain re-executes this test binary as the real dockerz CLI. The command
// Run functions call os.Exit, so an in-process Execute cannot observe the
// exit-code contract; the child process can.
func TestMain(m *testing.M) {
	if os.Getenv(subprocessEnv) == "1" {
		os.Args = append([]string{"dockerz"}, os.Args[1:]...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type cliResult struct {
	exitCode int
	stdout   string
	stderr   string
}

// runCLI drives the real root command in a child process. It returns only
// after the process exits, so all captured output is final (quiescent).
func runCLI(t *testing.T, dir string, env []string, args ...string) cliResult {
	t.Helper()
	bin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), subprocessEnv+"=1"), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()

	result := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		return result
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("run dockerz %v: %v", args, err)
	}
	result.exitCode = exitErr.ExitCode()
	return result
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// newCLIProject creates a two-service project in a test-owned temp directory.
func newCLIProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "build.yaml"), "global_tag: test\n")
	for _, name := range []string{"api", "worker"} {
		writeTestFile(t, filepath.Join(dir, name, "Dockerfile"), "FROM scratch\n")
	}
	return dir
}

// newCLIRegistryProject is newCLIProject with a registry in build.yaml. The
// auth gate reads cfg.RegistryURL before CLI overrides are applied, so the
// registry must come from the config file to exercise it.
func newCLIRegistryProject(t *testing.T) string {
	t.Helper()
	dir := newCLIProject(t)
	writeTestFile(t, filepath.Join(dir, "build.yaml"),
		"global_tag: test\nregistry_url: registry.example.com/team/app\n")
	return dir
}

// installFakeDocker puts a logging docker stub first on PATH. It succeeds for
// "info", reports a missing manifest for "manifest inspect", and fails every
// real build. It returns the PATH entry and the call log path.
func installFakeDocker(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "docker-calls.log")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> '" + logPath + "'\n" +
		"case \"$1\" in\n" +
		"  info) exit 0 ;;\n" +
		"  manifest) echo 'manifest unknown' >&2; exit 1 ;;\n" +
		"  *) exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	pathEnv := "PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")
	return pathEnv, logPath
}

// readDockerCalls returns the fake docker log, or "" when docker was never run.
func readDockerCalls(t *testing.T, logPath string) string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	return string(data)
}

// SCENE:   A user scopes a dry-run build to one service.
// SEAM:    buildCmd Run via rootCmd Execute -> dry-run logger output -> stdout.
// ASSERTS: the selected service is listed to build and no other service is.
// MUTANT:  ignore serviceFilter when calling cliutil.FilterServices in main.go.
func TestBuildDryRunServiceFilterKeepsOnlySelectedService(t *testing.T) {
	project := newCLIProject(t)
	result := runCLI(t, project, nil, "build", "--service", "api", "--dry-run")

	if result.exitCode != 0 {
		t.Fatalf("exit = %d, stderr = %q", result.exitCode, result.stderr)
	}
	if !strings.Contains(result.stdout, "Would build: api") {
		t.Fatalf("stdout missing selected service:\n%s", result.stdout)
	}
	if strings.Contains(result.stdout, "Would build: worker") {
		t.Fatalf("stdout contains unselected service:\n%s", result.stdout)
	}
}

// SCENE:   A dry-run against a registry must not touch the Docker daemon for auth.
// SEAM:    buildCmd Run -> CheckRegistryAuth gate -> fake docker process log.
// ASSERTS: dry-run exits 0 and never invokes "docker info".
// MUTANT:  change the `!dryRun` guard on CheckRegistryAuth to `dryRun`.
func TestBuildDryRunSkipsRegistryAuthCheck(t *testing.T) {
	project := newCLIRegistryProject(t)
	pathEnv, logPath := installFakeDocker(t)
	result := runCLI(t, project, []string{pathEnv}, "build", "--dry-run")

	if result.exitCode != 0 {
		t.Fatalf("exit = %d, stderr = %q", result.exitCode, result.stderr)
	}
	if calls := readDockerCalls(t, logPath); strings.Contains(calls, "info") {
		t.Fatalf("dry-run invoked docker info: %q", calls)
	}
}

// SCENE:   A real build against a registry authenticates before building.
// SEAM:    buildCmd Run -> CheckRegistryAuth -> builder.BuildImages -> fake docker log.
// ASSERTS: "docker info" is logged before the build invocation; failed fake build exits 1.
// MUTANT:  guard CheckRegistryAuth with `dryRun` instead of `!dryRun`.
func TestBuildRegistryAuthCheckedBeforeBuild(t *testing.T) {
	project := newCLIRegistryProject(t)
	pathEnv, logPath := installFakeDocker(t)
	result := runCLI(t, project, []string{pathEnv}, "build", "--service", "api")

	if result.exitCode != 1 {
		t.Fatalf("exit = %d, want 1 (fake build must fail); stderr = %q", result.exitCode, result.stderr)
	}
	calls := readDockerCalls(t, logPath)
	infoAt := strings.Index(calls, "info")
	buildAt := strings.Index(calls, "buildx")
	if infoAt < 0 {
		t.Fatalf("registry auth never ran docker info: %q", calls)
	}
	if buildAt >= 0 && infoAt > buildAt {
		t.Fatalf("docker info logged after the build: %q", calls)
	}
}

// SCENE:   --platform overrides the target platform used for the Docker build.
// SEAM:    buildCmd Run -> config.ResolvePlatform -> buildArgs -> fake docker argv.
// ASSERTS: the build invocation carries "--platform linux/arm64".
// MUTANT:  pass platformChanged=false to ResolvePlatform in main.go.
func TestBuildPlatformFlagReachesDockerInvocation(t *testing.T) {
	project := newCLIProject(t)
	pathEnv, logPath := installFakeDocker(t)
	result := runCLI(t, project, []string{pathEnv},
		"build", "--platform", "linux/arm64", "--service", "api")

	if result.exitCode != 1 {
		t.Fatalf("exit = %d, want 1 (fake build must fail); stderr = %q", result.exitCode, result.stderr)
	}
	if calls := readDockerCalls(t, logPath); !strings.Contains(calls, "--platform linux/arm64") {
		t.Fatalf("platform override missing from docker argv: %q", calls)
	}
}

// SCENE:   An invalid --platform value is rejected before any build.
// SEAM:    buildCmd Run -> config.ValidatePlatform on the CLI override -> exit code.
// ASSERTS: exit code 1 and an "invalid platform" diagnostic on stderr.
// MUTANT:  drop the ValidatePlatform(platform) call in main.go.
func TestBuildInvalidPlatformExitsNonZero(t *testing.T) {
	project := newCLIProject(t)
	result := runCLI(t, project, nil, "build", "--platform", "bad value", "--dry-run")

	if result.exitCode != 1 {
		t.Fatalf("exit = %d, want 1; stdout = %q", result.exitCode, result.stdout)
	}
	if !strings.Contains(result.stderr, "invalid platform") {
		t.Fatalf("stderr missing platform diagnostic: %q", result.stderr)
	}
}

// SCENE:   --max-processes 0 means "use the default", not "start zero workers".
// SEAM:    buildCmd Run -> config.Validate -> 0-to-default normalization -> dry-run output.
// ASSERTS: exit 0, services still discovered, and no "0 of 0" summary.
// MUTANT:  change Validate's `MaxProcesses < 0` check to `<= 0`.
func TestBuildDryRunMaxProcessesZeroUsesDefault(t *testing.T) {
	project := newCLIProject(t)
	result := runCLI(t, project, nil, "build", "--max-processes", "0", "--dry-run")

	if result.exitCode != 0 {
		t.Fatalf("exit = %d, stderr = %q", result.exitCode, result.stderr)
	}
	if strings.Contains(result.stdout, "0 of 0") {
		t.Fatalf("dry-run reported an empty build set:\n%s", result.stdout)
	}
	if !strings.Contains(result.stdout, "Would build: api") {
		t.Fatalf("dry-run discovered no services:\n%s", result.stdout)
	}
}

// SCENE:   A negative --max-processes value is rejected.
// SEAM:    buildCmd Run -> config.Validate on the CLI override -> exit code.
// ASSERTS: exit code 1 and a "must not be negative" diagnostic.
// MUTANT:  delete the MaxProcesses < 0 check from config.Validate.
func TestBuildNegativeMaxProcessesExitsNonZero(t *testing.T) {
	project := newCLIProject(t)
	result := runCLI(t, project, nil, "build", "--max-processes=-1", "--dry-run")

	if result.exitCode != 1 {
		t.Fatalf("exit = %d, want 1; stdout = %q", result.exitCode, result.stdout)
	}
	if !strings.Contains(result.stderr, "max_processes must not be negative") {
		t.Fatalf("stderr missing max_processes diagnostic: %q", result.stderr)
	}
}

// SCENE:   An unknown flag is a usage error, not a silent no-op.
// SEAM:    rootCmd Execute -> cobra flag parsing -> main's error exit.
// ASSERTS: non-zero exit and an "unknown flag" diagnostic.
// MUTANT:  set buildCmd.FParseErrWhitelist.UnknownFlags = true.
func TestBuildUnknownFlagExitsNonZeroWithUsage(t *testing.T) {
	result := runCLI(t, t.TempDir(), nil, "build", "--definitely-not-a-flag")

	if result.exitCode == 0 {
		t.Fatalf("unknown flag exited 0; stdout = %q", result.stdout)
	}
	if !strings.Contains(result.stderr, "unknown flag") {
		t.Fatalf("stderr missing unknown-flag diagnostic: %q", result.stderr)
	}
}

// SCENE:   An unknown subcommand is a usage error, not the root command.
// SEAM:    rootCmd Execute -> cobra subcommand resolution -> main's error exit.
// ASSERTS: non-zero exit and an "unknown command" diagnostic.
// MUTANT:  set rootCmd.Args = cobra.ArbitraryArgs.
func TestUnknownSubcommandExitsNonZero(t *testing.T) {
	result := runCLI(t, t.TempDir(), nil, "frobnicate")

	if result.exitCode == 0 {
		t.Fatalf("unknown subcommand exited 0; stdout = %q", result.stdout)
	}
	if !strings.Contains(result.stderr, "unknown command") {
		t.Fatalf("stderr missing unknown-command diagnostic: %q", result.stderr)
	}
}

// SCENE:   --service accepts both repeated flags and comma-separated values.
// SEAM:    the real build command's registered flag -> serviceFilter.
// ASSERTS: parsing "--service api,worker --service webapp" yields all three.
// MUTANT:  register the flag with StringVar (or drop it) instead of StringSliceVar.
func TestBuildCommandServiceFlagSupportsRepeatAndComma(t *testing.T) {
	serviceFilter = nil
	if err := buildCmd.Flags().Parse([]string{"--service", "api,worker", "--service", "webapp"}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	want := "api,worker,webapp"
	if got := strings.Join(serviceFilter, ","); got != want {
		t.Fatalf("serviceFilter = %q, want %q", got, want)
	}
}
