package ui

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func TestStripANSIAndVisibleWidth(t *testing.T) {
	color := Theme{Color: true}
	tests := []struct {
		name string
		in   string
		want int
	}{
		{name: "empty", in: "", want: 0},
		{name: "ascii", in: "hello", want: 5},
		{name: "cyrillic", in: "Рабочие IP", want: 10},
		{name: "symbols and box", in: "╭─●✔✖›┃▲│╰╯█░─", want: 14},
		{name: "trophy emoji best", in: color.BrightGreen("🏆 Лучший"), want: 9},
		{name: "check emoji", in: "✅", want: 2},
		{name: "cross emoji", in: "❌", want: 2},
		{name: "chevron", in: "❯", want: 1},
		{name: "nested colors", in: color.BoldWhite("v1.2.0") + " " + color.Secondary("привет"), want: 13},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := VisibleWidth(tt.in); got != tt.want {
				t.Errorf("VisibleWidth(%q) = %d; want %d (stripped=%q)", tt.in, got, tt.want, StripANSI(tt.in))
			}
		})
	}

	if got := StripANSI("\x1b[2K\r\x1b[38;2;29;185;84m●\x1b[0m ok"); got != "\r● ok" {
		t.Errorf("StripANSI = %q; want %q", got, "\r● ok")
	}
	if got := StripANSI("a\x1b]0;title\x07b\x1b]8;;https://e.x\x1b\\c\u009b31md\x1bMe"); got != "abcde" {
		t.Errorf("StripANSI OSC/C1/2-byte = %q; want %q", got, "abcde")
	}
	if got := StripANSI("a\x1bPdcs\x1b\\b\x1bXsos\x1b\\c\x1b^pm\x1b\\d\x1b_apc\x1b\\e\x1b(Bf\x1b[31\x1b[0mg"); got != "abcdefg" {
		t.Errorf("StripANSI DCS/SOS/PM/APC/nF/embedded-ESC = %q; want %q", got, "abcdefg")
	}
	if got := StripANSI("a\u0090dcs\u009cb\u0098sos\u009cc\u009epm\u009cd\u009fapc\u009ce"); got != "abcde" {
		t.Errorf("StripANSI C1 string seqs = %q; want %q", got, "abcde")
	}
	if got := StripANSI("plain"); got != "plain" {
		t.Errorf("StripANSI(plain) = %q; want %q", got, "plain")
	}
}

func TestFitVisible(t *testing.T) {
	if got := fitVisible("abc", 0); got != "" {
		t.Errorf("fitVisible zero width = %q; want empty", got)
	}
	if got := fitVisible("", 5); got != "" {
		t.Errorf("fitVisible empty = %q; want empty", got)
	}
	if got := fitVisible("🏆 Лучший", 9); got != "🏆 Лучший" {
		t.Errorf("fitVisible exact = %q; want 🏆 Лучший", got)
	}
	if got := fitVisible("🏆🏆🏆", 5); got != "🏆🏆" {
		t.Errorf("fitVisible emoji clamp = %q (w=%d); want 🏆🏆", got, VisibleWidth(got))
	}
	if got := fitVisible("🏆", 1); got != "" {
		t.Errorf("fitVisible narrow emoji = %q; want empty", got)
	}
	if got := fitVisible(Theme{Color: true}.Green("abcdef"), 3); got != "abc" {
		t.Errorf("fitVisible ansi = %q; want abc", got)
	}
}

func TestNewThemeNoColorEnv(t *testing.T) {
	var buf bytes.Buffer

	t.Run("non-tty buffer always disabled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		th := NewTheme(&buf, false)
		if th.Color || th.Animate {
			t.Errorf("NewTheme(buffer) = %+v; want false/false", th)
		}
	})

	t.Run("NO_COLOR=1 disables color and animate", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		th := NewTheme(&buf, false)
		if th.Color || th.Animate {
			t.Errorf("NewTheme with NO_COLOR=1 = %+v; want false/false", th)
		}
	})

	t.Run("noColor flag disables color and animate", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		th := NewTheme(&buf, true)
		if th.Color || th.Animate {
			t.Errorf("NewTheme with noColor=true = %+v; want false/false", th)
		}
	})

	t.Run("themeEnabled helper", func(t *testing.T) {
		if !themeEnabled(true, false, "") {
			t.Error("expected enabled when tty=true, noColor=false, NO_COLOR empty")
		}
		if themeEnabled(true, false, "1") {
			t.Error("expected disabled when NO_COLOR=1")
		}
		if themeEnabled(true, true, "") {
			t.Error("expected disabled when noColor=true")
		}
		if themeEnabled(false, false, "") {
			t.Error("expected disabled when tty=false")
		}
	})
}

