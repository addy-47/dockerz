package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/addy-47/dockerz/internal/config"
	"github.com/addy-47/dockerz/internal/logging"
)

var logger *logging.Logger

var (
	invalidCharsRegex    = regexp.MustCompile(`[^a-z0-9.-]`)
	multipleHyphensRegex = regexp.MustCompile(`-+`)
	startWithAlnumRegex  = regexp.MustCompile(`^[a-z0-9]`)
	validImageNameRegex  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	// Docker tag grammar: must not start with '-' or '.', so a tag can never
	// be parsed as a CLI flag or a relative path.
	validTagRegex = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// ValidateTag checks a Docker image tag. An empty tag is allowed: callers
// apply a default later. The tag is used verbatim in docker argv, so this is a
// trust boundary, not a style check.
func ValidateTag(tag string) error {
	if tag == "" {
		return nil
	}
	if !validTagRegex.MatchString(tag) {
		return fmt.Errorf("invalid tag %q: must match %s", tag, validTagRegex.String())
	}
	return nil
}

// containedPath checks that p stays inside root, which is resolved to an
// absolute path. Relative names such as "services/api" are accepted; ".."
// escapes and absolute paths outside root are rejected. The project working
// directory is the root for service paths from YAML and input files.
func containedPath(root, p string) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("cannot resolve project root %s: %w", root, err)
	}
	absPath, err := filepath.Abs(p)
	if err != nil {
		return fmt.Errorf("cannot resolve path %s: %w", p, err)
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return fmt.Errorf("path %s is not inside project root %s", p, absRoot)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %s escapes project root %s", p, absRoot)
	}
	return nil
}

// SetLogger sets the package-level logger for the discovery package
func SetLogger(l *logging.Logger) {
	logger = l
}

// NormalizeImageName converts service names to Docker-compatible kebab-case
func NormalizeImageName(serviceName string) string {
	// Convert to lowercase
	name := strings.ToLower(serviceName)

	// Replace underscores and spaces with hyphens
	name = strings.ReplaceAll(name, "_", "-")
	name = strings.ReplaceAll(name, " ", "-")

	// Remove any other invalid characters (keep only alphanumeric, hyphens, periods)
	name = invalidCharsRegex.ReplaceAllString(name, "-")

	// Remove multiple consecutive hyphens
	name = multipleHyphensRegex.ReplaceAllString(name, "-")

	// Remove leading/trailing hyphens
	name = strings.Trim(name, "-")

	// Ensure it starts with alphanumeric
	if name == "" || !startWithAlnumRegex.MatchString(name) {
		name = "service-" + name
	}

	return name
}

// DockerfilePath validates a service Dockerfile path and returns it relative
// to the service directory. An empty dockerfile means the default "Dockerfile".
// The path must stay inside the service directory: absolute paths and ".."
// escapes are rejected.
func DockerfilePath(servicePath, dockerfile string) (string, error) {
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	if filepath.IsAbs(dockerfile) {
		return "", fmt.Errorf("dockerfile %q must be relative to service directory %s", dockerfile, servicePath)
	}

	clean := filepath.Clean(dockerfile)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("dockerfile %q escapes service directory %s", dockerfile, servicePath)
	}
	return clean, nil
}

// ValidateDockerfile checks that the service Dockerfile exists and stays inside
// the service directory. An empty dockerfile means "Dockerfile".
func ValidateDockerfile(servicePath, dockerfile string) error {
	rel, err := DockerfilePath(servicePath, dockerfile)
	if err != nil {
		return err
	}

	info, err := os.Stat(filepath.Join(servicePath, rel))
	if err != nil || info.IsDir() {
		return fmt.Errorf("no Dockerfile found at %s for service %s", rel, servicePath)
	}
	return nil
}

