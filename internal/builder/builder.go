package builder

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/addy-47/dockerz/internal/config"
	"github.com/addy-47/dockerz/internal/discovery"
	"github.com/addy-47/dockerz/internal/logging"
)

var logger *logging.Logger

const tailBufferLimit = 64 * 1024

// tailBuffer is a concurrency-safe ring buffer that keeps only the last
// tailBufferLimit bytes written to it. It replaces bytes.Buffer at call
// sites where stdout and stderr are written from separate goroutines.
type tailBuffer struct {
	mu   sync.Mutex
	buf  []byte // ring storage, grows to at most tailBufferLimit
	head int    // oldest byte once full (also the next write position)
	size int    // number of valid bytes
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)

	// Fill any free space first, growing the backing array up to the cap.
	if b.size < tailBufferLimit && len(p) > 0 {
		want := b.size + len(p)
		if want > tailBufferLimit {
			want = tailBufferLimit
		}
		if want > len(b.buf) {
			grown := make([]byte, want)
			copy(grown, b.buf[:b.size])
			b.buf = grown
		}
		take := len(b.buf) - b.size
		if take > len(p) {
			take = len(p)
		}
		copy(b.buf[b.size:], p[:take])
		b.size += take
		p = p[take:]
	}

	// The ring is full: overwrite the oldest bytes in place.
	for _, c := range p {
		b.buf[b.head] = c
		b.head = (b.head + 1) % tailBufferLimit
	}
	return n, nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.head == 0 {
		return string(b.buf[:b.size])
	}
	out := make([]byte, 0, b.size)
	out = append(out, b.buf[b.head:b.size]...)
	out = append(out, b.buf[:b.head]...)
	return string(out)
}

func (b *tailBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.size
}

// SetLogger sets the package-level logger for the builder package
func SetLogger(l *logging.Logger) {
	logger = l
}

// GetGitCommitID fetches the short Git commit ID for default tagging
func GetGitCommitID() string {
	cmd := exec.Command("git", "rev-parse", "--short", "HEAD")
	output, err := cmd.Output()
	if err != nil {
		if logger != nil {
			logger.Error(logging.CATEGORY_GIT, "Failed to fetch Git commit ID. Ensure this is a Git repository.")
		}
		return "unknown"
	}
	return strings.TrimSpace(string(output))
}

// CheckRegistryAuth verifies Docker can authenticate to the configured registry.
// It checks that Docker is running and prints a registry-specific hint if auth fails.
func CheckRegistryAuth(cfg *config.Config) error {
	if cfg.RegistryURL == "" {
		return nil // No registry configured, nothing to check
	}

	// Try docker info as a basic connectivity check
	dockerCmd := exec.Command("docker", "info")
	if err := dockerCmd.Run(); err != nil {
		return fmt.Errorf("Docker daemon is not available: %w", err)
	}

	// Try docker manifest inspect to verify registry auth.
	// Use a non-existent tag to avoid pulling. A "no such manifest" error
	// means auth is fine (image doesn't exist). Other errors mean auth failed.
	testImage := cfg.RegistryURL + "/dockerz-auth-check:test"
	testCmd := exec.Command("docker", "manifest", "inspect", testImage)
	output, err := testCmd.CombinedOutput()
	if err != nil {
		errMsg := strings.ToLower(string(output))
		// "no such manifest" / "manifest unknown" = auth OK, image doesn't exist
		if strings.Contains(errMsg, "no such manifest") || strings.Contains(errMsg, "manifest unknown") || strings.Contains(errMsg, "not found") {
			return nil
		}
		// Real auth failure — show registry-specific hint
		hint := registryAuthHint(cfg.RegistryURL)
		return fmt.Errorf("registry authentication failed: %s. %s", strings.TrimSpace(string(output)), hint)
	}
	return nil
}

