package cliutil

import (
	"errors"
	"fmt"
	"strings"

	"github.com/addy-47/dockerz/internal/discovery"
)

// maxListedServices is the most services the filter error prints one per line.
// Above it the error prints a count and a hint instead.
const maxListedServices = 20

// FilterServices keeps only the services that match at least one token.
//
// A token matches a service when it equals, case-insensitively, the service
// Name, ImageName or Path. Matching is exact: there are no substrings or globs.
// An empty token list returns every service unchanged. Tokens are deduplicated
// case-insensitively. If any token matches no service, the function returns an
// error that lists the unknown tokens and the available identifiers.
func FilterServices(services []discovery.DiscoveredService, tokens []string) ([]discovery.DiscoveredService, error) {
	tokens = dedupeTokens(tokens)
	if len(tokens) == 0 {
		return services, nil
	}

	matched := make(map[string]bool, len(tokens))
	selected := make([]bool, len(services))
	for i, service := range services {
		for _, token := range tokens {
			if serviceMatches(service, token) {
				matched[token] = true
				selected[i] = true
			}
		}
	}

	var unknown []string
	for _, token := range tokens {
		if !matched[token] {
			unknown = append(unknown, token)
		}
	}
	if len(unknown) > 0 {
		return nil, unknownServiceError(unknown, services)
	}

	filtered := make([]discovery.DiscoveredService, 0, len(services))
	for i, service := range services {
		if selected[i] {
			filtered = append(filtered, service)
		}
	}
	return filtered, nil
}

func serviceMatches(service discovery.DiscoveredService, token string) bool {
	return strings.EqualFold(token, service.Name) ||
		strings.EqualFold(token, service.ImageName) ||
		strings.EqualFold(token, service.Path)
}

func dedupeTokens(tokens []string) []string {
	seen := make(map[string]bool, len(tokens))
	unique := make([]string, 0, len(tokens))
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		key := strings.ToLower(token)
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, token)
	}
	return unique
}

func unknownServiceError(unknown []string, services []discovery.DiscoveredService) error {
	var message strings.Builder
	fmt.Fprintf(&message, "unknown service(s): %s", strings.Join(unknown, ", "))

	switch {
	case len(services) == 0:
		message.WriteString("\nno services were discovered")
	case len(services) > maxListedServices:
		fmt.Fprintf(&message, "\n%d services available; pass a service name, image name or path (use --dry-run to list them)", len(services))
	default:
		message.WriteString("\navailable services (name / image_name / path):")
		for _, service := range services {
			fmt.Fprintf(&message, "\n  %s / %s / %s", service.Name, service.ImageName, service.Path)
		}
	}
	return errors.New(message.String())
}
