//go:build windows

package flyout

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

var (
	procGetCurrentProcess = modKernel32.NewProc("GetCurrentProcess")
	procGetGuiResources   = modUser32.NewProc("GetGuiResources")
)

const grGDIObjects = 0

func currentGDICount() uint32 {
	proc, _, _ := procGetCurrentProcess.Call()
	if proc == 0 {
		return 0
	}
	n, _, _ := procGetGuiResources.Call(proc, grGDIObjects)
	return uint32(n)
}

func BenchmarkFlyoutPaintFrame(b *testing.B) {
	prevLang := i18n.Current()
	defer i18n.Set(prevLang)

	fixedNow := time.Date(2026, 12, 30, 19, 10, 0, 0, time.UTC)
	tabs := []struct {
		name string
		tab  Tab
	}{
		{"Overview", TabOverview},
		{"Servers", TabServers},
		{"Settings", TabSettings},
	}
	dpis := []int{96, 144, 192}
	langs := []struct {
		name string
		lang i18n.Lang
	}{
		{"EN", i18n.LangEN},
		{"RU", i18n.LangRU},
	}

	snap := benchSnapshot(14)
	for _, tb := range tabs {
		for _, dpi := range dpis {
			for _, lg := range langs {
				name := fmt.Sprintf("%s_%d_%s", tb.name, dpi, lg.name)
				b.Run(name, func(b *testing.B) {
					i18n.Set(lg.lang)
					scale := float64(dpi) / 96.0
					w := int(math.Round(float64(LogicalWidth) * scale))
					h := int(math.Round(float64(LogicalHeight) * scale))
					buf, err := newDIBBuffer(w, h)
					if err != nil {
						b.Fatalf("newDIBBuffer: %v", err)
					}
					defer buf.close()

					s := NewState(Callbacks{})
					s.SyncSnapshot(snap)
					s.ActiveTab = tb.tab
					lay := ComputeLayout(snap, tb.tab, 0)
					s.Anim.SetTabTarget(lay.TabIndicatorX, lay.TabIndicatorW, 0, true)
					s.Anim.TabFade.Snap(1)
					s.Anim.SetPending(snap.HasPending, true)

					// Warm fonts, sprite cache, and GDI+ state before measuring.
					if err := buf.paint(scale, s, fixedNow); err != nil {
						b.Fatalf("warmup paint: %v", err)
					}
					gdiBefore := currentGDICount()

					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if err := buf.paint(scale, s, fixedNow); err != nil {
							b.Fatalf("paint: %v", err)
						}
					}
					b.StopTimer()
					gdiAfter := currentGDICount()
					b.ReportMetric(float64(int64(gdiAfter)-int64(gdiBefore))/float64(b.N), "gdi_delta/op")
				})
			}
		}
	}
}

func BenchmarkDrawLucideIconAll20(b *testing.B) {
	buf, err := newDIBBuffer(256, 256)
	if err != nil {
		b.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		b.Fatalf("newGPGraphics: %v", err)
	}
	defer gp.close()

	// Warm Lucide SVG command cache.
	for id := lucideIconID(0); id < lucideIconCount; id++ {
		_ = lucideIconCommands(id)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for id := lucideIconID(0); id < lucideIconCount; id++ {
			drawLucideIcon(gp, id, 64, 64, 16, ColorTextPrimary)
		}
	}
}

func BenchmarkGetSolidBrushAndPenHoverChurn(b *testing.B) {
	buf, err := newDIBBuffer(64, 64)
	if err != nil {
		b.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		b.Fatalf("newGPGraphics: %v", err)
	}
	defer gp.close()

	// Fill brush/pen caches with transient interpolated hover colors.
	for i := 0; i < 80; i++ {
		col := LerpARGB(ColorBgElevated, ColorBgElevatedHover, float64(i)/79.0)
		br, owned := gp.getSolidBrush(col)
		if owned && br != 0 {
			procGdipDeleteBrush.Call(br)
		}
		pen, pOwned := gp.getPen(col, 1.0, false)
		if pOwned && pen != 0 {
			procGdipDeletePen.Call(pen)
		}
	}

	steady := []uint32{ColorBgCard, ColorBrandGreen, ColorTextPrimary, ColorBorderSubtle}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		col := steady[i%len(steady)]
		br, owned := gp.getSolidBrush(col)
		if owned && br != 0 {
			procGdipDeleteBrush.Call(br)
		}
		pen, pOwned := gp.getPen(col, 1.5, false)
		if pOwned && pen != 0 {
			procGdipDeletePen.Call(pen)
		}
	}
}

func BenchmarkDrawBrandWordmark(b *testing.B) {
	buf, err := newDIBBuffer(int(LogicalWidth), 64)
	if err != nil {
		b.Fatalf("newDIBBuffer: %v", err)
	}
	defer buf.close()
	gp, err := newGPGraphics(buf.hdcMem, 1.0)
	if err != nil {
		b.Fatalf("newGPGraphics: %v", err)
	}
	defer gp.close()

	rect := Rect{X: 52, Y: 14, W: 200, H: 28}
	gp.drawBrandWordmark(rect) // warm Fredoka cache

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gp.drawBrandWordmark(rect)
	}
}

func BenchmarkParseSVGPathAllLucide(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for id := lucideIconID(0); id < lucideIconCount; id++ {
			if _, err := compileSVGIcon(lucideIconSpecs[id]); err != nil {
				b.Fatalf("compileSVGIcon(%s): %v", lucideIconSpecs[id].name, err)
			}
		}
	}
}