// ValidateImageName validates that the image name is Docker-compatible
func ValidateImageName(imageName string) error {
	// Docker image names must be lowercase, alphanumeric, with hyphens, underscores, or periods
	if !validImageNameRegex.MatchString(imageName) {
		return fmt.Errorf("invalid image name '%s': must be lowercase and contain only alphanumeric, hyphens, underscores, or periods", imageName)
	}
	return nil
}

// isExcludedDirectory checks if a directory should be excluded from service discovery
func isExcludedDirectory(dirName string) bool {
	excludedDirs := map[string]bool{
		// Build and packaging directories
		"debian":     true,
		".debhelper": true,
		"build":      true,
		"dist":       true,
		"target":     true,

		// Dependency directories
		"node_modules": true,
		"vendor":       true,
		"__pycache__":  true,

		// Version control
		".git": true,
		".svn": true,
		".hg":  true,

		// IDE and editor directories
		".vscode": true,
		".idea":   true,
		".vs":     true,

		// OS generated files
		".DS_Store": true,
		"Thumbs.db": true,
	}

	// Exclude any directory starting with a dot (hidden directories)
	if strings.HasPrefix(dirName, ".") {
		return true
	}

	return excludedDirs[dirName]
}

// discoverExplicitServices discovers services explicitly listed in YAML configuration
func discoverExplicitServices(cfg *config.Config, defaultTag string) ([]DiscoveredService, []error) {
	var services []DiscoveredService
	var errors []error

	for _, service := range cfg.Services {
		if service.Name == "" {
			errors = append(errors, fmt.Errorf("service name missing in services list"))
			continue
		}

		if err := containedPath(".", service.Name); err != nil {
			errors = append(errors, fmt.Errorf("service %q: %w", service.Name, err))
			continue
		}

		if err := ValidateDockerfile(service.Name, service.Dockerfile); err != nil {
			errors = append(errors, err)
			continue
		}

		imageName := service.ImageName
		if imageName == "" {
			imageName = filepath.Base(service.Name)
		}
		// Normalize to kebab-case for Docker/GAR compatibility
		imageName = NormalizeImageName(imageName)

		if err := ValidateImageName(imageName); err != nil {
			errors = append(errors, err)
			continue
		}

		tag := service.Tag
		if tag == "" {
			tag = defaultTag
		}

		discovered := DiscoveredService{
			Path:      service.Name,
			Name:      filepath.Base(service.Name),
			ImageName: imageName,
			Tag:       tag,
			Spec:      service,
		}
		services = append(services, discovered)
	}

	return services, errors
}

// walkForDockerfiles walks a root path and returns all directories with Dockerfiles
func walkForDockerfiles(root string, defaultTag string) ([]DiscoveredService, []error) {
	var services []DiscoveredService
	var errors []error

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			errors = append(errors, err)
			return nil
		}

		if info.IsDir() {
			isExcluded := isExcludedDirectory(info.Name())
			// Never exclude the root directory being walked
			if path == root {
				isExcluded = false
			}
			// Skip excluded directories
			if isExcluded {
				return filepath.SkipDir
			}
		}

		// Find Dockerfile (must be a file)
		if !info.IsDir() && info.Name() == "Dockerfile" {
			servicePath := filepath.Dir(path)
			serviceName := filepath.Base(servicePath)

			imageName := NormalizeImageName(serviceName)
			if err := ValidateImageName(imageName); err != nil {
				errors = append(errors, fmt.Errorf("service %s: %w", servicePath, err))
				return nil
			}

			discovered := DiscoveredService{
				Path:      servicePath,
				Name:      serviceName,
				ImageName: imageName,
				Tag:       defaultTag,
			}
			services = append(services, discovered)
		}

		return nil
	})

	if err != nil {
		errors = append(errors, fmt.Errorf("error walking %s: %w", root, err))
	}

	return services, errors
}

