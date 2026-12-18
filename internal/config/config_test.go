package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateTxtFile(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"empty path", "", false},
		{"valid .txt", "changes.txt", false},
		{"valid .TXT uppercase", "changes.TXT", false},
		{"no extension", "changes", true},
		{"wrong extension .csv", "changes.csv", true},
		{"wrong extension .yaml", "changes.yaml", true},
		{"wrong extension .json", "changes.json", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateTxtFile(tt.path)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateTxtFile(%q) error = %v, wantErr = %v", tt.path, err, tt.wantErr)
			}
		})
	}
}

func TestSaveSampleConfig(t *testing.T) {
	// Test saving to a temp location
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	err := SaveSampleConfig(configPath)
	if err != nil {
		t.Fatalf("SaveSampleConfig() unexpected error: %v", err)
	}

	// Verify file exists
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		t.Fatal("SaveSampleConfig() did not create the file")
	}

	// Verify content is non-empty
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("failed to read saved config: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("SaveSampleConfig() created empty file")
	}

	// The sample must be loadable and carry its documented values. A broken
	// template (bad YAML or a dropped key) fails here.
	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig(sample) failed: %v", err)
	}
	if cfg.Project != "my-gcp-project" || cfg.Region != "us-central1" || cfg.GAR != "my-artifact-registry" {
		t.Errorf("sample registry fields = project %q region %q gar %q", cfg.Project, cfg.Region, cfg.GAR)
	}
	if cfg.GlobalTag != "latest" {
		t.Errorf("GlobalTag = %q, want latest", cfg.GlobalTag)
	}
	if cfg.MaxProcesses != 4 || cfg.PushConcurrency != 2 || cfg.CacheType != "inline" {
		t.Errorf("sample build defaults = %d/%d/%q, want 4/2/inline", cfg.MaxProcesses, cfg.PushConcurrency, cfg.CacheType)
	}
	if !cfg.PushToRegistry {
		t.Error("PushToRegistry = false, want true from the sample")
	}

	// Test saving again (should fail - file exists)
	err = SaveSampleConfig(configPath)
	if err == nil {
		t.Fatal("SaveSampleConfig() should error when file already exists")
	}
}

func TestLoadConfig_MissingFile(t *testing.T) {
	_, err := LoadConfig("/nonexistent/path/build.yaml")
	if err == nil {
		t.Fatal("LoadConfig() expected error for missing file")
	}
}

