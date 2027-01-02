package ui

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestRenderDoctorBranches(t *testing.T) {
	t.Run("healthy color", func(t *testing.T) {
		var buf bytes.Buffer
		rep := doctor.Report{
			HostsStatus: hosts.Status{
				Active:        true,
				IP:            "104.199.64.18",
				Domains:       []string{"open.spotify.com", "misc.scdn.co"},
				HasLikedCover: true,
			},
			LiveChecked:        true,
			LiveOK:             true,
			LivePing:           42 * time.Millisecond,
			IPv6:               doctor.IPv6Status{},
			IsAdmin:            true,
			AutostartInstalled: true,
			SpotifyRunning:     true,
			SpotifyPath:        `C:\Spotify\Spotify.exe`,
			DataDir:            `C:\Data`,
			DataDirWritable:    true,
			SavedIPCount:       12,
			CurrentVersion:     "v2.0.0",
			LatestVersion:      "v2.0.0",
		}
		RenderDoctor(&buf, Theme{Color: true}, rep)
		raw := buf.String()
		plain := StripANSI(raw)
		for _, want := range []string{
			"104.199.64.18",
			"Работает",
			"42 мс",
			"misc.scdn.co",
			"Утечек IPv6 не обнаружено",
			"Конфликтов нет",
			"Включена",
			"Запущен",
			"доступен для записи",
			"12 IP в ips.txt",
			"Актуальная версия (v2.0.0)",
		} {
			if !strings.Contains(plain, want) {
				t.Errorf("missing %q in:\n%s", want, plain)
			}
		}
		if strings.Contains(plain, "\u2714") {
			t.Errorf("must not contain U+2714:\n%s", plain)
		}
	})

	t.Run("ipv6 leak conflicts update available non-writable", func(t *testing.T) {
		var buf bytes.Buffer
		rep := doctor.Report{
			HostsStatus: hosts.Status{Active: true, IP: "10.0.0.1", Domains: []string{"a"}},
			LiveChecked: true,
			LiveOK:      false,
			Conflicts: []hosts.Conflict{
				{Line: 5, IP: "1.1.1.1", Host: "open.spotify.com"},
				{Line: 6, IP: "2.2.2.2", Host: "a.com"},
				{Line: 7, IP: "3.3.3.3", Host: "b.com"},
				{Line: 8, IP: "4.4.4.4", Host: "c.com"},
				{Line: 9, IP: "5.5.5.5", Host: "d.com"},
			},
			IPv6: doctor.IPv6Status{
				HasGlobal:      true,
				LeakWarning:    true,
				SpotifyRecords: []string{"2600::1", "2600::2", "2600::3", "2600::4", "2600::5"},
			},
			DataDir:         `C:\Very\Long\Nested\Directory\Path\For\Spotify\IP\Finder\Data\Folder\Inside\AppData`,
			DataDirWritable: false,
			SpotifyPath:     `C:\Users\Example\AppData\Roaming\Spotify\Subfolder\Deep\Path\Spotify.exe`,
			LatestVersion:   "v2.1.0",
			UpdateAvailable: true,
			ReleaseURL:      "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.1.0",
		}
		RenderDoctor(&buf, Theme{Color: false}, rep)
		out := buf.String()
		if strings.ContainsRune(out, '\x1b') {
			t.Fatalf("Color:false output contains ESC:\n%q", out)
		}
		if strings.Contains(out, "\u2714") {
			t.Fatalf("must not contain U+2714:\n%s", out)
		}
		for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			if w := VisibleWidth(line); w > layoutWidth {
				t.Errorf("line %d exceeds %d cols (%d): %q", i, layoutWidth, w, line)
			}
		}
		for _, want := range []string{
			"❌ Недоступен",
			"Обнаружена утечка IPv6",
			"AAAA поверх IPv4 hosts",
			"2600::1",
			"+ ещё 1",
			"Найдено: 5",
			"стр. 5: 1.1.1.1 → open.spotify.com",
			"Выключена",
			"только чтение",
			"Доступна v2.1.0",
			"https://github.com/Faboris1/Spotify-ipfinder/releases/",
			"tag/v2.1.0",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
	})

	t.Run("global ipv6 no leak and update err and unchecked", func(t *testing.T) {
		var buf bytes.Buffer
		rep := doctor.Report{
			IPv6:           doctor.IPv6Status{HasGlobal: true},
			UpdateCheckErr: "connection\x1b[31m   timed out\x1b]0;pwn\x07 while dialing api.github.com because network is down",
		}
		RenderDoctor(&buf, Theme{Color: false}, rep)
		out := buf.String()
		if strings.ContainsRune(out, '\x1b') || strings.Contains(out, "pwn") {
			t.Fatalf("Color:false output leaked control/OSC sequence:\n%q", out)
		}
		for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			if w := VisibleWidth(line); w > layoutWidth {
				t.Errorf("line %d exceeds %d cols (%d): %q", i, layoutWidth, w, line)
			}
		}
		for _, want := range []string{
			"Не выполнялась",
			"Глобальный IPv6, AAAA в норме",
			"Не удалось проверить",
			"connection timed out",
			"…",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
	})

	t.Run("sanitizes ansi and wraps long versions", func(t *testing.T) {
		var buf bytes.Buffer
		rep := doctor.Report{
			LatestVersion:  "v9.9.9-" + strings.Repeat("alpha", 12) + "\x1b[31m\r\n",
			CurrentVersion: "v9.9.9-" + strings.Repeat("alpha", 12) + "\x1b[31m\r\n",
			SpotifyPath:    `C:\Path\` + "\x1b]0;evil\x07" + "Spotify.exe",
			DataDir:        `C:\Data\` + "\x9b31m" + "dir",
		}
		RenderDoctor(&buf, Theme{Color: false}, rep)
		out := buf.String()
		if strings.ContainsRune(out, '\x1b') || strings.Contains(out, "evil") || strings.Contains(out, "\u009b") {
			t.Fatalf("sanitization failed:\n%q", out)
		}
		for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			if w := VisibleWidth(line); w > layoutWidth {
				t.Errorf("line %d exceeds %d cols (%d): %q", i, layoutWidth, w, line)
			}
		}
	})

	t.Run("latest version without current and no update info", func(t *testing.T) {
		var b1, b2 bytes.Buffer
		RenderDoctor(&b1, Theme{Color: false}, doctor.Report{LatestVersion: "v2.0.1"})
		if !strings.Contains(b1.String(), "Актуальная версия (v2.0.1)") {
			t.Errorf("expected fallback to LatestVersion: %s", b1.String())
		}
		RenderDoctor(&b2, Theme{Color: false}, doctor.Report{})
		if !strings.Contains(b2.String(), "Не проверялось") {
			t.Errorf("expected unchecked update label: %s", b2.String())
		}
		if doctorAccentColor(doctor.Report{HostsStatus: hosts.Status{Active: true}, DataDirWritable: true}) != colorGreen {
			t.Errorf("expected green accent for healthy active report")
		}
		if doctorAccentColor(doctor.Report{DataDirWritable: true}) != colorMuted {
			t.Errorf("expected muted accent for inactive healthy report")
		}
		if doctorAccentColor(doctor.Report{DataDirWritable: true, HostsErr: "denied"}) != colorRed {
			t.Errorf("expected red accent when HostsErr is set")
		}
		for name, rep := range map[string]doctor.Report{
			"ConflictsErr": {DataDirWritable: true, ConflictsErr: "boom"},
			"LoadIPsErr":   {DataDirWritable: true, LoadIPsErr: "boom"},
			"AutostartErr": {DataDirWritable: true, AutostartErr: "boom"},
			"AddrErr":      {DataDirWritable: true, IPv6: doctor.IPv6Status{AddrErr: "boom"}},
			"LookupErrs":   {DataDirWritable: true, IPv6: doctor.IPv6Status{LookupErrs: []string{"boom"}}},
		} {
			if got := doctorAccentColor(rep); got != colorAmber {
				t.Errorf("%s: expected amber accent, got %v", name, got)
			}
		}
	})

	t.Run("report error fields sanitize wrap and never fake healthy", func(t *testing.T) {
		var buf bytes.Buffer
		rep := doctor.Report{
			HostsErr:        "access denied\x1b[31m\r\n" + strings.Repeat("path/segment/", 6),
			ConflictsErr:    "parse failed\x1b]0;evil\x07",
			LoadIPsErr:      "ips.txt unreadable\u009b31m",
			AutostartErr:    "schtasks error 5",
			DataDirWritable: true,
			IPv6: doctor.IPv6Status{
				HasGlobal: true,
				AddrErr:   "net.InterfaceAddrs failed",
				LookupErrs: []string{
					"open.spotify.com: timeout",
					"api.spotify.com: timeout",
					"audio-fa.scdn.co: timeout",
					"misc.scdn.co: timeout",
					"spclient.wg.spotify.com: timeout",
				},
			},
		}
		RenderDoctor(&buf, Theme{Color: false}, rep)
		out := buf.String()
		if strings.ContainsRune(out, '\x1b') || strings.Contains(out, "evil") || strings.Contains(out, "\u009b") {
			t.Fatalf("error fields leaked control/escape sequence:\n%q", out)
		}
		for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			if w := VisibleWidth(line); w > layoutWidth {
				t.Errorf("line %d exceeds %d cols (%d): %q", i, layoutWidth, w, line)
			}
		}
		for _, want := range []string{
			"❌ Ошибка чтения",
			"access denied",
			"Конфликты hosts",
			"parse failed",
			"ips.txt unreadable",
			"schtasks error 5",
			"Неполная проверка IPv6",
			"net.InterfaceAddrs failed",
			"open.spotify.com: timeout",
			"+ ещё 1 ошибок AAAA",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
		for _, forbidden := range []string{
			"Стандартный (не изменён)",
			"Конфликтов нет",
			"0 IP в ips.txt",
			"— Выключена",
			"Утечек IPv6 не обнаружено",
			"AAAA в норме",
		} {
			if strings.Contains(out, forbidden) {
				t.Errorf("must not show fake healthy text %q:\n%s", forbidden, out)
			}
		}
	})
}

func TestRenderSparkline(t *testing.T) {
	if got := RenderSparkline(Theme{Color: false}, nil, 10); got != "—" {
		t.Errorf("empty sparkline = %q, want —", got)
	}
	if got := RenderSparkline(Theme{Color: false}, []int{0, -5}, 10); got != "—" {
		t.Errorf("non-positive sparkline = %q, want —", got)
	}
	if got := RenderSparkline(Theme{Color: false}, []int{50}, 0); got != "" {
		t.Errorf("zero width sparkline = %q, want empty", got)
	}
	if got := RenderSparkline(Theme{Color: false}, []int{80}, 10); got != "▄" {
		t.Errorf("single value sparkline = %q, want ▄", got)
	}

	asc := RenderSparkline(Theme{Color: false}, []int{10, 50, 120, 180, 250, 400}, 4)
	if len([]rune(asc)) != 4 {
		t.Fatalf("expected truncated width 4, got %q", asc)
	}
	if asc != "▁▂▄█" {
		t.Errorf("unexpected ascending sparkline: %q", asc)
	}

	colored := RenderSparkline(Theme{Color: true}, []int{50, 150, 260}, 10)
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("expected ANSI codes in colored sparkline: %q", colored)
	}
	if !strings.Contains(colored, "38;2;30;215;96") || !strings.Contains(colored, "38;2;179;179;179") || !strings.Contains(colored, "38;2;245;158;11") {
		t.Errorf("missing expected threshold RGB colors in sparkline: %q", colored)
	}
}

func TestWatchModelLifecycleAndViews(t *testing.T) {
	baseTime := time.Date(2026, 12, 30, 14, 15, 16, 0, time.UTC)
	snap := watchdog.Snapshot{
		State:           watchdog.StateOK,
		ActiveIP:        "104.199.64.18",
		HasCovers:       true,
		LastPingMs:      54,
		WatchdogEnabled: true,
		PingHistory:     []int{40, 55, 120, 240},
		NextCheckAt:     baseTime.Add(95 * time.Second),
		Failures:        2,
		FailThreshold:   3,
		PendingApply: &watchdog.PendingApply{
			IP:           "104.199.65.1",
			PassedCount:  9,
			TotalDomains: 10,
		},
		Events: []watchdog.Event{
			{At: baseTime, Level: "info", Message: "event 1"},
			{At: baseTime, Level: "ok", Message: "event 2"},
			{At: baseTime, Level: "warn", Message: "event 3"},
			{At: baseTime, Level: "error", Message: "event 4"},
			{At: baseTime, Level: "ok", Message: "event 5"},
			{At: baseTime, Level: "info", Message: "event 6"},
			{At: baseTime, Level: "ok", Message: "event 7 very long message that should be truncated cleanly inside the card width"},
		},
	}

	var mu sync.Mutex
	var actions []string
	m := newWatchModel(Theme{Color: true, Animate: true}, func() watchdog.Snapshot {
		return snap
	}, func(a string) {
		mu.Lock()
		actions = append(actions, a)
		mu.Unlock()
	})
	m.now = baseTime

	if m.Init() == nil {
		t.Fatal("Init() must schedule tick cmd")
	}

	// Verify 64-col exact box alignment with color enabled.
	coloredView := m.View()
	for i, line := range strings.Split(strings.TrimSuffix(coloredView, "\n"), "\n") {
		if strings.HasPrefix(StripANSI(line), "  r проверить") {
			continue
		}
		if w := VisibleWidth(line); w != layoutWidth {
			t.Errorf("line %d width=%d want %d: %q", i, w, layoutWidth, StripANSI(line))
		}
	}
	plain := StripANSI(coloredView)
	for _, want := range []string{
		"104.199.64.18",
		"54 мс",
		"через 1м 35с",
		"Сбоев: 2/3",
		"Ожидает применения: 104.199.65.1 (9/10)",
		"event 7",
		"r проверить",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in watch view:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "event 1") {
		t.Errorf("expected oldest event beyond limit 6 to be omitted:\n%s", plain)
	}
	if strings.Contains(plain, "\u2714") {
		t.Errorf("must not contain U+2714:\n%s", plain)
	}

	// Tick updates now and re-pulls snapshot.
	next, cmd := m.Update(watchTickMsg(baseTime.Add(30 * time.Second)))
	m = next.(watchModel)
	if cmd == nil {
		t.Fatal("tick must reschedule")
	}

	// Action hotkeys r/R, l/L, p/P, s/S.
	for _, tc := range []struct {
		key  rune
		want string
	}{
		{'r', "scan"},
		{'R', "scan"},
		{'l', "light"},
		{'L', "light"},
		{'p', "pause"},
		{'P', "pause"},
		{'s', "spotify"},
		{'S', "spotify"},
	} {
		next, cmd = m.Update(keyRunes(tc.key))
		m = next.(watchModel)
		if cmd == nil {
			t.Fatalf("key %q returned nil cmd", tc.key)
		}
		msg := cmd()
		done, ok := msg.(watchActionDoneMsg)
		if !ok || done.action != tc.want {
			t.Fatalf("key %q produced %#v, want action %q", tc.key, msg, tc.want)
		}
		next, _ = m.Update(msg)
		m = next.(watchModel)
	}
	mu.Lock()
	gotActions := strings.Join(actions, ",")
	mu.Unlock()
	if gotActions != "scan,scan,light,light,pause,pause,spotify,spotify" {
		t.Errorf("actions=%q, want scan,scan,light,light,pause,pause,spotify,spotify", gotActions)
	}

	// Quit keys including uppercase Q.
	for _, km := range []tea.KeyMsg{keyRunes('q'), keyRunes('Q'), keyType(tea.KeyEsc), keyType(tea.KeyCtrlC)} {
		qm := newWatchModel(Theme{}, nil, nil)
		res, qcmd := qm.Update(km)
		if qcmd == nil || !res.(watchModel).quitting {
			t.Errorf("key %v did not quit cleanly", km)
		}
		if res.(watchModel).Update(watchTickMsg(time.Now())); res.(watchModel).quitting {
			// tick after quitting returns nil cmd
			_, tcmd := res.(watchModel).Update(watchTickMsg(time.Now()))
			if tcmd != nil {
				t.Errorf("tick after quit should not reschedule")
			}
		}
	}

	// Nil onAction returns nil cmd safely.
	nilAct := newWatchModel(Theme{}, nil, nil)
	if _, acmd := nilAct.Update(keyRunes('r')); acmd != nil {
		t.Errorf("expected nil cmd when onAction is nil")
	}
}

func TestWatchStateBadgesAndCountdowns(t *testing.T) {
	now := time.Now()
	states := []watchdog.State{
		watchdog.StateStarting,
		watchdog.StateOK,
		watchdog.StateScanning,
		watchdog.StateSuspect,
		watchdog.StateNeedsApply,
		watchdog.StateOffline,
		watchdog.StatePaused,
		watchdog.StateCooldown,
		watchdog.StateError,
	}
	for _, st := range states {
		out := renderWatchCard(Theme{Color: false}, watchdog.Snapshot{State: st}, now, false)
		if strings.ContainsRune(out, '\x1b') {
			t.Errorf("state %s leaked ESC in ASCII mode", st)
		}
	}
	if got := formatWatchCountdown(watchdog.Snapshot{ManualPaused: true}, now); got != "на паузе" {
		t.Errorf("paused countdown = %q", got)
	}
	if got := formatWatchCountdown(watchdog.Snapshot{WatchdogEnabled: false, NextCheckAt: now.Add(30 * time.Second)}, now); got != "на паузе" {
		t.Errorf("disabled countdown = %q", got)
	}
	if got := formatWatchCountdown(watchdog.Snapshot{WatchdogEnabled: true, NextCheckAt: now.Add(-time.Second)}, now); got != "сейчас" {
		t.Errorf("past countdown = %q", got)
	}
	if got := formatWatchCountdown(watchdog.Snapshot{WatchdogEnabled: true, NextCheckAt: now.Add(200 * time.Millisecond)}, now); got != "сейчас" {
		t.Errorf("sub-500ms countdown = %q", got)
	}
	if got := formatWatchCountdown(watchdog.Snapshot{WatchdogEnabled: true, NextCheckAt: now.Add(45 * time.Second)}, now); got != "через 45с" {
		t.Errorf("sec countdown = %q", got)
	}
	if got := formatWatchCountdown(watchdog.Snapshot{WatchdogEnabled: true, NextCheckAt: now.Add(2 * time.Minute)}, now); got != "через 2м" {
		t.Errorf("exact min countdown = %q", got)
	}
}

func TestRunWatchDashboardNonAnimated(t *testing.T) {
	var buf bytes.Buffer
	snap := watchdog.Snapshot{
		State:      watchdog.StateOK,
		ActiveIP:   "1.2.3.4",
		HasCovers:  true,
		LastPingMs: 33,
	}
	err := RunWatchDashboard(context.Background(), nil, &buf, Theme{Color: false, Animate: false}, func() watchdog.Snapshot {
		return snap
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := buf.String()
	if strings.ContainsRune(out, '\x1b') {
		t.Fatalf("non-animated output contains ESC:\n%q", out)
	}
	if !strings.Contains(out, "1.2.3.4") || !strings.Contains(out, "33 мс") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestSanitizeTextAndMenuFooter(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"cyrillic preserved", "Привет, Spotify! ✅", "Привет, Spotify! ✅"},
		{"csi stripped", "ok\x1b[31;1mred\x1b[0m!", "okred!"},
		{"osc bel stripped", "a\x1b]0;title\x07b", "ab"},
		{"osc st stripped", "a\x1b]8;;https://evil\x1b\\b", "ab"},
		{"c1 csi and osc", "a\u009b31mb\u009d0;t\u009cc", "abc"},
		{"c0 del c1 controls", "x\x00\x01\r\n\t\x1f\x7f\u0080\u0085\u0097y", "xy"},
		{"unterminated esc", "abc\x1b", "abc"},
		{"2-byte esc", "a\x1bMb", "ab"},
		{"dcs sos pm apc", "a\x1bP1\x1b\\b\x1bX2\x1b\\c\x1b^3\x1b\\d\x1b_4\x1b\\e", "abcde"},
		{"c1 string seqs", "a\u00901\u009cb\u00982\u009cc\u009e3\u009cd\u009f4\u009ce", "abcde"},
		{"nf sequence", "a\x1b(Bb", "ab"},
		{"embedded esc in csi", "a\x1b[31\x1b[0mb", "ab"},
		{"unicode line sep and bidi", "a\u2028\u2029\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069b", "ab"},
		{"cyrillic clean", "Привет, мир! 123 — обложки ✅", "Привет, мир! 123 — обложки ✅"},
	}
	for _, tc := range cases {
		if got := SanitizeText(tc.in); got != tc.want {
			t.Errorf("%s: SanitizeText(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}

	ev := watchdog.Event{
		At:      time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		Level:   "info",
		Message: "line1\x1b[31m\nline2\x1b]0;bad\x07!",
	}
	card := renderWatchCard(Theme{Color: false}, watchdog.Snapshot{Events: []watchdog.Event{ev}}, ev.At, false)
	if strings.ContainsRune(card, '\x1b') || strings.Contains(card, "bad") {
		t.Fatalf("watch event leaked escape/OSC:\n%q", card)
	}
	if !strings.Contains(card, "line1 line2!") {
		t.Fatalf("expected sanitized single-line watch event:\n%q", card)
	}

	mm := newMenuModel(Theme{Color: false}, "App", "v2.0.1", "ok", []MenuItem{{Key: "1", Title: "One"}})
	if !strings.Contains(mm.View(), "1–6 быстрый выбор") {
		t.Fatalf("expected updated menu footer '1–6 быстрый выбор', got:\n%s", mm.View())
	}

	if got := wrapVisible("", 10); got != nil {
		t.Errorf("wrapVisible empty = %v, want nil", got)
	}
	if got := wrapVisible("abc", 0); len(got) != 1 || got[0] != "abc" {
		t.Errorf("wrapVisible zero width = %v", got)
	}
	hard := wrapVisible(strings.Repeat("x", 10), 4)
	if len(hard) != 3 || hard[0] != "xxxx" || hard[1] != "xxxx" || hard[2] != "xx" {
		t.Errorf("unexpected hard wrap: %v", hard)
	}
	trimmed := wrapVisible("abc   ", 10)
	if len(trimmed) != 1 || trimmed[0] != "abc" {
		t.Errorf("wrapVisible trailing spaces = %q, want [\"abc\"]", trimmed)
	}
	spacesOnly := wrapVisible("     ", 3)
	if len(spacesOnly) != 0 {
		t.Errorf("wrapVisible spaces-only = %q, want empty", spacesOnly)
	}
}

func TestRunWatchDashboardAnimatedQuit(t *testing.T) {
	var buf bytes.Buffer
	in := strings.NewReader("q")
	err := RunWatchDashboard(context.Background(), in, &buf, Theme{Color: true, Animate: true}, nil, nil)
	if err != nil {
		t.Fatalf("animated dashboard quit failed: %v", err)
	}
	if !strings.Contains(StripANSI(buf.String()), i18n.T("ui.watch.title")) {
		t.Errorf("expected dashboard card in output: %q", StripANSI(buf.String()))
	}
}

func TestWatchCardErrorStateWidth64(t *testing.T) {
	origLang := i18n.Current()
	t.Cleanup(func() { i18n.Set(origLang) })

	now := time.Date(2026, 12, 30, 14, 15, 16, 0, time.UTC)
	cases := []struct {
		lang      i18n.Lang
		wantState string
		msg       string
	}{
		{i18n.LangRU, "❌ Ошибка", "Ошибка подключения к Spotify API: превышено время ожидания ответа сервера"},
		{i18n.LangEN, "❌ Error", "Failed connecting to Spotify API: request timed out waiting for remote endpoint"},
	}

	for _, tc := range cases {
		for _, color := range []bool{false, true} {
			name := string(tc.lang) + map[bool]string{false: "_plain", true: "_color"}[color]
			t.Run(name, func(t *testing.T) {
				i18n.Set(tc.lang)
				snap := watchdog.Snapshot{
					State:    watchdog.StateError,
					ActiveIP: "104.199.64.18",
					Events:   []watchdog.Event{{At: now, Level: "err", Message: tc.msg}},
				}
				out := renderWatchCard(Theme{Color: color}, snap, now, false)
				assertWidth64(t, name, out)
				plain := StripANSI(out)
				if !strings.Contains(plain, tc.wantState) || strings.Count(plain, "❌") < 2 {
					t.Errorf("expected %q and two ❌ icons in:\n%s", tc.wantState, plain)
				}
				if strings.Contains(plain, "\u2716") || strings.Contains(plain, "\ufe0f") {
					t.Errorf("must not contain U+2716 or U+FE0F in:\n%s", plain)
				}
				if !color && strings.ContainsRune(out, '\x1b') {
					t.Errorf("plain output leaked ESC:\n%q", out)
				}
			})
		}
	}
}

func TestRenderDoctorErrorIconsRUEN(t *testing.T) {
	origLang := i18n.Current()
	t.Cleanup(func() { i18n.Set(origLang) })

	cases := []struct {
		lang      i18n.Lang
		wantHosts string
		wantLive  string
	}{
		{i18n.LangRU, "❌ Ошибка чтения", "❌ Недоступен"},
		{i18n.LangEN, "❌ Read error", "❌ Unreachable"},
	}

	for _, tc := range cases {
		i18n.Set(tc.lang)
		var buf bytes.Buffer
		RenderDoctor(&buf, Theme{Color: false}, doctor.Report{
			HostsErr:    "permission denied",
			LiveChecked: true,
			LiveOK:      false,
		})
		out := buf.String()
		if !strings.Contains(out, tc.wantHosts) || !strings.Contains(out, tc.wantLive) {
			t.Errorf("%s: expected %q and %q in:\n%s", tc.lang, tc.wantHosts, tc.wantLive, out)
		}
		if strings.Contains(out, "\u2716") || strings.Contains(out, "\ufe0f") {
			t.Errorf("%s: must not contain U+2716 or U+FE0F in:\n%s", tc.lang, out)
		}
		for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			if w := VisibleWidth(line); w > layoutWidth {
				t.Errorf("%s line %d width %d > %d: %q", tc.lang, i, w, layoutWidth, line)
			}
		}
	}
}

func TestAbbreviateUserProfile(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\Alice`)
	cases := []struct {
		in   string
		want string
	}{
		{`C:\Users\Alice`, `~`},
		{`C:\Users\Alice\AppData\Local\Spotify-ipfinder`, `~\AppData\Local\Spotify-ipfinder`},
		{`c:\users\alice/foo`, `~/foo`},
		{`C:\Users\Alice2\foo`, `C:\Users\Alice2\foo`},
		{`D:\Data`, `D:\Data`},
		{"", ""},
	}
	for _, tc := range cases {
		if got := abbreviateUserProfile(tc.in); got != tc.want {
			t.Errorf("abbreviateUserProfile(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}
