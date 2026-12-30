package ui

import (
	"bytes"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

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
		{name: "symbols and box", in: "╭─●✓★›┃▲│╰╯█░─", want: 14},
		{name: "colored text", in: color.BrightGreen("★ Лучший"), want: 8},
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
	if got := StripANSI("plain"); got != "plain" {
		t.Errorf("StripANSI(plain) = %q; want %q", got, "plain")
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
		name string
		got  string
		want string
	}{
		{"Green", color.Green("ok"), "\x1b[38;2;29;185;84mok\x1b[0m"},
		{"BrightGreen", color.BrightGreen("ok"), "\x1b[38;2;30;215;96mok\x1b[0m"},
		{"Bold", color.Bold("ok"), "\x1b[1mok\x1b[0m"},
		{"BoldWhite", color.BoldWhite("ok"), "\x1b[1;38;2;255;255;255mok\x1b[0m"},
		{"Secondary", color.Secondary("ok"), "\x1b[38;2;179;179;179mok\x1b[0m"},
		{"Muted", color.Muted("ok"), "\x1b[38;2;122;130;136mok\x1b[0m"},
		{"Amber", color.Amber("ok"), "\x1b[38;2;245;158;11mok\x1b[0m"},
		{"Red", color.Red("ok"), "\x1b[38;2;241;94;108mok\x1b[0m"},
		{"boldGreen", color.boldGreen("[1]"), "\x1b[1;38;2;29;185;84m[1]\x1b[0m"},
		{"AccentDot", color.AccentDot(), "\x1b[38;2;29;185;84m●\x1b[0m"},
		{"MutedDot", color.MutedDot(), "\x1b[38;2;122;130;136m●\x1b[0m"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q; want %q", c.name, c.got, c.want)
		}
	}

	plain := Theme{Color: false}
	if got := plain.Secondary("ok"); got != "ok" {
		t.Errorf("plain Secondary = %q; want ok", got)
	}
	if got := plain.MutedDot(); got != "●" {
		t.Errorf("plain MutedDot = %q; want ●", got)
	}
	if got := plain.Green(""); got != "" {
		t.Errorf("plain Green empty = %q; want empty", got)
	}
	if got := color.Green(""); got != "" {
		t.Errorf("color Green empty = %q; want empty", got)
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
	RenderHeader(&buf, plain, "Spotify-ipfinder", "v1.2.0", "Активен: 37.221.93.128 · 17 доменов · Обложки ✓")
	RenderMenu(&buf, plain, sampleMenuItems())
	RenderStatus(&buf, plain, StatusInfo{Active: true, IP: "37.221.93.128", DomainCount: 17, HasLikedCover: true, HasOrigBackup: true, SpotifyRunning: true, SavedIPCount: 24})
	RenderStatus(&buf, plain, StatusInfo{})
	RenderStepOK(&buf, plain, "Загрузка диапазонов", "1420 IP", "0.4s")
	RenderStepWarn(&buf, plain, "Предупреждение")
	RenderStepErr(&buf, plain, "Ошибка")
	RenderStepInfo(&buf, plain, "Режим", "быстрый")
	RenderWorkingTable(&buf, plain, sampleRows(), 15)
	RenderPrompt(&buf, plain, "Введите адрес:")
	RenderSelectPrompt(&buf, plain, 12)
	RenderSummary(&buf, plain, "Готово", "9.8s", []string{"IP: 104.199.65.1", "Доменов: 15"}, false)
	RenderSummary(&buf, plain, "Сбой", "", []string{"Таймаут"}, true)
	RenderFooter(&buf, plain, "Готово", "9.8s", []string{"Применено"})
	RenderEmptyState(&buf, plain, "IP не найдены", []string{"Проверьте интернет", "Обновите список ips.txt"})
	RenderPermissionNotice(&buf, plain, "запись в hosts")
	RenderPermissionNotice(&buf, plain, "")

	sp := NewSpinner(&buf, plain, "Проверка")
	sp.Start()
	sp.Update(5, 10, "3 живых")
	sp.Success("Проверка", "3 живых", "1.2s")
	sp.Fail("Ошибка", "таймаут")
	sp.Stop()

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
	RenderWorkingTable(&buf, color, sampleRows(), 15)
	RenderSummary(&buf, color, "Готово", "9.8s", []string{"Применено в hosts"}, false)
	RenderSummary(&buf, color, "Ошибка", "1.2s", []string{"Нет доступа"}, true)
	RenderEmptyState(&buf, color, "Пусто", []string{"Шаг 1"})
	RenderPermissionNotice(&buf, color, "обновление hosts")
	RenderSelectPrompt(&buf, color, 5)
	RenderStepWarn(&buf, color, "Медленный отклик")

	out := buf.String()
	for _, token := range []string{
		"38;2;29;185;84",   // Green #1DB954
		"38;2;30;215;96",   // BrightGreen #1ED760
		"38;2;241;94;108",  // Red #F15E6C
		"38;2;122;130;136", // Muted #7A8288
		"38;2;179;179;179", // Secondary #B3B3B3
		"38;2;245;158;11",  // Amber #F59E0B
		"1;38;2;255;255;255",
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
		{"zero is Muted", 0, false, "38;2;122;130;136"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatLatency(color, tc.d, tc.failed)
			if !strings.Contains(got, tc.token) {
				t.Errorf("formatLatency(%v, %v) = %q; want ANSI token %q", tc.d, tc.failed, got, tc.token)
			}
		})
	}
}