func TestLoadConfig_InvalidYAML(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	// Write invalid YAML
	if err := os.WriteFile(configPath, []byte("invalid: [yaml: broken"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := LoadConfig(configPath)
	if err == nil {
		t.Fatal("LoadConfig() expected error for invalid YAML")
	}
}

func TestLoadConfig_ValidMinimal(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	yamlContent := `
project: my-project
gar: my-repo
region: us-central1
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}

	// Verify defaults are applied
	if cfg.Project != "my-project" {
		t.Errorf("Project = %q, want %q", cfg.Project, "my-project")
	}
	if cfg.MaxProcesses != 4 {
		t.Errorf("MaxProcesses = %d, want 4", cfg.MaxProcesses)
	}
	if cfg.PushConcurrency != 2 {
		t.Errorf("PushConcurrency = %d, want 2", cfg.PushConcurrency)
	}
	if cfg.CacheType != "inline" {
		t.Errorf("CacheType = %q, want %q", cfg.CacheType, "inline")
	}
	if cfg.GitCacheTTL != "5m" {
		t.Errorf("GitCacheTTL = %q, want %q", cfg.GitCacheTTL, "5m")
	}
	if cfg.CacheTTL != "24h" {
		t.Errorf("CacheTTL = %q, want %q", cfg.CacheTTL, "24h")
	}
	if !cfg.EnableBuildKit {
		t.Error("EnableBuildKit should default to true")
	}

	// Platform-aware resource thresholds must be applied, not left at zero.
	cpu, mem, disk := defaultThresholds()
	if cfg.MaxCPUThreshold != cpu || cfg.MaxMemoryThreshold != mem || cfg.MaxDiskThreshold != disk {
		t.Errorf("thresholds = %v/%v/%v, want %v/%v/%v",
			cfg.MaxCPUThreshold, cfg.MaxMemoryThreshold, cfg.MaxDiskThreshold, cpu, mem, disk)
	}
	if cfg.MaxCPUThreshold <= 0 || cfg.MaxMemoryThreshold <= 0 || cfg.MaxDiskThreshold <= 0 {
		t.Errorf("thresholds not applied: %v/%v/%v", cfg.MaxCPUThreshold, cfg.MaxMemoryThreshold, cfg.MaxDiskThreshold)
	}
}

func TestLoadConfig_GARValidation(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	// use_gar=true but missing project/gar/region
	yamlContent := `
use_gar: true
project: ""
gar: ""
region: ""
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := LoadConfig(configPath)
	if err == nil {
		t.Fatal("LoadConfig() expected error for missing GAR fields")
	}
}

func TestLoadConfig_InvalidCacheType(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	yamlContent := `
cache_type: invalid-cache
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := LoadConfig(configPath)
	if err == nil {
		t.Fatal("LoadConfig() expected error for invalid cache_type")
	}
}

func TestLoadConfig_InvalidGitCacheTTL(t *testing.T) {
	for _, ttl := range []string{"not-a-duration", "-5m"} {
		t.Run(ttl, func(t *testing.T) {
			tmpDir := t.TempDir()
			configPath := filepath.Join(tmpDir, "build.yaml")

			yamlContent := "git_cache_ttl: " + ttl + "\n"
			if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
				t.Fatalf("failed to write test file: %v", err)
			}

			_, err := LoadConfig(configPath)
			if err == nil {
				t.Fatalf("LoadConfig() expected error for git_cache_ttl %q", ttl)
			}
		})
	}
	// 0s stays valid: it means "no override".
	if err := Validate(&Config{GitCacheTTL: "0s"}); err != nil {
		t.Errorf("Validate(0s) = %v, want nil", err)
	}
	if err := Validate(&Config{GitCacheTTL: "-1s"}); err == nil {
		t.Error("Validate(-1s) = nil, want error")
	}
}

func TestLoadConfig_InvalidCacheTTL(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	yamlContent := `
cache_ttl: bad-value
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := LoadConfig(configPath)
	if err == nil {
		t.Fatal("LoadConfig() expected error for invalid cache_ttl")
	}
}

func TestLoadConfig_BackwardCompatServicesDirString(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	// services_dir as a single string (old format)
	yamlContent := `
services_dir: services,backend
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}

	if len(cfg.ServicesDir) != 2 {
		t.Fatalf("ServicesDir length = %d, want 2", len(cfg.ServicesDir))
	}
	if cfg.ServicesDir[0] != "services" {
		t.Errorf("ServicesDir[0] = %q, want %q", cfg.ServicesDir[0], "services")
	}
	if cfg.ServicesDir[1] != "backend" {
		t.Errorf("ServicesDir[1] = %q, want %q", cfg.ServicesDir[1], "backend")
	}
}

func TestLoadConfig_BackwardCompatServicesDirList(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	// services_dir as a list (new format)
	yamlContent := `
services_dir:
  - services
  - backend
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}

	if len(cfg.ServicesDir) != 2 {
		t.Fatalf("ServicesDir length = %d, want 2", len(cfg.ServicesDir))
	}
	if cfg.ServicesDir[0] != "services" {
		t.Errorf("ServicesDir[0] = %q, want %q", cfg.ServicesDir[0], "services")
	}
	if cfg.ServicesDir[1] != "backend" {
		t.Errorf("ServicesDir[1] = %q, want %q", cfg.ServicesDir[1], "backend")
	}
}

func TestLoadConfig_InputChangedServicesValidation(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	// input_changed_services without .txt extension should fail
	yamlContent := `
input_changed_services: changes.csv
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := LoadConfig(configPath)
	if err == nil {
		t.Fatal("LoadConfig() expected error for non-.txt input file")
	}
}

func TestLoadConfig_OutputChangedServicesValidation(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	yamlContent := `
output_changed_services: results.csv
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := LoadConfig(configPath)
	if err == nil {
		t.Fatal("LoadConfig() expected error for non-.txt output file")
	}
}

func TestLoadConfig_WithExplicitValues(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	yamlContent := `
project: prod-project
gar: prod-repo
region: europe-west1
global_tag: v2.0.0
max_processes: 8
platform: linux/arm64
push_concurrency: 4
cache_type: registry
enable_buildkit: true
git_cache_ttl: 10m
cache_ttl: 48h
services:
  - name: services/api
    image_name: my-api
    tag: v1.0.0
    target: runtime
    platform: linux/amd64
    build_args:
      VERSION: 1.2.3
      VITE_MODE: production
      lower_key: kept
    dockerfile: docker/Dockerfile.prod
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}

	if cfg.Project != "prod-project" {
		t.Errorf("Project = %q, want %q", cfg.Project, "prod-project")
	}
	if cfg.GlobalTag != "v2.0.0" {
		t.Errorf("GlobalTag = %q, want %q", cfg.GlobalTag, "v2.0.0")
	}
	if cfg.MaxProcesses != 8 {
		t.Errorf("MaxProcesses = %d, want 8", cfg.MaxProcesses)
	}
	if cfg.Platform != "linux/arm64" {
		t.Errorf("Platform = %q, want %q", cfg.Platform, "linux/arm64")
	}
	if cfg.PushConcurrency != 4 {
		t.Errorf("PushConcurrency = %d, want 4", cfg.PushConcurrency)
	}
	if cfg.CacheType != "registry" {
		t.Errorf("CacheType = %q, want %q", cfg.CacheType, "registry")
	}
	if cfg.GitCacheTTL != "10m" {
		t.Errorf("GitCacheTTL = %q, want %q", cfg.GitCacheTTL, "10m")
	}
	if cfg.CacheTTL != "48h" {
		t.Errorf("CacheTTL = %q, want %q", cfg.CacheTTL, "48h")
	}
	if len(cfg.Services) != 1 {
		t.Fatalf("Services length = %d, want 1", len(cfg.Services))
	}
	if cfg.Services[0].Name != "services/api" {
		t.Errorf("Services[0].Name = %q, want %q", cfg.Services[0].Name, "services/api")
	}
	if cfg.Services[0].ImageName != "my-api" {
		t.Errorf("Services[0].ImageName = %q, want %q", cfg.Services[0].ImageName, "my-api")
	}
	if cfg.Services[0].Target != "runtime" {
		t.Errorf("Services[0].Target = %q, want %q", cfg.Services[0].Target, "runtime")
	}
	if cfg.Services[0].Platform != "linux/amd64" {
		t.Errorf("Services[0].Platform = %q, want %q", cfg.Services[0].Platform, "linux/amd64")
	}
	// Build-arg keys keep their YAML case: they are case-sensitive env names.
	if got := cfg.Services[0].BuildArgs["VERSION"]; got != "1.2.3" {
		t.Errorf("Services[0].BuildArgs[VERSION] = %q, want %q", got, "1.2.3")
	}
	if got := cfg.Services[0].BuildArgs["VITE_MODE"]; got != "production" {
		t.Errorf("Services[0].BuildArgs[VITE_MODE] = %q, want %q", got, "production")
	}
	if got := cfg.Services[0].BuildArgs["lower_key"]; got != "kept" {
		t.Errorf("Services[0].BuildArgs[lower_key] = %q, want %q", got, "kept")
	}
	if _, ok := cfg.Services[0].BuildArgs["version"]; ok {
		t.Error("Services[0].BuildArgs still has viper-lowercased key \"version\"")
	}
	if cfg.Services[0].Dockerfile != "docker/Dockerfile.prod" {
		t.Errorf("Services[0].Dockerfile = %q, want %q", cfg.Services[0].Dockerfile, "docker/Dockerfile.prod")
	}
}

func TestLoadConfig_TargetOptional(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "build.yaml")

	yamlContent := `
services:
  - name: services/api
    target: production
  - name: services/worker
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}
	if len(cfg.Services) != 2 {
		t.Fatalf("Services length = %d, want 2", len(cfg.Services))
	}
	if cfg.Services[0].Target != "production" {
		t.Errorf("Services[0].Target = %q, want %q", cfg.Services[0].Target, "production")
	}
	if cfg.Services[1].Target != "" {
		t.Errorf("Services[1].Target = %q, want empty", cfg.Services[1].Target)
	}
}

