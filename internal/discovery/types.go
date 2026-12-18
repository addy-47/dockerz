package discovery

import "github.com/addy-47/dockerz/internal/config"

// DiscoveredService represents a service discovered during directory scanning
type DiscoveredService struct {
	Path         string
	Name         string
	ImageName    string
	Tag          string
	Spec         config.Service // per-service YAML settings; zero for auto-discovered services
	CurrentHash  string
	ChangedFiles []string
	NeedsBuild   bool
}

// DiscoveryResult contains the results of service discovery
type DiscoveryResult struct {
	Services []DiscoveredService
	Errors   []error
}