func TestWorkingTableExact64Cols(t *testing.T) {
	const tcpCaption = "Пинг — медиана TCP-подключения (3 замера) поверх HTTPS"
	modes := []struct {
		name  string
		theme Theme
	}{
		{name: "plain", theme: Theme{Color: false}},
		{name: "color", theme: Theme{Color: true}},
	}
	for _, m := range modes {
		t.Run("rows_"+m.name, func(t *testing.T) {
			var buf bytes.Buffer
			RenderWorkingTable(&buf, m.theme, sampleRows(), 15)
			out := buf.String()
			assertWidth64(t, "rows_"+m.name, out)
			plain := StripANSI(out)
			for _, want := range []string{"#", "Обложки", "★ Лучший", "● Работает", "— Частичный", "<1 мс", "ошибка", tcpCaption} {
				if !strings.Contains(plain, want) {
					t.Errorf("table missing %q:\n%s", want, plain)
				}
			}
			for _, forbidden := range []string{"№", "misc.scdn"} {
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
			if !strings.Contains(StripANSI(lastLine), tcpCaption) {
				t.Errorf("expected TCP caption on line after ╰, got %q", lastLine)
			}
			if m.theme.Color && !strings.Contains(lastLine, "38;2;122;130;136") {
				t.Errorf("expected muted ANSI color on TCP caption, got %q", lastLine)
			}
		})

		t.Run("empty_"+m.name, func(t *testing.T) {
			var buf bytes.Buffer
			RenderWorkingTable(&buf, m.theme, nil, 15)
			assertWidth64(t, "empty_"+m.name, buf.String())
			if strings.Contains(StripANSI(buf.String()), tcpCaption) {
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
		if !strings.Contains(StripANSI(buf.String()), defaultSubtitle) {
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
		if !strings.Contains(out, "\x1b[1;38;2;29;185;84m[1]\x1b[0m") {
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
		for _, want := range []string{"Активен · 1.2.3.4 (17 доменов)", "✓ Включены (misc.scdn.co)", "hosts.orig.backup", "9 IP в ips.txt", "● Запущен"} {
			if !strings.Contains(plain, want) {
				t.Errorf("active status missing %q:\n%s", want, plain)
			}
		}

		buf.Reset()
		RenderStatus(&buf, color, StatusInfo{})
		plain = StripANSI(buf.String())
		for _, want := range []string{"Стандартный (не изменён)", "— Не настроены", "Будет создана при применении", "0 IP в ips.txt", "○ Не запущен"} {
			if !strings.Contains(plain, want) {
				t.Errorf("inactive status missing %q:\n%s", want, plain)
			}
		}
	})

	t.Run("summary footer empty permission prompts steps", func(t *testing.T) {
		var buf bytes.Buffer
		RenderSummary(&buf, color, "ОК", "1.0s", []string{"Строка 1"}, false)
		if !strings.Contains(buf.String(), color.Green("┃")) {
			t.Errorf("success summary missing green accent bar")
		}
		buf.Reset()
		RenderSummary(&buf, color, "Сбой", "0.2s", []string{"Причина"}, true)
		if !strings.Contains(buf.String(), color.Red("┃")) {
			t.Errorf("error summary missing red accent bar")
		}
		buf.Reset()
		RenderEmptyState(&buf, color, "Ничего не найдено", []string{"Проверьте сеть", "Повторите"})
		if !strings.Contains(StripANSI(buf.String()), "1. Проверьте сеть") || !strings.Contains(buf.String(), color.Amber("┃")) {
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
		RenderStepWarn(&buf, color, "Внимание")
		if !strings.Contains(StripANSI(buf.String()), "▲ Внимание") {
			t.Errorf("RenderStepWarn = %q", StripANSI(buf.String()))
		}
	})

	t.Run("secondary table status is calm gray not green", func(t *testing.T) {
		got := formatStatus(color, 1, true)
		if !strings.Contains(got, "38;2;179;179;179") || strings.Contains(got, "38;2;29;185;84") {
			t.Errorf("row 2 working status should be Secondary, got %q", got)
		}
		if fitPlain("abc", 0) != "" {
			t.Error("expected empty string for zero width")
		}
		var buf bytes.Buffer
		writeBoxTop(&buf, Theme{}, "title", 2)
		if !strings.Contains(buf.String(), "╮") {
			t.Errorf("expected closing box corner, got %q", buf.String())
		}
	})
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RenderProgressBar(plain, tt.done, tt.total, tt.w); got != tt.want {
				t.Errorf("RenderProgressBar(%d,%d,%d) = %q; want %q", tt.done, tt.total, tt.w, got, tt.want)
			}
		})
	}
}

func TestSpinnerAnimatedLifecycleNoLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	buf := &syncBuffer{}
	theme := Theme{Color: true, Animate: true}
	sp := NewSpinner(buf, theme, "Сканирование")
	sp.interval = 10 * time.Millisecond

	sp.Start()
	sp.Start()
	sp.Update(5, 10, "2 живых")
	time.Sleep(45 * time.Millisecond)
	sp.Success("Сканирование", "2 живых", "0.1s")
	sp.Stop()
	sp.Stop()

	if defaultBarWidth != 20 {
		t.Errorf("defaultBarWidth = %d; want 20", defaultBarWidth)
	}
	out := buf.String()
	foundBraille := false
	for _, frame := range spinnerFrames {
		if strings.Contains(out, frame) {
			foundBraille = true
			break
		}
	}
	if !foundBraille {
		t.Errorf("expected Braille spinner frame in output: %q", out)
	}
	if !strings.Contains(StripANSI(out), strings.Repeat("█", 10)+strings.Repeat("░", 10)) {
		t.Errorf("expected 20-cell progress bar in output: %q", StripANSI(out))
	}
	if !strings.Contains(out, "\r\x1b[2K") {
		t.Errorf("expected line clear sequence: %q", out)
	}
	if !strings.Contains(StripANSI(out), "✓ Сканирование") {
		t.Errorf("expected success line: %q", StripANSI(out))
	}
	time.Sleep(15 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("goroutine leak: before=%d after=%d", before, after)
	}
}

func TestSpinnerFailAndPlainStop(t *testing.T) {
	buf := &syncBuffer{}
	theme := Theme{Color: true, Animate: true}
	sp := NewSpinner(buf, theme, "Запрос")
	sp.interval = 10 * time.Millisecond

	sp.Start()
	time.Sleep(25 * time.Millisecond)
	sp.Fail("Запрос", "не удалось")
	sp.Stop()

	out := StripANSI(buf.String())
	if !strings.Contains(out, "✗ Запрос") || !strings.Contains(out, "не удалось") {
		t.Errorf("expected fail line in output: %q", out)
	}

	var plainBuf bytes.Buffer
	plainSp := NewSpinner(&plainBuf, Theme{}, "Тихо")
	plainSp.Start()
	plainSp.Stop()
	plainSp.Stop()
}
