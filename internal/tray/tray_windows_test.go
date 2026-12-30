//go:build windows

package tray

import (
	"context"
	"fmt"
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
	rel1, ok := AcquireSingleInstance(name, 0)
	if !ok {
		t.Fatal("first AcquireSingleInstance should succeed")
	}
	defer rel1()

	if _, ok2 := AcquireSingleInstance(name, 0); ok2 {
		t.Fatal("second AcquireSingleInstance should report collision")
	}
	if _, ok3 := AcquireSingleInstance(name, 80*time.Millisecond); ok3 {
		t.Fatal("retry AcquireSingleInstance should still report collision while held")
	}

	rel1()
	rel1() // idempotent

	rel4, ok4 := AcquireSingleInstance(name, 0)
	if !ok4 {
		t.Fatal("AcquireSingleInstance after release should succeed")
	}
	rel4()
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
