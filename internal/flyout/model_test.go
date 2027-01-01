package flyout

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func makeServers(n int) []ServerItem {
	out := make([]ServerItem, n)
	for i := 0; i < n; i++ {
		out[i] = ServerItem{
			IP:        fmt.Sprintf("10.0.0.%d", i+1),
			Passed:    10,
			Total:     10,
			PingMs:    30 + i*10,
			Working:   true,
			HasCovers: i%2 == 0,
			Active:    i == 0,
		}
	}
	return out
}

func TestSyncSnapshotAndTransitions(t *testing.T) {
	s := NewState(Callbacks{})
	// First sync snaps switches, pending, and update progress immediately.
	s.SyncSnapshot(Snapshot{
		State:              "ok",
		WatchdogEnabled:    true,
		ManualPaused:       false,
		AutoRestartSpotify: true,
		AutoUpdateCheck:    true,
		HasPending:         true,
		UpdateProgress:     50,
		Servers:            nil,
	})
	if s.Anim.SwitchPos[0].Active || s.Anim.SwitchPos[0].Current != 1 {
		t.Fatalf("expected immediate switch snap on first sync")
	}
	if s.Anim.SwitchPos[5].Active || s.Anim.SwitchPos[5].Current != 1 {
		t.Fatalf("expected immediate AutoUpdateCheck switch snap on first sync")
	}
	if s.Anim.PendingAlpha.Active || s.Anim.PendingAlpha.Current != 1 {
		t.Fatalf("expected immediate pending snap on first sync")
	}
	if s.Anim.UpdateProgressTween.Active || s.Anim.UpdateProgressTween.Current != 0.5 {
		t.Fatalf("expected immediate update progress snap to 0.5, got %v", s.Anim.UpdateProgressTween.Current)
	}

	// Start scan -> CTALoading, then finish ok -> CTASuccess + row stagger.
	s.SyncSnapshot(Snapshot{State: "scanning", WatchdogEnabled: true, UpdateProgress: 80})
	if s.Anim.CTAPhase != CTALoading {
		t.Fatalf("expected CTALoading while scanning")
	}
	if !s.Anim.UpdateProgressTween.Active {
		t.Fatalf("expected animated UpdateProgressTween on subsequent sync")
	}
	s.SyncSnapshot(Snapshot{
		State:           "ok",
		WatchdogEnabled: false,
		AutoUpdateCheck: false,
		Servers:         makeServers(14),
	})
	if s.Anim.CTAPhase != CTASuccess {
		t.Fatalf("expected CTASuccess after scan->ok")
	}
	if !s.Anim.StaggerActive || s.Anim.StaggerCount != RowStaggerCap {
		t.Fatalf("expected first-scan row stagger triggered")
	}
	if !s.Anim.SwitchPos[0].Active || !s.Anim.SwitchPos[5].Active {
		t.Fatalf("expected animated switch transitions on subsequent sync")
	}

	// Scan -> error triggers CTAError.
	s.SyncSnapshot(Snapshot{State: "scanning", Servers: makeServers(14)})
	s.SyncSnapshot(Snapshot{State: "error", Servers: makeServers(14)})
	if s.Anim.CTAPhase != CTAError {
		t.Fatalf("expected CTAError after scan->error")
	}

	// Quick Check transitions via QuickCheckState + QuickCheckSeq.
	s.SyncSnapshot(Snapshot{State: "ok", QuickCheckState: "checking", QuickCheckSeq: 1, Servers: makeServers(14)})
	if s.Anim.QuickPhase != QuickChecking {
		t.Fatalf("expected QuickChecking, got %v", s.Anim.QuickPhase)
	}
	s.SyncSnapshot(Snapshot{State: "ok", QuickCheckState: "ok", QuickCheckPingMs: 42, QuickCheckSeq: 2, Servers: makeServers(14)})
	if s.Anim.QuickPhase != QuickOK {
		t.Fatalf("expected QuickOK, got %v", s.Anim.QuickPhase)
	}
	s.Anim.Advance(1.0, false)
	// Same seq must not reset hold timer.
	s.SyncSnapshot(Snapshot{State: "ok", QuickCheckState: "ok", QuickCheckPingMs: 42, QuickCheckSeq: 2, Servers: makeServers(14)})
	if s.Anim.QuickElapsed < 0.9 {
		t.Fatalf("unchanged QuickCheckSeq must not reset QuickElapsed, got %v", s.Anim.QuickElapsed)
	}
	// New seq with fail transitions immediately to QuickFail.
	s.SyncSnapshot(Snapshot{State: "ok", QuickCheckState: "fail", QuickCheckSeq: 3, Servers: makeServers(14)})
	if s.Anim.QuickPhase != QuickFail {
		t.Fatalf("expected QuickFail, got %v", s.Anim.QuickPhase)
	}

	// Shrinking server list clamps TargetScrollY.
	s.SetTab(TabServers)
	if !s.HandleWheel(-10) {
		t.Fatalf("expected HandleWheel(-10) to return true when scrolling")
	}
	if s.HandleWheel(-10) {
		t.Fatalf("expected HandleWheel(-10) at bottom bound to return false")
	}
	if s.TargetScrollY <= 0 {
		t.Fatalf("expected scrolled down on servers tab")
	}
	s.SyncSnapshot(Snapshot{State: "ok", Servers: makeServers(2)})
	if s.TargetScrollY != 0 {
		t.Fatalf("expected TargetScrollY clamped to 0, got %v", s.TargetScrollY)
	}
}

