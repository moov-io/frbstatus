//go:build live

package frbstatus

import (
	"strings"
	"testing"
)

// TestLive reads the real status page. It is not part of the normal test run.
// Run it with: go test -tags live -run '^TestLive$' -count=1 ./pkg/frbstatus
func TestLive(t *testing.T) {
	client := NewClient()

	page, err := client.FetchStatusPage()
	if err != nil {
		t.Fatalf("fetching %s: %v", DefaultBaseURL, err)
	}

	services := ParseStatusPage(page)
	if len(services) < 10 {
		t.Fatalf("expected at least 10 services, got %d: the page layout probably changed", len(services))
	}

	found := make(map[string]bool)
	for _, svc := range services {
		if svc.Status == "" {
			t.Errorf("%s has no status", svc.Name)
		}
		// Legend rows use status labels as the name. They are not services.
		if strings.HasPrefix(svc.Name, "Service Issue") ||
			strings.HasPrefix(svc.Name, "Service Disruption") ||
			strings.HasPrefix(svc.Name, "Normal Operations") {
			t.Errorf("service name %q looks like a legend row", svc.Name)
		}
		found[svc.Name] = true
	}
	// FedLine Advantage and FedMail are on the Access Solutions table.
	for _, name := range []string{"FedACH", "Fedwire Funds", "FedNow", "FedLine Advantage", "FedMail"} {
		if !found[name] {
			t.Errorf("service %q not found", name)
		}
	}
}
