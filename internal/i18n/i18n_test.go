package i18n

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestParseAndNormalize(t *testing.T) {
	cases := []struct {
		raw  string
		want Lang
		ok   bool
	}{
		{"ru", LangRU, true},
		{"RU", LangRU, true},
		{" ru-RU ", LangRU, true},
		{"ru_ru", LangRU, true},
		{"Russian", LangRU, true},
		{"en", LangEN, true},
		{"EN", LangEN, true},
		{" en-US ", LangEN, true},
		{"en-gb", LangEN, true},
		{"en_US", LangEN, true},
		{"en_gb", LangEN, true},
		{"english", LangEN, true},
		{"", "", false},
		{"   ", "", false},
		{"de", "", false},
		{"fr-FR", "", false},
	}
	for _, tc := range cases {
		got, ok := Parse(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Parse(%q) = (%q, %v); want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
		wantNorm := LangRU
		if tc.ok && tc.want == LangEN {
			wantNorm = LangEN
		}
		if norm := Normalize(tc.raw); norm != wantNorm {
			t.Errorf("Normalize(%q) = %q; want %q", tc.raw, norm, wantNorm)
		}
	}
}

func TestSetCurrentToggleAndDisplayName(t *testing.T) {
	prev := Current()
	t.Cleanup(func() { Set(prev) })

	Set(LangRU)
	if Current() != LangRU {
		t.Fatalf("Current() = %q; want ru", Current())
	}
	if DisplayName(LangRU) != "Русский" || DisplayName(LangEN) != "English" {
		t.Fatalf("unexpected DisplayName values: %q, %q", DisplayName(LangRU), DisplayName(LangEN))
	}

	if got := Toggle(); got != LangEN || Current() != LangEN {
		t.Fatalf("Toggle() = %q, Current() = %q; want en", got, Current())
	}
	if got := Toggle(); got != LangRU || Current() != LangRU {
		t.Fatalf("Toggle() = %q, Current() = %q; want ru", got, Current())
	}

	Set(Lang("xx"))
	if Current() != LangRU {
		t.Fatalf("Set(invalid) left Current() = %q; want ru", Current())
	}
}

func TestLookupAndFallback(t *testing.T) {
	prev := Current()
	t.Cleanup(func() { Set(prev) })

	Set(LangRU)
	if got := T("ui.confirm.yes"); got != "Да" {
		t.Errorf("RU T(ui.confirm.yes) = %q; want Да", got)
	}
	if got := Tf("storage.latency.ms", 42); got != "42 мс" {
		t.Errorf("RU Tf(storage.latency.ms, 42) = %q; want 42 мс", got)
	}

	Set(LangEN)
	if got := T("ui.confirm.yes"); got != "Yes" {
		t.Errorf("EN T(ui.confirm.yes) = %q; want Yes", got)
	}
	if got := Tf("storage.latency.ms", 42); got != "42 ms" {
		t.Errorf("EN Tf(storage.latency.ms, 42) = %q; want 42 ms", got)
	}

	if got := For(LangRU, "missing.key"); got != "missing.key" {
		t.Errorf("missing key RU = %q; want key", got)
	}
	if got := For(LangEN, "missing.key"); got != "missing.key" {
		t.Errorf("missing key EN = %q; want key", got)
	}
	if got := Forf(LangEN, "storage.results.working_line", "1.1.1.1", 9, 10, "5 ms"); !strings.Contains(got, "ping: 5 ms") {
		t.Errorf("Forf EN working_line = %q", got)
	}

	const tmpKey = "__test_ru_only__"
	messagesRU[tmpKey] = "только русский"
	t.Cleanup(func() { delete(messagesRU, tmpKey) })
	if got := For(LangEN, tmpKey); got != "только русский" {
		t.Errorf("EN fallback to RU = %q; want %q", got, "только русский")
	}
}

func TestCatalogParityAndConstraints(t *testing.T) {
	if len(messagesRU) == 0 {
		t.Fatal("messagesRU is empty")
	}
	for k, v := range messagesRU {
		if v == "" {
			t.Errorf("messagesRU[%q] is empty", k)
		}
		if strings.ContainsRune(v, '\u2714') {
			t.Errorf("messagesRU[%q] contains forbidden U+2714 glyph", k)
		}
		en, ok := messagesEN[k]
		if !ok {
			t.Errorf("key %q missing in messagesEN", k)
			continue
		}
		ruVerbs := extractFmtVerbs(v)
		enVerbs := extractFmtVerbs(en)
		if !slices.Equal(ruVerbs, enVerbs) {
			t.Errorf("fmt verbs mismatch for %q: RU=%v EN=%v", k, ruVerbs, enVerbs)
		}
	}
	for k, v := range messagesEN {
		if v == "" {
			t.Errorf("messagesEN[%q] is empty", k)
		}
		if strings.ContainsRune(v, '\u2714') {
			t.Errorf("messagesEN[%q] contains forbidden U+2714 glyph", k)
		}
		if _, ok := messagesRU[k]; !ok {
			t.Errorf("key %q missing in messagesRU", k)
		}
	}
}

func TestEnglishTableColumnWidths(t *testing.T) {
	checks := []struct {
		key string
		max int
	}{
		{"ui.table.col_index", 2},
		{"ui.table.col_ip", 15},
		{"ui.table.col_domains", 7},
		{"ui.table.col_ping", 7},
		{"ui.table.col_covers", 7},
		{"ui.table.col_status", 12},
		{"ui.table.status_best", 12},
		{"ui.table.status_working", 12},
		{"ui.table.status_partial", 12},
	}
	for _, tc := range checks {
		got := utf8.RuneCountInString(For(LangEN, tc.key))
		if got > tc.max {
			t.Errorf("EN %q width = %d (> %d): %q", tc.key, got, tc.max, For(LangEN, tc.key))
		}
	}
}

func TestV23UpdateAndQuickCheckKeys(t *testing.T) {
	keys := []string{
		"flyout.quick.checking",
		"flyout.quick.ok",
		"flyout.quick.fail",
		"flyout.settings.auto_update",
		"flyout.update.title",
		"flyout.update.subtitle",
		"flyout.update.btn",
		"flyout.update.checking",
		"flyout.update.downloading",
		"flyout.update.verifying",
		"flyout.update.installing",
		"flyout.update.restarting",
		"flyout.update.err",
		"flyout.hero.cover_fallback",
		"tray.toggle_auto_update",
		"tray.install_update",
		"tray.install_update_busy",
		"watchdog.event_quick_ok",
		"watchdog.event_quick_fail",
		"watchdog.event_cover_fallback",
		"cli.tray.notify_update_installing",
		"cli.tray.notify_update_install_e",
	}
	for _, k := range keys {
		if _, ok := messagesRU[k]; !ok {
			t.Errorf("missing RU key %q", k)
		}
		if _, ok := messagesEN[k]; !ok {
			t.Errorf("missing EN key %q", k)
		}
	}
	if got := Forf(LangEN, "flyout.update.downloading", 55); got != "Downloading 55%…" {
		t.Errorf("EN downloading = %q", got)
	}
	if got := Forf(LangRU, "flyout.update.downloading", 55); got != "Скачивание 55%…" {
		t.Errorf("RU downloading = %q", got)
	}
	if got := Forf(LangEN, "watchdog.event_quick_ok", "1.1.1.1", 12); got != "Quick check: 1.1.1.1 (12 ms)" {
		t.Errorf("EN event_quick_ok = %q", got)
	}
}

func TestConcurrentAccess(t *testing.T) {
	prev := Current()
	t.Cleanup(func() { Set(prev) })

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 200 {
				if (id+j)%3 == 0 {
					Toggle()
				} else if j%2 == 0 {
					Set(LangEN)
				} else {
					Set(LangRU)
				}
				_ = Current()
				_ = T("ui.confirm.yes")
				_ = Tf("storage.latency.ms", j)
				_ = For(LangEN, "tray.quit")
				_ = Forf(LangRU, "ui.table.title", j)
			}
		}(i)
	}
	wg.Wait()
}

func extractFmtVerbs(s string) []string {
	var verbs []string
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		i++
		if i >= len(s) || s[i] == '%' {
			continue
		}
		start := i - 1
		for i < len(s) && strings.ContainsRune("+-# 0123456789.*[]", rune(s[i])) {
			i++
		}
		if i < len(s) {
			verbs = append(verbs, s[start:i+1])
		}
	}
	return verbs
}
