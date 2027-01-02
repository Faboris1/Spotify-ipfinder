package updater

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var (
	benchCmpSink    int
	benchDigestSink string
)

func BenchmarkCompareSemver(b *testing.B) {
	pairs := [][2]string{
		{"v2.3.8", "v2.3.9"},
		{"2.3.9", "v2.3.9"},
		{"v2.4.0-rc.1", "v2.4.0"},
		{"v2.4.0-rc.1", "v2.4.0-rc.2"},
		{"v2.3.9+build.1", "v2.3.10"},
		{"dev", "v2.3.9"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, p := range pairs {
			benchCmpSink = CompareSemver(p[0], p[1])
		}
	}
}

func BenchmarkExtractBodySHA256(b *testing.B) {
	const digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var sb strings.Builder
	sb.WriteString("## Release v2.3.9\n\n")
	for range 40 {
		sb.WriteString("- Bug fix and stability improvement in background watchdog check loop.\n")
	}
	sb.WriteString("\n**SHA-256 (`Spotify-ipfinder.exe`):** `")
	sb.WriteString(digest)
	sb.WriteString("`\n")
	body := sb.String()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := extractBodySHA256(body, ExpectedAssetName)
		if err != nil {
			b.Fatalf("extractBodySHA256: %v", err)
		}
		benchDigestSink = got
	}
}

func BenchmarkCopyWithHashAndProgress(b *testing.B) {
	const size = 10 << 20 // 10 MiB
	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x3c, 0xc3}, size/4)
	ctx := context.Background()
	onProgress := func(_, _ int64) {}

	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		sum, err := copyWithHashAndProgress(ctx, io.Discard, bytes.NewReader(payload), size, onProgress)
		if err != nil {
			b.Fatalf("copyWithHashAndProgress: %v", err)
		}
		benchDigestSink = sum
	}
}

func BenchmarkReleaseCheckerStage1Hit(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" && r.Method == http.MethodHead {
			w.Header().Set("Location", "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.3.9")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := srv.Client()
	checker := newReleaseCheckerWithRedirect(client, srv.URL+"/releases/latest", srv.URL+"/api")
	defer checker.Close()
	ctx := context.Background()

	b.Run("up_to_date", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, avail, err := checker.CheckLatest(ctx, "v2.3.9")
			if err != nil || avail {
				b.Fatalf("CheckLatest avail=%v err=%v", avail, err)
			}
		}
	})

	b.Run("cached_asset_hit", func(b *testing.B) {
		checker.mu.Lock()
		checker.hasVerifiedAsset = true
		checker.cachedAsset = ReleaseAsset{
			Tag:        "v2.3.9",
			ReleaseURL: "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.3.9",
		}
		checker.mu.Unlock()

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, avail, err := checker.CheckLatest(ctx, "v2.3.8")
			if err != nil || !avail {
				b.Fatalf("CheckLatest avail=%v err=%v", avail, err)
			}
		}
	})
}
