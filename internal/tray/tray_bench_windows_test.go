//go:build windows

package tray

import (
	"fmt"
	"testing"
)

func BenchmarkCreateAllTrayIconsAtSize(b *testing.B) {
	for _, size := range []int{16, 24, 32} {
		b.Run(fmt.Sprintf("%dpx", size), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				icons, scanIcons, err := createAllTrayIconsAtSize(size)
				if err != nil {
					b.Fatalf("createAllTrayIconsAtSize(%d): %v", size, err)
				}
				destroyAllIcons(icons)
				destroyScanIconArray(&scanIcons)
			}
			b.ReportMetric(float64(len(allIconKinds)+scanFrameCount), "hicons/op")
		})
	}
}

func BenchmarkTrayIdleRefreshCycle(b *testing.B) {
	orig := shellNotifyIconFn
	var ipcCalls int
	shellNotifyIconFn = func(_ uintptr, _ *notifyIconDataW) bool {
		ipcCalls++
		return true
	}
	defer func() { shellNotifyIconFn = orig }()

	icons, scanIcons, err := createAllTrayIconsAtSize(16)
	if err != nil {
		b.Fatalf("createAllTrayIconsAtSize(16): %v", err)
	}
	defer func() {
		destroyAllIcons(icons)
		destroyScanIconArray(&scanIcons)
	}()

	snapOK := benchRichTraySnapshot()
	snapErr := snapOK
	snapErr.State = "error"
	snapErr.StatusText = "Error"

	b.Run("Unchanged", func(b *testing.B) {
		fb := &fakeBackend{snap: snapOK}
		c := &Controller{
			backend:   fb,
			icons:     icons,
			scanIcons: scanIcons,
			iconSize:  16,
			hasIcon:   true,
		}
		c.hwnd.Store(1)
		c.updateIcon() // warm initial icon/tooltip state
		ipcCalls = 0
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			c.updateIcon()
		}
		b.StopTimer()
		b.ReportMetric(float64(ipcCalls)/float64(b.N), "ipc_calls/op")
	})

	b.Run("Changed", func(b *testing.B) {
		fb := &fakeBackend{snap: snapOK}
		c := &Controller{
			backend:   fb,
			icons:     icons,
			scanIcons: scanIcons,
			iconSize:  16,
			hasIcon:   true,
		}
		c.hwnd.Store(1)
		c.updateIcon()
		ipcCalls = 0
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if i%2 == 0 {
				fb.snap = snapErr
			} else {
				fb.snap = snapOK
			}
			c.updateIcon()
		}
		b.StopTimer()
		b.ReportMetric(float64(ipcCalls)/float64(b.N), "ipc_calls/op")
	})
}

func BenchmarkTrayScanTimerTick(b *testing.B) {
	orig := shellNotifyIconFn
	shellNotifyIconFn = func(_ uintptr, _ *notifyIconDataW) bool { return true }
	defer func() { shellNotifyIconFn = orig }()

	icons, scanIcons, err := createAllTrayIconsAtSize(16)
	if err != nil {
		b.Fatalf("createAllTrayIconsAtSize(16): %v", err)
	}
	defer func() {
		destroyAllIcons(icons)
		destroyScanIconArray(&scanIcons)
	}()

	scanSnap := benchRichTraySnapshot()
	scanSnap.State = "scanning"
	scanSnap.StatusText = "Scanning..."
	c := &Controller{
		backend:         &fakeBackend{snap: scanSnap},
		icons:           icons,
		scanIcons:       scanIcons,
		iconSize:        16,
		hasIcon:         true,
		scanTimerActive: true,
	}
	c.hwnd.Store(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.handleScanTimer()
	}
}
