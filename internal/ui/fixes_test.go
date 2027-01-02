package ui

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

func TestScrolledSelectTableKeepsTotalAndBestBadge(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)
	rows := make([]TableRow, 10)
	for i := range rows {
		rows[i] = TableRow{
			Index:   i + 1,
			IP:      "104.199.64.1",
			Passed:  10,
			Total:   10,
			Latency: 25 * time.Millisecond,
			Working: true,
		}
	}
	m := newSelectModel(Theme{}, rows, 10)
	m.height = 10 // viewport of 3 rows
	m.cursor = 4
	m.clampOffset()
	view := m.View()
	if !strings.Contains(view, "10") {
		t.Fatalf("expected total count 10 in scrolled table title:\n%s", view)
	}
	if strings.Contains(view, i18n.T("ui.table.status_best")) {
		t.Fatalf("scrolled viewport without row #1 must not show Best badge:\n%s", view)
	}
}

func TestRunLanguagePickerNilCtxAndCancel(t *testing.T) {
	var out bytes.Buffer
	lang, err := RunLanguagePicker(nil, strings.NewReader("2\n"), &out, Theme{}, "App", "v1")
	if err != nil || lang != i18n.LangEN {
		t.Fatalf("nil ctx picker = (%v, %v); want (en, nil)", lang, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = RunLanguagePicker(ctx, strings.NewReader("2\n"), &out, Theme{}, "App", "v1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx picker err = %v; want context.Canceled", err)
	}
	// Countdown with disabled watchdog.
	if got := formatWatchCountdown(watchdog.Snapshot{WatchdogEnabled: false, State: watchdog.StateOK, NextCheckAt: time.Now().Add(time.Minute)}, time.Now()); got != i18n.T("ui.watch.paused") {
		t.Fatalf("disabled watchdog countdown = %q", got)
	}
}

func TestReadLineByteByByteCapAndSanitizeCoverage(t *testing.T) {
	// Cap stored bytes at maxPlainLineBytes while discarding excess until '\n'.
	huge := strings.Repeat("a", maxPlainLineBytes+1024) + "\nnext"
	r := strings.NewReader(huge)
	line, err := readLineByteByByte(context.Background(), r)
	if err != nil {
		t.Fatalf("readLineByteByByte err = %v", err)
	}
	if len(line) != maxPlainLineBytes {
		t.Fatalf("readLineByteByByte len = %d; want %d", len(line), maxPlainLineBytes)
	}
	rest := make([]byte, 4)
	n, _ := r.Read(rest)
	if string(rest[:n]) != "next" {
		t.Fatalf("remaining stream after newline = %q; want \"next\"", string(rest[:n]))
	}

	// SanitizeText coverage across renderers and models.
	const dirty = "ok\x1b]0;pwn\x07\u202e!"
	var buf bytes.Buffer
	RenderStatus(&buf, Theme{}, StatusInfo{Active: true, IP: dirty, DomainCount: 1})
	RenderMenu(&buf, Theme{}, []MenuItem{{Key: "1\x1b[31m", Title: dirty, Hint: dirty}})
	RenderPrompt(&buf, Theme{}, dirty)
	buf.WriteString(FormatWorkingTable(Theme{}, []TableRow{{Index: 1, IP: dirty, Passed: 1, Total: 1, Working: true}}, 1, -1))
	buf.WriteString(newConfirmModel(Theme{}, dirty, true).View())
	buf.WriteString(renderWatchCard(Theme{}, watchdog.Snapshot{State: watchdog.StateOK, ActiveIP: dirty}, time.Now(), false))
	out := buf.String()
	if strings.ContainsRune(out, '\x1b') || strings.Contains(out, "pwn") || strings.ContainsRune(out, '\u202e') {
		t.Fatalf("unsanitized escape/OSC/BiDi leaked:\n%q", out)
	}
}
