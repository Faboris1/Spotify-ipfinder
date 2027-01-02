//go:build windows

package tray

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type blockingConfirmBackend struct {
	fakeBackend
	inConfirm  chan struct{}
	release    chan struct{}
	removeRuns atomic.Int32
	panicScan  bool
}

func (b *blockingConfirmBackend) Confirm(_, _ string) bool {
	if b.inConfirm != nil {
		close(b.inConfirm)
	}
	if b.release != nil {
		<-b.release
	}
	return true
}

func (b *blockingConfirmBackend) RemoveHosts() {
	b.removeRuns.Add(1)
}

func (b *blockingConfirmBackend) ScanNow() {
	if b.panicScan {
		panic("boom scan")
	}
}

func TestDispatchMenuCommandH2DeadlockAndPanicRecovery(t *testing.T) {
	b := &blockingConfirmBackend{
		inConfirm: make(chan struct{}),
		release:   make(chan struct{}),
		panicScan: true,
	}
	c := &Controller{backend: b}

	// Confirm command runs detached so c.wg.Wait() never blocks on modal Confirm.
	c.dispatchMenuCommand(CmdRemoveHosts, StateSnapshot{})
	select {
	case <-b.inConfirm:
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm was not entered")
	}
	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		close(b.release)
		t.Fatal("c.wg.Wait() deadlocked waiting on modal Confirm")
	}

	// After Stop (closed==true), releasing Confirm must NOT invoke RemoveHosts.
	c.closed.Store(true)
	close(b.release)
	time.Sleep(20 * time.Millisecond)
	if got := b.removeRuns.Load(); got != 0 {
		t.Fatalf("RemoveHosts ran %d times after closed==true, want 0", got)
	}

	// Panicking regular command recovers cleanly and releases c.wg.
	c.dispatchMenuCommand(CmdScanNow, StateSnapshot{})
	c.wg.Wait()

	// Nil backend is a safe no-op.
	cNil := &Controller{}
	cNil.dispatchMenuCommand(CmdScanNow, StateSnapshot{})
}

func TestEscapeMenuMnemonicM4(t *testing.T) {
	got := escapeMenuMnemonic("Status: A & B\x00!")
	want := "Status: A && B!"
	if got != want {
		t.Fatalf("escapeMenuMnemonic = %q, want %q", got, want)
	}
}

func TestValidateOpenTargetHardeningM7(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "app.log")
	if err := os.WriteFile(logFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	allowed := []string{
		"https://github.com/Faboris1/Spotify-ipfinder/releases",
		"https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0",
		"  https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.4.0  ",
		logFile,
	}
	for _, target := range allowed {
		got, err := validateOpenTarget(target)
		if err != nil {
			t.Errorf("expected allowed %q, got err=%v", target, err)
		}
		if strings.HasPrefix(target, " ") && got != strings.TrimSpace(target) {
			t.Errorf("expected trimmed URL %q, got %q", strings.TrimSpace(target), got)
		}
	}

	rejected := []string{
		"https://github.com/Faboris1/Spotify-ipfinder/issues/1",
		"https://github.com/Faboris1/Spotify-ipfinder/releases?foo=bar",
		"https://github.com/Faboris1/Spotify-ipfinder/releases#frag",
		"https://github.com/Faboris1/Spotify-ipfinder/releases-evil/tag/v1",
		filepath.Join(dir, "evil.exe:stream.log"),
		filepath.Join(dir, "app.log:hidden"),
		`:stream.log`,
	}
	for _, target := range rejected {
		if got, err := validateOpenTarget(target); err == nil {
			t.Errorf("expected rejected %q, got %q", target, got)
		}
	}
	if !hasNTFSADS(`C:\dir\evil.exe:stream.log`) || !hasNTFSADS(`:ads`) {
		t.Fatal("hasNTFSADS failed to detect ADS paths")
	}
	if hasNTFSADS(`C:\dir\app.log`) || hasNTFSADS(`relative\app.log`) {
		t.Fatal("hasNTFSADS falsely flagged normal paths")
	}
}