func TestInteractionAndFocusFixes(t *testing.T) {
	s := NewState(Callbacks{})
	s.SyncSnapshot(Snapshot{State: "ok", HasPending: true, Servers: makeServers(4)})

	// HandleMouseDown returns true when FocusVisible changes even outside controls.
	s.FocusVisible = true
	s.Focused = ControlPrimaryCTA
	s.Anim.SetFocusVisible(true, true)
	if !s.HandleMouseDown(2, 2, 1.0) {
		t.Fatal("expected HandleMouseDown to return true when FocusVisible cleared")
	}
	if s.FocusVisible {
		t.Fatal("expected FocusVisible cleared")
	}

	// HandleMouseUp returns true when releasing a pressed control outside its bounds.
	lay := s.Layout()
	cx := lay.PrimaryCTA.X + 10
	cy := lay.PrimaryCTA.Y + 10
	if !s.HandleMouseDown(cx, cy, 1.0) || s.Pressed != ControlPrimaryCTA {
		t.Fatal("expected PrimaryCTA pressed")
	}
	if !s.HandleMouseUp(2, 2, 1.0) || s.Pressed != ControlNone {
		t.Fatal("expected HandleMouseUp outside control to return true and clear Pressed")
	}

	// SetTab clears Hovered and Pressed.
	s.Hovered = ControlPrimaryCTA
	s.Pressed = ControlPrimaryCTA
	s.SetTab(TabServers)
	if s.Hovered != ControlNone || s.Pressed != ControlNone {
		t.Fatalf("SetTab did not clear interaction state: hovered=%v pressed=%v", s.Hovered, s.Pressed)
	}

	// HandleWheel returns false on non-Servers tab.
	s.SetTab(TabOverview)
	if s.HandleWheel(-1) {
		t.Fatal("expected HandleWheel to return false on Overview tab")
	}

	// SyncSnapshot resets/clamps Focused when control disappears.
	s.FocusVisible = true
	s.Focused = ControlPendingApply
	s.SyncSnapshot(Snapshot{State: "ok", HasPending: false, Servers: makeServers(4)})
	if s.Focused != ControlNone || s.FocusVisible {
		t.Fatalf("expected disappearing banner focus reset, got focused=%v visible=%v", s.Focused, s.FocusVisible)
	}

	s.SetTab(TabServers)
	s.FocusVisible = true
	s.Focused = ControlServerRowBase + 3
	s.SyncSnapshot(Snapshot{State: "ok", Servers: makeServers(2)})
	if s.Focused != ControlServerRowBase+1 {
		t.Fatalf("expected server row focus clamped to last row, got %v", s.Focused)
	}

	// ResetInteraction clears everything.
	s.Hovered = ControlClose
	s.Pressed = ControlClose
	s.FocusVisible = true
	s.ResetInteraction()
	if s.Hovered != ControlNone || s.Pressed != ControlNone || s.FocusVisible {
		t.Fatalf("ResetInteraction failed: hovered=%v pressed=%v focus=%v", s.Hovered, s.Pressed, s.FocusVisible)
	}

	// confirmAndRun bails out if window closed during confirm dialog.
	ran := false
	s.isClosed = func() bool { return true }
	s.CB.Confirm = func(_, _ string) bool { return true }
	s.confirmAndRun("t", "m", func() { ran = true })
	if ran {
		t.Fatal("confirmAndRun must not execute callback after window closed")
	}
}