func TestThemeColorCodes(t *testing.T) {
	color := Theme{Color: true}
	checks := []struct {
		name  string
		got   string
		token string
	}{
		{"Green", color.Green("ok"), "38;2;29;185;84"},
		{"BrightGreen", color.BrightGreen("ok"), "38;2;30;215;96"},
		{"Bold", color.Bold("ok"), "\x1b[1mok\x1b[0m"},
		{"BoldWhite", color.BoldWhite("ok"), "38;2;255;255;255"},
		{"Secondary", color.Secondary("ok"), "38;2;179;179;179"},
		{"Muted", color.Muted("ok"), "38;2;121;130;136"},
		{"Amber", color.Amber("ok"), "38;2;245;158;11"},
		{"Red", color.Red("ok"), "38;2;241;94;108"},
		{"boldGreen", color.boldGreen("[1]"), "38;2;29;185;84"},
		{"AccentDot", color.AccentDot(), "38;2;29;185;84"},
	}
	for _, c := range checks {
		if !strings.Contains(c.got, c.token) {
			t.Errorf("%s = %q; want token %q", c.name, c.got, c.token)
		}
	}

	plain := Theme{Color: false}
	if plain.renderer() != asciiRenderer || color.renderer() != trueColorRenderer {
		t.Error("Theme.renderer() returned unexpected singleton")
	}
	if got := plain.Secondary("ok"); got != "ok" {
		t.Errorf("plain Secondary = %q; want ok", got)
	}
	if got := plain.Green(""); got != "" {
		t.Errorf("plain Green empty = %q; want empty", got)
	}
	if got := color.Green(""); got != "" {
		t.Errorf("color Green empty = %q; want empty", got)
	}
	if got := color.Bold(""); got != "" {
		t.Errorf("color Bold empty = %q; want empty", got)
	}
}

func sampleMenuItems() []MenuItem {
	return []MenuItem{
		{Key: "1", Title: "Найти и применить лучший IP", Hint: "~10 сек", Primary: true},
		{Key: "2", Title: "Проверить текущие IP", Hint: "из ips.txt"},
		{Key: "3", Title: "Очень длинный заголовок пункта меню для проверки отступа", Hint: "подсказка"},
		{Key: "0", Title: "Выход"},
	}
}

func sampleRows() []TableRow {
	return []TableRow{
		{Index: 1, IP: "104.199.65.1", Passed: 15, Total: 15, Latency: 42 * time.Millisecond, Working: true, MiscOK: true},
		{Index: 2, IP: "35.186.224.25", Passed: 15, Total: 15, Latency: 150 * time.Millisecond, Working: true, MiscOK: false},
		{Index: 10, IP: "192.168.100.123", Passed: 14, Total: 15, Latency: 260 * time.Millisecond, Working: true, MiscOK: true},
		{Index: 11, IP: "127.0.0.1", Passed: 12, Total: 15, Latency: 500 * time.Microsecond, Working: false, MiscOK: false},
		{Index: 12, IP: "10.0.0.5", Passed: 10, Total: 15, LatencyFailed: true, Working: false, MiscOK: false},
	}
}

