package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// secretIDRegex keeps IDs safe to pass as a single argv token:
// no spaces, commas, or shell metacharacters.
var secretIDRegex = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// MergeSecrets combines global and per-service secrets. A service entry with
// the same ID replaces the global entry in place; service-only entries are
// appended in service order. Order is deterministic:
//  1. global entries in YAML order, overridden ones replaced in place
//  2. new service-only entries in service order
func MergeSecrets(global, service []SecretSpec) []SecretSpec {
	if len(global) == 0 && len(service) == 0 {
		return nil
	}

	overrides := make(map[string]SecretSpec, len(service))
	for _, s := range service {
		overrides[s.ID] = s
	}

	merged := make([]SecretSpec, 0, len(global)+len(service))
	seen := make(map[string]bool, len(global)+len(service))
	for _, g := range global {
		if o, ok := overrides[g.ID]; ok {
			merged = append(merged, o)
		} else {
			merged = append(merged, g)
		}
		seen[g.ID] = true
	}
	for _, s := range service {
		if seen[s.ID] {
			continue
		}
		merged = append(merged, s)
		seen[s.ID] = true
	}
	return merged
}

// ValidateSecrets checks one secret list: IDs are present, unique, and argv
// safe, and exactly one of Env or Src is set. It never reads or prints values.
func ValidateSecrets(secrets []SecretSpec) error {
	seen := make(map[string]bool, len(secrets))
	for i, s := range secrets {
		if s.ID == "" {
			return fmt.Errorf("secret #%d: id is required", i+1)
		}
		if !secretIDRegex.MatchString(s.ID) || strings.HasPrefix(s.ID, "-") {
			return fmt.Errorf("secret %q: id must match %s and must not start with '-'", s.ID, secretIDRegex.String())
		}
		if seen[s.ID] {
			return fmt.Errorf("secret %q: duplicate id", s.ID)
		}
		seen[s.ID] = true

		switch {
		case s.Env != "" && s.Src != "":
			return fmt.Errorf("secret %q: set exactly one of env or src, not both", s.ID)
		case s.Env == "" && s.Src == "":
			return fmt.Errorf("secret %q: one of env or src is required", s.ID)
		}
	}
	return nil
}

// ValidateSecretConfig validates global secrets and each service's merged
// secrets. It covers structure only; paths are checked against the service
// directory later, when the service path is known.
func (c *Config) ValidateSecretConfig() error {
	if err := ValidateSecrets(c.Secrets); err != nil {
		return fmt.Errorf("global secrets: %w", err)
	}
	for _, svc := range c.Services {
		name := svc.Name
		if name == "" {
			name = "(unnamed)"
		}
		if err := ValidateSecrets(svc.Secrets); err != nil {
			return fmt.Errorf("service %s secrets: %w", name, err)
		}
		merged := MergeSecrets(c.Secrets, svc.Secrets)
		if err := ValidateSecrets(merged); err != nil {
			return fmt.Errorf("service %s secrets: %w", name, err)
		}
	}
	return nil
}

// HasSecrets reports whether any global or per-service secret is declared.
func (c *Config) HasSecrets() bool {
	if len(c.Secrets) > 0 {
		return true
	}
	for _, svc := range c.Services {
		if len(svc.Secrets) > 0 {
			return true
		}
	}
	return false
}

// SecretSrcPath validates a secret src path and returns it relative to the
// service directory. It mirrors discovery.DockerfilePath: absolute paths and
// ".." escapes are rejected.
func SecretSrcPath(servicePath, src string) (string, error) {
	if src == "" {
		return "", fmt.Errorf("secret src is empty")
	}
	if filepath.IsAbs(src) {
		return "", fmt.Errorf("secret src %q must be relative to service directory %s", src, servicePath)
	}

	clean := filepath.Clean(src)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("secret src %q escapes service directory %s", src, servicePath)
	}
	return clean, nil
}

// ValidateSecretSrc checks that a secret src file exists inside the service
// directory. It returns a path error that never contains file contents.
func ValidateSecretSrc(servicePath, src string) error {
	rel, err := SecretSrcPath(servicePath, src)
	if err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(servicePath, rel))
	if err != nil {
		return fmt.Errorf("secret src %q not found in service directory %s", rel, servicePath)
	}
	if info.IsDir() {
		return fmt.Errorf("secret src %q is a directory, want a file", rel)
	}
	return nil
}
