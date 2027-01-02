package storage

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadResultsJSONClampsNegativeFields(t *testing.T) {
	p := filepath.Join(t.TempDir(), "results.json")
	raw := `{
		"total_domains": -5,
		"min_pass": -2,
		"elapsed_sec": -12.5,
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
	if snap.TotalDomains != 0 || snap.MinPass != 0 || snap.ElapsedSec != 0 {
		t.Fatalf("snapshot bounds not clamped: %+v", snap)
	}
	if len(snap.Results) != 1 {
		t.Fatalf("len(Results) = %d; want 1", len(snap.Results))
	}
	r := snap.Results[0]
	if r.PassedCount != 0 || r.TotalDomains != 0 || r.Latency != 0 {
		t.Fatalf("expected negative fields clamped to 0, got %+v", r)
	}
}

func TestLoadResultsJSONSanitizesSnapshot(t *testing.T) {
	p := filepath.Join(t.TempDir(), "results.json")
	raw := `{
		"total_domains": 18,
		"min_pass": 99,
		"elapsed_sec": 999999,
		"results": [
			{
				"IP": "1.1.1.1",
				"PassedCount": 25,
				"TotalDomains": 18,
				"Working": true,
				"PassedDomains": [
					" OPEN.SPOTIFY.COM. ",
					"open.spotify.com",
					"evil.example.com",
					"evilspotify.com",
					"api.spotify.com",
					"accounts.spotify.com",
					"misc.scdn.co",
					"i.scdn.co",
					"scdn.co",
					"www.scdn.co",
					"aet.spotify.com",
					"login5.spotify.com",
					"misc.scdn.co",
					""
				],
				"FailedDomains": ["  BAD.COM ", "i.scdn.co", "I.SCDN.CO"]
			},
			{
				"IP": " 1.1.1.1 ",
				"PassedCount": 1,
				"TotalDomains": 18,
				"Working": false
			},
			{
				"IP": "8.8.8.8",
				"PassedCount": 5,
				"TotalDomains": 18,
				"Working": false,
				"PassedDomains": ["open.spotify.com", "open.spotify.com"]
			}
		]
	}`
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := LoadResultsJSON(p)
	if err != nil {
		t.Fatalf("LoadResultsJSON: %v", err)
	}
	if snap.MinPass != 18 || snap.ElapsedSec != maxElapsedSec {
		t.Fatalf("unexpected clamped snap scalars: min_pass=%d elapsed=%v", snap.MinPass, snap.ElapsedSec)
	}
	if len(snap.Results) != 2 {
		t.Fatalf("len(Results) = %d; want 2 (duplicate IP dropped)", len(snap.Results))
	}
	first := snap.Results[0]
	if first.PassedCount != 18 {
		t.Errorf("PassedCount = %d; want clamped 18", first.PassedCount)
	}
	wantPassed := []string{
		"open.spotify.com",
		"api.spotify.com",
		"accounts.spotify.com",
		"misc.scdn.co",
		"i.scdn.co",
		"scdn.co",
		"www.scdn.co",
		"aet.spotify.com",
		"login5.spotify.com",
	}
	if !reflect.DeepEqual(first.PassedDomains, wantPassed) {
		t.Errorf("PassedDomains = %v; want %v", first.PassedDomains, wantPassed)
	}
	if wantFailed := []string{"i.scdn.co"}; !reflect.DeepEqual(first.FailedDomains, wantFailed) {
		t.Errorf("FailedDomains = %v; want %v", first.FailedDomains, wantFailed)
	}
	if wantSecond := []string{"open.spotify.com"}; !reflect.DeepEqual(snap.Results[1].PassedDomains, wantSecond) {
		t.Errorf("second PassedDomains = %v; want %v", snap.Results[1].PassedDomains, wantSecond)
	}

	// Verify NaN/Inf ElapsedSec and zero TotalDomains upper bound clamping.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		s := ResultsSnapshot{TotalDomains: 0, MinPass: 100, ElapsedSec: bad}
		sanitizeResultsSnapshot(&s)
		if s.ElapsedSec != 0 || s.MinPass != 22 {
			t.Errorf("bad ElapsedSec=%v -> got elapsed=%v min_pass=%d; want 0, 22", bad, s.ElapsedSec, s.MinPass)
		}
	}
}
