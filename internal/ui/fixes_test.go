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
	// Verify countdown with disabled watchdog.
	if got := formatWatchCountdown(watchdog.Snapshot{WatchdogEnabled: false, State: watchdog.StateOK, NextCheckAt: time.Now().Add(time.Minute)}, time.Now()); got != i18n.T("ui.watch.paused") {
		t.Fatalf("disabled watchdog countdown = %q", got)
	}
}
