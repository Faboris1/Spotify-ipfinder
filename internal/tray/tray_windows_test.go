//go:build windows

package tray

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	if got := badgePixelColor(0, iconGreenHex); got == 0 {
		t.Error("center dot pixel should be opaque")
	}
	if got := badgePixelColor(6.5, iconGreenHex); got == 0 {
		t.Error("dark inner gap pixel should be opaque")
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
	if !c2.handleMessage(wmAppStop, 0) {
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