// registryAuthHint returns a shell command hint for authenticating to a registry
// based on the URL pattern.
func registryAuthHint(registryURL string) string {
	switch {
	case strings.Contains(registryURL, "pkg.dev"):
		// Google Artifact Registry
		host := strings.SplitN(registryURL, "/", 2)[0]
		return fmt.Sprintf("Run: gcloud auth configure-docker %s", host)
	case strings.Contains(registryURL, "dkr.ecr"):
		// AWS ECR
		parts := strings.SplitN(registryURL, ".", 2)
		region := ""
		if len(parts) >= 2 {
			subParts := strings.SplitN(parts[1], ".", 3)
			if len(subParts) >= 2 {
				region = subParts[0]
			}
		}
		if region != "" {
			return fmt.Sprintf("Run: aws ecr get-login-password --region %s | docker login --username AWS --password-stdin %s", region, strings.SplitN(registryURL, "/", 2)[0])
		}
		return fmt.Sprintf("Run: aws ecr get-login-password | docker login --username AWS --password-stdin %s", strings.SplitN(registryURL, "/", 2)[0])
	case strings.Contains(registryURL, "azurecr.io"):
		// Azure Container Registry
		return fmt.Sprintf("Run: az acr login --name %s", strings.SplitN(registryURL, ".", 2)[0])
	default:
		// Generic Docker registry
		host := strings.SplitN(registryURL, "/", 2)[0]
		return fmt.Sprintf("Run: docker login %s", host)
	}
}

// appendServiceArgs appends the per-service Dockerfile and build-arg flags.
// Build-arg keys are sorted so the argv is deterministic. Values are never
// logged (there is no sensitivity marking; dockerz prints only image refs).
func appendServiceArgs(args []string, spec config.Service) []string {
	if spec.Dockerfile != "" {
		args = append(args, "-f", spec.Dockerfile)
	}

	keys := make([]string, 0, len(spec.BuildArgs))
	for key := range spec.BuildArgs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "--build-arg", key+"="+spec.BuildArgs[key])
	}
	return args
}

// appendSecretArgs adds BuildKit --secret flags in merged order. Only the ID
// and the env NAME or file path are passed; values are never placed on argv.
func appendSecretArgs(args []string, secrets []config.SecretSpec) []string {
	for _, s := range secrets {
		if s.Env != "" {
			args = append(args, "--secret", "id="+s.ID+",env="+s.Env)
			continue
		}
		args = append(args, "--secret", "id="+s.ID+",src="+s.Src)
	}
	return args
}

// buildkitActive reports whether the build path uses docker buildx.
func buildkitActive(cfg *config.Config) bool {
	cacheType := cfg.CacheType
	if cacheType == "" {
		cacheType = "inline"
	}
	return cfg.EnableBuildKit && cacheType != "none"
}

// mergedSecrets returns the effective secret list for one service.
func mergedSecrets(cfg *config.Config, spec config.Service) []config.SecretSpec {
	return config.MergeSecrets(cfg.Secrets, spec.Secrets)
}

// validateSecretsForTask returns the merged secrets after checking that they
// can be honored. It fails when BuildKit is inactive, when a src file is
// missing or escapes the service directory, or when an env NAME is not set in
// the environment. It never reads or prints a secret value.
func validateSecretsForTask(cfg *config.Config, spec config.Service, servicePath string) ([]config.SecretSpec, error) {
	merged := mergedSecrets(cfg, spec)
	if len(merged) == 0 {
		return nil, nil
	}

	if !buildkitActive(cfg) {
		return nil, fmt.Errorf("service %s: %d BuildKit secret(s) configured but BuildKit is not active (enable_buildkit must be true and cache_type must not be \"none\")", servicePath, len(merged))
	}

	for _, s := range merged {
		if s.Env != "" {
			if _, ok := os.LookupEnv(s.Env); !ok {
				return nil, fmt.Errorf("service %s: secret %q requires environment variable %s, which is not set", servicePath, s.ID, s.Env)
			}
		}
		if s.Src != "" {
			if err := config.ValidateSecretSrc(servicePath, s.Src); err != nil {
				return nil, fmt.Errorf("service %s: secret %q: %w", servicePath, s.ID, err)
			}
		}
	}
	return merged, nil
}