func TestLoadConfig_EnableBuildKitDefault(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want bool
	}{
		{name: "omitted defaults true", yaml: "global_tag: latest\n", want: true},
		{name: "explicit true", yaml: "enable_buildkit: true\n", want: true},
		{name: "explicit false survives", yaml: "enable_buildkit: false\n", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "build.yaml")
			if err := os.WriteFile(configPath, []byte(tt.yaml), 0644); err != nil {
				t.Fatalf("failed to write test file: %v", err)
			}
			cfg, err := LoadConfig(configPath)
			if err != nil {
				t.Fatalf("LoadConfig() unexpected error: %v", err)
			}
			if cfg.EnableBuildKit != tt.want {
				t.Errorf("EnableBuildKit = %v, want %v", cfg.EnableBuildKit, tt.want)
			}
		})
	}
}

func TestLoadConfig_UnknownKey(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		key  string
	}{
		{name: "top-level typo", yaml: "max_proceses: 4\n", key: "max_proceses"},
		{name: "service-level typo", yaml: "services:\n  - name: svc\n    image_nam: api\n", key: "image_nam"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "build.yaml")
			if err := os.WriteFile(configPath, []byte(tt.yaml), 0644); err != nil {
				t.Fatalf("failed to write test file: %v", err)
			}
			_, err := LoadConfig(configPath)
			if err == nil {
				t.Fatal("LoadConfig() expected error for unknown key")
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("error %q does not name the unknown key %q", err, tt.key)
			}
			if !strings.Contains(err.Error(), "dockerz init") {
				t.Errorf("error %q is missing the actionable hint", err)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{name: "zero values", cfg: Config{}},
		{name: "valid cache types", cfg: Config{CacheType: "registry"}},
		{name: "negative max processes", cfg: Config{MaxProcesses: -1}, wantErr: true},
		{name: "negative push concurrency", cfg: Config{PushConcurrency: -1}, wantErr: true},
		{name: "git depth 0 full history", cfg: Config{GitTrackDepth: 0}},
		{name: "git depth 2", cfg: Config{GitTrackDepth: 2}},
		{name: "git depth 1 rejected", cfg: Config{GitTrackDepth: 1}, wantErr: true},
		{name: "negative git depth", cfg: Config{GitTrackDepth: -1}, wantErr: true},
		{name: "unknown cache type", cfg: Config{CacheType: "bogus"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(&tt.cfg)
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestLoadConfig_NegativeCounts(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{name: "negative max_processes", yaml: "max_processes: -1\n"},
		{name: "negative push_concurrency", yaml: "push_concurrency: -1\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "build.yaml")
			if err := os.WriteFile(configPath, []byte(tt.yaml), 0644); err != nil {
				t.Fatalf("failed to write test file: %v", err)
			}
			if _, err := LoadConfig(configPath); err == nil {
				t.Fatal("LoadConfig() expected error for negative value")
			}
		})
	}
}

func TestLoadConfig_GitTrackDepth(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		want    int
		wantErr bool
	}{
		{name: "unset uses default 2", yaml: "max_processes: 2\n", want: 2},
		{name: "explicit 0 means full history", yaml: "git_track_depth: 0\n", want: 0},
		{name: "explicit 5", yaml: "git_track_depth: 5\n", want: 5},
		{name: "default depth", yaml: "git_track_depth: 2\n", want: 2},
		{name: "depth 1 rejected", yaml: "git_track_depth: 1\n", wantErr: true},
		{name: "negative depth rejected", yaml: "git_track_depth: -1\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "build.yaml")
			if err := os.WriteFile(configPath, []byte(tt.yaml), 0644); err != nil {
				t.Fatalf("failed to write test file: %v", err)
			}
			cfg, err := LoadConfig(configPath)
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadConfig() error = %v, wantErr = %v", err, tt.wantErr)
			}
			if err == nil && cfg.GitTrackDepth != tt.want {
				t.Errorf("GitTrackDepth = %d, want %d", cfg.GitTrackDepth, tt.want)
			}
		})
	}
}

