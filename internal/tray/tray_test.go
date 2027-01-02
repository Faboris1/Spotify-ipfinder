package tray

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

type fakeBackend struct {
	snap    StateSnapshot
	confirm bool

	calls       []string
	pickedIP    string
	confirmArgs [][2]string
}

func (f *fakeBackend) Snapshot() StateSnapshot { return f.snap }
func (f *fakeBackend) ScanNow()                { f.calls = append(f.calls, "scan") }
func (f *fakeBackend) LightCheck()             { f.calls = append(f.calls, "light") }
func (f *fakeBackend) ApplyPending()           { f.calls = append(f.calls, "apply") }
func (f *fakeBackend) PickIP(ip string) {
	f.pickedIP = ip
	f.calls = append(f.calls, "pick:"+ip)
}
func (f *fakeBackend) ToggleWatchdog()      { f.calls = append(f.calls, "watchdog") }
func (f *fakeBackend) TogglePause()         { f.calls = append(f.calls, "pause") }
func (f *fakeBackend) ToggleAutoRestart()   { f.calls = append(f.calls, "autorestart") }
func (f *fakeBackend) ToggleNotifications() { f.calls = append(f.calls, "notifications") }
func (f *fakeBackend) RestartSpotify()      { f.calls = append(f.calls, "restart") }
func (f *fakeBackend) RemoveHosts()         { f.calls = append(f.calls, "remove") }
func (f *fakeBackend) RestoreHosts()        { f.calls = append(f.calls, "restore") }
func (f *fakeBackend) ToggleAutostart()     { f.calls = append(f.calls, "autostart") }
func (f *fakeBackend) ToggleAutoUpdate()    { f.calls = append(f.calls, "autoupdate") }
func (f *fakeBackend) ToggleLanguage()      { f.calls = append(f.calls, "language") }
func (f *fakeBackend) Elevate()             { f.calls = append(f.calls, "elevate") }
func (f *fakeBackend) CheckUpdate()         { f.calls = append(f.calls, "update") }
func (f *fakeBackend) InstallUpdate()       { f.calls = append(f.calls, "install") }
func (f *fakeBackend) OpenDataDir()         { f.calls = append(f.calls, "datadir") }
func (f *fakeBackend) OpenLog()             { f.calls = append(f.calls, "log") }
func (f *fakeBackend) Quit()                { f.calls = append(f.calls, "quit") }
func (f *fakeBackend) Confirm(title, message string) bool {
	f.confirmArgs = append(f.confirmArgs, [2]string{title, message})
	return f.confirm
}

func TestIconKindForState(t *testing.T) {
	cases := map[string]IconKind{
		"ok":          IconGreen,
		"scanning":    IconBrightGreen,
		"suspect":     IconAmber,
		"cooldown":    IconAmber,
		"needs_apply": IconAmber,
		"offline":     IconAmber,
		"pending":     IconAmber,
		"error":       IconRed,
		"paused":      IconGray,
		"starting":    IconGray,
		"unknown":     IconGray,
		"":            IconGray,
	}
	for state, want := range cases {
		if got := IconKindForState(state); got != want {
			t.Errorf("IconKindForState(%q) = %v, want %v", state, got, want)
		}
	}
}