func TestExpireTransient(t *testing.T) {
	a := NewAnimState()
	a.SetCTAPhase(CTASuccess)
	a.SetQuickPhase(QuickOK)
	a.TriggerRowStagger(4)
	a.ExpireTransient()
	if a.CTAPhase != CTAIdle || a.QuickPhase != QuickIdle || a.StaggerActive {
		t.Fatalf("ExpireTransient did not clear states: cta=%v quick=%v stagger=%v",
			a.CTAPhase, a.QuickPhase, a.StaggerActive)
	}
	a.SetCTAPhase(CTAError)
	a.SetQuickPhase(QuickFail)
	a.ExpireTransient()
	if a.CTAPhase != CTAIdle || a.QuickPhase != QuickIdle {
		t.Fatalf("ExpireTransient did not clear error/fail states: cta=%v quick=%v",
			a.CTAPhase, a.QuickPhase)
	}
}

func TestKeyboardNavigationAndActions(t *testing.T) {
	var called []string
	var picked string
	confirmResult := true

	s := NewState(Callbacks{
		Hide:                func() { called = append(called, "hide") },
		ScanNow:             func() { called = append(called, "scan") },
		LightCheck:          func() { called = append(called, "light") },
		RestartSpotify:      func() { called = append(called, "restart") },
		ApplyPending:        func() { called = append(called, "apply") },
		RemoveHosts:         func() { called = append(called, "remove") },
		RestoreHosts:        func() { called = append(called, "restore") },
		Elevate:             func() { called = append(called, "elevate") },
		OpenDataDir:         func() { called = append(called, "folder") },
		OpenLog:             func() { called = append(called, "log") },
		CheckUpdate:         func() { called = append(called, "update") },
		InstallUpdate:       func() { called = append(called, "install") },
		ToggleLanguage:      func() { called = append(called, "lang") },
		ToggleWatchdog:      func() { called = append(called, "watchdog") },
		TogglePause:         func() { called = append(called, "pause") },
		ToggleAutoRestart:   func() { called = append(called, "autorestart") },
		ToggleNotifications: func() { called = append(called, "notif") },
		ToggleAutostart:     func() { called = append(called, "autostart") },
		ToggleAutoUpdate:    func() { called = append(called, "autoupdate") },
		Quit:                func() { called = append(called, "quit") },
		PickIP:              func(ip string) { picked = ip },
		Confirm:             func(_, _ string) bool { return confirmResult },
	})
	s.SyncSnapshot(Snapshot{
		State:            "ok",
		HasPending:       true,
		LatestReleaseTag: "v2.4.0",
		IsAdmin:          false,
		Servers:          makeServers(12),
	})

	if s.HandleKey(KeyNone) {
		t.Fatalf("KeyNone should not be handled")
	}
	s.HandleKey(KeyEscape)
	if len(called) != 1 || called[0] != "hide" {
		t.Fatalf("expected Escape to call Hide")
	}

	// Tab cycling & wrap.
	s.HandleKey(KeyTab)
	if !s.FocusVisible || s.Focused != ControlVersionPill {
		t.Fatalf("expected first Tab focus on VersionPill, got %v", s.Focused)
	}
	s.HandleKey(KeyShiftTab)
	if s.Focused != ControlOpenLog {
		t.Fatalf("expected Shift+Tab wrap to OpenLog, got %v", s.Focused)
	}

	// FocusableControls includes UpdateApply when update banner is visible.
	hasUpdateFocus := false
	for _, id := range s.FocusableControls() {
		if id == ControlUpdateApply {
			hasUpdateFocus = true
		}
	}
	if !hasUpdateFocus {
		t.Fatalf("expected ControlUpdateApply in Overview focusable controls")
	}

	// Tab bar left/right switches tabs.
	s.Focused = ControlTabOverview
	s.HandleKey(KeyRight)
	if s.ActiveTab != TabServers || s.Focused != ControlTabServers {
		t.Fatalf("expected Right on tab bar to switch to Servers")
	}
	s.HandleKey(KeyLeft)
	if s.ActiveTab != TabOverview {
		t.Fatalf("expected Left on tab bar to switch back to Overview")
	}

	// Direct 1/2/3 shortcuts.
	s.HandleKey(Key2)
	if s.ActiveTab != TabServers {
		t.Fatalf("expected Key2 -> Servers")
	}
	// Roving focus + auto-scroll inside Servers list.
	s.HandleKey(KeyHome)
	if s.Focused != ControlServerRowBase {
		t.Fatalf("expected Home -> first server row")
	}
	s.HandleKey(KeyEnd)
	if s.Focused != ControlServerRowBase+11 || s.TargetScrollY <= 0 {
		t.Fatalf("expected End -> last row and scrolled down, focused=%v scroll=%v", s.Focused, s.TargetScrollY)
	}
	s.HandleKey(KeyPageUp)
	if s.Focused != ControlServerRowBase+3 {
		t.Fatalf("expected PageUp to jump 8 rows, got %v", s.Focused)
	}
	s.HandleKey(KeyUp)
	s.HandleKey(KeyDown)
	s.HandleKey(KeyEnter)
	if picked != "10.0.0.4" {
		t.Fatalf("expected PickIP(10.0.0.4), got %q", picked)
	}

	// Horizontal paired groups & confirm guard on Settings.
	s.HandleKey(Key3)
	if s.ActiveTab != TabSettings {
		t.Fatalf("expected Key3 -> Settings")
	}
	s.Focused = ControlRemoveHosts
	confirmResult = false
	s.HandleKey(KeySpace)
	for _, c := range called {
		if c == "remove" {
			t.Fatalf("RemoveHosts must not run when Confirm returns false")
		}
	}
	confirmResult = true
	s.HandleKey(KeyEnter)
	s.HandleKey(KeyRight)
	if s.Focused != ControlRestoreHosts {
		t.Fatalf("expected Right on RemoveHosts -> RestoreHosts")
	}
	s.HandleKey(KeyEnter)

	// Activate remaining controls.
	for _, id := range []ControlID{
		ControlVersionPill, ControlLangPill, ControlPrimaryCTA, ControlQuickCheck,
		ControlRestartSpotify, ControlUpdateApply, ControlPendingApply, ControlOpenLog,
		ControlToggleWatchdog, ControlTogglePause, ControlToggleAutoRestart,
		ControlToggleNotifications, ControlToggleAutostart, ControlToggleAutoUpdate,
		ControlElevate, ControlUtilFolder, ControlUtilUpdate, ControlUtilQuit,
	} {
		s.Focused = id
		s.HandleKey(KeyEnter)
	}
	// With LatestReleaseTag set, VersionPill / UpdateApply / UtilUpdate must call InstallUpdate.
	installCount := 0
	for _, c := range called {
		if c == "install" {
			installCount++
		}
		if c == "update" {
			t.Fatalf("CheckUpdate must not be called when LatestReleaseTag is set")
		}
	}
	if installCount != 3 {
		t.Fatalf("expected InstallUpdate called 3 times, got %d (%v)", installCount, called)
	}

	// Without LatestReleaseTag, UtilUpdate calls CheckUpdate.
	s.Snap.LatestReleaseTag = ""
	s.Focused = ControlUtilUpdate
	s.HandleKey(KeyEnter)
	if called[len(called)-1] != "update" {
		t.Fatalf("expected CheckUpdate when no release tag, got %q", called[len(called)-1])
	}

	// Scanning suppresses ScanNow.
	before := len(called)
	s.Snap.State = "scanning"
	s.Focused = ControlPrimaryCTA
	s.HandleKey(KeyEnter)
	if len(called) != before {
		t.Fatalf("ScanNow must be suppressed while scanning")
	}
}

