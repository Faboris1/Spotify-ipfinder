//go:build windows

package tray

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/brand"
	"golang.org/x/sys/windows"
)

func TestWin32StructLayouts(t *testing.T) {
	if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
		t.Fatalf("sizeof(notifyIconDataW) = %d, want 976", got)
	}
	var nid notifyIconDataW
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"cbSize", unsafe.Offsetof(nid.cbSize), 0},
		{"hWnd", unsafe.Offsetof(nid.hWnd), 8},
		{"uID", unsafe.Offsetof(nid.uID), 16},
		{"uFlags", unsafe.Offsetof(nid.uFlags), 20},
		{"uCallbackMessage", unsafe.Offsetof(nid.uCallbackMessage), 24},
		{"hIcon", unsafe.Offsetof(nid.hIcon), 32},
		{"szTip", unsafe.Offsetof(nid.szTip), 40},
		{"dwState", unsafe.Offsetof(nid.dwState), 296},
		{"dwStateMask", unsafe.Offsetof(nid.dwStateMask), 300},
		{"szInfo", unsafe.Offsetof(nid.szInfo), 304},
		{"uTimeout", unsafe.Offsetof(nid.uTimeout), 816},
		{"szInfoTitle", unsafe.Offsetof(nid.szInfoTitle), 820},
		{"dwInfoFlags", unsafe.Offsetof(nid.dwInfoFlags), 948},
		{"guidItem", unsafe.Offsetof(nid.guidItem), 952},
		{"hBalloonIcon", unsafe.Offsetof(nid.hBalloonIcon), 968},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("offsetof(notifyIconDataW.%s) = %d, want %d", c.name, c.got, c.want)
		}
	}
	if got := unsafe.Sizeof(wndClassExW{}); got != 80 {
		t.Errorf("sizeof(wndClassExW) = %d, want 80", got)
	}
	if got := unsafe.Sizeof(winMsg{}); got != 48 {
		t.Errorf("sizeof(winMsg) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(iconInfo{}); got != 32 {
		t.Errorf("sizeof(iconInfo) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(winRect{}); got != 16 {
		t.Errorf("sizeof(winRect) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(notifyIconIdentifier{}); got != 40 {
		t.Errorf("sizeof(notifyIconIdentifier) = %d, want 40", got)
	}
	var nii notifyIconIdentifier
	if got := unsafe.Offsetof(nii.hWnd); got != 8 {
		t.Errorf("offsetof(notifyIconIdentifier.hWnd) = %d, want 8", got)
	}
	if got := unsafe.Offsetof(nii.uID); got != 16 {
		t.Errorf("offsetof(notifyIconIdentifier.uID) = %d, want 16", got)
	}
	if got := unsafe.Offsetof(nii.guidItem); got != 20 {
		t.Errorf("offsetof(notifyIconIdentifier.guidItem) = %d, want 20", got)
	}
}

func TestCopyUTF16(t *testing.T) {
	copyUTF16(nil, "ignored")

	var buf [8]uint16
	copyUTF16(buf[:], "hi\x00!")
	if got := syscall.UTF16ToString(buf[:]); got != "hi!" {
		t.Errorf("got %q, want %q", got, "hi!")
	}

	// Verify surrogate pair is never split at buffer boundary.
	var tiny [4]uint16 // 3 code units + NUL
	copyUTF16(tiny[:], "ab🏆")
	if got := syscall.UTF16ToString(tiny[:]); got != "ab" {
		t.Errorf("surrogate split check got %q, want %q", got, "ab")
	}

	// Single-unit destination must NUL-terminate without panicking.
	one := [1]uint16{0xFFFF}
	copyUTF16(one[:], "hello")
	if one[0] != 0 {
		t.Errorf("len(dst)=1 got %#x, want 0", one[0])
	}
}

func TestCreateAndDestroyStatusIcons(t *testing.T) {
	kinds := []IconKind{IconGreen, IconBrightGreen, IconAmber, IconRed, IconGray}
	for _, size := range []int{16, 24, 32} {
		for _, k := range kinds {
			h, err := createStatusIconAtSize(k, size)
			if err != nil {
				t.Fatalf("createStatusIconAtSize(%v, %d) failed: %v", k, size, err)
			}
			if h == 0 {
				t.Fatalf("createStatusIconAtSize(%v, %d) returned zero handle", k, size)
			}
			destroyIcon(h)
		}
	}
	// Destroy zero handle is a safe no-op.
	destroyIcon(0)

	// Guard against invalid size / short buffer.
	renderBadgePixels(nil, 0, IconGreen)
	renderBadgePixels(make([]uint32, 4), 16, IconGreen)

	seenCenters := make(map[uint32]IconKind, len(kinds))
	for _, k := range kinds {
		const sz = 32
		pixels := make([]uint32, sz*sz)
		renderBadgePixels(pixels, sz, k)
		if pixels[0] != 0 || pixels[sz-1] != 0 || pixels[(sz-1)*sz] != 0 || pixels[sz*sz-1] != 0 {
			t.Errorf("kind %v corners not transparent: tl=%#x tr=%#x bl=%#x br=%#x",
				k, pixels[0], pixels[sz-1], pixels[(sz-1)*sz], pixels[sz*sz-1])
		}
		hasPartialEdge := false
		for i, p := range pixels {
			a, r, g, b := (p>>24)&0xFF, (p>>16)&0xFF, (p>>8)&0xFF, p&0xFF
			if a == 0 && (r != 0 || g != 0 || b != 0) {
				t.Fatalf("kind %v pixel %d has non-zero RGB with zero alpha: %#x", k, i, p)
			}
			if a > 0 && a < 200 && (r > a || g > a || b > a) {
				hasPartialEdge = true
			}
		}
		if !hasPartialEdge {
			t.Errorf("kind %v expected straight-alpha anti-aliased edge pixels (RGB > A)", k)
		}
		sample := pixels[25*sz+22]
		if prev, dup := seenCenters[sample]; dup {
			t.Errorf("kind %v shares disc color %#x with %v", k, sample, prev)
		}
		seenCenters[sample] = k
	}
}

func TestAcquireSingleInstance(t *testing.T) {
	name := fmt.Sprintf("Local\\Spotify-ipfinderTrayTest-%d", time.Now().UnixNano())
	rel1, ok, err := AcquireSingleInstance(name, 0)
	if err != nil || !ok {
		t.Fatalf("first AcquireSingleInstance should succeed, ok=%v err=%v", ok, err)
	}
	defer rel1()

	if _, ok2, err2 := AcquireSingleInstance(name, 0); err2 != nil || ok2 {
		t.Fatalf("second AcquireSingleInstance should report collision (false, nil), got ok=%v err=%v", ok2, err2)
	}
	if _, ok3, err3 := AcquireSingleInstance(name, 80*time.Millisecond); err3 != nil || ok3 {
		t.Fatalf("retry AcquireSingleInstance should still report collision (false, nil), got ok=%v err=%v", ok3, err3)
	}

	rel1()
	rel1() // idempotent

	rel4, ok4, err4 := AcquireSingleInstance(name, 0)
	if err4 != nil || !ok4 {
		t.Fatalf("AcquireSingleInstance after release should succeed, ok=%v err=%v", ok4, err4)
	}
	rel4()

	if _, okBad, errBad := AcquireSingleInstance("bad\x00name", 0); okBad || errBad == nil {
		t.Fatalf("invalid mutex name should return (false, err), got ok=%v err=%v", okBad, errBad)
	}
}

func TestValidateOpenTargetAndConfirmGuard(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "app.log")
	txtFile := filepath.Join(dir, "notes.txt")
	exeFile := filepath.Join(dir, "run.exe")
	for _, f := range []string{logFile, txtFile, exeFile} {
		if err := os.WriteFile(f, []byte("test"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	allowed := []string{
		"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.1.0",
		dir,
		logFile,
		txtFile,
	}
	for _, target := range allowed {
		if _, err := validateOpenTarget(target); err != nil {
			t.Errorf("expected allowed target %q, got error: %v", target, err)
		}
	}

	rejected := []string{
		"",
		"https://github.com/Faboris1/Spotify-ipfinder/releases\n",
		"http://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.1.0",
		"https://evil.example/Faboris1/Spotify-ipfinder/releases/tag/v2.1.0",
		"https://user:pass@github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.1.0",
		"https://github.com/other/repo/releases",
		"https://github.com/Faboris1/Spotify-ipfinder/releases/../../other/repo",
		"https://github.com/Faboris1/Spotify-ipfinder/releases/%2e%2e/%2e%2e/other/repo",
		"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.1.0/..",
		`https://github.com/Faboris1/Spotify-ipfinder/releases\tag\v2.1.0`,
		"https://github.com/Faboris1/Spotify-ipfinder/releases%5c..%5cother",
		"https://github.com/Faboris1/Spotify-ipfinder/",
		"https:github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.1.0",
		"file:///C:/Windows/System32/cmd.exe",
		"javascript:alert(1)",
		`\\server\share\file.txt`,
		`//server/share/file.txt`,
		"relative.txt",
		exeFile,
		filepath.Join(dir, "script.bat"),
		filepath.Join(dir, "missing.txt"),
	}
	for _, target := range rejected {
		if got, err := validateOpenTarget(target); err == nil {
			t.Errorf("expected rejected target %q, got %q", target, got)
		}
	}

	// Re-entrancy guard on MessageBoxConfirm.
	confirming.Store(true)
	defer confirming.Store(false)
	if MessageBoxConfirm("t", "m") {
		t.Error("MessageBoxConfirm must return false when already confirming")
	}
}

func TestNotifyQueueCapAndClosedGuard(t *testing.T) {
	c := &Controller{}
	c.closed.Store(true)
	c.Notify("ignored", "closed")
	if len(c.notifyQueue) != 0 {
		t.Fatalf("closed controller queued %d notifications", len(c.notifyQueue))
	}

	c2 := &Controller{}
	c2.hwnd.Store(1)
	c2.closed.Store(true)
	c2.Notify("ignored", "closed")
	c2.Refresh()
	if len(c2.notifyQueue) != 0 {
		t.Fatalf("closed controller with hwnd queued %d notifications", len(c2.notifyQueue))
	}

	// Verify dropQueuedNotify removes matching seq cleanly.
	c2.notifyQueue = []notifyPayload{
		{seq: 1, title: "a"},
		{seq: 2, title: "b"},
		{seq: 3, title: "c"},
	}
	c2.dropQueuedNotify(2)
	if len(c2.notifyQueue) != 2 || c2.notifyQueue[0].seq != 1 || c2.notifyQueue[1].seq != 3 {
		t.Fatalf("unexpected queue after drop: %+v", c2.notifyQueue)
	}

	// Verify pendingStop path in handleMessage when menuOpen is true.
	c2.menuOpen = true
	if !c2.handleMessage(wmAppStop, 0, 0) {
		t.Fatal("wmAppStop should be handled")
	}
	if !c2.pendingStop || !c2.closed.Load() {
		t.Fatalf("expected pendingStop=true and closed=true, got pendingStop=%v closed=%v", c2.pendingStop, c2.closed.Load())
	}
}

func TestConsoleAndOpenTargetHelpers(t *testing.T) {
	HideConsoleWindow()

	if err := LaunchTrayDetached("", nil); err == nil {
		t.Error("expected error for empty exePath")
	}
	cmd := buildDetachedCmd("spotify-ipfinder.exe", []string{"--tray"})
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow {
		t.Fatalf("expected HideWindow=true, got %+v", cmd.SysProcAttr)
	}
	wantFlags := uint32(createNoWindow | detachedProcess)
	if cmd.SysProcAttr.CreationFlags != wantFlags {
		t.Fatalf("CreationFlags = %#x, want %#x", cmd.SysProcAttr.CreationFlags, wantFlags)
	}

	if err := OpenTarget(""); err == nil {
		t.Error("expected error for empty target")
	}
}

func TestBuildWin32Menu(t *testing.T) {
	snap := StateSnapshot{
		State:                "ok",
		StatusText:           "Работает",
		ActiveIP:             "198.51.100.5",
		DomainCount:          12,
		HasCovers:            true,
		WatchdogEnabled:      true,
		AutoRestartSpotify:   true,
		NotificationsEnabled: true,
		HasPending:           true,
		Choices: []IPChoice{
			{IP: "198.51.100.5", Passed: 10, Total: 10, PingMs: 25, Working: true, HasCovers: true, Active: true},
		},
	}
	menu, err := buildWin32Menu(BuildMenuSpec(snap))
	if err != nil {
		t.Fatalf("buildWin32Menu failed: %v", err)
	}
	if menu == 0 {
		t.Fatal("buildWin32Menu returned zero HMENU")
	}
	procDestroyMenu.Call(menu)
}

func TestRunLifecycleAndMessages(t *testing.T) {
	if err := RunWithOptions(context.Background(), nil, RunOptions{}, nil); err == nil {
		t.Fatal("expected error for nil backend")
	}

	fb := &fakeBackend{
		snap: StateSnapshot{
			State:      "ok",
			StatusText: "Работает",
			ActiveIP:   "198.51.100.7",
			HasCovers:  true,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- RunWithOptions(ctx, fb, RunOptions{}, func(c *Controller) {
			c.Refresh()
			c.Notify("Тест\nЗаголовок", strings.Repeat("а", 300))
			if c.taskbarCreatedMsg != 0 {
				if hwnd := c.hwnd.Load(); hwnd != 0 {
					procPostMessageW.Call(hwnd, uintptr(c.taskbarCreatedMsg), 0, 0)
				}
			}
			// Post stop directly into the message queue so prior Refresh/Notify drain first.
			c.Stop()
			c.Stop() // idempotent
		})
	}()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunWithOptions failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("RunWithOptions did not exit after Stop")
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	fb := &fakeBackend{snap: StateSnapshot{State: "paused"}}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- RunWithOptions(ctx, fb, RunOptions{}, func(_ *Controller) {
			cancel()
		})
	}()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit on context cancel")
	}
}

type fakeFlyout struct {
	mu      sync.Mutex
	toggles [][2]int32
	shows   [][2]int32
	hides   int
	refresh int
	closes  atomic.Int32
	shownCh chan struct{}
}

func newFakeFlyout() *fakeFlyout {
	return &fakeFlyout{shownCh: make(chan struct{}, 8)}
}

func (f *fakeFlyout) Toggle(x, y int32) {
	f.mu.Lock()
	f.toggles = append(f.toggles, [2]int32{x, y})
	f.mu.Unlock()
}

func (f *fakeFlyout) Show(x, y int32) {
	f.mu.Lock()
	f.shows = append(f.shows, [2]int32{x, y})
	f.mu.Unlock()
	select {
	case f.shownCh <- struct{}{}:
	default:
	}
}

func (f *fakeFlyout) Hide() {
	f.mu.Lock()
	f.hides++
	f.mu.Unlock()
}

func (f *fakeFlyout) Refresh() {
	f.mu.Lock()
	f.refresh++
	f.mu.Unlock()
}

func (f *fakeFlyout) Close() {
	f.closes.Add(1)
}

func TestRenderAndCreateScanFrameIcons(t *testing.T) {
	renderScanFramePixels(nil, 0, 0)
	renderScanFramePixels(make([]uint32, 4), defaultIconSize, 0)

	const sz = defaultIconSize
	var frames [scanFrameCount][sz * sz]uint32
	for f := 0; f < scanFrameCount; f++ {
		renderScanFramePixels(frames[f][:], sz, f)
		if got := frames[f][0]; got != 0 {
			t.Errorf("frame %d corner pixel = %#x, want 0", f, got)
		}
	}
	assertFrameBrandColors(t, frames[0][:])
	for i := 0; i < scanFrameCount; i++ {
		for j := i + 1; j < scanFrameCount; j++ {
			if frames[i] == frames[j] {
				t.Fatalf("scan frame %d and %d are identical", i, j)
			}
		}
	}
	var wrapped [sz * sz]uint32
	renderScanFramePixels(wrapped[:], sz, -1)
	if wrapped != frames[scanFrameCount-1] {
		t.Fatal("negative frame -1 should wrap to frame 5")
	}
	verifyCreateAndDestroyScanIcons(t)
}

func assertFrameBrandColors(t *testing.T, pixels []uint32) {
	t.Helper()
	var hasBright, hasDark bool
	for _, p := range pixels {
		a, r, g, b := (p>>24)&0xFF, (p>>16)&0xFF, (p>>8)&0xFF, p&0xFF
		if a == 255 && g > r+40 && g > b+20 && g > 140 {
			hasBright = true
		}
		if a == 255 && r < 45 && g < 60 && b < 45 {
			hasDark = true
		}
	}
	if !hasBright || !hasDark {
		t.Fatalf("frame 0 missing brand colors: hasBright=%v hasDark=%v", hasBright, hasDark)
	}
}

func verifyCreateAndDestroyScanIcons(t *testing.T) {
	t.Helper()
	var icons [scanFrameCount]uintptr
	for i := 0; i < scanFrameCount; i++ {
		h, err := createScanFrameIconAtSize(i, 32)
		if err != nil || h == 0 {
			destroyScanIconArray(&icons)
			t.Fatalf("createScanFrameIconAtSize(%d, 32) failed: h=%#x err=%v", i, h, err)
		}
		icons[i] = h
	}
	destroyScanIconArray(&icons)
	for i, h := range icons {
		if h != 0 {
			t.Errorf("destroyScanIconArray left icons[%d] = %#x", i, h)
		}
	}
}

func TestNativeTrayIconSizeAndHelpers(t *testing.T) {
	if sz := nativeTrayIconSize(0); sz < minIconSize || sz > maxIconSize {
		t.Fatalf("nativeTrayIconSize(0) = %d, want [%d, %d]", sz, minIconSize, maxIconSize)
	}
	for _, tc := range []struct {
		in, want int
	}{
		{-5, 16}, {0, 16}, {15, 16}, {16, 16}, {24, 24}, {32, 32}, {64, 64}, {96, 64},
	} {
		if got := clampIconSize(tc.in); got != tc.want {
			t.Errorf("clampIconSize(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct {
		size, want int
	}{
		{-1, 0}, {0, 0}, {16, 32}, {17, 68}, {24, 96}, {32, 128}, {48, 288}, {64, 512},
	} {
		if got := andMaskBytesLen(tc.size); got != tc.want {
			t.Errorf("andMaskBytesLen(%d) = %d, want %d", tc.size, got, tc.want)
		}
	}
	statusCases := []struct {
		kind IconKind
		want brand.Status
	}{
		{IconGreen, brand.StatusOK},
		{IconBrightGreen, brand.StatusScan},
		{IconAmber, brand.StatusAmber},
		{IconRed, brand.StatusRed},
		{IconGray, brand.StatusGray},
		{IconKind(99), brand.StatusGray},
	}
	for _, tc := range statusCases {
		if got := statusForIconKind(tc.kind); got != tc.want {
			t.Errorf("statusForIconKind(%v) = %v, want %v", tc.kind, got, tc.want)
		}
	}
}

func TestRebuildIconsForSizeAndDPIChanged(t *testing.T) {
	if (*Controller)(nil).rebuildIconsForSize(24) {
		t.Fatal("nil controller must return false")
	}
	icons, scanIcons, err := createAllTrayIconsAtSize(16)
	if err != nil {
		t.Fatalf("createAllTrayIconsAtSize(16) failed: %v", err)
	}
	c := &Controller{icons: icons, scanIcons: scanIcons, iconSize: 16}
	defer c.cleanup()

	if !c.hasAllIcons() {
		t.Fatal("expected hasAllIcons() == true")
	}
	// Same size and invalid sizes keep existing handles intact.
	origGreen := c.icons[IconGreen]
	if c.rebuildIconsForSize(16) || c.rebuildIconsForSize(0) || c.rebuildIconsForSize(128) {
		t.Fatal("rebuildIconsForSize should return false for same or invalid sizes")
	}
	if c.icons[IconGreen] != origGreen || c.iconSize != 16 {
		t.Fatal("handles or size changed on no-op rebuild")
	}

	// Changing size swaps handles and keeps all slots populated.
	if !c.rebuildIconsForSize(24) {
		t.Fatal("expected rebuildIconsForSize(24) to return true")
	}
	if c.iconSize != 24 || !c.hasAllIcons() {
		t.Fatalf("unexpected state after rebuild: size=%d hasAll=%v", c.iconSize, c.hasAllIcons())
	}

	// Missing icon forces rebuild even when size matches.
	c.icons[IconRed] = 0
	if c.hasAllIcons() {
		t.Fatal("expected hasAllIcons() == false when IconRed is zero")
	}
	if !c.rebuildIconsForSize(24) || !c.hasAllIcons() {
		t.Fatal("expected rebuildIconsForSize(24) to restore missing icon")
	}

	// wmDpiChanged returns true so wndProc stops default handling.
	if !c.handleMessage(wmDpiChanged, 0, 0) {
		t.Fatal("expected wmDpiChanged to be handled")
	}
}

func TestDrawIconExReadback(t *testing.T) {
	const (
		bgPixel = uint32(0x00202020) // #202020 dark taskbar
		bgLum   = 32.0
	)
	for _, size := range []int{24, 16} {
		t.Run(fmt.Sprintf("%dx%d", size, size), func(t *testing.T) {
			hIcon, err := createStatusIconAtSize(IconGreen, size)
			if err != nil {
				t.Fatalf("createStatusIconAtSize failed: %v", err)
			}
			defer destroyIcon(hIcon)
			rendered := drawIconOntoBG(t, hIcon, size, bgPixel)
			src := make([]uint32, size*size)
			renderBadgePixels(src, size, IconGreen)
			checkDrawIconExPixels(t, rendered, src, size, bgPixel, bgLum)
		})
	}
}

func drawIconOntoBG(t *testing.T, hIcon uintptr, size int, bgPixel uint32) []uint32 {
	t.Helper()
	var (
		procDrawIconEx         = modUser32.NewProc("DrawIconEx")
		procCreateCompatibleDC = modGdi32.NewProc("CreateCompatibleDC")
		procSelectObject       = modGdi32.NewProc("SelectObject")
		procDeleteDC           = modGdi32.NewProc("DeleteDC")
		procGdiFlush           = modGdi32.NewProc("GdiFlush")
	)
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		t.Fatal("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)
	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		t.Fatal("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)
	bi := bitmapInfo{bmiHeader: bitmapInfoHeader{
		biSize:  uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		biWidth: int32(size), biHeight: -int32(size),
		biPlanes: 1, biBitCount: 32, biCompression: biRGB,
	}}
	var bits unsafe.Pointer
	hDib, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hDib == 0 || bits == nil {
		t.Fatal("CreateDIBSection failed")
	}
	defer procDeleteObject.Call(hDib)
	oldObj, _, _ := procSelectObject.Call(memDC, hDib)
	defer procSelectObject.Call(memDC, oldObj)
	pixels := unsafe.Slice((*uint32)(bits), size*size)
	for i := range pixels {
		pixels[i] = bgPixel
	}
	if ok, _, err := procDrawIconEx.Call(memDC, 0, 0, hIcon, uintptr(size), uintptr(size), 0, 0, 0x0003); ok == 0 {
		t.Fatalf("DrawIconEx failed: %v", err)
	}
	procGdiFlush.Call()
	out := make([]uint32, size*size)
	copy(out, pixels)
	return out
}

func checkDrawIconExPixels(t *testing.T, pixels, src []uint32, size int, bgPixel uint32, bgLum float64) {
	t.Helper()
	for _, idx := range [4]int{0, size - 1, (size - 1) * size, size*size - 1} {
		if pixels[idx]&0x00FFFFFF != bgPixel {
			t.Errorf("corner idx %d = %#06x, want %#06x", idx, pixels[idx]&0x00FFFFFF, bgPixel)
		}
	}
	var hasEmerald, hasWave bool
	minEdgeLum, minEdgeRGB, minEdgeSrc := 999.0, uint32(0), uint32(0)
	minEdgeX, minEdgeY := -1, -1
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			rgb := pixels[y*size+x] & 0x00FFFFFF
			r, g, b := (rgb>>16)&0xFF, (rgb>>8)&0xFF, rgb&0xFF
			hasEmerald = hasEmerald || (g > r+40 && g > b+20 && g > 120)
			hasWave = hasWave || (rgb != bgPixel && r < 55 && g < 60 && b < 55)
			if rgb != bgPixel && isNeighborBG(pixels, size, x, y, bgPixel) {
				if lum := 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b); lum < minEdgeLum {
					minEdgeLum, minEdgeRGB, minEdgeSrc = lum, rgb, src[y*size+x]
					minEdgeX, minEdgeY = x, y
				}
			}
		}
	}
	t.Logf("size=%d DrawIconEx edge minLum=%.2f (bgLum=%.2f) at (%d,%d) RGB=#%06X srcARGB=#%08X",
		size, minEdgeLum, bgLum, minEdgeX, minEdgeY, minEdgeRGB, minEdgeSrc)
	if !hasEmerald || !hasWave {
		t.Fatalf("missing rendered colors: hasEmerald=%v hasWave=%v", hasEmerald, hasWave)
	}
	if minEdgeLum < bgLum-1.5 {
		t.Errorf("dark halo fringe detected: minEdgeLum=%.2f (< %.2f) RGB=#%06X at (%d,%d)",
			minEdgeLum, bgLum-1.5, minEdgeRGB, minEdgeX, minEdgeY)
	}
}

func isNeighborBG(pixels []uint32, size, x, y int, bgPixel uint32) bool {
	dirs := [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}
	for _, d := range dirs {
		nx, ny := x+d[0], y+d[1]
		if nx >= 0 && nx < size && ny >= 0 && ny < size && pixels[ny*size+nx]&0x00FFFFFF == bgPixel {
			return true
		}
	}
	return false
}

func TestDarkMenusAndReducedMotionSafety(t *testing.T) {
	enableDarkMenus()
	applyDarkMenus()
	if got := procByOrdinal(0, uxOrdSetPreferredAppMode); got != 0 {
		t.Errorf("procByOrdinal(0, ...) = %#x, want 0", got)
	}
	if got := procByOrdinal(1, 0); got != 0 {
		t.Errorf("procByOrdinal(1, 0) = %#x, want 0", got)
	}
	if _, _, build, ok := windowsVersionNumbers(); ok && build > 0xFFFF {
		t.Errorf("windowsVersionNumbers returned unmasked build %#x", build)
	}
	_ = isReducedMotion()
}

func TestDarkMenuModeForBuild(t *testing.T) {
	cases := []struct {
		name     string
		major    uint32
		build    uint32
		wantMode uintptr
		wantOK   bool
	}{
		{"Win7", 6, 7601, 0, false},
		{"Win10_1803", 10, 17134, 0, false},
		{"Win10_1809", 10, 17763, preferredAppModeAllowDark, true},
		{"Win10_1903", 10, 18362, preferredAppModeForceDark, true},
		{"Win11", 10, 22000, preferredAppModeForceDark, true},
		{"FutureMajor", 11, 1000, preferredAppModeForceDark, true},
	}
	for _, tc := range cases {
		mode, ok := darkMenuModeForBuild(tc.major, tc.build)
		if mode != tc.wantMode || ok != tc.wantOK {
			t.Errorf("%s (%d.%d): got (%d, %v), want (%d, %v)",
				tc.name, tc.major, tc.build, mode, ok, tc.wantMode, tc.wantOK)
		}
	}
}

func TestNewControllerCreatesWindowAndFilter(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	fb := &fakeBackend{snap: StateSnapshot{State: "ok", StatusText: "OK"}}
	c, err := newController(fb, RunOptions{})
	if err != nil {
		t.Fatalf("newController failed: %v", err)
	}
	defer c.cleanup()
	if c.hwnd.Load() == 0 {
		t.Fatal("expected non-zero hwnd")
	}
	if c.showFlyoutMsg == 0 {
		t.Fatal("expected non-zero showFlyoutMsg")
	}
}

func TestSignalAndRunWithOptionsFlyout(t *testing.T) {
	if SignalExistingFlyout() {
		t.Log("existing tray window found; skipping negative SignalExistingFlyout check")
	}
	if signalFlyoutForClass("SpotifyIPFinderNoSuchWindowClass_XYZ") {
		t.Fatal("signalFlyoutForClass returned true for non-existent class")
	}

	fb := &fakeBackend{snap: StateSnapshot{State: "ok", StatusText: "OK"}}
	ff := newFakeFlyout()
	var factoryHwnd uintptr

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- RunWithOptions(ctx, fb, RunOptions{
			OpenOnStart: true,
			FlyoutFactory: func(ownerHwnd uintptr) Flyout {
				factoryHwnd = ownerHwnd
				return ff
			},
		}, func(c *Controller) {
			select {
			case <-ff.shownCh:
			case <-time.After(2 * time.Second):
			}
			SignalExistingFlyout()
			select {
			case <-ff.shownCh:
			case <-time.After(2 * time.Second):
			}
			c.Refresh()
			c.Stop()
		})
	}()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunWithOptions failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("RunWithOptions did not exit")
	}

	if factoryHwnd == 0 {
		t.Error("expected non-zero ownerHwnd passed to FlyoutFactory")
	}
	ff.mu.Lock()
	shows, refresh := len(ff.shows), ff.refresh
	ff.mu.Unlock()
	if shows < 1 {
		t.Errorf("expected at least 1 Show call (OpenOnStart / SignalExistingFlyout), got %d", shows)
	}
	if refresh < 1 {
		t.Errorf("expected at least 1 Refresh call, got %d", refresh)
	}
	if got := ff.closes.Load(); got != 1 {
		t.Errorf("expected Close called exactly once, got %d", got)
	}
}

func TestHandleMessageFlyoutClicksAndScanTimer(t *testing.T) {
	fb := &fakeBackend{snap: StateSnapshot{State: "scanning"}}
	ff := newFakeFlyout()
	c := &Controller{
		backend:           fb,
		flyout:            ff,
		taskbarCreatedMsg: 0xC123,
		showFlyoutMsg:     0xC124,
		icons:             map[IconKind]uintptr{IconBrightGreen: 11, IconGreen: 22},
		scanIcons:         [scanFrameCount]uintptr{100, 101, 102, 103, 104, 105},
	}

	// Left-click toggles flyout.
	if !c.handleMessage(wmTrayCallback, 0, wmLButtonUp) {
		t.Fatal("expected wmLButtonUp handled")
	}
	// Right-click hides flyout before popup menu (guard menuOpen so it never blocks).
	c.menuOpen = true
	if !c.handleMessage(wmTrayCallback, 0, wmRButtonUp) {
		t.Fatal("expected wmRButtonUp handled")
	}
	c.menuOpen = false

	// Show flyout registered message.
	if !c.handleMessage(c.showFlyoutMsg, 0, 0) {
		t.Fatal("expected showFlyoutMsg handled")
	}
	// Refresh forwards to flyout.
	if !c.handleMessage(wmAppRefresh, 0, 0) {
		t.Fatal("expected wmAppRefresh handled")
	}

	ff.mu.Lock()
	if len(ff.toggles) != 1 || ff.hides != 1 || len(ff.shows) != 1 || ff.refresh != 1 {
		t.Fatalf("unexpected flyout calls: toggles=%d hides=%d shows=%d refresh=%d",
			len(ff.toggles), ff.hides, len(ff.shows), ff.refresh)
	}
	ff.mu.Unlock()

	// Scan timer advances frame when scanning, stops immediately when not scanning.
	c.scanTimerActive = true
	if got := c.currentIconHandle("scanning"); got != 100 {
		t.Fatalf("frame 0 handle = %d, want 100", got)
	}
	if !c.handleMessage(wmTimer, scanTimerID, 0) {
		t.Fatal("expected scan wmTimer handled")
	}
	if c.scanFrame != 1 || c.currentIconHandle("scanning") != 101 {
		t.Fatalf("expected scanFrame=1 handle=101, got frame=%d", c.scanFrame)
	}
	if c.handleMessage(wmTimer, 999, 0) {
		t.Fatal("unexpected timer ID should not be handled")
	}

	// Reduced motion falls back to static IconBrightGreen and stops timer.
	c.reducedMotion = true
	if got := c.currentIconHandle("scanning"); got != 11 {
		t.Fatalf("reduced motion handle = %d, want 11", got)
	}
	c.handleScanTimer()
	if c.scanTimerActive || c.scanFrame != 0 {
		t.Fatalf("expected timer stopped on reduced motion, active=%v frame=%d", c.scanTimerActive, c.scanFrame)
	}

	// State leaving "scanning" also stops timer cleanly.
	c.reducedMotion = false
	c.scanTimerActive = true
	c.scanFrame = 4
	fb.snap.State = "ok"
	c.handleScanTimer()
	if c.scanTimerActive || c.scanFrame != 0 {
		t.Fatalf("expected timer stopped on state=ok, active=%v frame=%d", c.scanTimerActive, c.scanFrame)
	}

	// wmSettingChange returns false so DefWindowProcW also processes it.
	if c.handleMessage(wmSettingChange, 0, 0) {
		t.Fatal("expected wmSettingChange to return false")
	}
	// Unknown message returns false.
	if c.handleMessage(0x1234, 0, 0) {
		t.Fatal("expected unknown message to return false")
	}

	// Anchor helpers succeed with valid fallback coordinates.
	if x, y, ok := c.trayRectAnchor(); ok || x != 0 || y != 0 {
		t.Fatalf("expected no tray rect without icon, got (%d,%d,%v)", x, y, ok)
	}
	_, _ = workAreaBottomRight()
	_, _ = c.trayAnchorOrWorkArea()
	_, _ = c.trayAnchorOrCursor()

	// Closing flyout is idempotent.
	c.closeFlyout()
	c.closeFlyout()
	if ff.closes.Load() != 1 {
		t.Fatalf("expected Close called once, got %d", ff.closes.Load())
	}
}

func TestPowerResumeHookAndPanicRecovery(t *testing.T) {
	called := make(chan struct{}, 2)
	c := &Controller{
		onPowerResume: func() {
			called <- struct{}{}
		},
	}
	// Non-resume event must not trigger.
	if c.handleMessage(wmPowerBroadcast, 0x0004, 0) {
		t.Fatal("wmPowerBroadcast should return false so DefWindowProcW continues")
	}
	select {
	case <-called:
		t.Fatal("unexpected OnPowerResume for non-resume wParam")
	default:
	}

	for _, event := range []uintptr{pbtApmResumeAutomatic, pbtApmResumeSuspend} {
		c.handleMessage(wmPowerBroadcast, event, 0)
		select {
		case <-called:
		case <-time.After(2 * time.Second):
			t.Fatalf("OnPowerResume did not fire for wParam %#x", event)
		}
	}

	// Panicking callback must be recovered without crashing.
	done := make(chan struct{})
	c2 := &Controller{
		onPowerResume: func() {
			defer close(done)
			panic("boom")
		},
	}
	c2.handleMessage(wmPowerBroadcast, pbtApmResumeAutomatic, 0)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("panicking OnPowerResume did not run")
	}
}

func TestOpenTargetDeElevated(t *testing.T) {
	newOps := func() (*openDeElevateOps, *[]string) {
		var calls []string
		ops := &openDeElevateOps{
			getShellWindow: func() uintptr { return 100 },
			getWindowPID:   func(uintptr) uint32 { return 4242 },
			openProcess:    func(uint32) (windows.Handle, error) { return 10, nil },
			openToken:      func(windows.Handle) (windows.Token, error) { return 20, nil },
			isElevated:     func(windows.Token) bool { return false },
			dupToken:       func(windows.Token) (windows.Token, error) { return 30, nil },
			windowsDir:     func() (string, error) { return `C:\Windows`, nil },
			createProcess: func(tok windows.Token, exe, target, cwd string) error {
				calls = append(calls, fmt.Sprintf("tok=%d exe=%s target=%s cwd=%s", tok, exe, target, cwd))
				return nil
			},
			closeHandle: func(h windows.Handle) {
				calls = append(calls, fmt.Sprintf("close=%d", h))
			},
		}
		return ops, &calls
	}

	ops, calls := newOps()
	if err := openTargetDeElevated(*ops, "https://github.com/Faboris1/Spotify-ipfinder/releases"); err != nil {
		t.Fatalf("openTargetDeElevated failed: %v", err)
	}
	if len(*calls) != 4 || !strings.Contains((*calls)[0], `exe=C:\Windows\explorer.exe`) || !strings.Contains((*calls)[0], `cwd=C:\Windows`) {
		t.Fatalf("unexpected calls: %v", *calls)
	}

	// Must refuse quotes.
	if err := openTargetDeElevated(*ops, `C:\bad"path.log`); err == nil {
		t.Fatal("expected error for target containing quotes")
	}

	// Must fail closed when Explorer token is elevated.
	elevOps, elevCalls := newOps()
	elevOps.isElevated = func(windows.Token) bool { return true }
	if err := openTargetDeElevated(*elevOps, "https://github.com/Faboris1/Spotify-ipfinder/releases"); err == nil {
		t.Fatal("expected error when Explorer token is elevated")
	}
	for _, c := range *elevCalls {
		if strings.HasPrefix(c, "tok=") {
			t.Fatalf("must not launch process when Explorer token is elevated: %v", *elevCalls)
		}
	}

	// Must refuse non-explorer shell window process before opening token or launching.
	badProc, badCalls := newOps()
	badProc.verifyShellProc = func(uint32) error { return errors.New("not explorer.exe") }
	if err := openTargetDeElevated(*badProc, "https://github.com/Faboris1/Spotify-ipfinder/releases"); err == nil {
		t.Fatal("expected error when shell process is not explorer.exe")
	}
	if len(*badCalls) != 0 {
		t.Fatalf("must not open/launch when shell process check fails: %v", *badCalls)
	}

	// Verify basename matcher and current-process rejection via verifyExplorerProcess.
	if !isExplorerImage(`C:\Windows\explorer.exe`) || !isExplorerImage(`C:\Windows\EXPLORER.EXE`) {
		t.Error("expected explorer.exe image paths to match")
	}
	for _, img := range []string{"", `C:\Windows\System32\cmd.exe`, `C:\Temp\fake-explorer.exe`} {
		if isExplorerImage(img) {
			t.Errorf("expected %q to be rejected by isExplorerImage", img)
		}
	}
	if err := verifyExplorerProcess(uint32(os.Getpid())); err == nil {
		t.Error("expected verifyExplorerProcess to reject test binary PID")
	}
	if err := verifyExplorerProcess(0); err == nil {
		t.Error("expected verifyExplorerProcess to reject PID 0")
	}

	// Missing shell window fails closed.
	noShell, _ := newOps()
	noShell.getShellWindow = func() uintptr { return 0 }
	if err := openTargetDeElevated(*noShell, "https://github.com/Faboris1/Spotify-ipfinder/releases"); err == nil {
		t.Fatal("expected error for missing shell window")
	}

	// CreateProcess failure propagates.
	failProc, _ := newOps()
	failProc.createProcess = func(windows.Token, string, string, string) error { return errors.New("denied") }
	if err := openTargetDeElevated(*failProc, "https://github.com/Faboris1/Spotify-ipfinder/releases"); err == nil {
		t.Fatal("expected error when createProcess fails")
	}

	// OpenProcess, OpenToken, DupToken, and WindowsDir error paths fail closed.
	for _, tc := range []struct {
		name string
		edit func(*openDeElevateOps)
	}{
		{"zeroPID", func(o *openDeElevateOps) { o.getWindowPID = func(uintptr) uint32 { return 0 } }},
		{"openProcess", func(o *openDeElevateOps) {
			o.openProcess = func(uint32) (windows.Handle, error) { return 0, errors.New("op") }
		}},
		{"openToken", func(o *openDeElevateOps) {
			o.openToken = func(windows.Handle) (windows.Token, error) { return 0, errors.New("ot") }
		}},
		{"dupToken", func(o *openDeElevateOps) {
			o.dupToken = func(windows.Token) (windows.Token, error) { return 0, errors.New("dt") }
		}},
		{"windowsDir", func(o *openDeElevateOps) {
			o.windowsDir = func() (string, error) { return "", errors.New("wd") }
		}},
	} {
		o, _ := newOps()
		tc.edit(o)
		if err := openTargetDeElevated(*o, "https://github.com/Faboris1/Spotify-ipfinder/releases"); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}

	// Exercise non-mutating default ops safely.
	_ = isProcessElevated()
	_ = defaultOpenDeElevateOps.getShellWindow()
	defaultOpenDeElevateOps.closeHandle(0)
	defaultOpenDeElevateOps.closeHandle(windows.InvalidHandle)
	if dir, err := defaultOpenDeElevateOps.windowsDir(); err != nil || dir == "" {
		t.Errorf("defaultOpenDeElevateOps.windowsDir() = (%q, %v)", dir, err)
	}
	if err := LaunchTrayDetached(filepath.Join(t.TempDir(), "nonexistent-tray-bin.exe"), nil); err == nil {
		t.Error("expected error launching nonexistent executable")
	}
}

func TestSettingChangeAndSyncScanTimer(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	fb := &fakeBackend{snap: StateSnapshot{State: "scanning", StatusText: "Scanning"}}
	c, err := newController(fb, RunOptions{})
	if err != nil {
		t.Fatalf("newController failed: %v", err)
	}
	defer c.cleanup()

	c.reducedMotion = false
	c.syncScanTimer("scanning")
	if !c.scanTimerActive {
		t.Fatal("expected scan timer active when state=scanning")
	}
	// Idempotent start.
	c.syncScanTimer("scanning")
	// Stop via state transition.
	c.syncScanTimer("ok")
	if c.scanTimerActive {
		t.Fatal("expected scan timer stopped when state=ok")
	}

	c.handleSettingChange()
	// Also test MessageBoxConfirm single-flight guard while already confirming.
	confirming.Store(true)
	defer confirming.Store(false)
	if MessageBoxConfirm("t", "m") {
		t.Fatal("expected MessageBoxConfirm to return false when already confirming")
	}

	// Exercise local target validation for directory, .log, and .txt files.
	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "app.log")
	txtFile := filepath.Join(tmp, "notes.txt")
	exeFile := filepath.Join(tmp, "bad.exe")
	for _, f := range []string{logFile, txtFile, exeFile} {
		if err := os.WriteFile(f, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := validateLocalTarget(tmp); err != nil {
		t.Errorf("validateLocalTarget(dir) failed: %v", err)
	}
	if _, err := validateLocalTarget(logFile); err != nil {
		t.Errorf("validateLocalTarget(.log) failed: %v", err)
	}
	if _, err := validateLocalTarget(txtFile); err != nil {
		t.Errorf("validateLocalTarget(.txt) failed: %v", err)
	}
	if _, err := validateLocalTarget(exeFile); err == nil {
		t.Error("expected validateLocalTarget(.exe) to fail")
	}
	if _, err := validateLocalTarget(filepath.Join(tmp, "missing.log")); err == nil {
		t.Error("expected validateLocalTarget(missing) to fail")
	}
}

func TestOpenTargetRoutingAndDialogs(t *testing.T) {
	const relURL = "https://github.com/Faboris1/Spotify-ipfinder/releases"
	var got string
	if err := openTargetWith(relURL, false, func(s string) error { got = "shell:" + s; return nil }, func(s string) error { got = "de:" + s; return nil }); err != nil || got != "shell:"+relURL {
		t.Fatalf("non-elevated route = (%q, %v)", got, err)
	}
	if err := openTargetWith(relURL, true, func(s string) error { got = "shell:" + s; return nil }, func(s string) error { got = "de:" + s; return nil }); err != nil || got != "de:"+relURL {
		t.Fatalf("elevated route = (%q, %v)", got, err)
	}
	if err := openTargetWith("", true, nil, nil); err == nil {
		t.Fatal("expected error for empty target")
	}

	origShell := shellExecuteFn
	t.Cleanup(func() { shellExecuteFn = origShell })
	shellExecuteFn = func(_, _ *uint16) (uintptr, error) { return 42, nil }
	if err := openTargetShellExecute(relURL); err != nil {
		t.Fatalf("openTargetShellExecute success path failed: %v", err)
	}
	shellExecuteFn = func(_, _ *uint16) (uintptr, error) { return 5, errors.New("denied") }
	if err := openTargetShellExecute(relURL); err == nil {
		t.Fatal("expected error when ShellExecuteW returns <= 32")
	}
	if err := openTargetShellExecute("bad\x00target"); err == nil {
		t.Fatal("expected error for NUL byte target")
	}

	origCreate := createProcessWithTokenFn
	t.Cleanup(func() { createProcessWithTokenFn = origCreate })
	var gotCmd string
	createProcessWithTokenFn = func(_ uintptr, _, cmd, _ *uint16, _ *syscall.StartupInfo, pi *syscall.ProcessInformation) (uintptr, error) {
		gotCmd = windows.UTF16PtrToString(cmd)
		pi.Process = syscall.InvalidHandle
		pi.Thread = syscall.InvalidHandle
		return 1, nil
	}
	if err := createExplorerProcessWithToken(1, `C:\Windows\explorer.exe`, relURL, `C:\Windows`); err != nil {
		t.Fatalf("createExplorerProcessWithToken success path failed: %v", err)
	}
	// Drive-root without spaces stays unquoted; spaced path with trailing backslash doubles it.
	if err := createExplorerProcessWithToken(1, `C:\Windows\explorer.exe`, `C:\`, `C:\Windows`); err != nil {
		t.Fatalf("createExplorerProcessWithToken drive-root failed: %v", err)
	}
	if gotCmd != `C:\Windows\explorer.exe C:\` {
		t.Fatalf("drive-root command line = %q, want %q", gotCmd, `C:\Windows\explorer.exe C:\`)
	}
	if err := createExplorerProcessWithToken(1, `C:\Windows\explorer.exe`, `C:\My Folder\`, `C:\Windows`); err != nil {
		t.Fatalf("createExplorerProcessWithToken spaced trailing backslash failed: %v", err)
	}
	if gotCmd != `C:\Windows\explorer.exe "C:\My Folder\\"` {
		t.Fatalf("spaced trailing backslash command line = %q, want %q", gotCmd, `C:\Windows\explorer.exe "C:\My Folder\\"`)
	}
	if err := createExplorerProcessWithToken(1, `C:\Windows\explorer.exe`, relURL, "bad\x00cwd"); err == nil {
		t.Fatal("expected error for NUL cwd")
	}
	if err := createExplorerProcessWithToken(1, `C:\Windows\explorer.exe`, "bad\x00target", `C:\Windows`); err == nil {
		t.Fatal("expected error for NUL target")
	}
	createProcessWithTokenFn = func(_ uintptr, _, _, _ *uint16, _ *syscall.StartupInfo, _ *syscall.ProcessInformation) (uintptr, error) {
		return 0, errors.New("boom")
	}
	if err := createExplorerProcessWithToken(1, `C:\Windows\explorer.exe`, relURL, `C:\Windows`); err == nil {
		t.Fatal("expected error when CreateProcessWithTokenW fails")
	}
	if err := createExplorerProcessWithToken(1, "bad\x00exe", relURL, `C:\Windows`); err == nil {
		t.Fatal("expected error for NUL exe")
	}

	origMB := messageBoxW
	t.Cleanup(func() { messageBoxW = origMB })
	var lastFlags uintptr
	messageBoxW = func(_, _ *uint16, flags uintptr) uintptr {
		lastFlags = flags
		return idYes
	}
	if !MessageBoxConfirm("t", "m") || lastFlags != mbYesNo|mbIconQuestion|mbTopMost {
		t.Fatalf("MessageBoxConfirm idYes failed, flags=%#x", lastFlags)
	}
	messageBoxW = func(_, _ *uint16, _ uintptr) uintptr { return 7 }
	if MessageBoxConfirm("t", "m") {
		t.Fatal("MessageBoxConfirm should return false on IDNO")
	}
	if MessageBoxConfirm("bad\x00t", "m") {
		t.Fatal("MessageBoxConfirm should return false on NUL title")
	}
	MessageBoxError("t", "m")
	if lastFlags != mbYesNo|mbIconQuestion|mbTopMost {
		// Expected update from MessageBoxError (idNo stub didn't assign lastFlags).
	}
	var errShown bool
	messageBoxW = func(_, _ *uint16, flags uintptr) uintptr {
		errShown = flags == mbOK|mbIconError|mbTopMost
		return 1
	}
	MessageBoxError("t", "m")
	if !errShown {
		t.Fatal("MessageBoxError did not pass expected flags")
	}
	MessageBoxError("bad\x00t", "m")

	// Empty and NUL-only strings in copyUTF16.
	b := [4]uint16{1, 2, 3, 4}
	copyUTF16(b[:], "")
	if b[0] != 0 {
		t.Fatalf("copyUTF16 empty got %#x", b[0])
	}

	// hasAllIcons returns false on missing status or scan icon handles.
	ic := &Controller{icons: map[IconKind]uintptr{IconGreen: 1}}
	if ic.hasAllIcons() {
		t.Fatal("expected hasAllIcons false when missing kinds")
	}
	ic.icons = map[IconKind]uintptr{
		IconGreen: 1, IconBrightGreen: 2, IconAmber: 3, IconRed: 4, IconGray: 5,
	}
	if ic.hasAllIcons() {
		t.Fatal("expected hasAllIcons false when scan icons are zero")
	}

	// dropQueuedNotify on missing seq leaves queue intact.
	ic.notifyQueue = []notifyPayload{{seq: 10, title: "x"}}
	ic.dropQueuedNotify(999)
	if len(ic.notifyQueue) != 1 {
		t.Fatalf("dropQueuedNotify(999) mutated queue: %+v", ic.notifyQueue)
	}

	// appendMenuEntry disabled submenu and NUL-byte safe handling.
	subMenu, err := buildWin32Menu([]MenuItemSpec{
		{Label: "sub\x00x", Enabled: false, Submenu: []MenuItemSpec{{ID: 1, Label: "child", Enabled: false}}},
	})
	if err != nil {
		t.Fatalf("buildWin32Menu disabled submenu failed: %v", err)
	}
	procDestroyMenu.Call(subMenu)
	if m, err := buildWin32Menu([]MenuItemSpec{{ID: 1, Label: "ok", Enabled: true}}); err != nil {
		t.Fatalf("buildWin32Menu simple item failed: %v", err)
	} else {
		procDestroyMenu.Call(m)
	}
	// Disabled item in populateWin32Menu.
	if m, err := buildWin32Menu([]MenuItemSpec{{Label: "hdr", Enabled: false}}); err != nil {
		t.Fatalf("buildWin32Menu disabled item failed: %v", err)
	} else {
		procDestroyMenu.Call(m)
	}
}
