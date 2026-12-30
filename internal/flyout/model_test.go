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
	// First sync snaps switches and pending immediately.
	s.SyncSnapshot(Snapshot{
		State:              "ok",
		WatchdogEnabled:    true,
		ManualPaused:       false,
		AutoRestartSpotify: true,
		HasPending:         true,
		Servers:            nil,
	})
	if s.Anim.SwitchPos[0].Active || s.Anim.SwitchPos[0].Current != 1 {
		t.Fatalf("expected immediate switch snap on first sync")
	}
	if s.Anim.PendingAlpha.Active || s.Anim.PendingAlpha.Current != 1 {
		t.Fatalf("expected immediate pending snap on first sync")
	}

	// Start scan -> CTALoading, then finish ok -> CTASuccess + row stagger.
	s.SyncSnapshot(Snapshot{State: "scanning", WatchdogEnabled: true})
	if s.Anim.CTAPhase != CTALoading {
		t.Fatalf("expected CTALoading while scanning")
	}
	s.SyncSnapshot(Snapshot{
		State:           "ok",
		WatchdogEnabled: false,
		Servers:         makeServers(12),
	})
	if s.Anim.CTAPhase != CTASuccess {
		t.Fatalf("expected CTASuccess after scan->ok")
	}
	if !s.Anim.StaggerActive || s.Anim.StaggerCount != RowStaggerCap {
		t.Fatalf("expected first-scan row stagger triggered")
	}
	if !s.Anim.SwitchPos[0].Active {
		t.Fatalf("expected animated switch transition on subsequent sync")
	}

	// Scan -> error triggers CTAError.
	s.SyncSnapshot(Snapshot{State: "scanning", Servers: makeServers(12)})
	s.SyncSnapshot(Snapshot{State: "error", Servers: makeServers(12)})
	if s.Anim.CTAPhase != CTAError {
		t.Fatalf("expected CTAError after scan->error")
	}

	// Shrinking server list clamps TargetScrollY.
	s.SetTab(TabServers)
	s.HandleWheel(-10)
	if s.TargetScrollY <= 0 {
		t.Fatalf("expected scrolled down on servers tab")
	}
	s.SyncSnapshot(Snapshot{State: "ok", Servers: makeServers(2)})
	if s.TargetScrollY != 0 {
		t.Fatalf("expected TargetScrollY clamped to 0, got %v", s.TargetScrollY)
	}
}

func TestKeyboardNavigationAndActions(t *testing.T) {
	var called []string
	var picked string
	confirmResult := true

	s := NewState(Callbacks{
		Hide:           func() { called = append(called, "hide") },
		ScanNow:        func() { called = append(called, "scan") },
		LightCheck:     func() { called = append(called, "light") },
		RestartSpotify: func() { called = append(called, "restart") },
		ApplyPending:   func() { called = append(called, "apply") },
		RemoveHosts:    func() { called = append(called, "remove") },
		RestoreHosts:   func() { called = append(called, "restore") },
		Elevate:        func() { called = append(called, "elevate") },
		OpenDataDir:    func() { called = append(called, "folder") },
		OpenLog:        func() { called = append(called, "log") },
		CheckUpdate:    func() { called = append(called, "update") },
		ToggleLanguage: func() { called = append(called, "lang") },
		ToggleWatchdog: func() { called = append(called, "watchdog") },
		TogglePause:    func() { called = append(called, "pause") },
		ToggleAutoRestart: func() {
			called = append(called, "autorestart")
		},
		ToggleNotifications: func() { called = append(called, "notif") },
		ToggleAutostart:     func() { called = append(called, "autostart") },
		Quit:                func() { called = append(called, "quit") },
		PickIP:              func(ip string) { picked = ip },
		Confirm:             func(_, _ string) bool { return confirmResult },
	})
	s.SyncSnapshot(Snapshot{
		State:      "ok",
		HasPending: true,
		IsAdmin:    false,
		Servers:    makeServers(10),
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
	if s.Focused != ControlServerRowBase+9 || s.TargetScrollY <= 0 {
		t.Fatalf("expected End -> last row and scrolled down, focused=%v scroll=%v", s.Focused, s.TargetScrollY)
	}
	s.HandleKey(KeyPageUp)
	if s.Focused != ControlServerRowBase+2 {
		t.Fatalf("expected PageUp to jump 7 rows, got %v", s.Focused)
	}
	s.HandleKey(KeyUp)
	s.HandleKey(KeyDown)
	s.HandleKey(KeyEnter)
	if picked != "10.0.0.3" {
		t.Fatalf("expected PickIP(10.0.0.3), got %q", picked)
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
		ControlRestartSpotify, ControlPendingApply, ControlOpenLog,
		ControlToggleWatchdog, ControlTogglePause, ControlToggleAutoRestart,
		ControlToggleNotifications, ControlToggleAutostart, ControlElevate,
		ControlUtilFolder, ControlUtilQuit,
	} {
		s.Focused = id
		s.HandleKey(KeyEnter)
	}
	if len(called) < 18 {
		t.Fatalf("expected all callbacks invoked, got %v", called)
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
}