func TestInstantLanguageSwitch(t *testing.T) {
	lang := "en"
	var s *State
	s = NewState(Callbacks{
		ToggleLanguage: func() {
			if lang == "en" {
				lang = "ru"
			} else {
				lang = "en"
			}
		},
		Snapshot: func() Snapshot {
			return Snapshot{Lang: lang, State: "ok"}
		},
	})
	s.SyncSnapshot(Snapshot{Lang: "en", State: "ok"})
	s.Focused = ControlLangPill
	s.HandleKey(KeyEnter)
	if s.Snap.Lang != "ru" {
		t.Fatalf("expected synchronous snapshot refresh to 'ru', got %q", s.Snap.Lang)
	}
	s.HandleKey(KeySpace)
	if s.Snap.Lang != "en" {
		t.Fatalf("expected synchronous snapshot refresh back to 'en', got %q", s.Snap.Lang)
	}
}

func TestMouseInteractionAndDPI(t *testing.T) {
	var scans int
	s := NewState(Callbacks{
		ScanNow: func() { scans++ },
	})
	s.SetReducedMotion(true)
	s.SyncSnapshot(Snapshot{State: "ok"})
	s.HandleKey(KeyTab)
	if !s.FocusVisible {
		t.Fatalf("expected FocusVisible after key")
	}

	lay := s.Layout()
	scale := 1.5
	cx := (lay.PrimaryCTA.X + 20) * float32(scale)
	cy := (lay.PrimaryCTA.Y + 20) * float32(scale)

	if !s.HandleMouseMove(cx, cy, scale) || s.Hovered != ControlPrimaryCTA {
		t.Fatalf("expected hover on PrimaryCTA at 150%% DPI")
	}
	if !s.HandleMouseDown(cx, cy, scale) || s.Pressed != ControlPrimaryCTA {
		t.Fatalf("expected press on PrimaryCTA")
	}
	if s.FocusVisible {
		t.Fatalf("mouse down must clear FocusVisible")
	}
	// Release over button activates callback.
	if !s.HandleMouseUp(cx, cy, scale) || scans != 1 {
		t.Fatalf("expected click to trigger ScanNow once, got %d", scans)
	}
	// Drag off before release cancels activation.
	s.HandleMouseDown(cx, cy, scale)
	s.HandleMouseUp(2, 2, scale)
	if scans != 1 {
		t.Fatalf("drag-off release must not trigger ScanNow")
	}
}