func TestFormatTooltip(t *testing.T) {
	tip := FormatTooltip(StateSnapshot{
		StatusText: "Работает",
		ActiveIP:   "192.0.2.1",
		HasCovers:  true,
	})
	if !strings.Contains(tip, "Spotify-ipfinder") || !strings.Contains(tip, "192.0.2.1") || !strings.Contains(tip, "✅") {
		t.Fatalf("unexpected tooltip: %q", tip)
	}

	emptyTip := FormatTooltip(StateSnapshot{})
	if !strings.Contains(emptyTip, "запуск") {
		t.Fatalf("expected fallback status in empty tooltip, got %q", emptyTip)
	}

	stateTip := FormatTooltip(StateSnapshot{State: "offline"})
	if !strings.Contains(stateTip, "offline") {
		t.Fatalf("expected state fallback in tooltip, got %q", stateTip)
	}

	longStatus := strings.Repeat("Ж", 200)
	clipped := FormatTooltip(StateSnapshot{StatusText: longStatus, ActiveIP: "198.51.100.1"})
	if n := utf8.RuneCountInString(clipped); n > 125 {
		t.Fatalf("tooltip exceeds 125 runes: %d", n)
	}
	if !strings.HasSuffix(clipped, "…") {
		t.Fatalf("expected ellipsis on clipped tooltip: %q", clipped)
	}
}

func TestClipNotify(t *testing.T) {
	title, msg := ClipNotify("Заголовок\r\nвторая строка", "Строка 1\nСтрока 2\rСтрока 3")
	if strings.ContainsAny(title, "\r\n") || strings.ContainsAny(msg, "\r\n") {
		t.Fatalf("newlines were not stripped: %q / %q", title, msg)
	}
	if title != "Заголовок вторая строка" || msg != "Строка 1 Строка 2 Строка 3" {
		t.Fatalf("unexpected sanitized notify: %q / %q", title, msg)
	}

	longTitle, longMsg := ClipNotify(strings.Repeat("Я", 100), strings.Repeat("П", 400))
	if utf8.RuneCountInString(longTitle) != 60 {
		t.Fatalf("title rune count = %d, want 60", utf8.RuneCountInString(longTitle))
	}
	if utf8.RuneCountInString(longMsg) != 250 {
		t.Fatalf("msg rune count = %d, want 250", utf8.RuneCountInString(longMsg))
	}
	if clipRunes("abc", 1) != "…" {
		t.Fatalf("clipRunes(abc, 1) = %q, want ellipsis", clipRunes("abc", 1))
	}
	// UTF-16 code unit clipping for supplementary-plane runes (emoji = 2 units each).
	emojiTitle, emojiMsg := ClipNotify(strings.Repeat("🏆", 40), strings.Repeat("🎵", 150))
	if utf8.RuneCountInString(emojiTitle) > 30 || !strings.HasSuffix(emojiTitle, "…") {
		t.Fatalf("emoji title not UTF-16 bounded: runes=%d %q", utf8.RuneCountInString(emojiTitle), emojiTitle)
	}
	if utf8.RuneCountInString(emojiMsg) > 125 || !strings.HasSuffix(emojiMsg, "…") {
		t.Fatalf("emoji msg not UTF-16 bounded: runes=%d %q", utf8.RuneCountInString(emojiMsg), emojiMsg)
	}
	if got := clipUTF16Units("abc", 0); got != "" {
		t.Fatalf("clipUTF16Units(abc, 0) = %q, want empty", got)
	}
	if got := clipUTF16Units("abc", 1); got != "…" {
		t.Fatalf("clipUTF16Units(abc, 1) = %q, want ellipsis", got)
	}
	if got := cleanOneLine("a\x07b\r\nc"); got != "a b c" {
		t.Fatalf("cleanOneLine control chars = %q, want %q", got, "a b c")
	}
}

func findItemByID(items []MenuItemSpec, id uint32) (MenuItemSpec, bool) {
	for _, it := range items {
		if it.ID == id {
			return it, true
		}
		if sub, ok := findItemByID(it.Submenu, id); ok {
			return sub, true
		}
	}
	return MenuItemSpec{}, false
}

func findItemByPrefix(items []MenuItemSpec, prefix string) (MenuItemSpec, bool) {
	for _, it := range items {
		if strings.HasPrefix(it.Label, prefix) {
			return it, true
		}
		if sub, ok := findItemByPrefix(it.Submenu, prefix); ok {
			return sub, true
		}
	}
	return MenuItemSpec{}, false
}

