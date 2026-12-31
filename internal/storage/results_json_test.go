package storage

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sampleSnapshot() ResultsSnapshot {
	return ResultsSnapshot{
		Timestamp:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		TotalDomains: 18,
		MinPass:      9,
		ElapsedSec:   12.5,
		Results: []ResultEntry{
			{
				IP:            "1.2.3.4",
				PassedCount:   18,
				TotalDomains:  18,
				Latency:       42 * time.Millisecond,
				Working:       true,
				PassedDomains: []string{"open.spotify.com"},
				FailedDomains: []string{},
			},
			{
				IP:            "5.6.7.8",
				PassedCount:   2,
				TotalDomains:  18,
				LatencyFailed: true,
				PassedDomains: []string{"spotify.com"},
				FailedDomains: []string{"open.spotify.com"},
			},
		},
	}
}

func TestResultsJSONRoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nested", "results.json")
	want := sampleSnapshot()

	if err := SaveResultsJSON(path, want); err != nil {
		t.Fatalf("SaveResultsJSON: %v", err)
	}
	got, err := LoadResultsJSON(path)
	if err != nil {
		t.Fatalf("LoadResultsJSON: %v", err)
	}
	if !got.Timestamp.Equal(want.Timestamp) {
		t.Errorf("Timestamp = %v; want %v", got.Timestamp, want.Timestamp)
	}
	got.Timestamp = want.Timestamp
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip mismatch:\n got  %+v\n want %+v", got, want)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"timestamp"`, `"total_domains"`, `"min_pass"`, `"elapsed_sec"`, `"results"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("JSON missing key %s", key)
		}
	}
	if strings.Contains(string(raw), "\r") {
		t.Error("JSON contains CR bytes")
	}
}

func TestLoadResultsJSONMissing(t *testing.T) {
	t.Parallel()
	got, err := LoadResultsJSON(filepath.Join(t.TempDir(), "absent.json"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(got, ResultsSnapshot{}) {
		t.Errorf("got %+v; want zero snapshot", got)
	}
}

func TestLoadResultsJSONInvalid(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadResultsJSON(path); err == nil {
		t.Error("error = nil; want parse error")
	}
}

func TestLoadResultsJSONStripsUTF8BOM(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "bom.json")
	raw := "\xef\xbb\xbf" + `{"total_domains":18,"min_pass":9,"results":[{"IP":"1.1.1.1","PassedCount":18,"Working":true}]}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadResultsJSON(path)
	if err != nil {
		t.Fatalf("LoadResultsJSON with BOM failed: %v", err)
	}
	if got.TotalDomains != 18 || len(got.Results) != 1 || got.Results[0].IP != "1.1.1.1" {
		t.Fatalf("unexpected snapshot: %+v", got)
	}
}

func TestLoadResultsJSONTooLarge(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", maxResultsJSONBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadResultsJSON(path); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("error = %v; want size limit error", err)
	}
}

func TestLoadResultsJSONRejectsDirectory(t *testing.T) {
	t.Parallel()
	if _, err := LoadResultsJSON(t.TempDir()); err == nil {
		t.Error("error = nil; want refusal for directory")
	}
}

func TestResultsJSONSymlinkRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	if err := SaveResultsJSON(target, sampleSnapshot()); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := LoadResultsJSON(link); err == nil {
		t.Error("LoadResultsJSON followed symlink; want error")
	}
	if err := SaveResultsJSON(link, sampleSnapshot()); err == nil {
		t.Error("SaveResultsJSON replaced symlink; want error")
	}
}

func TestSaveResultsJSONOverwriteAndError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "results.json")
	if err := SaveResultsJSON(path, ResultsSnapshot{TotalDomains: 1}); err != nil {
		t.Fatal(err)
	}
	if err := SaveResultsJSON(path, sampleSnapshot()); err != nil {
		t.Fatal(err)
	}
	got, err := LoadResultsJSON(path)
	if err != nil || got.TotalDomains != 18 {
		t.Errorf("got %+v, err %v; want overwritten snapshot", got, err)
	}
	if err := SaveResultsJSON(dir, sampleSnapshot()); err == nil {
		t.Error("saving over a directory: error = nil; want error")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("dir has %d entries; want only results.json (no temp leftovers)", len(entries))
	}
}

func TestSaveResultsJSONEncodeError(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "results.json")
	if err := SaveResultsJSON(path, ResultsSnapshot{ElapsedSec: math.NaN()}); err == nil {
		t.Error("NaN ElapsedSec: error = nil; want encode error")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("file created despite encode error")
	}
}

func TestReplaceWithRetryFailures(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src.tmp")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := replaceWithRetry(src, dir); err == nil {
		t.Error("replacing a directory: error = nil")
	}
	if err := replaceWithRetry(filepath.Join(dir, "missing.tmp"), filepath.Join(dir, "dst")); err == nil {
		t.Error("missing source: error = nil")
	}
	if err := checkReplaceTarget(filepath.Join(dir, "a\x00b")); err == nil {
		t.Error("invalid target path: error = nil")
	}
}

func TestLoadResultsJSONFiltersNonPublicIPs(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "results.json")
	raw := `{
  "total_domains": 18,
  "min_pass": 9,
  "results": [
    {"IP": " 1.1.1.1 ", "PassedCount": 18, "Working": true},
    {"IP": "127.0.0.1", "PassedCount": 18, "Working": true},
    {"IP": "10.0.0.5", "PassedCount": 18, "Working": true},
    {"IP": "169.254.169.254", "PassedCount": 18, "Working": true},
    {"IP": "::1", "PassedCount": 18, "Working": true},
    {"IP": "::ffff:8.8.8.8", "PassedCount": 18, "Working": true},
    {"IP": "not-an-ip", "PassedCount": 18, "Working": true},
    {"IP": "8.8.8.8", "PassedCount": 10, "Working": true}
  ]
}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := LoadResultsJSON(path)
	if err != nil {
		t.Fatalf("LoadResultsJSON: %v", err)
	}
	if len(snap.Results) != 2 {
		t.Fatalf("Results len = %d (%+v); want 2 public IPv4 entries", len(snap.Results), snap.Results)
	}
	if snap.Results[0].IP != "1.1.1.1" || snap.Results[1].IP != "8.8.8.8" {
		t.Errorf("got IPs [%q, %q]; want [1.1.1.1, 8.8.8.8]", snap.Results[0].IP, snap.Results[1].IP)
	}
}