func TestFormatNextCheck(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s := NewState(Callbacks{})

	s.Snap.ManualPaused = true
	if got := s.FormatNextCheck(now); got != i18n.T("flyout.hero.next_paused") {
		t.Fatalf("paused = %q", got)
	}
	s.Snap.ManualPaused = false
	if got := s.FormatNextCheck(now); got != "" {
		t.Fatalf("zero time should return empty, got %q", got)
	}
	s.Snap.NextCheckAt = now.Add(-time.Second)
	if got := s.FormatNextCheck(now); got != i18n.T("flyout.hero.next_now") {
		t.Fatalf("past time = %q", got)
	}
	s.Snap.NextCheckAt = now.Add(25 * time.Second)
	if got := s.FormatNextCheck(now); !strings.Contains(got, "25") {
		t.Fatalf("25s = %q", got)
	}
	s.Snap.NextCheckAt = now.Add(2 * time.Minute)
	if got := s.FormatNextCheck(now); !strings.Contains(got, "2") {
		t.Fatalf("2m = %q", got)
	}
	s.Snap.NextCheckAt = now.Add(2*time.Minute + 15*time.Second)
	if got := s.FormatNextCheck(now); !strings.Contains(got, "2") || !strings.Contains(got, "15") {
		t.Fatalf("2m15s = %q", got)
	}
	// Ceil rounding: 59.9s -> 60s (1m), 59.0s -> 59s, 0.2s -> 1s.
	s.Snap.NextCheckAt = now.Add(59*time.Second + 900*time.Millisecond)
	if got := s.FormatNextCheck(now); got != i18n.Tf("flyout.hero.next_min", 1) {
		t.Fatalf("59.9s = %q, want %q", got, i18n.Tf("flyout.hero.next_min", 1))
	}
	s.Snap.NextCheckAt = now.Add(59 * time.Second)
	if got := s.FormatNextCheck(now); got != i18n.Tf("flyout.hero.next_sec", 59) {
		t.Fatalf("59.0s = %q, want %q", got, i18n.Tf("flyout.hero.next_sec", 59))
	}
	s.Snap.NextCheckAt = now.Add(200 * time.Millisecond)
	if got := s.FormatNextCheck(now); got != i18n.Tf("flyout.hero.next_sec", 1) {
		t.Fatalf("0.2s = %q, want %q", got, i18n.Tf("flyout.hero.next_sec", 1))
	}
}

