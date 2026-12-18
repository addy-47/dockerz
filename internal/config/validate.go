package config

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Registry URL grammar: host[:port] followed by path segments. It rejects
// whitespace, a leading dash (which docker could read as a flag) and any other
// character that is not valid in an image reference.
var validRegistryURLRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]+)?(/[A-Za-z0-9._-]+)*$`)

// Platform grammar: os[/arch[/variant]] as Docker accepts it, e.g. linux/amd64,
// linux/arm/v7, windows/amd64. No whitespace and no leading dash (a value like
// "-x" would be read as a flag).
var validPlatformRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// ValidatePlatform checks a Docker platform value. Empty means "host default".
func ValidatePlatform(platform string) error {
	if platform == "" {
		return nil
	}
	if !validPlatformRegex.MatchString(platform) {
		return fmt.Errorf("invalid platform %q: expected os[/arch[/variant]] using letters, digits, '.', '_', '-' and '/'", platform)
	}
	return nil
}

// Validate checks decoded configuration values that would otherwise fail later,
// deep inside a build. It also validates values that arrive through CLI
// overrides after LoadConfig has already run.
func Validate(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	if cfg.MaxProcesses < 0 {
		return fmt.Errorf("max_processes must not be negative (got %d)", cfg.MaxProcesses)
	}
	if cfg.PushConcurrency < 0 {
		return fmt.Errorf("push_concurrency must not be negative (got %d)", cfg.PushConcurrency)
	}
	if cfg.GitTrackDepth < 0 {
		return fmt.Errorf("git_track_depth must not be negative (got %d)", cfg.GitTrackDepth)
	}
	if cfg.GitTrackDepth == 1 {
		return fmt.Errorf("invalid git_track_depth 1: depth 1 compares HEAD to itself; use 2 or more, or 0 for full history")
	}
	switch cfg.CacheType {
	case "", "none", "inline", "registry":
		// Valid, or unset (LoadConfig applies the "inline" default).
	default:
		return fmt.Errorf("invalid cache_type '%s': must be one of: none, inline, registry", cfg.CacheType)
	}
	if cfg.GitCacheTTL != "" {
		ttl, err := time.ParseDuration(cfg.GitCacheTTL)
		if err != nil {
			return fmt.Errorf("invalid git_cache_ttl %q: %w", cfg.GitCacheTTL, err)
		}
		if ttl < 0 {
			return fmt.Errorf("git_cache_ttl must not be negative (got %q)", cfg.GitCacheTTL)
		}
	}
	if err := ValidatePlatform(cfg.Platform); err != nil {
		return err
	}
	for _, svc := range cfg.Services {
		if err := ValidatePlatform(svc.Platform); err != nil {
			return fmt.Errorf("service %s: %w", svc.Name, err)
		}
	}
	if cfg.RegistryURL != "" {
		if strings.ContainsAny(cfg.RegistryURL, " \t\r\n") {
			return fmt.Errorf("registry_url %q must not contain whitespace", cfg.RegistryURL)
		}
		if !validRegistryURLRegex.MatchString(cfg.RegistryURL) {
			return fmt.Errorf("invalid registry_url %q: expected host[:port][/path] using letters, digits, '.', '-', '_'", cfg.RegistryURL)
		}
	}
	return nil
}
