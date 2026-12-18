package builder

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/addy-47/dockerz/internal/config"
	"github.com/addy-47/dockerz/internal/discovery"
	"github.com/addy-47/dockerz/internal/logging"
)

const (
	headMarker = "HEADMARKER-UNIQUE-7f3a"
	tailMarker = "TAILMARKER-UNIQUE-9c1e"
)

// installFakeDocker puts a `docker` script that floods stdout and stderr
// with many lines (head marker first, tail marker last) and exits 1 on
// PATH for the duration of the test.
func installFakeDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
echo "` + headMarker + `"
i=0
while [ $i -lt 3000 ]; do
  echo "stdout flood line $i xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
  echo "stderr flood line $i yyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyy" >&2
  i=$((i + 1))
done
echo "` + tailMarker + `" >&2
exit 1
`
	path := filepath.Join(dir, "docker")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir)
	return dir
}

// SCENE:   a noisy failed build reports only its tail, while live progress
//
//	still receives every line.
//
// SEAM:    BuildDockerImage -> BuildResult.BuildOutput and ProgressCb.
// ASSERTS: output is capped and keeps the tail marker (not the head), and the
//
//	callback received both markers for the same service name.
//
// MUTANT:  delete the ProgressCb call, or stop truncating the captured buffer.
func TestBuildDockerImageCapturesTailOnly(t *testing.T) {
	installFakeDocker(t)
	svcDir := t.TempDir()

	run := func(t *testing.T, task BuildTask) {
		t.Helper()
		result := BuildDockerImage(task)
		if result.Status != "failed" {
			t.Fatalf("Status = %q, want failed (output: %.200q)", result.Status, result.BuildOutput)
		}
		if len(result.BuildOutput) > tailBufferLimit+len(tailMarker) {
			t.Errorf("captured output length = %d, want <= %d", len(result.BuildOutput), tailBufferLimit+len(tailMarker))
		}
		if !strings.Contains(result.BuildOutput, tailMarker) {
			t.Errorf("captured output missing tail marker %q", tailMarker)
		}
		if strings.Contains(result.BuildOutput, headMarker) {
			t.Errorf("captured output still contains head marker %q; truncation did not happen", headMarker)
		}
	}

	base := func() BuildTask {
		return BuildTask{
			ServicePath: svcDir,
			ServiceName: "svc",
			ImageName:   "svc",
			Tag:         "test",
			Config:      &config.Config{}, // no BuildKit, no registry: "docker build"
			NeedsBuild:  true,
		}
	}

	t.Run("live progress mode", func(t *testing.T) {
		task := base()
		task.Quiet = true
		var mu sync.Mutex
		var lines strings.Builder
		task.ProgressCb = func(serviceName, line string) {
			mu.Lock()
			defer mu.Unlock()
			lines.WriteString(serviceName + "|" + line + "\n")
		}
		run(t, task)

		mu.Lock()
		delivered := lines.String()
		mu.Unlock()
		if delivered == "" {
			t.Fatal("ProgressCb was never called")
		}
		if !strings.Contains(delivered, "svc|"+headMarker) || !strings.Contains(delivered, "svc|"+tailMarker) {
			t.Errorf("ProgressCb did not receive the full stream (head and tail markers)")
		}
	})

	t.Run("quiet captured mode", func(t *testing.T) {
		task := base()
		task.Quiet = true
		run(t, task)
	})
}

// A non-executable `docker` on PATH makes exec.Cmd.Start fail in the
// live-progress path; the build must report failed with the start error.
func TestBuildDockerImageStartError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("write non-executable docker: %v", err)
	}
	t.Setenv("PATH", dir)

	result := BuildDockerImage(BuildTask{
		ServicePath: t.TempDir(),
		ServiceName: "svc",
		ImageName:   "svc",
		Tag:         "test",
		Config:      &config.Config{},
		NeedsBuild:  true,
		Quiet:       true,
		ProgressCb:  func(string, string) {},
	})
	if result.Status != "failed" {
		t.Fatalf("Status = %q, want failed", result.Status)
	}
	if result.BuildOutput == "" {
		t.Fatal("BuildOutput empty, want the Start error")
	}
	if !strings.Contains(result.BuildOutput, "executable file not found in $PATH") {
		t.Fatalf("BuildOutput = %q, want the real Start cause (non-executable docker)", result.BuildOutput)
	}
}

// Writes far beyond the cap in many small chunks: Len stays capped, and
// String returns exactly the last limit bytes in original order.
func TestTailBufferRingWraps(t *testing.T) {
	var b tailBuffer
	line := func(i int) string { return fmt.Sprintf("line-%05d\n", i) }

	var all strings.Builder
	for i := 0; i < 20000; i++ {
		if _, err := b.Write([]byte(line(i))); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if b.Len() > tailBufferLimit {
			t.Fatalf("Len = %d after write %d, want <= %d", b.Len(), i, tailBufferLimit)
		}
		all.WriteString(line(i))
	}

	want := all.String()
	if len(want) > tailBufferLimit {
		want = want[len(want)-tailBufferLimit:]
	}
	if got := b.String(); got != want {
		t.Fatalf("tail mismatch: got %d bytes, want %d (got tail %.40q, want tail %.40q)",
			len(got), len(want), got[max(0, len(got)-40):], want[max(0, len(want)-40):])
	}
}

// One write larger than the cap keeps only its final limit bytes.
func TestTailBufferOversizedWriteKeepsTail(t *testing.T) {
	var b tailBuffer
	big := make([]byte, tailBufferLimit*2+17)
	for i := range big {
		big[i] = byte('a' + i%26)
	}

	n, err := b.Write(big)
	if err != nil || n != len(big) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(big))
	}
	if b.Len() != tailBufferLimit {
		t.Fatalf("Len = %d, want %d", b.Len(), tailBufferLimit)
	}
	if got, want := b.String(), string(big[len(big)-tailBufferLimit:]); got != want {
		t.Fatalf("tail mismatch after oversized write")
	}
}

// BuildImages with N services and W workers must never run more than W
// docker builds at once. The fake docker logs start/end so overlap is
// counted from the log, not from wall-clock timing.
func TestBuildImagesBoundsWorkerConcurrency(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "docker.log")
	script := "#!/bin/sh\n" +
		"echo start >> " + logPath + "\n" +
		"sleep 0.05\n" +
		"echo end >> " + logPath + "\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(t.TempDir()) // keep build.log out of the repo

	services := make([]discovery.DiscoveredService, 0, 12)
	svcRoot := t.TempDir()
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("svc%d", i)
		svcPath := filepath.Join(svcRoot, name)
		if err := os.Mkdir(svcPath, 0o755); err != nil {
			t.Fatalf("mkdir service: %v", err)
		}
		services = append(services, discovery.DiscoveredService{
			Name: name, Path: svcPath, ImageName: name, Tag: "test", NeedsBuild: true,
		})
	}

	const workers = 4
	results, summary := BuildImages(&config.Config{}, &discovery.DiscoveryResult{Services: services}, workers)
	if len(results) != len(services) {
		t.Fatalf("results = %d, want %d", len(results), len(services))
	}
	if summary.FailedBuilds != 0 {
		t.Fatalf("FailedBuilds = %d, want 0", summary.FailedBuilds)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	cur, maxInFlight := 0, 0
	for _, line := range strings.Fields(string(data)) {
		switch line {
		case "start":
			cur++
			if cur > maxInFlight {
				maxInFlight = cur
			}
		case "end":
			cur--
		}
	}
	if maxInFlight > workers {
		t.Errorf("max in-flight builds = %d, want <= %d", maxInFlight, workers)
	}
	if maxInFlight < 2 {
		t.Errorf("max in-flight builds = %d, want overlap (>= 2)", maxInFlight)
	}
}

// maxProcesses 0 means "use the default", never "start zero workers".
func TestBuildImagesZeroWorkersUsesDefault(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(t.TempDir()) // keep build.log out of the repo

	svcDir := t.TempDir()
	services := []discovery.DiscoveredService{{
		Name: "svc", Path: svcDir, ImageName: "svc", Tag: "test", NeedsBuild: true,
	}}

	results, summary := BuildImages(&config.Config{}, &discovery.DiscoveryResult{Services: services}, 0)
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1 (zero workers would build nothing)", len(results))
	}
	if summary.FailedBuilds != 0 || results[0].Status != "success" {
		t.Fatalf("build with maxProcesses=0 did not run: status=%q failed=%d", results[0].Status, summary.FailedBuilds)
	}
}

// TestBuildArgs pins the exact argv produced for a zero-value per-service
// spec (today's behavior) and checks the per-service fields that are wired.
func TestBuildArgs(t *testing.T) {
	const imageRef = "repo/api:v1"

	tests := []struct {
		name         string
		cfg          *config.Config
		spec         config.Service
		progressFlag string
		want         []string
	}{
		{
			name: "traditional build",
			cfg:  &config.Config{},
			want: []string{"build", "-t", imageRef, "."},
		},
		{
			name:         "traditional ignores progress flag",
			cfg:          &config.Config{},
			spec:         config.Service{},
			progressFlag: "plain",
			want:         []string{"build", "-t", imageRef, "."},
		},
		{
			name: "buildkit cache none falls back to traditional",
			cfg:  &config.Config{EnableBuildKit: true, CacheType: "none"},
			want: []string{"build", "-t", imageRef, "."},
		},
		{
			name:         "buildkit inline default",
			cfg:          &config.Config{EnableBuildKit: true},
			progressFlag: "plain",
			want: []string{
				"buildx", "build", "--load", "--progress=plain",
				"--cache-to=type=inline", "-t", imageRef, ".",
			},
		},
		{
			name:         "buildkit quiet progress",
			cfg:          &config.Config{EnableBuildKit: true, CacheType: "inline"},
			progressFlag: "quiet",
			want: []string{
				"buildx", "build", "--load", "--progress=quiet",
				"--cache-to=type=inline", "-t", imageRef, ".",
			},
		},
		{
			name:         "buildkit registry cache",
			cfg:          &config.Config{EnableBuildKit: true, CacheType: "registry"},
			progressFlag: "plain",
			want: []string{
				"buildx", "build", "--load", "--progress=plain",
				"--cache-from=type=registry,ref=" + imageRef,
				"--cache-to=type=registry,ref=" + imageRef + ",mode=max",
				"-t", imageRef, ".",
			},
		},
		{
			name:         "buildkit target",
			cfg:          &config.Config{EnableBuildKit: true},
			spec:         config.Service{Target: "runtime"},
			progressFlag: "plain",
			want: []string{
				"buildx", "build", "--load", "--progress=plain",
				"--cache-to=type=inline", "--target", "runtime",
				"-t", imageRef, ".",
			},
		},
		{
			name: "traditional target",
			cfg:  &config.Config{},
			spec: config.Service{Target: "runtime"},
			want: []string{"build", "--target", "runtime", "-t", imageRef, "."},
		},
		{
			name: "traditional per-service platform",
			cfg:  &config.Config{},
			spec: config.Service{Platform: "linux/amd64"},
			want: []string{"build", "--platform", "linux/amd64", "-t", imageRef, "."},
		},
		{
			name: "traditional global platform",
			cfg:  &config.Config{Platform: "linux/arm64"},
			want: []string{"build", "--platform", "linux/arm64", "-t", imageRef, "."},
		},
		{
			name: "traditional service platform wins over global",
			cfg:  &config.Config{Platform: "linux/arm64"},
			spec: config.Service{Platform: "linux/amd64"},
			want: []string{"build", "--platform", "linux/amd64", "-t", imageRef, "."},
		},
		{
			name:         "buildkit platform before cache and target",
			cfg:          &config.Config{EnableBuildKit: true},
			spec:         config.Service{Platform: "linux/amd64", Target: "runtime"},
			progressFlag: "plain",
			want: []string{
				"buildx", "build", "--load", "--progress=plain",
				"--platform", "linux/amd64", "--cache-to=type=inline",
				"--target", "runtime", "-t", imageRef, ".",
			},
		},
		{
			name:         "buildkit sorted build args and dockerfile",
			cfg:          &config.Config{EnableBuildKit: true},
			spec:         config.Service{Dockerfile: "Dockerfile.prod", BuildArgs: map[string]string{"ZETA": "z", "ALPHA": "a", "BETA": "b"}},
			progressFlag: "plain",
			want: []string{
				"buildx", "build", "--load", "--progress=plain",
				"--cache-to=type=inline",
				"-f", "Dockerfile.prod",
				"--build-arg", "ALPHA=a", "--build-arg", "BETA=b", "--build-arg", "ZETA=z",
				"-t", imageRef, ".",
			},
		},
		{
			name: "traditional combined target dockerfile and build args",
			cfg:  &config.Config{},
			spec: config.Service{
				Target:     "runtime",
				Dockerfile: "docker/Dockerfile.prod",
				BuildArgs:  map[string]string{"B": "2", "A": "1"},
			},
			want: []string{
				"build", "--target", "runtime",
				"-f", "docker/Dockerfile.prod",
				"--build-arg", "A=1", "--build-arg", "B=2",
				"-t", imageRef, ".",
			},
		},
		{
			name:         "buildkit global env secret",
			cfg:          &config.Config{EnableBuildKit: true, Secrets: []config.SecretSpec{{ID: "gcp", Env: "GCP_TOKEN"}}},
			progressFlag: "plain",
			want: []string{
				"buildx", "build", "--load", "--progress=plain",
				"--cache-to=type=inline",
				"--secret", "id=gcp,env=GCP_TOKEN",
				"-t", imageRef, ".",
			},
		},
		{
			name: "buildkit merged secrets keep merge order",
			cfg: &config.Config{EnableBuildKit: true, Secrets: []config.SecretSpec{
				{ID: "a", Env: "A"},
				{ID: "b", Env: "B"},
			}},
			spec: config.Service{Secrets: []config.SecretSpec{
				{ID: "b", Src: "secrets/b.txt"},
				{ID: "c", Env: "C"},
			}},
			progressFlag: "plain",
			want: []string{
				"buildx", "build", "--load", "--progress=plain",
				"--cache-to=type=inline",
				"--secret", "id=a,env=A",
				"--secret", "id=b,src=secrets/b.txt",
				"--secret", "id=c,env=C",
				"-t", imageRef, ".",
			},
		},
		{
			name: "traditional path never gets secret flags",
			cfg:  &config.Config{Secrets: []config.SecretSpec{{ID: "a", Env: "A"}}},
			want: []string{"build", "-t", imageRef, "."},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildArgs(tt.cfg, tt.spec, imageRef, tt.progressFlag)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("buildArgs() = %q, want %q", got, tt.want)
			}
		})
	}
}

// SCENE:   a per-service spec reaches the real docker command line.
// SEAM:    BuildDockerImage -> exec docker argv (logged by a fake docker).
// ASSERTS: --target from task.Spec is present in the argv.
// MUTANT:  pass config.Service{} (or the global config) instead of task.Spec.
func TestBuildDockerImageUsesTaskSpec(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> " + logPath + "\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir)

	result := BuildDockerImage(BuildTask{
		ServicePath: t.TempDir(),
		ServiceName: "svc",
		ImageName:   "svc",
		Tag:         "test",
		Config:      &config.Config{},
		Spec:        config.Service{Target: "runtime"},
		NeedsBuild:  true,
		Quiet:       true,
	})
	if result.Status != "success" {
		t.Fatalf("Status = %q, want success (output: %.200q)", result.Status, result.BuildOutput)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read argv log: %v", err)
	}
	if !strings.Contains(string(data), "--target runtime") {
		t.Fatalf("docker argv = %q, want --target runtime from task.Spec", string(data))
	}
}

func TestValidateSecretsForTask(t *testing.T) {
	svcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(svcDir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svcDir, "secrets", "token.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	const envName = "DOCKERZ_TEST_SECRET"
	t.Setenv(envName, "SUPERSECRET-value")

	tests := []struct {
		name    string
		cfg     *config.Config
		spec    config.Service
		wantErr string
	}{
		{
			name: "buildkit env ok",
			cfg:  &config.Config{EnableBuildKit: true, Secrets: []config.SecretSpec{{ID: "a", Env: envName}}},
		},
		{
			name: "buildkit src ok",
			cfg:  &config.Config{EnableBuildKit: true},
			spec: config.Service{Secrets: []config.SecretSpec{{ID: "a", Src: "secrets/token.txt"}}},
		},
		{
			name:    "traditional rejected",
			cfg:     &config.Config{Secrets: []config.SecretSpec{{ID: "a", Env: envName}}},
			wantErr: "BuildKit is not active",
		},
		{
			name:    "cache none fallback rejected",
			cfg:     &config.Config{EnableBuildKit: true, CacheType: "none", Secrets: []config.SecretSpec{{ID: "a", Env: envName}}},
			wantErr: "BuildKit is not active",
		},
		{
			name:    "missing env is named",
			cfg:     &config.Config{EnableBuildKit: true, Secrets: []config.SecretSpec{{ID: "a", Env: "DOCKERZ_TEST_MISSING_ENV"}}},
			spec:    config.Service{},
			wantErr: "DOCKERZ_TEST_MISSING_ENV",
		},
		{
			name:    "missing src",
			cfg:     &config.Config{EnableBuildKit: true},
			spec:    config.Service{Secrets: []config.SecretSpec{{ID: "a", Src: "secrets/missing.txt"}}},
			wantErr: "not found",
		},
		{
			name:    "escaping src",
			cfg:     &config.Config{EnableBuildKit: true},
			spec:    config.Service{Secrets: []config.SecretSpec{{ID: "a", Src: "../token.txt"}}},
			wantErr: "escapes",
		},
	}

	// Guarantee the env var is absent for the missing-env case, then let
	// t.Setenv's cleanup restore whatever was there before.
	t.Setenv("DOCKERZ_TEST_MISSING_ENV", "placeholder")
	os.Unsetenv("DOCKERZ_TEST_MISSING_ENV")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := validateSecretsForTask(tt.cfg, tt.spec, svcDir)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateSecretsForTask() unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validateSecretsForTask() error = %v, want containing %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "SUPERSECRET-value") {
				t.Fatalf("error leaked the secret value: %v", err)
			}
		})
	}
}

func TestValidateSecretsForBuild(t *testing.T) {
	svcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(svcDir, "token.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	services := []discovery.DiscoveredService{{
		Path: svcDir,
		Spec: config.Service{Secrets: []config.SecretSpec{{ID: "a", Src: "token.txt"}}},
	}}

	if err := ValidateSecretsForBuild(&config.Config{EnableBuildKit: true}, services); err != nil {
		t.Fatalf("ValidateSecretsForBuild() unexpected error: %v", err)
	}
	if err := ValidateSecretsForBuild(&config.Config{}, services); err == nil {
		t.Fatal("ValidateSecretsForBuild() expected error without BuildKit (dry-run path)")
	}
	if err := ValidateSecretsForBuild(&config.Config{EnableBuildKit: true, CacheType: "none"}, services); err == nil {
		t.Fatal("ValidateSecretsForBuild() expected error with cache_type none")
	}

	missing := []discovery.DiscoveredService{{
		Path: svcDir,
		Spec: config.Service{Secrets: []config.SecretSpec{{ID: "a", Src: "missing.txt"}}},
	}}
	if err := ValidateSecretsForBuild(&config.Config{EnableBuildKit: true}, missing); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("ValidateSecretsForBuild() missing src error = %v, want not found", err)
	}

	escaping := []discovery.DiscoveredService{{
		Path: svcDir,
		Spec: config.Service{Secrets: []config.SecretSpec{{ID: "a", Src: "../outside.txt"}}},
	}}
	if err := ValidateSecretsForBuild(&config.Config{EnableBuildKit: true}, escaping); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("ValidateSecretsForBuild() escaping src error = %v, want escapes", err)
	}
}

// installEchoEnvDocker installs a fake docker that echoes an env var to both
// streams and exits 1, to prove captured output is redacted.
func installEchoEnvDocker(t *testing.T, envName string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo \"stdout secret: $" + envName + "\"\n" +
		"echo \"stderr secret: $" + envName + "\" >&2\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir)
}

func TestBuildDockerImageRedactsSecretValues(t *testing.T) {
	const envName = "DOCKERZ_REDACT_TEST"
	const secretValue = "SUPERSECRET-9f3a"
	t.Setenv(envName, secretValue)
	installEchoEnvDocker(t, envName)

	result := BuildDockerImage(BuildTask{
		ServicePath: t.TempDir(),
		ServiceName: "svc",
		ImageName:   "svc",
		Tag:         "test",
		Config: &config.Config{EnableBuildKit: true,
			Secrets: []config.SecretSpec{{ID: "tok", Env: envName}}},
		NeedsBuild: true,
		Quiet:      true,
	})

	if result.Status != "failed" {
		t.Fatalf("Status = %q, want failed", result.Status)
	}
	if strings.Contains(result.BuildOutput, secretValue) {
		t.Fatalf("BuildOutput leaked secret value: %q", result.BuildOutput)
	}
	if !strings.Contains(result.BuildOutput, "***") {
		t.Fatalf("BuildOutput not redacted: %q", result.BuildOutput)
	}
}

// installEchoFileDocker installs a fake docker that prints the file named by
// DOCKERZ_ECHO_FILE to both streams and exits 1.
func installEchoFileDocker(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"cat \"$DOCKERZ_ECHO_FILE\"\n" +
		"cat \"$DOCKERZ_ECHO_FILE\" >&2\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestBuildImagesRedactsSrcSecretValues(t *testing.T) {
	const secretValue = "SRC-SUPERSECRET-4b2d"
	installEchoFileDocker(t)
	t.Chdir(t.TempDir()) // keep build.log out of the repo

	svcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(svcDir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(svcDir, "secrets", "token.txt")
	if err := os.WriteFile(secretFile, []byte(secretValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKERZ_ECHO_FILE", secretFile)

	lg, err := logging.NewLogger("build.log")
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	SetLogger(lg)
	t.Cleanup(func() {
		SetLogger(nil)
		lg.Close()
	})

	services := []discovery.DiscoveredService{{
		Path: svcDir, Name: "svc", ImageName: "svc", Tag: "test", NeedsBuild: true,
	}}
	cfg := &config.Config{EnableBuildKit: true,
		Secrets: []config.SecretSpec{{ID: "tok", Src: "secrets/token.txt"}}}

	results, summary := BuildImages(cfg, &discovery.DiscoveryResult{Services: services}, 1)
	if summary.FailedBuilds != 1 {
		t.Fatalf("FailedBuilds = %d, want 1", summary.FailedBuilds)
	}
	for _, r := range results {
		if strings.Contains(r.BuildOutput, secretValue) {
			t.Fatalf("result BuildOutput leaked src secret: %q", r.BuildOutput)
		}
		if !strings.Contains(r.BuildOutput, "***") {
			t.Fatalf("result BuildOutput not redacted: %q", r.BuildOutput)
		}
	}

	data, err := os.ReadFile("build.log")
	if err != nil {
		t.Fatalf("read build.log: %v", err)
	}
	if strings.Contains(string(data), secretValue) {
		t.Fatalf("build.log leaked src secret: %q", string(data))
	}
	if !strings.Contains(string(data), "***") {
		t.Fatalf("build.log not redacted: %q", string(data))
	}
}

func TestBuildImagesDoesNotLogSecretValues(t *testing.T) {
	const envName = "DOCKERZ_REDACT_LOG_TEST"
	const secretValue = "SUPERSECRET-log-7c1e"
	t.Setenv(envName, secretValue)
	installEchoEnvDocker(t, envName)
	t.Chdir(t.TempDir()) // keep build.log out of the repo

	// BuildImages writes build.log through the injected logger now.
	lg, err := logging.NewLogger("build.log")
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	SetLogger(lg)
	t.Cleanup(func() {
		SetLogger(nil)
		lg.Close()
	})

	svcDir := t.TempDir()
	services := []discovery.DiscoveredService{{
		Path: svcDir, Name: "svc", ImageName: "svc", Tag: "test", NeedsBuild: true,
	}}
	cfg := &config.Config{EnableBuildKit: true,
		Secrets: []config.SecretSpec{{ID: "tok", Env: envName}}}

	results, summary := BuildImages(cfg, &discovery.DiscoveryResult{Services: services}, 1)
	if summary.FailedBuilds != 1 {
		t.Fatalf("FailedBuilds = %d, want 1", summary.FailedBuilds)
	}
	for _, r := range results {
		if strings.Contains(r.BuildOutput, secretValue) {
			t.Fatalf("result BuildOutput leaked secret value: %q", r.BuildOutput)
		}
	}

	data, err := os.ReadFile("build.log")
	if err != nil {
		t.Fatalf("read build.log: %v", err)
	}
	if strings.Contains(string(data), secretValue) {
		t.Fatalf("build.log leaked secret value: %q", string(data))
	}
}

func TestBuildDockerImageFailsFastWithoutBuildKit(t *testing.T) {
	const envName = "DOCKERZ_NO_BUILDKIT_TEST"
	const secretValue = "SUPERSECRET-nobuildkit"
	t.Setenv(envName, secretValue)

	// If the guard fails, this fake docker makes the test fail instead of
	// running a real build.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	result := BuildDockerImage(BuildTask{
		ServicePath: t.TempDir(),
		ServiceName: "svc",
		ImageName:   "svc",
		Tag:         "test",
		Config:      &config.Config{Secrets: []config.SecretSpec{{ID: "tok", Env: envName}}},
		NeedsBuild:  true,
		Quiet:       true,
	})
	if result.Status != "failed" {
		t.Fatalf("Status = %q, want failed", result.Status)
	}
	if !strings.Contains(result.BuildOutput, "BuildKit is not active") {
		t.Fatalf("BuildOutput = %q, want BuildKit error", result.BuildOutput)
	}
	if strings.Contains(result.BuildOutput, secretValue) {
		t.Fatalf("BuildOutput leaked secret value: %q", result.BuildOutput)
	}
}

func TestBuildArgsNeverContainsSecretValues(t *testing.T) {
	const envName = "DOCKERZ_ARGV_SECRET"
	const secretValue = "SUPERSECRET-argv"
	t.Setenv(envName, secretValue)

	args := buildArgs(&config.Config{EnableBuildKit: true,
		Secrets: []config.SecretSpec{{ID: "a", Env: envName}}}, config.Service{}, "img:tag", "plain")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "id=a,env="+envName) {
		t.Fatalf("argv missing secret reference: %q", joined)
	}
	if strings.Contains(joined, secretValue) {
		t.Fatalf("argv leaked secret value: %q", joined)
	}
}
