package ui

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestLangModelNavigationAndHotkeys(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangRU)

	m := newLangModel(Theme{Color: false, Animate: true}, "Spotify-ipfinder", "v2.1.0")
	if m.Init() != nil {
		t.Error("expected nil Init cmd")
	}
	if m.cursor != 0 {
		t.Fatalf("initial cursor in RU = %d, want 0", m.cursor)
	}
	view := m.View()
	if strings.ContainsRune(view, '\x1b') {
		t.Errorf("plain lang View contains ESC: %q", view)
	}
	for _, want := range []string{"Выберите язык / Choose language", "[1]", "Русский", "[2]", "English", "❯"} {
		if !strings.Contains(view, want) {
			t.Errorf("lang View missing %q:\n%s", want, view)
		}
	}

	// Wrap up -> EN, wrap down -> RU, j -> EN, k -> RU.
	next, _ := m.Update(keyType(tea.KeyUp))
	m = next.(langModel)
	if m.cursor != 1 {
		t.Errorf("up wrap cursor = %d, want 1", m.cursor)
	}
	next, _ = m.Update(keyType(tea.KeyDown))
	m = next.(langModel)
	if m.cursor != 0 {
		t.Errorf("down wrap cursor = %d, want 0", m.cursor)
	}
	next, _ = m.Update(keyRunes('j'))
	m = next.(langModel)
	if m.cursor != 1 {
		t.Errorf("j cursor = %d, want 1", m.cursor)
	}
	next, _ = m.Update(keyRunes('k'))
	m = next.(langModel)
	if m.cursor != 0 {
		t.Errorf("k cursor = %d, want 0", m.cursor)
	}

	// Direct hotkeys 1 and 2.
	next, cmd := m.Update(keyRunes('2'))
	got := next.(langModel)
	if cmd == nil || !got.done || got.cancelled || got.selected != i18n.LangEN {
		t.Errorf("hotkey 2 failed: %+v cmd=%v", got, cmd)
	}
	if !strings.Contains(got.View(), "Language saved: English") {
		t.Errorf("saved EN view unexpected: %q", got.View())
	}

	next, cmd = newLangModel(Theme{Color: true}, "App", "v2.1.0").Update(keyRunes('1'))
	got = next.(langModel)
	if cmd == nil || got.selected != i18n.LangRU {
		t.Errorf("hotkey 1 failed: %+v cmd=%v", got, cmd)
	}
	if !strings.Contains(StripANSI(got.View()), "Язык сохранён: Русский") {
		t.Errorf("saved RU view unexpected: %q", StripANSI(got.View()))
	}

	// Enter confirms focused item; initial cursor in EN mode is 1.
	i18n.Set(i18n.LangEN)
	enModel := newLangModel(Theme{Color: false}, "App", "v2.1.0")
	if enModel.cursor != 1 {
		t.Fatalf("initial cursor in EN = %d, want 1", enModel.cursor)
	}
	next, cmd = enModel.Update(keyType(tea.KeyEnter))
	got = next.(langModel)
	if cmd == nil || got.selected != i18n.LangEN {
		t.Errorf("enter in EN failed: %+v cmd=%v", got, cmd)
	}

	// Cancel keys return cancelled.
	for _, msg := range []tea.KeyMsg{keyRunes('q'), keyType(tea.KeyEsc), keyType(tea.KeyCtrlC)} {
		cm := newLangModel(Theme{}, "App", "v2.1.0")
		next, cmd = cm.Update(msg)
		got = next.(langModel)
		if cmd == nil || !got.cancelled || !got.done {
			t.Errorf("cancel %v failed: %+v cmd=%v", msg, got, cmd)
		}
		if !strings.Contains(got.View(), "cancelled") {
			t.Errorf("cancelled EN view missing 'cancelled': %q", got.View())
		}
	}

	// Non-key message is ignored.
	unchanged, cmd := enModel.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if cmd != nil || unchanged.(langModel).cursor != 1 {
		t.Errorf("non-key msg should be no-op")
	}
}

