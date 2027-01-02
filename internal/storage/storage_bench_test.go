package storage

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func makeBenchIPs(n int) []string {
	out := make([]string, n)
	for i := range n {
		out[i] = fmt.Sprintf("45.%d.%d.%d", 1+(i%200), (i/200)%256, 1+(i*13)%250)
	}
	return out
}

func makeBenchResults(n int) []ResultEntry {
	out := make([]ResultEntry, n)
	passed := []string{"open.spotify.com", "api.spotify.com", "accounts.spotify.com", "misc.scdn.co"}
	failed := []string{"i.scdn.co"}
	for i := range n {
		working := i%3 != 0
		out[i] = ResultEntry{
			IP:            fmt.Sprintf("45.%d.%d.%d", 1+(i%200), (i/200)%256, 1+(i*7)%250),
			PassedCount:   len(passed),
			TotalDomains:  18,
			Latency:       time.Duration(10+i%120) * time.Millisecond,
			LatencyFailed: !working && i%5 == 0,
			Working:       working,
			PassedDomains: passed,
			FailedDomains: failed,
		}
	}
	return out
}

func BenchmarkSaveIPs_10k(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "ips.txt")
	existing := makeBenchIPs(5000)
	working := makeBenchIPs(10000)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := SaveIPs(path, existing, working, false); err != nil {
			b.Fatalf("SaveIPs: %v", err)
		}
	}
}

func BenchmarkWriteResults_1k(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "results.txt")
	entries := makeBenchResults(1000)
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := WriteResults(path, at, entries, 18, 9); err != nil {
			b.Fatalf("WriteResults: %v", err)
		}
	}
}

func BenchmarkLoadResultsJSON(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "results.json")
	snap := ResultsSnapshot{
		Timestamp:    time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC),
		TotalDomains: 18,
		MinPass:      9,
		ElapsedSec:   12.4,
		Results:      makeBenchResults(1000),
	}
	if err := SaveResultsJSON(path, snap); err != nil {
		b.Fatalf("SaveResultsJSON: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		loaded, err := LoadResultsJSON(path)
		if err != nil {
			b.Fatalf("LoadResultsJSON: %v", err)
		}
		if len(loaded.Results) != 1000 {
			b.Fatalf("unexpected count: %d", len(loaded.Results))
		}
	}
}