func TestBuildMenuSpecFull(t *testing.T) {
	choices := make([]IPChoice, 0, 18)
	// First item is non-working to verify IDs track original slice index.
	choices = append(choices, IPChoice{IP: "203.0.113.1", Working: false})
	for i := 1; i <= 17; i++ {
		choices = append(choices, IPChoice{
			IP:        fmt.Sprintf("198.51.100.%d", i),
			Passed:    10,
			Total:     12,
			PingMs:    20 + i,
			Working:   true,
			HasCovers: i == 1,
			Active:    i == 2,
		})
	}

	snap := StateSnapshot{
		State:                "needs_apply",
		StatusText:           "Есть новый IP",
		ActiveIP:             "198.51.100.2",
		DomainCount:          18,
		HasCovers:            true,
		WatchdogEnabled:      true,
		ManualPaused:         false,
		AutoRestartSpotify:   true,
		NotificationsEnabled: true,
		IsAdmin:              false,
		HasPending:           true,
		PendingIP:            "198.51.100.1",
		AutostartInstalled:   true,
		AutoUpdateCheck:      true,
		LatestReleaseTag:     "v2.1.0",
		Choices:              choices,
	}

	menu := BuildMenuSpec(snap)
	if len(menu) == 0 {
		t.Fatal("menu is empty")
	}

	// Disabled headers.
	for i := 0; i < 3; i++ {
		if menu[i].Enabled {
			t.Errorf("header item %d (%q) should be disabled", i, menu[i].Label)
		}
	}
	if !strings.Contains(menu[0].Label, "Статус: Есть новый IP") {
		t.Errorf("unexpected status header: %q", menu[0].Label)
	}
	if !strings.Contains(menu[1].Label, "198.51.100.2 (18)") || !strings.Contains(menu[1].Label, "✅") {
		t.Errorf("unexpected hosts header: %q", menu[1].Label)
	}
	if menu[2].Label != "Автосторож: вкл" {
		t.Errorf("unexpected watchdog header: %q", menu[2].Label)
	}

	scan, ok := findItemByID(menu, CmdScanNow)
	if !ok || !scan.Default || !scan.Enabled {
		t.Errorf("expected enabled default scan item, got %+v (ok=%v)", scan, ok)
	}
	if _, ok := findItemByID(menu, CmdApplyPending); !ok {
		t.Error("expected conditional CmdApplyPending item when HasPending=true")
	}
	if _, ok := findItemByID(menu, CmdElevate); !ok {
		t.Error("expected conditional CmdElevate item when IsAdmin=false")
	}
	upd, ok := findItemByID(menu, CmdInstallUpdate)
	if !ok || !strings.Contains(upd.Label, "v2.1.0") {
		t.Errorf("expected install update item with tag, got %+v (ok=%v)", upd, ok)
	}
	if _, ok := findItemByID(menu, CmdCheckUpdate); ok {
		t.Error("did not expect CmdCheckUpdate when LatestReleaseTag is set")
	}
	autostart, ok := findItemByID(menu, CmdToggleAutostart)
	if !ok || !autostart.Checked {
		t.Errorf("expected checked autostart item, got %+v", autostart)
	}
	autoUpd, ok := findItemByID(menu, CmdToggleAutoUpdate)
	if !ok || !autoUpd.Checked {
		t.Errorf("expected checked auto-update item, got %+v", autoUpd)
	}

	sub, ok := findItemByPrefix(menu, "Выбрать IP из последнего сканирования")
	if !ok {
		t.Fatal("IP submenu not found")
	}
	if len(sub.Submenu) != maxMenuChoices {
		t.Fatalf("submenu len = %d, want %d", len(sub.Submenu), maxMenuChoices)
	}
	best := sub.Submenu[0]
	if best.ID != CmdPickIPBase+1 {
		t.Errorf("best item ID = %d, want %d", best.ID, CmdPickIPBase+1)
	}
	if !strings.HasPrefix(best.Label, "🏆 198.51.100.1 — 10/12, 21 мс ✅") {
		t.Errorf("unexpected best label: %q", best.Label)
	}
	if !sub.Submenu[1].Checked || !sub.Submenu[1].Radio {
		t.Errorf("expected second item to be checked radio, got %+v", sub.Submenu[1])
	}
}