func TestLoadConfig_ServicesDirInvalid(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		hint string
	}{
		{name: "non-string list item", yaml: "services_dir:\n  - services\n  - 42\n", hint: "services_dir[1]"},
		{name: "wrong scalar type", yaml: "services_dir: 42\n", hint: "string or a list"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "build.yaml")
			if err := os.WriteFile(configPath, []byte(tt.yaml), 0644); err != nil {
				t.Fatalf("failed to write test file: %v", err)
			}
			_, err := LoadConfig(configPath)
			if err == nil {
				t.Fatal("LoadConfig() expected error for invalid services_dir")
			}
			if !strings.Contains(err.Error(), tt.hint) {
				t.Errorf("error %q does not contain %q", err, tt.hint)
			}
		})
	}
}

func TestLoadConfig_NoStateLeak(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.yaml")
	second := filepath.Join(dir, "second.yaml")

	if err := os.WriteFile(first, []byte("smart: true\nenable_buildkit: false\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(second, []byte("global_tag: latest\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cfg1, err := LoadConfig(first)
	if err != nil {
		t.Fatalf("LoadConfig(first) unexpected error: %v", err)
	}
	if !cfg1.Smart {
		t.Fatal("first config: Smart = false, want true")
	}
	if cfg1.EnableBuildKit {
		t.Fatal("first config: EnableBuildKit = true, want false")
	}

	cfg2, err := LoadConfig(second)
	if err != nil {
		t.Fatalf("LoadConfig(second) unexpected error: %v", err)
	}
	if cfg2.Smart {
		t.Error("second config leaked smart=true from the first load")
	}
	if !cfg2.EnableBuildKit {
		t.Error("second config leaked enable_buildkit=false from the first load")
	}
}

func TestLoadConfig_Secrets(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "build.yaml")
	yamlContent := `
secrets:
  - id: global_token
    env: GLOBAL_TOKEN
  - id: shared
    env: GLOBAL_SHARED
services:
  - name: services/api
    secrets:
      - id: shared
        src: secrets/shared.txt
      - id: api_key
        env: API_KEY
`
	if err := os.WriteFile(configPath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}
	if len(cfg.Secrets) != 2 {
		t.Fatalf("global Secrets length = %d, want 2", len(cfg.Secrets))
	}
	if cfg.Secrets[0].ID != "global_token" || cfg.Secrets[0].Env != "GLOBAL_TOKEN" {
		t.Errorf("global Secrets[0] = %+v", cfg.Secrets[0])
	}
	if len(cfg.Services) != 1 || len(cfg.Services[0].Secrets) != 2 {
		t.Fatalf("service secrets not loaded: %+v", cfg.Services)
	}
	if cfg.Services[0].Secrets[0].ID != "shared" || cfg.Services[0].Secrets[0].Src != "secrets/shared.txt" {
		t.Errorf("service Secrets[0] = %+v", cfg.Services[0].Secrets[0])
	}

	// The loaded service entry with the same id must win over the global one.
	merged := MergeSecrets(cfg.Secrets, cfg.Services[0].Secrets)
	if len(merged) != 3 {
		t.Fatalf("merged secrets = %d, want 3: %+v", len(merged), merged)
	}
	if merged[0].ID != "global_token" || merged[2].ID != "api_key" {
		t.Errorf("merged order = %+v", merged)
	}
	if merged[1].ID != "shared" || merged[1].Src != "secrets/shared.txt" || merged[1].Env != "" {
		t.Errorf("service shared did not override global shared: %+v", merged[1])
	}
}

func TestMergeSecretsOrder(t *testing.T) {
	global := []SecretSpec{
		{ID: "a", Env: "A"},
		{ID: "b", Env: "B"},
		{ID: "c", Env: "C"},
	}
	service := []SecretSpec{
		{ID: "b", Src: "secrets/b.txt"},
		{ID: "d", Env: "D"},
		{ID: "a", Env: "A_SERVICE"},
	}

	got := MergeSecrets(global, service)
	want := []SecretSpec{
		{ID: "a", Env: "A_SERVICE"}, // overridden in place
		{ID: "b", Src: "secrets/b.txt"},
		{ID: "c", Env: "C"},
		{ID: "d", Env: "D"}, // appended in service order
	}
	if len(got) != len(want) {
		t.Fatalf("MergeSecrets() length = %d, want %d (%+v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("MergeSecrets()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestValidateSecrets(t *testing.T) {
	tests := []struct {
		name    string
		secrets []SecretSpec
		wantErr string
	}{
		{name: "valid env", secrets: []SecretSpec{{ID: "a", Env: "A"}}},
		{name: "valid src", secrets: []SecretSpec{{ID: "a", Src: "s.txt"}}},
		{name: "empty id", secrets: []SecretSpec{{Env: "A"}}, wantErr: "id is required"},
		{name: "bad id space", secrets: []SecretSpec{{ID: "bad id", Env: "A"}}, wantErr: "must match"},
		{name: "bad id leading dash", secrets: []SecretSpec{{ID: "-bad", Env: "A"}}, wantErr: "must not start"},
		{name: "duplicate id", secrets: []SecretSpec{{ID: "a", Env: "A"}, {ID: "a", Src: "s"}}, wantErr: "duplicate id"},
		{name: "both env and src", secrets: []SecretSpec{{ID: "a", Env: "A", Src: "s"}}, wantErr: "not both"},
		{name: "neither", secrets: []SecretSpec{{ID: "a"}}, wantErr: "required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSecrets(tt.secrets)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateSecrets() unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateSecrets() error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadConfig_InvalidSecrets(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{name: "both env and src", yaml: "secrets:\n  - id: a\n    env: A\n    src: s\n"},
		{name: "neither", yaml: "secrets:\n  - id: a\n"},
		{name: "duplicate id", yaml: "secrets:\n  - id: a\n    env: A\n  - id: a\n    env: B\n"},
		{name: "bad id", yaml: "secrets:\n  - id: 'bad id'\n    env: A\n"},
		{name: "secrets without BuildKit", yaml: "enable_buildkit: false\nsecrets:\n  - id: a\n    env: A\n"},
		{name: "service duplicate id", yaml: "services:\n  - name: svc\n    secrets:\n      - id: a\n        env: A\n      - id: a\n        env: B\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "build.yaml")
			if err := os.WriteFile(configPath, []byte(tt.yaml), 0644); err != nil {
				t.Fatalf("failed to write test file: %v", err)
			}
			if _, err := LoadConfig(configPath); err == nil {
				t.Fatal("LoadConfig() expected error for invalid secrets")
			}
		})
	}
}

func TestSecretSrcPath(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantErr bool
	}{
		{name: "relative", src: "secrets/token.txt"},
		{name: "dot relative", src: "./secrets/token.txt"},
		{name: "absolute rejected", src: "/etc/passwd", wantErr: true},
		{name: "parent escape rejected", src: "../token.txt", wantErr: true},
		{name: "nested escape rejected", src: "secrets/../../token.txt", wantErr: true},
		{name: "empty rejected", src: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SecretSrcPath("/svc", tt.src)
			if (err != nil) != tt.wantErr {
				t.Errorf("SecretSrcPath(%q) error = %v, wantErr = %v", tt.src, err, tt.wantErr)
			}
		})
	}
}

func TestValidateSecretSrcExistence(t *testing.T) {
	svcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(svcDir, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svcDir, "secrets", "token.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ValidateSecretSrc(svcDir, "secrets/token.txt"); err != nil {
		t.Fatalf("ValidateSecretSrc() unexpected error: %v", err)
	}
	if err := ValidateSecretSrc(svcDir, "secrets/missing.txt"); err == nil {
		t.Fatal("ValidateSecretSrc() expected error for missing file")
	}
	if err := ValidateSecretSrc(svcDir, "../token.txt"); err == nil {
		t.Fatal("ValidateSecretSrc() expected error for escaping path")
	}
}

func TestResolvePlatform(t *testing.T) {
	tests := []struct {
		name       string
		cli        string
		cliChanged bool
		service    string
		global     string
		want       string
	}{
		{name: "all unset", want: ""},
		{name: "global only", global: "linux/amd64", want: "linux/amd64"},
		{name: "service wins over global", service: "linux/arm64", global: "linux/amd64", want: "linux/arm64"},
		{name: "cli wins over service and global", cli: "linux/386", cliChanged: true, service: "linux/arm64", global: "linux/amd64", want: "linux/386"},
		{name: "cli not changed keeps service", cli: "linux/386", service: "linux/arm64", global: "linux/amd64", want: "linux/arm64"},
		{name: "empty cli value does not override", cli: "", cliChanged: true, service: "linux/arm64", global: "linux/amd64", want: "linux/arm64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolvePlatform(tt.cli, tt.cliChanged, tt.service, tt.global); got != tt.want {
				t.Errorf("ResolvePlatform() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidatePlatform(t *testing.T) {
	tests := []struct {
		name     string
		platform string
		wantErr  bool
	}{
		{name: "empty", platform: ""},
		{name: "linux amd64", platform: "linux/amd64"},
		{name: "linux arm64", platform: "linux/arm64"},
		{name: "linux arm v7", platform: "linux/arm/v7"},
		{name: "windows amd64", platform: "windows/amd64"},
		{name: "space", platform: "linux/amd 64", wantErr: true},
		{name: "leading dash", platform: "-linux/amd64", wantErr: true},
		{name: "shell chars", platform: "linux/amd64;rm", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePlatform(tt.platform)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidatePlatform(%q) error = %v, wantErr = %v", tt.platform, err, tt.wantErr)
			}
			// Also through Validate, for the global and per-service fields.
			if err := Validate(&Config{Platform: tt.platform}); (err != nil) != tt.wantErr {
				t.Errorf("Validate(platform=%q) error = %v, wantErr = %v", tt.platform, err, tt.wantErr)
			}
			if err := Validate(&Config{Services: []Service{{Name: "svc", Platform: tt.platform}}}); (err != nil) != tt.wantErr {
				t.Errorf("Validate(service platform=%q) error = %v, wantErr = %v", tt.platform, err, tt.wantErr)
			}
		})
	}
}

func TestValidateRegistryURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "empty", url: ""},
		{name: "docker hub", url: "docker.io/myuser"},
		{name: "gar", url: "us-central1-docker.pkg.dev/my-project/my-repo"},
		{name: "ecr", url: "123456.dkr.ecr.us-east-1.amazonaws.com/my-repo"},
		{name: "localhost with port", url: "localhost:5000/team/repo"},
		{name: "leading dash", url: "-evil.example.com/repo", wantErr: true},
		{name: "space", url: "docker.io/my repo", wantErr: true},
		{name: "scheme", url: "https://docker.io/repo", wantErr: true},
		{name: "double slash", url: "docker.io//repo", wantErr: true},
		{name: "non numeric port", url: "host:abc/repo", wantErr: true},
		{name: "trailing slash", url: "docker.io/", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(&Config{RegistryURL: tt.url})
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate(registry_url=%q) error = %v, wantErr = %v", tt.url, err, tt.wantErr)
			}
		})
	}
}
