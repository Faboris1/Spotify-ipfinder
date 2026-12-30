package tray

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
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
func (f *fakeBackend) Elevate()             { f.calls = append(f.calls, "elevate") }
func (f *fakeBackend) CheckUpdate()         { f.calls = append(f.calls, "update") }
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
	upd, ok := findItemByID(menu, CmdCheckUpdate)
	if !ok || upd.Label != "Доступна v2.1.0" {
		t.Errorf("expected update label with tag, got %+v", upd)
	}
	autostart, ok := findItemByID(menu, CmdToggleAutostart)
	if !ok || !autostart.Checked {
		t.Errorf("expected checked autostart item, got %+v", autostart)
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
		{CmdElevate, "elevate"},
		{CmdCheckUpdate, "update"},
		{CmdOpenDataDir, "datadir"},
		{CmdOpenLog, "log"},
		{CmdQuit, "quit"},
	}
	for _, tc := range static {
		if !DispatchCommand(tc.id, snap, fb) {
			t.Errorf("DispatchCommand(%d) returned false", tc.id)
		}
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