func TestPlainModeZeroEscapeBytes(t *testing.T) {
	plain := Theme{Color: false, Animate: false}
	var buf bytes.Buffer

	RenderHeader(&buf, plain, "Spotify-ipfinder", "v1.2.0", "")
	RenderHeader(&buf, plain, "Spotify-ipfinder", "v1.2.0", "Активен: 37.221.93.128 · 17 доменов · Обложки ✅")
	RenderMenu(&buf, plain, sampleMenuItems())
	RenderStatus(&buf, plain, StatusInfo{Active: true, IP: "37.221.93.128", DomainCount: 17, HasLikedCover: true, HasOrigBackup: true, SpotifyRunning: true, SavedIPCount: 24})
	RenderStatus(&buf, plain, StatusInfo{})
	RenderStepOK(&buf, plain, "Загрузка диапазонов", "1420 IP", "0.4s")
	RenderStepWarn(&buf, plain, "Предупреждение")
	RenderStepErr(&buf, plain, "Ошибка")
	RenderStepInfo(&buf, plain, "Режим", "быстрый")
	RenderWorkingTable(&buf, plain, sampleRows(), 15)
	_, _ = buf.WriteString(FormatWorkingTable(plain, sampleRows(), 15, 0))
	RenderPrompt(&buf, plain, "Введите адрес:")
	RenderSelectPrompt(&buf, plain, 12)
	RenderSummary(&buf, plain, "Готово", "9.8s", []string{"IP: 104.199.65.1", "Доменов: 15"}, false)
	RenderSummary(&buf, plain, "Сбой", "", []string{"Таймаут"}, true)
	RenderEmptyState(&buf, plain, "IP не найдены", []string{"Проверьте интернет", "Обновите список ips.txt"})
	RenderPermissionNotice(&buf, plain, "запись в hosts")
	RenderPermissionNotice(&buf, plain, "")
	_ = RunStep(context.Background(), &buf, plain, "Проверка", func(_ context.Context, rep StepReporter) (StepOutcome, error) {
		rep.Update(5, 10, "3 живых")
		return StepOutcome{Summary: "3 живых", Elapsed: "1.2s"}, nil
	})

	if strings.ContainsRune(buf.String(), '\x1b') {
		t.Errorf("plain mode output contains ESC byte:\n%q", buf.String())
	}
}

func TestColorModeWCAGTokens(t *testing.T) {
	color := Theme{Color: true, Animate: false}
	var buf bytes.Buffer

	RenderHeader(&buf, color, "Spotify-ipfinder", "v1.2.0", "Активен: 37.221.93.128")
	RenderMenu(&buf, color, sampleMenuItems())
	RenderStatus(&buf, color, StatusInfo{Active: true, IP: "37.221.93.128", DomainCount: 17, HasLikedCover: true, HasOrigBackup: true, SpotifyRunning: true, SavedIPCount: 10})
	_, _ = buf.WriteString(FormatWorkingTable(color, sampleRows(), 15, 0))
	RenderSummary(&buf, color, "Готово", "9.8s", []string{"Применено в hosts"}, false)
	RenderSummary(&buf, color, "Ошибка", "1.2s", []string{"Нет доступа"}, true)
	RenderEmptyState(&buf, color, "Пусто", []string{"Шаг 1"})
	RenderPermissionNotice(&buf, color, "обновление hosts")
	RenderSelectPrompt(&buf, color, 5)
	RenderStepWarn(&buf, color, "Медленный отклик")
	RenderStepOK(&buf, color, "DNS", "сброшен", "0.1s")
	RenderStepErr(&buf, color, "Сбой")

	out := buf.String()
	for _, token := range []string{
		"38;2;29;185;84",   // Green #1DB954
		"38;2;30;215;96",   // BrightGreen #1ED760
		"38;2;241;94;108",  // Red #F15E6C
		"38;2;121;130;136", // Muted #7A8288 (termenv float rounding)
		"38;2;179;179;179", // Secondary #B3B3B3
		"38;2;245;158;11",  // Amber #F59E0B
		"38;2;255;255;255", // BoldWhite #FFFFFF
		"48;2;26;46;34",    // Selected row bg #1A2E22
	} {
		if !strings.Contains(out, token) {
			t.Errorf("color mode output missing WCAG token %q", token)
		}
	}
}

