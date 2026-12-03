//go:build live

package frbstatus

import "testing"

// TestLive reads the real status page. It is not part of the normal test run.
// Run it with: go test -tags live -run TestLive ./pkg/frbstatus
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
		found[svc.Name] = true
	}
	for _, name := range []string{"FedACH", "Fedwire Funds", "FedNow"} {
		if !found[name] {
			t.Errorf("service %q not found", name)
		}
	}
}