func TestBuildMenuSpecInstallUpdateBusyStates(t *testing.T) {
	for _, st := range []string{"checking", "downloading", "verifying", "installing", "restarting"} {
		menu := BuildMenuSpec(StateSnapshot{
			LatestReleaseTag: "v2.4.0",
			UpdateState:      st,
		})
		upd, ok := findItemByID(menu, CmdInstallUpdate)
		if !ok {
			t.Fatalf("state %q: CmdInstallUpdate missing", st)
		}
		if upd.Enabled {
			t.Errorf("state %q: CmdInstallUpdate should be disabled while busy, got %+v", st, upd)
		}
		if !strings.Contains(upd.Label, "v2.4.0") {
			t.Errorf("state %q: expected tag in busy label, got %q", st, upd.Label)
		}
	}
	// M8: CmdCheckUpdate disabled while UpdateState=="checking" and LatestReleaseTag=="".
	menuChecking := BuildMenuSpec(StateSnapshot{UpdateState: "checking"})
	chk, ok := findItemByID(menuChecking, CmdCheckUpdate)
	if !ok || chk.Enabled {
		t.Fatalf("expected disabled CmdCheckUpdate while checking, got ok=%v item=%+v", ok, chk)
	}
}

func TestBuildMenuSpecEmptyAndAdmin(t *testing.T) {
	menu := BuildMenuSpec(StateSnapshot{
		WatchdogEnabled: true,
		ManualPaused:    true,
		IsAdmin:         true,
		HasPending:      false,
	})
	if menu[0].Label != "Статус: —" {
		t.Errorf("unexpected empty status header: %q", menu[0].Label)
	}
	if menu[1].Label != "IP в hosts: не задан · Обложки —" {
		t.Errorf("unexpected empty hosts header: %q", menu[1].Label)
	}
	if menu[2].Label != "Автосторож: выкл (пауза)" {
		t.Errorf("unexpected paused watchdog header: %q", menu[2].Label)
	}
	if _, ok := findItemByID(menu, CmdApplyPending); ok {
		t.Error("did not expect CmdApplyPending when HasPending=false")
	}
	if _, ok := findItemByID(menu, CmdElevate); ok {
		t.Error("did not expect CmdElevate when IsAdmin=true")
	}
	upd, ok := findItemByID(menu, CmdCheckUpdate)
	if !ok || upd.Label != "Проверить обновления" {
		t.Errorf("unexpected default update label: %+v", upd)
	}
	sub, ok := findItemByPrefix(menu, "Выбрать IP")
	if !ok || len(sub.Submenu) != 1 || sub.Submenu[0].Enabled {
		t.Fatalf("expected single disabled placeholder in empty IP submenu, got %+v", sub.Submenu)
	}

	offMenu := BuildMenuSpec(StateSnapshot{WatchdogEnabled: false})
	if offMenu[2].Label != "Автосторож: выкл" {
		t.Errorf("unexpected off watchdog header: %q", offMenu[2].Label)
	}
}

