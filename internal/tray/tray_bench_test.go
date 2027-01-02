package tray

import (
	"fmt"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func benchRichTraySnapshot() StateSnapshot {
	now := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	choices := make([]IPChoice, 0, 15)
	for i := 0; i < 15; i++ {
		choices = append(choices, IPChoice{
			IP:        fmt.Sprintf("35.186.224.%d", 10+i),
			Passed:    12 - (i % 4),
			Total:     12,
			PingMs:    52 + i*12,
			Working:   true,
			HasCovers: i%2 == 0,
			Active:    i == 0,
		})
	}
	return StateSnapshot{
		State:                "ok",
		StatusText:           "Работает",
		ActiveIP:             "35.186.224.10",
		DomainCount:          12,
		HasCovers:            true,
		WatchdogEnabled:      true,
		AutoRestartSpotify:   true,
		NotificationsEnabled: true,
		AutoUpdateCheck:      true,
		LatestReleaseTag:     "v2.3.0",
		NextCheckAt:          now.Add(142 * time.Second),
		Choices:              choices,
	}
}

func BenchmarkFormatTooltipAndMenuSpec(b *testing.B) {
	prev := i18n.Current()
	defer i18n.Set(prev)

	snap := benchRichTraySnapshot()
	for _, tc := range []struct {
		name string
		lang i18n.Lang
	}{
		{"EN", i18n.LangEN},
		{"RU", i18n.LangRU},
	} {
		b.Run(tc.name, func(b *testing.B) {
			i18n.Set(tc.lang)
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = FormatTooltip(snap)
				_ = BuildMenuSpec(snap)
			}
		})
	}
}