// discoverFromDirectories discovers services in specified directories
func discoverFromDirectories(dirs []string, defaultTag string) ([]DiscoveredService, []error) {
	var services []DiscoveredService
	var errors []error

	for _, servicesDirPath := range dirs {
		if _, err := os.Stat(servicesDirPath); os.IsNotExist(err) {
			errors = append(errors, fmt.Errorf("services directory %s does not exist", servicesDirPath))
			continue
		}

		svcs, errs := walkForDockerfiles(servicesDirPath, defaultTag)
		services = append(services, svcs...)
		errors = append(errors, errs...)
	}

	return services, errors
}

// autoDiscoverServices performs auto-discovery in project root
func autoDiscoverServices(defaultTag string) ([]DiscoveredService, []error) {
	return walkForDockerfiles(".", defaultTag)
}

// discoverFromInputFile discovers services listed in an input file with enhanced logging
func discoverFromInputFile(inputFilePath string, defaultTag string) ([]DiscoveredService, []error) {
	var services []DiscoveredService
	var errors []error

	if logger != nil {
		logger.Debug(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Reading input file: %s", inputFilePath))
	}

	content, err := os.ReadFile(inputFilePath)
	if err != nil {
		errors = append(errors, fmt.Errorf("failed to read input file %s: %w", inputFilePath, err))
		if logger != nil {
			logger.Error(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Failed to read input file %s: %v", inputFilePath, err))
		}
		return services, errors
	}

	// Parse service names from file (one per line)
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")

	// Filter out empty lines for counting
	nonEmptyLines := 0
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			nonEmptyLines++
		}
	}

	if nonEmptyLines == 0 {
		if logger != nil {
			logger.Warn(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Input file '%s' is empty or contains no valid service paths", inputFilePath))
		}
		return services, errors
	}

	if logger != nil {
		logger.Debug(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Found %d service entries in input file", nonEmptyLines))
	}

	for _, line := range lines {
		serviceName := strings.TrimSpace(line)
		if serviceName == "" {
			continue
		}

		if logger != nil {
			logger.Debug(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Processing service from input file: %s", serviceName))
		}

		// Input-file entries are untrusted: keep them inside the project root.
		if err := containedPath(".", serviceName); err != nil {
			if logger != nil {
				logger.Warn(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Service '%s' from input file is outside the project root: %v", serviceName, err))
			}
			errors = append(errors, fmt.Errorf("service %s from input file: %w", serviceName, err))
			continue
		}

		// Validate that the service exists and has a Dockerfile
		if err := ValidateDockerfile(serviceName, ""); err != nil {
			if logger != nil {
				logger.Warn(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Service '%s' from input file is invalid: %v", serviceName, err))
			}
			errors = append(errors, fmt.Errorf("service %s from input file: %w", serviceName, err))
			continue
		}

		// Create service entry
		imageName := NormalizeImageName(filepath.Base(serviceName))
		if err := ValidateImageName(imageName); err != nil {
			if logger != nil {
				logger.Warn(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Service '%s' has invalid image name: %v", serviceName, err))
			}
			errors = append(errors, fmt.Errorf("service %s: %w", serviceName, err))
			continue
		}

		discovered := DiscoveredService{
			Path:      serviceName,
			Name:      filepath.Base(serviceName),
			ImageName: imageName,
			Tag:       defaultTag,
		}
		services = append(services, discovered)
		if logger != nil {
			logger.Debug(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Successfully added service '%s' from input file", serviceName))
		}
	}

	if len(services) == 0 {
		if logger != nil {
			logger.Warn(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Input file '%s' contained %d entries but no valid services were found", inputFilePath, nonEmptyLines))
		}
	} else {
		if logger != nil {
			logger.Debug(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Successfully discovered %d services from input file", len(services)))
		}
	}

	return services, errors
}

// deduplicateServices removes duplicate services based on their path
func deduplicateServices(services []DiscoveredService) []DiscoveredService {
	seen := make(map[string]bool)
	var uniqueServices []DiscoveredService

	for _, service := range services {
		if !seen[service.Path] {
			seen[service.Path] = true
			uniqueServices = append(uniqueServices, service)
		}
	}

	return uniqueServices
}

// DiscoverServices scans directories for services based on configuration
// Uses unified discovery only when multiple sources are provided
func DiscoverServices(cfg *config.Config, defaultTag string, inputFilePath ...string) (*DiscoveryResult, error) {
	var allServices []DiscoveredService
	var allErrors []error

	// Determine which discovery sources are available
	hasExplicitServices := len(cfg.Services) > 0

	// Check if services directories are configured (user explicitly set values)
	// services_dir: [] (empty/not set by user) = no services directories
	// services_dir: ["."] (user explicitly set ".") = services directories
	hasServicesDirectories := len(cfg.ServicesDir) > 0

	hasInputFile := len(inputFilePath) > 0 && inputFilePath[0] != ""

	// Count active sources (auto-discovery only when no other sources are configured)
	numSources := 0
	if hasExplicitServices {
		numSources++
	}
	if hasServicesDirectories {
		numSources++
	}
	if hasInputFile {
		numSources++
	}

	if logger != nil {
		logger.Debug(logging.CATEGORY_DISCOVERY, fmt.Sprintf("Discovery sources - explicit_services: %v, services_dirs: %v, input_file: %v, total_sources: %d",
			hasExplicitServices, hasServicesDirectories, hasInputFile, numSources))
	}

	// UNIFIED DISCOVERY: Use when multiple sources are provided
	if numSources > 1 {
		if logger != nil {
			logger.Debug(logging.CATEGORY_DISCOVERY, "Using unified discovery (multiple sources)")
		}
		// 1. Collect explicit services from YAML (if any)
		if hasExplicitServices {
			services, errors := discoverExplicitServices(cfg, defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		}

		// 2. Collect services from configured directories (if any)
		if hasServicesDirectories {
			services, errors := discoverFromDirectories(cfg.ServicesDir, defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		}

		// 3. Auto-discovery (if no explicit config provided)
		if !hasExplicitServices && !hasServicesDirectories && !hasInputFile {
			services, errors := autoDiscoverServices(defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		}

		// 4. Collect services from input file (if provided)
		if hasInputFile {
			services, errors := discoverFromInputFile(inputFilePath[0], defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		}

		// Remove duplicates to prevent double builds
		allServices = deduplicateServices(allServices)
	} else {
		if logger != nil {
			logger.Debug(logging.CATEGORY_DISCOVERY, "Using single source discovery")
		}
		// SINGLE SOURCE DISCOVERY: Use only the provided source

		if hasExplicitServices {
			// Use explicit services only
			services, errors := discoverExplicitServices(cfg, defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		} else if hasServicesDirectories {
			// Use services directories only
			services, errors := discoverFromDirectories(cfg.ServicesDir, defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		} else if hasInputFile {
			// Use input file only
			services, errors := discoverFromInputFile(inputFilePath[0], defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		} else {
			// No sources configured - fall back to auto-discovery
			services, errors := autoDiscoverServices(defaultTag)
			allServices = append(allServices, services...)
			allErrors = append(allErrors, errors...)
		}
	}

	// Tags come verbatim from YAML, the input file or the CLI and are placed in
	// docker argv. Validate the effective tag once here, after defaulting.
	for _, service := range allServices {
		if err := ValidateTag(service.Tag); err != nil {
			return nil, fmt.Errorf("service %q: %w", service.Path, err)
		}
	}

	result := &DiscoveryResult{
		Services: allServices,
		Errors:   allErrors,
	}

	if len(result.Services) == 0 {
		return nil, fmt.Errorf("no valid services found to build")
	}

	return result, nil
}

// WriteChangedServicesFile writes the list of changed services to a file
func WriteChangedServicesFile(services []DiscoveredService, outputFilePath string) error {
	var lines []string
	for _, service := range services {
		lines = append(lines, service.Path)
	}

	content := strings.Join(lines, "\n")
	return os.WriteFile(outputFilePath, []byte(content), 0644)
}