func TestDispatchCommand(t *testing.T) {
	if DispatchCommand(CmdScanNow, StateSnapshot{}, nil) {
		t.Error("expected false for nil backend")
	}

	snap := StateSnapshot{
		Choices: []IPChoice{
			{IP: ""},
			{IP: "198.51.100.42", Working: true},
			{IP: "203.0.113.99", Working: false},
		},
	}
	fb := &fakeBackend{snap: snap, confirm: true}

	static := []struct {
		id   uint32
		want string
	}{
		{CmdScanNow, "scan"},
		{CmdLightCheck, "light"},
		{CmdApplyPending, "apply"},
		{CmdToggleWatchdog, "watchdog"},
		{CmdTogglePause, "pause"},
		{CmdToggleAutoRestart, "autorestart"},
		{CmdToggleNotifications, "notifications"},
		{CmdRestartSpotify, "restart"},
		{CmdRemoveHosts, "remove"},
		{CmdRestoreHosts, "restore"},
		{CmdToggleAutostart, "autostart"},
		{CmdToggleAutoUpdate, "autoupdate"},
		{CmdToggleLanguage, "language"},
		{CmdElevate, "elevate"},
		{CmdCheckUpdate, "update"},
		{CmdInstallUpdate, "install"},
		{CmdOpenDataDir, "datadir"},
		{CmdOpenLog, "log"},
		{CmdQuit, "quit"},
	}
	for _, tc := range static {
		if !DispatchCommand(tc.id, snap, fb) {
			t.Errorf("DispatchCommand(%d) returned false", tc.id)
		}
	}
	if len(fb.calls) != len(static) {
		t.Fatalf("expected %d calls, got %d (%v)", len(static), len(fb.calls), fb.calls)
	}
	if len(fb.confirmArgs) != 2 {
		t.Fatalf("expected 2 confirmations, got %d", len(fb.confirmArgs))
	}

	// Pick IP valid, empty, and out of range.
	if !DispatchCommand(CmdPickIPBase+1, snap, fb) || fb.pickedIP != "198.51.100.42" {
		t.Fatalf("expected pick of 198.51.100.42, got %q", fb.pickedIP)
	}
	if DispatchCommand(CmdPickIPBase, snap, fb) {
		t.Error("expected false for empty IP choice")
	}
	if DispatchCommand(CmdPickIPBase+2, snap, fb) {
		t.Error("expected false for non-working IP choice")
	}
	if DispatchCommand(CmdPickIPBase+99, snap, fb) {
		t.Error("expected false for out-of-range IP choice")
	}
	if DispatchCommand(999, snap, fb) {
		t.Error("expected false for unknown command ID")
	}

	// Declined confirmations must not call destructive methods.
	declined := &fakeBackend{snap: snap, confirm: false}
	if !DispatchCommand(CmdRemoveHosts, snap, declined) {
		t.Error("expected true for handled CmdRemoveHosts")
	}
	if !DispatchCommand(CmdRestoreHosts, snap, declined) {
		t.Error("expected true for handled CmdRestoreHosts")
	}
	if len(declined.calls) != 0 {
		t.Fatalf("expected no destructive calls when declined, got %v", declined.calls)
	}
}

