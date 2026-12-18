package cliutil

import (
	"strings"
	"testing"

	"github.com/addy-47/dockerz/internal/discovery"
)

func testServices() []discovery.DiscoveredService {
	return []discovery.DiscoveredService{
		{Name: "webapp", ImageName: "frontend-webapp", Path: "frontend/webapp"},
		{Name: "api", ImageName: "api", Path: "api"},
		{Name: "worker", ImageName: "worker", Path: "backend/worker"},
	}
}

func servicePaths(services []discovery.DiscoveredService) string {
	paths := make([]string, len(services))
	for i, service := range services {
		paths[i] = service.Path
	}
	return strings.Join(paths, ",")
}

func TestFilterServices(t *testing.T) {
	tests := []struct {
		name    string
		tokens  []string
		want    string
		wantErr string
	}{
		{name: "empty token list passes through", tokens: nil, want: "frontend/webapp,api,backend/worker"},
		{name: "match by name", tokens: []string{"webapp"}, want: "frontend/webapp"},
		{name: "match by image name", tokens: []string{"frontend-webapp"}, want: "frontend/webapp"},
		{name: "match by path", tokens: []string{"backend/worker"}, want: "backend/worker"},
		{name: "case insensitive", tokens: []string{"WEBAPP"}, want: "frontend/webapp"},
		{name: "multiple matches keep service order", tokens: []string{"worker", "webapp"}, want: "frontend/webapp,backend/worker"},
		{name: "duplicate tokens are harmless", tokens: []string{"api", "API"}, want: "api"},
		{name: "unknown token errors", tokens: []string{"does-not-exist"}, wantErr: "unknown service(s): does-not-exist"},
		{name: "duplicate unknown token is listed once", tokens: []string{"nope", "NOPE"}, wantErr: "unknown service(s): nope"},
		{name: "known and unknown token errors on unknown", tokens: []string{"api", "nope"}, wantErr: "unknown service(s): nope"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FilterServices(testServices(), tt.tokens)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %q, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotPaths := servicePaths(got); gotPaths != tt.want {
				t.Fatalf("selected = %q, want %q", gotPaths, tt.want)
			}
		})
	}
}

func TestFilterServicesUnknownErrorListsIdentifiers(t *testing.T) {
	_, err := FilterServices(testServices(), []string{"nope"})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, identifier := range []string{"webapp / frontend-webapp / frontend/webapp", "api / api / api", "worker / worker / backend/worker"} {
		if !strings.Contains(err.Error(), identifier) {
			t.Errorf("error %q does not list %q", err, identifier)
		}
	}
}