func TestAcquireSingleInstanceContextM5(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	_, ok, err := acquireSingleInstanceWithCtx(ctx, "Local\\TestCancel", 5*time.Second, func(*uint16) (uintptr, error) {
		attempts++
		cancel()
		return 0, windows.ERROR_ACCESS_DENIED
	})
	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected (false, context.Canceled), got ok=%v err=%v", ok, err)
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt before cancel, got %d", attempts)
	}
	// Public wrapper compiles and passes nil ctx safely.
	if _, ok2, err2 := acquireSingleInstanceWithCtx(nil, "bad\x00name", 0, createMutexFn); ok2 || err2 == nil {
		t.Fatalf("expected invalid mutex error, got ok=%v err=%v", ok2, err2)
	}
}

func TestBootRetryAndEndSessionM1(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var calls int
	explorerReady := false
	stubShellNotifyIcon(t, func(action uintptr, _ *notifyIconDataW) bool {
		calls++
		return explorerReady && action == nimAdd
	})
	fb := &fakeBackend{snap: StateSnapshot{State: "ok", StatusText: "OK"}}
	c, err := newController(fb, RunOptions{})
	if err != nil {
		t.Fatalf("newController failed: %v", err)
	}
	defer c.cleanup()

	c.installIcon()
	if c.hasIcon || !c.retryTimerActive || c.iconRetryAttempts != 1 {
		t.Fatalf("expected retry timer armed after boot NIM_ADD failure: hasIcon=%v retry=%v attempts=%d",
			c.hasIcon, c.retryTimerActive, c.iconRetryAttempts)
	}
	// Simulate retry timer firing after Explorer becomes ready.
	explorerReady = true
	if !c.handleMessage(wmTimer, retryTimerID, 0) {
		t.Fatal("expected retryTimerID to be handled")
	}
	if !c.hasIcon || c.retryTimerActive || c.iconRetryAttempts != 0 {
		t.Fatalf("expected icon installed and retry cleared: hasIcon=%v retry=%v attempts=%d",
			c.hasIcon, c.retryTimerActive, c.iconRetryAttempts)
	}

	// Verify bounded retry stops at maxIconRetryAttempts.
	c.hasIcon = false
	c.iconRetryAttempts = maxIconRetryAttempts
	c.scheduleIconRetry()
	if c.retryTimerActive {
		t.Fatal("retry timer must not arm past maxIconRetryAttempts")
	}

	// WM_ENDSESSION with wParam==0 is ignored; wParam!=0 triggers graceful stop.
	if c.handleMessage(wmEndSession, 0, 0) || c.closed.Load() {
		t.Fatal("wmEndSession with wParam=0 should not stop controller")
	}
	if !c.handleMessage(wmEndSession, 1, 0) || !c.closed.Load() {
		t.Fatal("wmEndSession with wParam=1 should stop controller")
	}
}

func TestDPIChangedUsesWParamAndSkipsNoOpUpdateM2(t *testing.T) {
	var ipcCalls int
	stubShellNotifyIcon(t, func(uintptr, *notifyIconDataW) bool {
		ipcCalls++
		return true
	})
	icons, err := createStatusIconsAtSize(16)
	if err != nil {
		t.Fatalf("createStatusIconsAtSize(16): %v", err)
	}
	c := &Controller{
		backend:  &fakeBackend{snap: StateSnapshot{State: "ok", StatusText: "OK"}},
		icons:    icons,
		iconSize: nativeTrayIconSizeForDPI(96),
		hasIcon:  true,
	}
	c.hwnd.Store(0x1234)
	defer c.cleanup()

	// Warm dirty-check cache.
	c.updateIcon()
	ipcCalls = 0

	// Same DPI -> icon size unchanged -> zero Shell_NotifyIconW calls.
	c.handleMessage(wmDpiChanged, 96, 0)
	if ipcCalls != 0 {
		t.Fatalf("expected 0 Shell_NotifyIconW calls when DPI size unchanged, got %d", ipcCalls)
	}
}