func assertWidth64(t *testing.T, name, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 4 {
		t.Fatalf("%s: expected >= 4 lines, got %d:\n%s", name, len(lines), out)
	}
	boxCount := 0
	for i, line := range lines {
		stripped := strings.TrimSpace(StripANSI(line))
		if strings.HasPrefix(stripped, "╭") || strings.HasPrefix(stripped, "│") ||
			strings.HasPrefix(stripped, "├") || strings.HasPrefix(stripped, "╰") {
			boxCount++
			if got := VisibleWidth(line); got != 64 {
				t.Errorf("%s box line %d width = %d; want 64\nline: %q\nstripped: %q", name, i, got, line, StripANSI(line))
			}
		}
	}
	if boxCount < 4 {
		t.Fatalf("%s: expected >= 4 box lines, got %d:\n%s", name, boxCount, out)
	}
}

func TestFormatLatencyThresholds(t *testing.T) {
	color := Theme{Color: true}
	cases := []struct {
		name   string
		d      time.Duration
		failed bool
		token  string
	}{
		{"below 100ms is BrightGreen", 85 * time.Millisecond, false, "38;2;30;215;96"},
		{"99ms is BrightGreen", 99 * time.Millisecond, false, "38;2;30;215;96"},
		{"100ms is Secondary", 100 * time.Millisecond, false, "38;2;179;179;179"},
		{"150ms is Secondary", 150 * time.Millisecond, false, "38;2;179;179;179"},
		{"200ms is Secondary", 200 * time.Millisecond, false, "38;2;179;179;179"},
		{"201ms is Amber", 201 * time.Millisecond, false, "38;2;245;158;11"},
		{"failed is Red", 50 * time.Millisecond, true, "38;2;241;94;108"},
		{"zero is Muted", 0, false, "38;2;121;130;136"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := color.renderFG(latencyColor(tc.d, tc.failed), false, formatLatencyPlain(tc.d, tc.failed))
			if !strings.Contains(got, tc.token) {
				t.Errorf("latencyColor/format(%v, %v) = %q; want ANSI token %q", tc.d, tc.failed, got, tc.token)
			}
		})
	}
}

