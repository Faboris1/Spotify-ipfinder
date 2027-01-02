package ui

import (
	"io"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
)

func BenchmarkSanitizeTextASCII(b *testing.B) {
	const s = "Applied 35.186.224.25 (12/12 domains, ping 62 ms, covers ok)"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SanitizeText(s)
	}
}

func BenchmarkSanitizeTextCyrillic(b *testing.B) {
	const s = "Применён адрес 35.186.224.25 (12/12 доменов, пинг 62 мс, обложки работают)"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SanitizeText(s)
	}
}

func BenchmarkFormatWorkingTable(b *testing.B) {
	rows := []TableRow{
		{Index: 1, IP: "35.186.224.25", Passed: 12, Total: 12, Latency: 62 * time.Millisecond, MiscOK: true, Working: true},
		{Index: 2, IP: "104.199.65.12", Passed: 12, Total: 12, Latency: 95 * time.Millisecond, MiscOK: true, Working: true},
		{Index: 3, IP: "34.117.12.88", Passed: 11, Total: 12, Latency: 148 * time.Millisecond, Working: true},
		{Index: 4, IP: "35.244.100.4", Passed: 10, Total: 12, Latency: 224 * time.Millisecond, MiscOK: true, Working: true},
		{Index: 5, IP: "35.190.22.17", Passed: 10, Total: 12, Latency: 88 * time.Millisecond, MiscOK: true, Working: true},
		{Index: 6, IP: "35.201.44.91", Passed: 9, Total: 12, Latency: 112 * time.Millisecond, Working: true},
		{Index: 7, IP: "35.222.18.33", Passed: 9, Total: 12, Latency: 175 * time.Millisecond, MiscOK: true, Working: true},
		{Index: 8, IP: "35.231.9.77", Passed: 8, Total: 12, Latency: 250 * time.Millisecond, Working: true},
	}
	theme := Theme{Color: true}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = FormatWorkingTable(theme, rows, 12, 0)
	}
}

func BenchmarkRenderDoctor(b *testing.B) {
	rep := doctor.Report{
		HostsStatus: hosts.Status{
			Active:        true,
			IP:            "104.199.64.18",
			Domains:       []string{"open.spotify.com", "misc.scdn.co"},
			HasLikedCover: true,
		},
		LiveChecked:        true,
		LiveOK:             true,
		LivePing:           42 * time.Millisecond,
		IsAdmin:            true,
		AutostartInstalled: true,
		SpotifyRunning:     true,
		SpotifyPath:        `C:\Users\User\AppData\Roaming\Spotify\Spotify.exe`,
		DataDir:            `C:\Users\User\AppData\Local\Spotify-ipfinder`,
		DataDirWritable:    true,
		SavedIPCount:       12,
		CurrentVersion:     "v2.2.0",
		LatestVersion:      "v2.3.0",
		UpdateAvailable:    true,
		ReleaseURL:         "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.3.0",
	}
	theme := Theme{Color: true}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		RenderDoctor(io.Discard, theme, rep)
	}
}

func BenchmarkRenderSparkline(b *testing.B) {
	samples := []int{78, 72, 69, 85, 64, 58, 61, 67, 63, 62, 70, 66, 59, 64, 68, 60, 57, 62}
	theme := Theme{Color: true}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = RenderSparkline(theme, samples, watchSparkWidth)
	}
}
