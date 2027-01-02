package flyout

import (
	"testing"
	"time"
)

func benchSnapshot(serverCount int) Snapshot {
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	servers := make([]ServerItem, 0, serverCount)
	for i := 0; i < serverCount; i++ {
		servers = append(servers, ServerItem{
			IP:        "35.186.224.25",
			Passed:    12 - (i % 5),
			Total:     12,
			PingMs:    55 + i*15,
			Working:   true,
			HasCovers: i%2 == 0,
			Active:    i == 0,
		})
	}
	return Snapshot{
		State:                "ok",
		ActiveIP:             "35.186.224.25",
		DomainCount:          12,
		HasCovers:            true,
		LastPingMs:           62,
		PingHistory:          []int{78, 72, 69, 85, 64, 58, 61, 67, 63, 62, 70, 66, 59, 64, 68, 60, 57, 62},
		NextCheckAt:          now.Add(142 * time.Second),
		WatchdogEnabled:      true,
		AutoRestartSpotify:   true,
		NotificationsEnabled: true,
		IsAdmin:              false,
		HasPending:           true,
		PendingIP:            "104.199.65.12",
		PendingPassed:        12,
		PendingTotal:         12,
		PendingPingMs:        54,
		LatestReleaseTag:     "v2.3.0",
		Version:              "2.2.0",
		Lang:                 "EN",
		Events: []EventItem{
			{At: now.Add(-12 * time.Minute), Level: "info", Message: "Applied 35.186.224.25"},
			{At: now.Add(-5 * time.Minute), Level: "warn", Message: "Transient latency spike"},
			{At: now.Add(-1 * time.Minute), Level: "info", Message: "Quick check passed (62 ms)"},
		},
		Servers: servers,
	}
}

func BenchmarkComputeLayout(b *testing.B) {
	overviewSnap := benchSnapshot(8)
	servers14Snap := benchSnapshot(14)
	settingsSnap := benchSnapshot(8)

	b.Run("Overview", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ComputeLayout(overviewSnap, TabOverview, 0)
		}
	})
	b.Run("Servers14", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ComputeLayout(servers14Snap, TabServers, 48)
		}
	})
	b.Run("Settings", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ComputeLayout(settingsSnap, TabSettings, 0)
		}
	})
}

func BenchmarkSparklineAndCatmullRom(b *testing.B) {
	samples := []int{78, 72, 69, 85, 64, 58, 61, 67, 63, 62, 70, 66, 59, 64, 68, 60, 57, 62}
	box := Rect{X: 28, Y: 180, W: 344, H: 46}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		pts := SparklinePoints(samples, box, MaxSparklineSamples)
		_ = CatmullRomToCubic(pts)
	}
}

func BenchmarkHandleMouseMoveServers(b *testing.B) {
	s := NewState(Callbacks{})
	s.SyncSnapshot(benchSnapshot(14))
	s.SetTab(TabServers)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		y := float32(140 + (i%8)*48)
		_ = s.HandleMouseMove(180, y, 1.0)
	}
}

func BenchmarkAnimStateAdvanceIdle(b *testing.B) {
	a := NewAnimState()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _, _ = a.advanceFrame(0.016, false, false)
	}
}

func BenchmarkAnimStateHoverChurn(b *testing.B) {
	a := NewAnimState()
	controls := []ControlID{
		ControlPrimaryCTA,
		ControlQuickCheck,
		ControlRestartSpotify,
		ControlTabOverview,
		ControlTabServers,
		ControlTabSettings,
	}
	prev := ControlNone
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		next := controls[i%len(controls)]
		a.SetHovered(prev, next)
		prev = next
	}
}