func TestRunLanguagePickerPlainAndAnimated(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangRU)

	cases := []struct {
		name    string
		input   string
		want    i18n.Lang
		wantErr error
	}{
		{"pick_1", "1\n", i18n.LangRU, nil},
		{"pick_2", "2\n", i18n.LangEN, nil},
		{"pick_en_name", "english\n", i18n.LangEN, nil},
		{"pick_ru_name", "русский\n", i18n.LangRU, nil},
		{"empty_keeps_current", "\n", i18n.LangRU, nil},
		{"eof_no_newline_valid", "2", i18n.LangEN, nil},
		{"eof_empty", "", "", ErrCancelled},
		{"cancel_q", "q\n", "", ErrCancelled},
		{"cancel_esc", "esc\n", "", ErrCancelled},
		{"invalid_then_valid", "9\n2\n", i18n.LangEN, nil},
		{"invalid_exhausted", "9\n8\n7\n", "", ErrCancelled},
		{"invalid_then_eof", "9", "", ErrCancelled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			got, err := RunLanguagePicker(context.Background(), strings.NewReader(tc.input), &buf, Theme{Color: false, Animate: false}, "Spotify-ipfinder", "v2.1.0")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("lang = %q, want %q", got, tc.want)
			}
			if strings.ContainsRune(buf.String(), '\x1b') {
				t.Errorf("plain picker leaked ESC: %q", buf.String())
			}
		})
	}

	if _, err := RunLanguagePicker(context.Background(), nil, &bytes.Buffer{}, Theme{}, "App", "v2.1.0"); !errors.Is(err, ErrCancelled) {
		t.Errorf("nil reader err = %v, want ErrCancelled", err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RunLanguagePicker(cancelCtx, strings.NewReader("2\n"), &bytes.Buffer{}, Theme{}, "App", "v2.1.0"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled ctx err = %v, want context.Canceled", err)
	}

	// Animated inline picker (hotkey '2' and cancel 'q').
	var out bytes.Buffer
	got, err := RunLanguagePicker(context.Background(), strings.NewReader("2"), &out, Theme{Color: true, Animate: true}, "App", "v2.1.0")
	if err != nil || got != i18n.LangEN {
		t.Fatalf("animated pick 2: got=%q err=%v", got, err)
	}
	out.Reset()
	if _, err := RunLanguagePicker(context.Background(), strings.NewReader("q"), &out, Theme{Color: true, Animate: true}, "App", "v2.1.0"); !errors.Is(err, ErrCancelled) {
		t.Fatalf("animated cancel q: err=%v, want ErrCancelled", err)
	}
}

func TestLocalizedUIAlignmentAndNoEscape(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	baseTime := time.Date(2026, 12, 30, 14, 15, 16, 0, time.UTC)

	for _, lang := range []i18n.Lang{i18n.LangRU, i18n.LangEN} {
		t.Run(string(lang), func(t *testing.T) {
			i18n.Set(lang)

			// FormatWorkingTable exact 64-col width in plain and color.
			for _, color := range []bool{false, true} {
				th := Theme{Color: color}
				for _, sel := range []int{-1, 0, 2} {
					tbl := FormatWorkingTable(th, sampleRows(), 15, sel)
					assertWidth64(t, string(lang)+"_table", tbl)
					if !color && strings.ContainsRune(tbl, '\x1b') {
						t.Errorf("plain table leaked ESC in %s", lang)
					}
				}
				empty := FormatWorkingTable(th, nil, 15, -1)
				assertWidth64(t, string(lang)+"_empty_table", empty)
			}

			// RenderDoctor <= 64 visible cols in plain and color, zero ESC in plain.
			rep := doctor.Report{
				HostsStatus: hosts.Status{
					Active:        true,
					IP:            "104.199.64.18",
					Domains:       []string{"open.spotify.com", "misc.scdn.co"},
					HasLikedCover: true,
				},
				LiveChecked:     true,
				LiveOK:          true,
				LivePing:        42 * time.Millisecond,
				IPv6:            doctor.IPv6Status{HasGlobal: true, LeakWarning: true, SpotifyRecords: []string{"2600::1"}},
				Conflicts:       []hosts.Conflict{{Line: 5, IP: "1.1.1.1", Host: "open.spotify.com"}},
				DataDir:         `C:\Users\Example\AppData\Local\Spotify-ipfinder\Data\Subdir`,
				DataDirWritable: false,
				SpotifyPath:     `C:\Users\Example\AppData\Roaming\Spotify\Spotify.exe`,
				LatestVersion:   "v2.2.0-rc.12345678901234567890",
				UpdateAvailable: true,
				ReleaseURL:      "https://github.com/Faboris1/Spotify-ipfinder/releases/tag/v2.2.0",
			}
			for _, color := range []bool{false, true} {
				var buf bytes.Buffer
				RenderDoctor(&buf, Theme{Color: color}, rep)
				out := buf.String()
				if !color && strings.ContainsRune(out, '\x1b') {
					t.Errorf("plain doctor leaked ESC in %s", lang)
				}
				for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
					if w := VisibleWidth(line); w > layoutWidth {
						t.Errorf("%s doctor line %d width=%d > %d: %q", lang, i, w, layoutWidth, StripANSI(line))
					}
				}
			}

			// watchModel.View() <= 64 visible cols in plain and color, zero ESC in plain.
			snap := watchdog.Snapshot{
				State:         watchdog.StateNeedsApply,
				ActiveIP:      "104.199.64.18",
				HasCovers:     true,
				LastPingMs:    54,
				PingHistory:   []int{40, 55, 120, 240},
				NextCheckAt:   baseTime.Add(95 * time.Second),
				Failures:      2,
				FailThreshold: 3,
				PendingApply:  &watchdog.PendingApply{IP: "104.199.65.1", PassedCount: 9, TotalDomains: 10},
				Events:        []watchdog.Event{{At: baseTime, Level: "ok", Message: "healthy"}},
			}
			for _, color := range []bool{false, true} {
				wm := newWatchModel(Theme{Color: color, Animate: true}, func() watchdog.Snapshot { return snap }, nil)
				wm.now = baseTime
				wv := wm.View()
				if !color && strings.ContainsRune(wv, '\x1b') {
					t.Errorf("plain watch leaked ESC in %s", lang)
				}
				for i, line := range strings.Split(strings.TrimSuffix(wv, "\n"), "\n") {
					if w := VisibleWidth(line); w > layoutWidth {
						t.Errorf("%s watch line %d width=%d > %d: %q", lang, i, w, layoutWidth, StripANSI(line))
					}
				}
			}

			// Confirm/Menu/Select/Status/PermissionNotice zero ESC in plain mode.
			var buf bytes.Buffer
			RenderHeader(&buf, Theme{}, "App", "v2.1.0", "")
			RenderStatus(&buf, Theme{}, StatusInfo{Active: true, IP: "1.2.3.4", DomainCount: 10, HasLikedCover: true, HasOrigBackup: true, SpotifyRunning: true, SavedIPCount: 5})
			RenderPermissionNotice(&buf, Theme{}, "")
			RenderSelectPrompt(&buf, Theme{}, 5)
			buf.WriteString(newMenuModel(Theme{}, "App", "v2.1.0", "", sampleMenuItems()).View())
			buf.WriteString(newSelectModel(Theme{}, sampleRows(), 15).View())
			buf.WriteString(newConfirmModel(Theme{}, "Restart?", true).View())
			if strings.ContainsRune(buf.String(), '\x1b') {
				t.Errorf("plain %s views leaked ESC", lang)
			}
		})
	}

	// Spot-check English labels explicitly.
	i18n.Set(i18n.LangEN)
	if tbl := FormatWorkingTable(Theme{}, sampleRows(), 15, -1); !strings.Contains(tbl, "Working IPs (5)") || !strings.Contains(tbl, "IP Address") || !strings.Contains(tbl, "🏆 Best") || !strings.Contains(tbl, "<1 ms") {
		t.Errorf("EN table missing expected strings:\n%s", tbl)
	}
	if got := newMenuModel(Theme{}, "App", "v2.1.0", "", []MenuItem{{Key: "1", Title: "One"}}).View(); !strings.Contains(got, "1–6 quick select") {
		t.Errorf("EN menu missing 1–6 footer:\n%s", got)
	}
	if got := newSelectModel(Theme{}, sampleRows(), 15).View(); !strings.Contains(got, "Esc cancel") {
		t.Errorf("EN select missing hint:\n%s", got)
	}
	if got := newConfirmModel(Theme{}, "Restart?", true).View(); !strings.Contains(got, "[ Yes ]") || !strings.Contains(got, "[ No ]") {
		t.Errorf("EN confirm missing pills:\n%s", got)
	}
}