func TestWorkingTableExact64Cols(t *testing.T) {
	modes := []struct {
		name  string
		theme Theme
	}{
		{name: "plain", theme: Theme{Color: false}},
		{name: "color", theme: Theme{Color: true}},
	}
	for _, m := range modes {
		for _, sel := range []int{-1, 0, 2} {
			name := m.name + "_sel" + string(rune('0'+sel+1))
			t.Run(name, func(t *testing.T) {
				out := FormatWorkingTable(m.theme, sampleRows(), 15, sel)
				assertWidth64(t, name, out)
				plain := StripANSI(out)
				tcpCap := i18n.T("ui.tcp_caption")
				for _, want := range []string{"#", "Обложки", "🏆 Лучший", "✅", "● Работает", "— Частичный", "<1 мс", "ошибка", tcpCap} {
					if !strings.Contains(plain, want) {
						t.Errorf("table missing %q:\n%s", want, plain)
					}
				}
				if sel >= 0 && !strings.Contains(plain, "❯") {
					t.Errorf("selected table missing ❯ marker:\n%s", plain)
				}
				if sel == -1 && strings.Contains(plain, "❯") {
					t.Errorf("unselected table must not contain ❯:\n%s", plain)
				}
				if sel >= 0 && m.theme.Color && !strings.Contains(out, "48;2;26;46;34") {
					t.Errorf("selected color table missing #1A2E22 background:\n%q", out)
				}
				if !m.theme.Color && strings.ContainsRune(out, '\x1b') {
					t.Errorf("plain table contains ESC byte:\n%q", out)
				}
				for _, forbidden := range []string{"№", "misc.scdn", "★ Лучший"} {
					if strings.Contains(plain, forbidden) {
						t.Errorf("table contains deprecated glyph/label %q:\n%s", forbidden, plain)
					}
				}
				lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
				lastLine := lines[len(lines)-1]
				prevLine := StripANSI(lines[len(lines)-2])
				if !strings.HasPrefix(prevLine, "╰") {
					t.Errorf("expected box bottom line before caption, got %q", prevLine)
				}
				if !strings.Contains(StripANSI(lastLine), tcpCap) {
					t.Errorf("expected TCP caption on line after ╰, got %q", lastLine)
				}
				if m.theme.Color && !strings.Contains(lastLine, "38;2;121;130;136") {
					t.Errorf("expected muted ANSI color on TCP caption, got %q", lastLine)
				}
			})
		}

		t.Run("empty_"+m.name, func(t *testing.T) {
			var buf bytes.Buffer
			RenderWorkingTable(&buf, m.theme, nil, 15)
			assertWidth64(t, "empty_"+m.name, buf.String())
			if strings.Contains(StripANSI(buf.String()), i18n.T("ui.tcp_caption")) {
				t.Errorf("empty table must not emit TCP caption:\n%s", StripANSI(buf.String()))
			}
		})

		t.Run("zero_total_and_zero_latency_"+m.name, func(t *testing.T) {
			var buf bytes.Buffer
			rows := []TableRow{{Index: 1, IP: "1.2.3.4", Passed: 3, Total: 0, Latency: 0, Working: true}}
			RenderWorkingTable(&buf, m.theme, rows, 5)
			assertWidth64(t, "zero_total_"+m.name, buf.String())
			if !strings.Contains(StripANSI(buf.String()), "3/5") {
				t.Errorf("expected fallback 3/5:\n%s", StripANSI(buf.String()))
			}
		})

		t.Run("overflow_values_clamped_"+m.name, func(t *testing.T) {
			var buf bytes.Buffer
			rows := []TableRow{{Index: 1234, IP: "2001:db8::1234:5678", Passed: 999, Total: 999, Latency: 12345 * time.Millisecond, Working: true}}
			RenderWorkingTable(&buf, m.theme, rows, 999)
			assertWidth64(t, "overflow_"+m.name, buf.String())
			if !strings.Contains(StripANSI(buf.String()), "1234") {
				t.Errorf("expected full index 1234 without truncation:\n%s", StripANSI(buf.String()))
			}
		})

		t.Run("index_100_not_truncated_"+m.name, func(t *testing.T) {
			rows := []TableRow{
				{Index: 100, IP: "104.199.65.100", Passed: 15, Total: 15, Latency: 42 * time.Millisecond, Working: true},
				{Index: 999, IP: "104.199.65.200", Passed: 15, Total: 15, Latency: 150 * time.Millisecond, Working: true},
			}
			out := FormatWorkingTable(m.theme, rows, 15, 0)
			assertWidth64(t, "index_100_"+m.name, out)
			plain := StripANSI(out)
			if !strings.Contains(plain, "100") || !strings.Contains(plain, "999") {
				t.Errorf("row indices >=100 truncated:\n%s", plain)
			}
		})
	}
}