// ValidateSecretsForBuild checks every service before a build (or dry-run).
// It verifies BuildKit is active when secrets exist and that src files exist
// inside their service directory. Env presence is checked per task.
func ValidateSecretsForBuild(cfg *config.Config, services []discovery.DiscoveredService) error {
	for _, svc := range services {
		merged := mergedSecrets(cfg, svc.Spec)
		if len(merged) == 0 {
			continue
		}
		if !buildkitActive(cfg) {
			return fmt.Errorf("service %s: %d BuildKit secret(s) configured but BuildKit is not active (enable_buildkit must be true and cache_type must not be \"none\")", svc.Path, len(merged))
		}
		for _, s := range merged {
			if s.Src == "" {
				continue
			}
			if err := config.ValidateSecretSrc(svc.Path, s.Src); err != nil {
				return fmt.Errorf("service %s: secret %q: %w", svc.Path, s.ID, err)
			}
		}
	}
	return nil
}

// maxRedactedSecretBytes caps how much of a file secret is read for redaction.
// A larger file is truncated: Docker would fail on it anyway.
const maxRedactedSecretBytes = 1 << 20 // 1 MiB

// secretRedactor builds a replacer for secret values so captured output cannot
// leak them. Env values and file (src) contents are read only for redaction,
// never logged. Both the raw and whitespace-trimmed forms are replaced because
// a Dockerfile may print either.
func secretRedactor(secrets []config.SecretSpec, servicePath string) *strings.Replacer {
	var pairs []string
	seen := make(map[string]bool)
	var add func(string)
	add = func(v string) {
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		pairs = append(pairs, v, "***")
		if trimmed := strings.TrimSpace(v); trimmed != v {
			add(trimmed)
		}
	}

	for _, s := range secrets {
		switch {
		case s.Env != "":
			if v, ok := os.LookupEnv(s.Env); ok {
				add(v)
			}
		case s.Src != "":
			rel, err := config.SecretSrcPath(servicePath, s.Src)
			if err != nil {
				continue // validation already reported this
			}
			f, err := os.Open(filepath.Join(servicePath, rel))
			if err != nil {
				continue // Docker will fail on a missing secret file
			}
			data, err := io.ReadAll(io.LimitReader(f, maxRedactedSecretBytes))
			f.Close()
			if err != nil {
				continue
			}
			add(string(data))
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	return strings.NewReplacer(pairs...)
}

func redact(r *strings.Replacer, s string) string {
	if r == nil {
		return s
	}
	return r.Replace(s)
}

// redactingWriter scrubs known secret values before they reach a terminal or
// build.log. Redaction is per write: a value split across two writes could
// slip through.
// shortcut: per-write redaction, upgrade to a streaming matcher if Docker
// ever chunks a secret value across writes.
type redactingWriter struct {
	w io.Writer
	r *strings.Replacer
}

func (rw redactingWriter) Write(p []byte) (int, error) {
	if _, err := rw.w.Write([]byte(rw.r.Replace(string(p)))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func redactWriter(w io.Writer, r *strings.Replacer) io.Writer {
	if r == nil {
		return w
	}
	return redactingWriter{w: w, r: r}
}

// buildArgs returns the full docker argv (excluding the "docker" binary) for a
// single build. It is pure: the same inputs always produce the same argv.
// progressFlag applies only to the buildx path.
func buildArgs(cfg *config.Config, spec config.Service, imageRef, progressFlag string) []string {
	cacheType := cfg.CacheType
	if cacheType == "" {
		cacheType = "inline" // Default fallback
	}

	// Per-service platform wins over the global one; empty keeps the host default.
	platform := spec.Platform
	if platform == "" {
		platform = cfg.Platform
	}

	if cfg.EnableBuildKit && cacheType != "none" {
		args := []string{"buildx", "build", "--load", "--progress=" + progressFlag}
		if platform != "" {
			args = append(args, "--platform", platform)
		}

		switch cacheType {
		case "inline":
			// Inline cache is stored in the image itself.
			// No --cache-from needed — Docker uses it automatically
			// from the local layer cache on subsequent builds.
			// Adding --cache-from=type=registry here would attempt
			// a remote pull that fails when the image doesn't exist.
			args = append(args, "--cache-to=type=inline")
		case "registry":
			args = append(args,
				"--cache-from=type=registry,ref="+imageRef,
				"--cache-to=type=registry,ref="+imageRef+",mode=max")
		}

		if spec.Target != "" {
			args = append(args, "--target", spec.Target)
		}
		args = appendServiceArgs(args, spec)
		args = appendSecretArgs(args, mergedSecrets(cfg, spec))

		return append(args, "-t", imageRef, ".")
	}

	args := []string{"build"}
	if platform != "" {
		args = append(args, "--platform", platform)
	}
	if spec.Target != "" {
		args = append(args, "--target", spec.Target)
	}
	args = appendServiceArgs(args, spec)
	return append(args, "-t", imageRef, ".")
}

// BuildDockerImage builds a single Docker image
func BuildDockerImage(task BuildTask) BuildResult {
	result := BuildResult{
		Service:   task.ServicePath,
		StartTime: time.Now(),
	}

	// Skip build if smart features indicate it shouldn't be built
	if !task.NeedsBuild {
		result.Status = "skipped"
		result.EndTime = time.Now()
		if logger != nil {
			logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Skipping build for %s (smart orchestration)", task.ServicePath))
		}
		return result
	}

	// Validate BuildKit secrets before any Docker work. Failures name the
	// service, secret ID, and env NAME only; values are never included.
	secrets, err := validateSecretsForTask(task.Config, task.Spec, task.ServicePath)
	if err != nil {
		result.Status = "failed"
		result.BuildOutput = err.Error()
		result.EndTime = time.Now()
		if logger != nil {
			logger.Error(logging.CATEGORY_BUILD, fmt.Sprintf("Cannot build %s: %v", task.ServicePath, err))
		}
		return result
	}
	redactor := secretRedactor(secrets, task.ServicePath)

	// Construct full image name
	var imageFullName string
	if task.Config.RegistryURL != "" {
		imageFullName = fmt.Sprintf("%s/%s:%s", task.Config.RegistryURL, task.ImageName, task.Tag)
	} else {
		imageFullName = fmt.Sprintf("%s:%s", task.ImageName, task.Tag)
	}

	result.Image = imageFullName
	result.ImageName = task.ImageName
	result.ServiceName = task.ServiceName
	// Use ServiceName for display identification (may differ from ImageName)

	if !task.Quiet && logger != nil {
		logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Building image for %s: %s", task.ServicePath, imageFullName))
	}

	// Build the image
	var buildCmd *exec.Cmd
	cacheType := task.Config.CacheType
	if cacheType == "" {
		cacheType = "inline" // Default fallback
	}

	if task.Config.EnableBuildKit && cacheType != "none" {
		// Use BuildKit for better caching and performance.
		// When a progress callback is set (live display active), always use
		// --progress=plain so we can capture real Docker step output.
		// Fall back to --progress=quiet only when there's no display.
		progressFlag := "plain"
		if task.Quiet && task.ProgressCb == nil {
			progressFlag = "quiet"
		}
		buildCmd = exec.Command("docker", buildArgs(task.Config, task.Spec, imageFullName, progressFlag)...)
		buildCmd.Env = append(os.Environ(), "DOCKER_BUILDKIT=1", "BUILDKIT_PROGRESS=plain")
		if !task.Quiet && logger != nil {
			logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Building %s with BuildKit (cache: %s)", imageFullName, cacheType))
		}
	} else {
		// Use traditional docker build
		buildCmd = exec.Command("docker", buildArgs(task.Config, task.Spec, imageFullName, "")...)
		if !task.Quiet && logger != nil {
			logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Building %s with traditional docker build", imageFullName))
		}
	}

	buildCmd.Dir = task.ServicePath

	// Capture build output: buffer for build.log (on failure) and optionally
	// feed Docker --progress=plain lines to the live display via ProgressCb.
	// Three modes:
	//   1. Quiet + ProgressCb → read piped output line-by-line, display Docker steps
	//   2. Quiet alone          → capture to buffer only (legacy)
	//   3. Not quiet            → tee to terminal AND buffer
	var buildBuf tailBuffer
	switch {
	case task.Quiet && task.ProgressCb != nil:
		// Live display mode: pipe stdout+stderr, read line-by-line.
		stdout, _ := buildCmd.StdoutPipe()
		stderr, _ := buildCmd.StderrPipe()

		var wg sync.WaitGroup
		wg.Add(2)

		readPipe := func(rc io.ReadCloser) {
			defer wg.Done()
			scanner := bufio.NewScanner(rc)
			scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)
			for scanner.Scan() {
				line := redact(redactor, scanner.Text())
				// Write releases the buffer lock before the callback runs.
				buildBuf.Write([]byte(line + "\n"))
				// Use ServiceName for display identification
				task.ProgressCb(task.ServiceName, line)
			}
			rc.Close()
		}

		go readPipe(stdout)
		go readPipe(stderr)

		if err := buildCmd.Start(); err != nil {
			// Readers started before Start; close the pipes so they
			// exit, then wait for them before returning.
			stdout.Close()
			stderr.Close()
			wg.Wait()
			result.Status = "failed"
			result.BuildOutput = err.Error()
			result.EndTime = time.Now()
			return result
		}
		wg.Wait()
		if err := buildCmd.Wait(); err != nil {
			result.Status = "failed"
			if buildBuf.Len() > 0 {
				result.BuildOutput = strings.TrimSpace(buildBuf.String())
			} else {
				result.BuildOutput = err.Error()
			}
			result.EndTime = time.Now()
			return result
		}

	case task.Quiet:
		// Quiet mode without display — capture to buffer only.
		buildCmd.Stdout = redactWriter(&buildBuf, redactor)
		buildCmd.Stderr = redactWriter(&buildBuf, redactor)
		if err := buildCmd.Run(); err != nil {
			result.Status = "failed"
			if buildBuf.Len() > 0 {
				result.BuildOutput = strings.TrimSpace(buildBuf.String())
			} else {
				result.BuildOutput = err.Error()
			}
			result.EndTime = time.Now()
			return result
		}

	default:
		// Not quiet — tee to terminal and buffer.
		buildCmd.Stdout = io.MultiWriter(redactWriter(os.Stdout, redactor), redactWriter(&buildBuf, redactor))
		buildCmd.Stderr = io.MultiWriter(redactWriter(os.Stderr, redactor), redactWriter(&buildBuf, redactor))
		if err := buildCmd.Run(); err != nil {
			if logger != nil {
				logger.Error(logging.CATEGORY_BUILD, fmt.Sprintf("Failed to build %s", imageFullName))
			}
			result.Status = "failed"
			if buildBuf.Len() > 0 {
				result.BuildOutput = strings.TrimSpace(buildBuf.String())
			} else {
				result.BuildOutput = err.Error()
			}
			result.EndTime = time.Now()
			return result
		}
		if logger != nil {
			logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Successfully built %s", imageFullName))
		}
	}

	result.Status = "success"
	result.EndTime = time.Now()

	// Push to registry if enabled and build was successful
	if task.Config.RegistryURL != "" && task.Config.PushToRegistry && result.Status == "success" {
		if !task.Quiet && logger != nil {
			logger.Info(logging.CATEGORY_BUILD, fmt.Sprintf("Queueing push to registry: %s", imageFullName))
		}
		result.PushStatus = "queued"
	}

	return result
}