func TestTrayEnglishAndLanguageToggle(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	if CmdToggleLanguage != 1017 {
		t.Fatalf("CmdToggleLanguage = %d, want 1017", CmdToggleLanguage)
	}

	// Verify language switcher sits right above Open data folder in RU and EN.
	for _, tc := range []struct {
		lang       i18n.Lang
		wantLang   string
		wantQuit   string
		wantStart  string
		wantStatus string
		wantRM     string
		wantRS     string
	}{
		{
			lang:       i18n.LangRU,
			wantLang:   "Язык: Русский → English",
			wantQuit:   "Выход",
			wantStart:  "запуск",
			wantStatus: "Статус: ОК",
			wantRM:     "Убрать Spotify из hosts",
			wantRS:     "Восстановить оригинальный hosts",
		},
		{
			lang:       i18n.LangEN,
			wantLang:   "Language: English → Русский",
			wantQuit:   "Quit",
			wantStart:  "starting",
			wantStatus: "Status: ОК",
			wantRM:     "Remove Spotify from hosts",
			wantRS:     "Restore original hosts",
		},
	} {
		i18n.Set(tc.lang)
		if tip := FormatTooltip(StateSnapshot{}); !strings.Contains(tip, tc.wantStart) {
			t.Errorf("%s empty tooltip = %q, want %q", tc.lang, tip, tc.wantStart)
		}
		snap := StateSnapshot{
			StatusText:      "ОК",
			ActiveIP:        "198.51.100.1",
			DomainCount:     12,
			HasCovers:       true,
			WatchdogEnabled: true,
			HasPending:      true,
			Choices: []IPChoice{
				{IP: "198.51.100.1", Passed: 10, Total: 12, PingMs: 25, Working: true, HasCovers: true, Active: true},
			},
		}
		menu := BuildMenuSpec(snap)
		if menu[0].Label != tc.wantStatus {
			t.Errorf("%s status header = %q, want %q", tc.lang, menu[0].Label, tc.wantStatus)
		}
		langIdx, dataIdx := -1, -1
		for i, it := range menu {
			if it.ID == CmdToggleLanguage {
				langIdx = i
				if it.Label != tc.wantLang {
					t.Errorf("%s language item = %q, want %q", tc.lang, it.Label, tc.wantLang)
				}
			}
			if it.ID == CmdOpenDataDir {
				dataIdx = i
			}
		}
		if langIdx < 0 || dataIdx != langIdx+1 {
			t.Errorf("%s expected CmdToggleLanguage (%d) immediately before CmdOpenDataDir (%d)", tc.lang, langIdx, dataIdx)
		}
		quit, ok := findItemByID(menu, CmdQuit)
		if !ok || quit.Label != tc.wantQuit {
			t.Errorf("%s quit item = %+v, want %q", tc.lang, quit, tc.wantQuit)
		}
		fb := &fakeBackend{snap: snap, confirm: true}
		if !DispatchCommand(CmdToggleLanguage, snap, fb) {
			t.Errorf("%s DispatchCommand(CmdToggleLanguage) returned false", tc.lang)
		}
		if !DispatchCommand(CmdRemoveHosts, snap, fb) || !DispatchCommand(CmdRestoreHosts, snap, fb) {
			t.Errorf("%s confirm dispatch failed", tc.lang)
		}
		if len(fb.confirmArgs) != 2 || fb.confirmArgs[0][0] != tc.wantRM || fb.confirmArgs[1][0] != tc.wantRS {
			t.Errorf("%s confirmArgs = %+v", tc.lang, fb.confirmArgs)
		}
		if len(fb.calls) == 0 || fb.calls[0] != "language" {
			t.Errorf("%s expected ToggleLanguage call, got %v", tc.lang, fb.calls)
		}
	}

	i18n.Set(i18n.LangEN)
	emptyMenu := BuildMenuSpec(StateSnapshot{})
	if emptyMenu[1].Label != "hosts IP: unset · Covers —" {
		t.Errorf("EN empty hosts header = %q", emptyMenu[1].Label)
	}
	if emptyMenu[2].Label != "Watchdog: off" {
		t.Errorf("EN watchdog header = %q", emptyMenu[2].Label)
	}
	pausedMenu := BuildMenuSpec(StateSnapshot{WatchdogEnabled: true, ManualPaused: true})
	if pausedMenu[2].Label != "Watchdog: off (paused)" {
		t.Errorf("EN paused watchdog header = %q", pausedMenu[2].Label)
	}
	if upd, ok := findItemByID(emptyMenu, CmdCheckUpdate); !ok || upd.Label != "Check for updates" {
		t.Errorf("EN default update label = %+v", upd)
	}
}

type noopFlyout struct{}

func (noopFlyout) Toggle(_, _ int32) {}
func (noopFlyout) Show(_, _ int32)   {}
func (noopFlyout) Hide()             {}
func (noopFlyout) Refresh()          {}
func (noopFlyout) Close()            {}