func TestUpdateIconDirtyCheckAndScanTimerSkipsTooltipP1P2(t *testing.T) {
	var calls []notifyIconCall
	stubShellNotifyIcon(t, func(_ uintptr, nid *notifyIconDataW) bool {
		calls = append(calls, notifyIconCall{
			flags: nid.uFlags,
			tip:   syscall.UTF16ToString(nid.szTip[:]),
		})
		return true
	})
	icons, err := createStatusIconsAtSize(16)
	if err != nil {
		t.Fatalf("createStatusIconsAtSize(16): %v", err)
	}
	fb := &fakeBackend{snap: StateSnapshot{State: "ok", StatusText: "OK", ActiveIP: "198.51.100.1"}}
	c := &Controller{backend: fb, icons: icons, iconSize: 16, hasIcon: true}
	c.hwnd.Store(0x1234)
	defer c.cleanup()

	c.updateIcon()
	c.updateIcon()
	c.updateIcon()
	if len(calls) != 1 {
		t.Fatalf("P1 dirty-check failed: expected 1 IPC call for 3 identical updates, got %d", len(calls))
	}

	// Changing tooltip triggers a new IPC call.
	fb.snap.ActiveIP = "198.51.100.2"
	c.updateIcon()
	if len(calls) != 2 {
		t.Fatalf("expected 2 IPC calls after tooltip change, got %d", len(calls))
	}

	// P2: buildNID with flags==nifIcon must skip formatting szTip.
	fb.snap.State = "scanning"
	nid := c.buildNID(fb.snap, nifIcon)
	if tip := syscall.UTF16ToString(nid.szTip[:]); tip != "" {
		t.Fatalf("P2 failed: expected empty szTip for nifIcon-only update, got %q", tip)
	}

	// P3: scan icons were lazily built only on entering scanning.
	if !c.scanIconsLoaded || !c.hasScanIcons() {
		t.Fatal("P3 failed: expected scanIcons to be lazily loaded on scanning state")
	}
}

func TestLazyScanIconsStartupP3AndCoalescedNotifyP5(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	fb := &fakeBackend{snap: StateSnapshot{State: "ok", StatusText: "OK"}}
	c, err := newController(fb, RunOptions{})
	if err != nil {
		t.Fatalf("newController failed: %v", err)
	}
	defer c.cleanup()

	// P3: startup builds only the 5 status icons, NOT the 6 scan frames.
	if !c.hasStatusIcons() || c.scanIconsLoaded || c.hasAnyScanIcon() {
		t.Fatalf("expected only 5 status icons at startup (scanLoaded=%v, anyScan=%v)",
			c.scanIconsLoaded, c.hasAnyScanIcon())
	}
	// Entering scanning with reducedMotion==true must NOT build scan icons.
	c.reducedMotion = true
	if c.ensureScanIcons() || c.scanIconsLoaded {
		t.Fatal("ensureScanIcons should skip when reducedMotion==true")
	}
	c.reducedMotion = false
	if !c.ensureScanIcons() || !c.hasScanIcons() {
		t.Fatal("ensureScanIcons failed to lazily build scan icons")
	}

	// P5: burst Notify sets notifyPosted once until flushed.
	c.Notify("t1", "m1")
	c.Notify("t2", "m2")
	c.mu.Lock()
	qlen, posted := len(c.notifyQueue), c.notifyPosted
	c.mu.Unlock()
	if qlen != 2 || !posted {
		t.Fatalf("expected 2 queued notifications and posted=true, got qlen=%d posted=%v", qlen, posted)
	}
	c.flushNotifications()
	c.mu.Lock()
	qlen, posted = len(c.notifyQueue), c.notifyPosted
	c.mu.Unlock()
	if qlen != 0 || posted {
		t.Fatalf("expected flushed queue and posted=false, got qlen=%d posted=%v", qlen, posted)
	}

	// L3: procByOrdinal rejects > 0xFFFF and maybeFlushTheme reads UTF-16 safely.
	if got := procByOrdinal(1, 0x10000); got != 0 {
		t.Fatalf("procByOrdinal(>0xFFFF) = %#x, want 0", got)
	}
	theme, _ := syscall.UTF16FromString("ImmersiveColorSet")
	maybeFlushTheme(uintptr(unsafe.Pointer(&theme[0])))
	runtime.KeepAlive(theme)

	// L4: wrapWin32Err omits errno 0.
	if err := wrapWin32Err("Op", syscall.Errno(0)); strings.Contains(strings.ToLower(err.Error()), "completed successfully") {
		t.Fatalf("wrapWin32Err leaked errno 0: %v", err)
	}
	if err := wrapWin32Err("Op", errors.New("boom")); !strings.Contains(err.Error(), "boom") {
		t.Fatalf("wrapWin32Err dropped error: %v", err)
	}
}