func TestHeaderMenuStatusSummaryHelpers(t *testing.T) {
	color := Theme{Color: true}

	t.Run("header rule is 64 cols and respects statusLine", func(t *testing.T) {
		var buf bytes.Buffer
		RenderHeader(&buf, color, "Spotify-ipfinder", "v1.2.0", "")
		lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
		if got := VisibleWidth(lines[len(lines)-1]); got != 64 {
			t.Errorf("header rule width = %d; want 64", got)
		}
		if !strings.Contains(StripANSI(buf.String()), i18n.T("ui.subtitle.default")) {
			t.Errorf("missing default subtitle:\n%s", StripANSI(buf.String()))
		}

		buf.Reset()
		RenderHeader(&buf, color, "Spotify-ipfinder", "v1.2.0", "Активен: 1.2.3.4")
		if !strings.Contains(StripANSI(buf.String()), "Активен: 1.2.3.4") {
			t.Errorf("missing custom statusLine:\n%s", StripANSI(buf.String()))
		}
	})

	t.Run("menu primary vs secondary and exit spacing", func(t *testing.T) {
		var buf bytes.Buffer
		RenderMenu(&buf, color, sampleMenuItems())
		out := buf.String()
		if !strings.Contains(out, "38;2;29;185;84") || !strings.Contains(StripANSI(out), "[1]") {
			t.Errorf("primary key missing bold green:\n%q", out)
		}
		if !strings.Contains(StripANSI(out), "\n\n  [0]") {
			t.Errorf("expected blank line before [0] exit:\n%s", StripANSI(out))
		}
	})

	t.Run("status active and inactive", func(t *testing.T) {
		var buf bytes.Buffer
		RenderStatus(&buf, color, StatusInfo{Active: true, IP: "1.2.3.4", DomainCount: 17, HasLikedCover: true, HasOrigBackup: true, SpotifyRunning: true, SavedIPCount: 9})
		plain := StripANSI(buf.String())
		for _, want := range []string{"┃  ", "Активен · 1.2.3.4 (17 доменов)", "✅ Включены (misc.scdn.co)", "✅ hosts.orig.backup", "9 IP в ips.txt", "● Запущен"} {
			if !strings.Contains(plain, want) {
				t.Errorf("active status missing %q:\n%s", want, plain)
			}
		}
		if strings.Contains(plain, "\u2714") || strings.Contains(plain, "\ufe0f") {
			t.Errorf("active status must use ✅ without U+2714/U+FE0F:\n%q", plain)
		}
		assertBorderBlockNoTrailingEmpty(t, "active status", plain, 5)

		buf.Reset()
		RenderStatus(&buf, color, StatusInfo{})
		plain = StripANSI(buf.String())
		for _, want := range []string{"┃  ", "Стандартный (не изменён)", "— Не настроены", "Будет создана при применении", "0 IP в ips.txt", "○ Не запущен"} {
			if !strings.Contains(plain, want) {
				t.Errorf("inactive status missing %q:\n%s", want, plain)
			}
		}
		assertBorderBlockNoTrailingEmpty(t, "inactive status", plain, 5)
	})

	t.Run("summary footer empty permission prompts steps", func(t *testing.T) {
		var buf bytes.Buffer
		RenderSummary(&buf, color, "ОК", "1.0s", []string{"Строка 1"}, false)
		plain := StripANSI(buf.String())
		if !strings.Contains(buf.String(), "38;2;29;185;84") || !strings.Contains(plain, "┃  ✅ ОК") {
			t.Errorf("unexpected success summary:\n%q", buf.String())
		}
		assertBorderBlockNoTrailingEmpty(t, "success summary", plain, 2)
		buf.Reset()
		RenderSummary(&buf, color, "Сбой", "0.2s", []string{"Причина"}, true)
		plain = StripANSI(buf.String())
		if !strings.Contains(buf.String(), "38;2;241;94;108") || !strings.Contains(plain, "┃  ") || !strings.Contains(plain, "❌ Сбой") {
			t.Errorf("unexpected error summary:\n%q", buf.String())
		}
		assertBorderBlockNoTrailingEmpty(t, "error summary", plain, 2)
		buf.Reset()
		RenderEmptyState(&buf, color, "Ничего не найдено", []string{"Проверьте сеть", "Повторите"})
		if !strings.Contains(StripANSI(buf.String()), "1. Проверьте сеть") || !strings.Contains(buf.String(), "38;2;245;158;11") {
			t.Errorf("unexpected empty state:\n%s", buf.String())
		}
		buf.Reset()
		RenderPermissionNotice(&buf, color, "обновление hosts")
		if !strings.Contains(StripANSI(buf.String()), "обновление hosts") || !strings.Contains(StripANSI(buf.String()), "UAC") {
			t.Errorf("unexpected permission notice:\n%s", StripANSI(buf.String()))
		}
		buf.Reset()
		RenderSelectPrompt(&buf, color, 7)
		if got := StripANSI(buf.String()); got != "  › Выберите номер [1–7] (Enter = 1): " {
			t.Errorf("RenderSelectPrompt = %q", got)
		}
		buf.Reset()
		RenderStepWarn(&buf, color, "Внимание\x1b[31m\x1b]0;pwn\x07\r\n")
		if got := StripANSI(buf.String()); !strings.Contains(got, "▲ Внимание") || strings.Contains(got, "pwn") || strings.ContainsRune(got, '\r') {
			t.Errorf("RenderStepWarn = %q", got)
		}
		buf.Reset()
		RenderStepOK(&buf, color, "Шаг", "ок", "0.5s")
		if plain = StripANSI(buf.String()); !strings.Contains(plain, "✅ Шаг") || strings.Contains(plain, "\u2714") || strings.Contains(plain, "\ufe0f") {
			t.Errorf("RenderStepOK = %q", plain)
		}
		buf.Reset()
		RenderStepErr(&buf, color, "Сбой\x1b]0;evil\x07")
		if plain = StripANSI(buf.String()); !strings.Contains(plain, "❌ Сбой") || strings.Contains(plain, "evil") || strings.Contains(plain, "\u2716") || strings.Contains(plain, "\ufe0f") {
			t.Errorf("RenderStepErr = %q", plain)
		}
		buf.Reset()
		RenderStepInfo(&buf, color, "Режим\x1b[31m", "деталь\x1b]0;x\x07")
		if plain = buf.String(); strings.Contains(plain, "\x1b]0;x") || strings.Contains(plain, "0;x") {
			t.Errorf("RenderStepInfo leaked OSC: %q", plain)
		}
		buf.Reset()
		RenderSummary(&buf, color, "Титл\x1b]0;t\x07", "", []string{"Линия\x1b]0;l\x07"}, false)
		if plain = StripANSI(buf.String()); strings.Contains(plain, "0;t") || strings.Contains(plain, "0;l") {
			t.Errorf("RenderSummary leaked OSC: %q", plain)
		}
	})

	t.Run("statusColor and narrow boxTop", func(t *testing.T) {
		if got := color.renderFG(statusColor(false, true), false, formatStatusPlain(false, true)); !strings.Contains(got, "38;2;179;179;179") || strings.Contains(got, "38;2;29;185;84") {
			t.Errorf("row 2 working status should be Secondary, got %q", got)
		}
		var buf bytes.Buffer
		writeBoxTop(&buf, Theme{}, "title", 2)
		if !strings.Contains(buf.String(), "╮") {
			t.Errorf("expected closing box corner, got %q", buf.String())
		}
	})
}

