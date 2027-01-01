package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadResultsJSONClampsNegativeFields(t *testing.T) {
	p := filepath.Join(t.TempDir(), "results.json")
	raw := `{
		"total_domains": -5,
		"min_pass": 1,
		"results": [{
			"IP": "1.1.1.1",
			"PassedCount": -3,
			"TotalDomains": -10,
			"Latency": -5000000,
			"Working": true
		}]
	}`
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := LoadResultsJSON(p)
	if err != nil {
		t.Fatalf("LoadResultsJSON: %v", err)
	}
	if snap.TotalDomains != 0 {
		t.Fatalf("snap.TotalDomains = %d; want 0", snap.TotalDomains)
	}
	if len(snap.Results) != 1 {
		t.Fatalf("len(Results) = %d; want 1", len(snap.Results))
	}
	r := snap.Results[0]
	if r.PassedCount != 0 || r.TotalDomains != 0 || r.Latency != 0 {
		t.Fatalf("expected negative fields clamped to 0, got %+v", r)
	}
}
