//go:build windows

package tray

import (
	"context"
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
}

func TestCreateAndDestroyStatusIcons(t *testing.T) {
	kinds := []IconKind{IconGreen, IconBrightGreen, IconAmber, IconRed, IconGray}
	for _, k := range kinds {
		h, err := createStatusIcon(k)
		if err != nil {
			t.Fatalf("createStatusIcon(%v) failed: %v", k, err)
		}
		if h == 0 {
			t.Fatalf("createStatusIcon(%v) returned zero handle", k)
		}
		destroyIcon(h)
	}
	// Destroy zero handle is a safe no-op.
	destroyIcon(0)

	if got := badgePixelColor(20, iconGreenHex); got != 0 {
		t.Errorf("outside badge pixel should be transparent, got %#x", got)
	}
	if got := badgePixelColor(0, iconGreenHex); got != (0xFF000000 | iconGreenHex) {
		t.Errorf("center disc pixel = %#x, want %#x", got, 0xFF000000|iconGreenHex)
	}

	// Guard against invalid size / short buffer.
	renderBadgePixels(nil, 0, iconGreenHex)
	renderBadgePixels(make([]uint32, 4), iconSize, iconGreenHex)

	var pixels [iconSize * iconSize]uint32
	renderBadgePixels(pixels[:], iconSize, iconGreenHex)
	if pixels[0] != 0 {
		t.Errorf("corner pixel = %#x, want 0", pixels[0])
	}
	var hasDisc, hasDark bool
	center := (float64(iconSize) - 1.0) / 2.0
	for y := 0; y < iconSize; y++ {
		for x := 0; x < iconSize; x++ {
			p := pixels[y*iconSize+x]
			if p == (0xFF000000 | iconGreenHex) {
				hasDisc = true
			}
			if p == (0xFF000000 | iconBadgeBG) {
				hasDark = true
				dx := float64(x) - center
				dy := float64(y) - center
				if d := dx*dx + dy*dy; d > 14.0*14.0 {
					t.Errorf("dark cutout pixel (%d,%d) exceeds r=14.0 inner margin (d2=%.2f)", x, y, d)
				}
			}
		}
	}
	if !hasDisc || !hasDark {
		t.Fatalf("signal wave badge missing colors: hasDisc=%v hasDark=%v", hasDisc, hasDark)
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

	c2 := &Controller{hwnd: 1}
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
	if err := Run(context.Background(), nil, nil); err == nil {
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
		errCh <- Run(ctx, fb, func(c *Controller) {
			c.Refresh()
			c.Notify("Тест\nЗаголовок", strings.Repeat("а", 300))
			if c.taskbarCreatedMsg != 0 {
				procPostMessageW.Call(c.hwnd, uintptr(c.taskbarCreatedMsg), 0, 0)
			}
			time.Sleep(30 * time.Millisecond)
			c.Stop()
			c.Stop() // idempotent
		})
	}()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("Run did not exit after Stop")
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	fb := &fakeBackend{snap: StateSnapshot{State: "paused"}}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, fb, func(_ *Controller) {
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
	// Guard against invalid size / short buffer.
	renderScanFramePixels(nil, 0, 0)
	renderScanFramePixels(make([]uint32, 4), iconSize, 0)

	var frames [scanFrameCount][iconSize * iconSize]uint32
	for f := 0; f < scanFrameCount; f++ {
		renderScanFramePixels(frames[f][:], iconSize, f)
		if got := frames[f][0]; got != 0 {
			t.Errorf("frame %d corner pixel = %#x, want 0", f, got)
		}
		// Origin dot at (9.5, 22.5) stays solid dark #121212 on every frame.
		origin := frames[f][22*iconSize+9]
		if origin != (0xFF000000 | iconBadgeBG) {
			t.Errorf("frame %d origin dot pixel = %#x, want %#x", f, origin, 0xFF000000|iconBadgeBG)
		}
		// Bottom-right disc area outside arcs stays solid bright green #1ED760.
		disc := frames[f][25*iconSize+22]
		if disc != (0xFF000000 | iconBrightHex) {
			t.Errorf("frame %d disc pixel = %#x, want %#x", f, disc, 0xFF000000|iconBrightHex)
		}
	}
	// Verify every scan frame differs (cascading wave animation) and contains disc + dark pixels.
	var hasBright, hasDark bool
	for i := 0; i < iconSize*iconSize; i++ {
		if frames[0][i] == (0xFF000000 | iconBrightHex) {
			hasBright = true
		}
		if frames[0][i] == (0xFF000000 | iconBadgeBG) {
			hasDark = true
		}
	}
	if !hasBright || !hasDark {
		t.Fatalf("frame 0 missing signal wave colors: hasBright=%v hasDark=%v", hasBright, hasDark)
	}
	for i := 0; i < scanFrameCount; i++ {
		for j := i + 1; j < scanFrameCount; j++ {
			if frames[i] == frames[j] {
				t.Fatalf("scan frame %d and %d are identical", i, j)
			}
		}
	}

	var wrapped [iconSize * iconSize]uint32
	renderScanFramePixels(wrapped[:], iconSize, -1)
	if wrapped != frames[scanFrameCount-1] {
		t.Fatal("negative frame -1 should wrap to frame 5")
	}

	var icons [scanFrameCount]uintptr
	for i := 0; i < scanFrameCount; i++ {
		h, err := createScanFrameIcon(i)
		if err != nil || h == 0 {
			destroyScanIconArray(&icons)
			t.Fatalf("createScanFrameIcon(%d) failed: h=%#x err=%v", i, h, err)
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
	defer func() {
		hwnd := c.hwnd
		c.cleanup()
		procDestroyWindow.Call(hwnd)
	}()
	if c.hwnd == 0 {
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
			time.Sleep(30 * time.Millisecond)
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