func assertBorderBlockNoTrailingEmpty(t *testing.T, name, plain string, wantLines int) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(plain, "\n"), "\n")
	if len(lines) != wantLines {
		t.Fatalf("%s: got %d lines, want %d:\n%q", name, len(lines), wantLines, plain)
	}
	last := strings.TrimSpace(strings.TrimPrefix(lines[len(lines)-1], "┃"))
	if last == "" {
		t.Errorf("%s: last line is an empty bordered line: %q", name, lines[len(lines)-1])
	}
}

func TestRenderProgressBarBounds(t *testing.T) {
	plain := Theme{Color: false}
	tests := []struct {
		name           string
		done, total, w int
		want           string
	}{
		{name: "zero width", done: 5, total: 10, w: 0, want: ""},
		{name: "zero total", done: 5, total: 0, w: 8, want: "░░░░░░░░"},
		{name: "zero done", done: 0, total: 10, w: 8, want: "░░░░░░░░"},
		{name: "half", done: 5, total: 10, w: 8, want: "████░░░░"},
		{name: "done equals total", done: 10, total: 10, w: 8, want: "████████"},
		{name: "done exceeds total", done: 20, total: 10, w: 8, want: "████████"},
		{name: "negative done", done: -3, total: 10, w: 8, want: "░░░░░░░░"},
		{name: "wider than defaultBarWidth", done: 12, total: 24, w: 24, want: strings.Repeat("█", 12) + strings.Repeat("░", 12)},
		{name: "large done overflow guard", done: 1<<30 - 1, total: 1 << 30, w: 20, want: strings.Repeat("█", 19) + "░"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RenderProgressBar(plain, tt.done, tt.total, tt.w); got != tt.want {
				t.Errorf("RenderProgressBar(%d,%d,%d) = %q; want %q", tt.done, tt.total, tt.w, got, tt.want)
			}
		})
	}
}