func TestStateSnapshotV220FieldsAndRunOptions(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	snap := StateSnapshot{
		State:         "needs_apply",
		LastPingMs:    42,
		PingHistory:   []int{40, 41, 42},
		NextCheckAt:   now.Add(30 * time.Second),
		Failures:      1,
		FailThreshold: 3,
		PendingPassed: 9,
		PendingTotal:  10,
		PendingPingMs: 38,
		Events: []Event{
			{At: now, Level: "warn", Message: "latency spike"},
		},
		Version:          "2.2.0",
		Lang:             "EN",
		AutoUpdateCheck:  true,
		QuickCheckState:  "ok",
		QuickCheckPingMs: 31,
		QuickCheckSeq:    7,
		UpdateState:      "downloading",
		UpdateProgress:   55,
		UpdateError:      "none",
		CoverFallbackIP:  "198.51.100.99",
	}
	if snap.LastPingMs != 42 || len(snap.PingHistory) != 3 || !snap.NextCheckAt.After(now) {
		t.Fatalf("unexpected ping/schedule fields: %+v", snap)
	}
	if snap.Failures != 1 || snap.FailThreshold != 3 || snap.PendingPassed != 9 || snap.PendingTotal != 10 || snap.PendingPingMs != 38 {
		t.Fatalf("unexpected failure/pending fields: %+v", snap)
	}
	if len(snap.Events) != 1 || snap.Events[0].Level != "warn" || snap.Version != "2.2.0" || snap.Lang != "EN" {
		t.Fatalf("unexpected event/meta fields: %+v", snap)
	}
	if !snap.AutoUpdateCheck || snap.QuickCheckState != "ok" || snap.QuickCheckPingMs != 31 || snap.QuickCheckSeq != 7 {
		t.Fatalf("unexpected quick check / auto-update fields: %+v", snap)
	}
	if snap.UpdateState != "downloading" || snap.UpdateProgress != 55 || snap.UpdateError != "none" || snap.CoverFallbackIP != "198.51.100.99" {
		t.Fatalf("unexpected update / fallback fields: %+v", snap)
	}

	opts := RunOptions{
		FlyoutFactory: func(_ uintptr) Flyout { return noopFlyout{} },
		OpenOnStart:   true,
	}
	if !opts.OpenOnStart || opts.FlyoutFactory(0) == nil {
		t.Fatalf("unexpected RunOptions: %+v", opts)
	}
}

func TestFormatChoiceLabelNoPing(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangRU} {
		i18n.Set(lang)
		gotZero := formatChoiceLabel(IPChoice{IP: "198.51.100.5", Passed: 10, Total: 12, PingMs: 0, Working: true}, true)
		wantZero := "🏆 198.51.100.5 — 10/12, —"
		if gotZero != wantZero {
			t.Errorf("%s PingMs=0: got %q, want %q", lang, gotZero, wantZero)
		}
		gotNeg := formatChoiceLabel(IPChoice{IP: "198.51.100.6", Passed: 9, Total: 12, PingMs: -3, Working: true, HasCovers: true}, false)
		wantNeg := "198.51.100.6 — 9/12, — ✅"
		if gotNeg != wantNeg {
			t.Errorf("%s PingMs=-3: got %q, want %q", lang, gotNeg, wantNeg)
		}
		gotPos := formatChoiceLabel(IPChoice{IP: "198.51.100.7", Passed: 11, Total: 12, PingMs: 42, Working: true}, false)
		if strings.Contains(gotPos, ", —") || !strings.Contains(gotPos, "42") {
			t.Errorf("%s PingMs=42: unexpected label %q", lang, gotPos)
		}
		gotDirty := formatChoiceLabel(IPChoice{IP: "198.51.100.8\r\n", Passed: 11, Total: 12, PingMs: 42, Working: true}, false)
		if strings.ContainsAny(gotDirty, "\r\n") {
			t.Errorf("%s formatChoiceLabel leaked newline: %q", lang, gotDirty)
		}
	}
}
