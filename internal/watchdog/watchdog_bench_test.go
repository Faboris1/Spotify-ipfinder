package watchdog

import (
	"fmt"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
)

var (
	benchSnapSink Snapshot
	benchWaitSink time.Duration
)

func makeBenchSnapshot() Snapshot {
	results := make([]storage.ResultEntry, 25)
	passed := []string{"open.spotify.com", "api.spotify.com", "accounts.spotify.com", "misc.scdn.co"}
	failed := []string{"i.scdn.co"}
	for i := range results {
		results[i] = storage.ResultEntry{
			IP:            fmt.Sprintf("104.199.%d.%d", 1+i, 10+i),
			PassedCount:   len(passed),
			TotalDomains:  18,
			Latency:       time.Duration(15+i*3) * time.Millisecond,
			Working:       i < 15,
			PassedDomains: passed,
			FailedDomains: failed,
		}
	}
	events := make([]Event, maxEvents)
	base := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := range events {
		events[i] = Event{
			At:      base.Add(time.Duration(i) * time.Second),
			Level:   eventOK,
			Message: "connection healthy",
		}
	}
	return Snapshot{
		State:                StateOK,
		StatusText:           "OK 104.199.1.10 (21 ms)",
		ActiveIP:             "104.199.1.10",
		DomainCount:          18,
		HasCovers:            true,
		LastPingMs:           21,
		PingHistory:          []int{20, 22, 19, 25, 21, 20, 24, 18, 22, 23, 21, 20},
		NextCheckAt:          base.Add(time.Minute),
		FailThreshold:        3,
		WatchdogEnabled:      true,
		AutoUpdateCheck:      true,
		NotificationsEnabled: true,
		PendingApply: &PendingApply{
			IP:              "104.199.1.11",
			PassedDomains:   passed,
			DomainOverrides: map[string]string{"misc.scdn.co": "104.199.1.12"},
			PassedCount:     len(passed),
			TotalDomains:    18,
			Latency:         19 * time.Millisecond,
			FoundAt:         base,
		},
		LastResults: results,
		Events:      events,
	}
}

func BenchmarkCloneSnapshot(b *testing.B) {
	snap := makeBenchSnapshot()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		benchSnapSink = cloneSnapshot(snap)
	}
}

func BenchmarkAppendEventLocked(b *testing.B) {
	fixed := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	svc := &Service{
		d: Deps{
			Now: func() time.Time { return fixed },
		},
	}
	svc.snap.Events = make([]Event, maxEvents)
	for i := range svc.snap.Events {
		svc.snap.Events[i] = Event{At: fixed, Level: eventInfo, Message: "init"}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		svc.appendEventLocked(eventOK, "health check passed")
	}
}

func BenchmarkWatchdogNextWait(b *testing.B) {
	fixed := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	svc := &Service{
		cfg: config.Default().Normalize(),
		snap: Snapshot{
			State:       StateOK,
			NextCheckAt: fixed.Add(30 * time.Second),
		},
	}
	wd := &Watchdog{
		svc:   svc,
		clock: func() time.Time { return fixed },
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		benchWaitSink = wd.nextWait()
	}
}

func BenchmarkSortResultEntries(b *testing.B) {
	base := make([]storage.ResultEntry, 200)
	for i := range base {
		base[i] = storage.ResultEntry{
			IP:            fmt.Sprintf("45.%d.%d.%d", 1+(i%200), (i*3)%256, 1+(i*17)%250),
			PassedCount:   i % 19,
			TotalDomains:  18,
			Latency:       time.Duration(5+(i*11)%250) * time.Millisecond,
			LatencyFailed: i%17 == 0,
			Working:       i%3 != 0,
		}
	}
	work := make([]storage.ResultEntry, len(base))

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		copy(work, base)
		sortResultEntries(work)
	}
}