func TestNextCountdownDelay(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s := NewState(Callbacks{})

	// Inactive when zero time, paused, non-Overview tab, failures>0, or expired.
	if _, ok := s.NextCountdownDelay(now); ok {
		t.Fatal("expected false for zero NextCheckAt")
	}
	s.Snap.NextCheckAt = now.Add(59 * time.Second)
	s.Snap.ManualPaused = true
	if _, ok := s.NextCountdownDelay(now); ok {
		t.Fatal("expected false when ManualPaused")
	}
	s.Snap.ManualPaused = false
	s.ActiveTab = TabServers
	if _, ok := s.NextCountdownDelay(now); ok {
		t.Fatal("expected false outside TabOverview")
	}
	s.ActiveTab = TabOverview
	s.Snap.Failures = 1
	s.Snap.FailThreshold = 3
	if _, ok := s.NextCountdownDelay(now); ok {
		t.Fatal("expected false when Failures > 0 and FailThreshold > 0")
	}
	s.Snap.Failures = 0
	s.Snap.NextCheckAt = now
	if _, ok := s.NextCountdownDelay(now); ok {
		t.Fatal("expected false when expired")
	}

	// Exact second boundary: 59.0s -> 1020ms.
	s.Snap.NextCheckAt = now.Add(59 * time.Second)
	d, ok := s.NextCountdownDelay(now)
	if !ok || d != 1020*time.Millisecond {
		t.Fatalf("59.0s delay = (%v, %v), want (1.02s, true)", d, ok)
	}
	// Fractional: 59.9s -> 920ms.
	s.Snap.NextCheckAt = now.Add(59*time.Second + 900*time.Millisecond)
	d, ok = s.NextCountdownDelay(now)
	if !ok || d != 920*time.Millisecond {
		t.Fatalf("59.9s delay = (%v, %v), want (920ms, true)", d, ok)
	}
	// Lower clamp: 10ms -> 50ms.
	s.Snap.NextCheckAt = now.Add(10 * time.Millisecond)
	d, ok = s.NextCountdownDelay(now)
	if !ok || d != 50*time.Millisecond {
		t.Fatalf("10ms delay = (%v, %v), want (50ms, true)", d, ok)
	}
}

func TestServersScanCallbacksAndFocusOrder(t *testing.T) {
	var scanNow, scanOnly int
	s := NewState(Callbacks{
		ScanNow:  func() { scanNow++ },
		ScanOnly: func() { scanOnly++ },
	})
	s.SyncSnapshot(Snapshot{State: "ok", Servers: nil})
	s.SetTab(TabServers)

	// Empty CTA prefers ScanOnly.
	s.Focused = ControlServersEmptyCTA
	s.HandleKey(KeyEnter)
	if scanOnly != 1 || scanNow != 0 {
		t.Fatalf("empty CTA: scanOnly=%d scanNow=%d, want 1, 0", scanOnly, scanNow)
	}

	// Populated list includes ControlServersRescan immediately before row 0.
	s.SyncSnapshot(Snapshot{State: "ok", Servers: makeServers(3)})
	focus := s.FocusableControls()
	rescanIdx := indexOfControl(focus, ControlServersRescan)
	row0Idx := indexOfControl(focus, ControlServerRowBase)
	if rescanIdx < 0 || row0Idx != rescanIdx+1 {
		t.Fatalf("expected ControlServersRescan right before row 0, got %v", focus)
	}
	s.Focused = ControlServersRescan
	s.HandleKey(KeyEnter)
	if scanOnly != 2 || scanNow != 0 {
		t.Fatalf("rescan btn: scanOnly=%d scanNow=%d, want 2, 0", scanOnly, scanNow)
	}

	// ControlPrimaryCTA still calls ScanNow.
	s.SetTab(TabOverview)
	s.Focused = ControlPrimaryCTA
	s.HandleKey(KeyEnter)
	if scanNow != 1 || scanOnly != 2 {
		t.Fatalf("primary CTA: scanNow=%d scanOnly=%d, want 1, 2", scanNow, scanOnly)
	}

	// Suppressed while scanning.
	s.Snap.State = "scanning"
	s.SetTab(TabServers)
	s.Focused = ControlServersRescan
	s.HandleKey(KeyEnter)
	s.Focused = ControlServersEmptyCTA
	s.HandleKey(KeyEnter)
	if scanOnly != 2 || scanNow != 1 {
		t.Fatalf("scan while scanning: scanOnly=%d scanNow=%d, want 2, 1", scanOnly, scanNow)
	}

	// Fallback to ScanNow when ScanOnly is nil.
	s.Snap.State = "ok"
	s.CB.ScanOnly = nil
	s.Focused = ControlServersRescan
	s.HandleKey(KeyEnter)
	if scanNow != 2 {
		t.Fatalf("fallback scanNow=%d, want 2", scanNow)
	}
}
