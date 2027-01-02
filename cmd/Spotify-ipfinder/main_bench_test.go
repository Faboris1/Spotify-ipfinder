package main

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/flyout"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

var (
	benchTraySnapSink   tray.StateSnapshot
	benchFlyoutSnapSink flyout.Snapshot
	benchMergedSink     []string
)

func makeBenchWatchdogSnapshot() watchdog.Snapshot {
	base := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	passed := []string{"open.spotify.com", "api.spotify.com", "accounts.spotify.com", "misc.scdn.co"}
	results := make([]storage.ResultEntry, 20)
	for i := range results {
		results[i] = storage.ResultEntry{
			IP:            fmt.Sprintf("104.199.%d.%d", 1+i, 10+i),
			PassedCount:   len(passed),
			TotalDomains:  18,
			Latency:       time.Duration(18+i*2) * time.Millisecond,
			Working:       i < 15,
			PassedDomains: passed,
		}
	}
	events := make([]watchdog.Event, 20)
	for i := range events {
		events[i] = watchdog.Event{
			At:      base.Add(time.Duration(i) * time.Second),
			Level:   "ok",
			Message: "connection healthy",
		}
	}
	return watchdog.Snapshot{
		State:                watchdog.StateOK,
		StatusText:           "OK 104.199.1.10 (20 ms)",
		ActiveIP:             "104.199.1.10",
		DomainCount:          18,
		HasCovers:            true,
		LastPingMs:           20,
		PingHistory:          []int{18, 20, 22, 19, 21, 20, 23, 19, 20, 21, 22, 20},
		NextCheckAt:          base.Add(time.Minute),
		FailThreshold:        3,
		WatchdogEnabled:      true,
		AutoUpdateCheck:      true,
		NotificationsEnabled: true,
		LastResults:          results,
		Events:               events,
	}
}

func BenchmarkMapWatchdogToTray(b *testing.B) {
	snap := makeBenchWatchdogSnapshot()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		benchTraySnapSink = mapWatchdogToTray(snap, true)
	}
}

func BenchmarkMapTrayToFlyout(b *testing.B) {
	traySnap := mapWatchdogToTray(makeBenchWatchdogSnapshot(), true)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		benchFlyoutSnapSink = mapTrayToFlyout(traySnap)
	}
}

func BenchmarkMergeCandidates(b *testing.B) {
	local := make([]string, 300)
	online := make([]string, 500)
	for i := range local {
		local[i] = fmt.Sprintf("104.199.%d.%d", i/250, 1+i%250)
	}
	for i := range online {
		online[i] = fmt.Sprintf("104.199.%d.%d", (i+150)/250, 1+(i+150)%250)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		benchMergedSink = mergeCandidates(local, online)
	}
}

func BenchmarkRotatingLogPrintf(b *testing.B) {
	dir := b.TempDir()
	logPath := filepath.Join(dir, "bench.log")
	rl, err := openRotatingLog(logPath, 64<<20)
	if err != nil {
		b.Fatalf("openRotatingLog: %v", err)
	}
	defer rl.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rl.Printf("watchdog check ip=%s ping=%dms status=%s", "104.199.1.10", 21, "ok")
	}
}
