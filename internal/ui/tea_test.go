package ui

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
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

func keyRunes(r ...rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: r}
}

func keyType(kt tea.KeyType) tea.KeyMsg {
	return tea.KeyMsg{Type: kt}
}

func TestStepModelLifecycle(t *testing.T) {
	m := newStepModel(Theme{Color: true, Animate: true}, "Сканирование")
	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init() must schedule tick command")
	}

	next, cmd := m.Update(stepTickMsg(time.Now()))
	m = next.(stepModel)
	if m.frame != 1 || cmd == nil {
		t.Fatalf("after tick: frame=%d cmd=%v", m.frame, cmd)
	}

	var ps stepProgressState
	m.progress = &ps
	ps.update(5, 10, "2 живых")
	next, _ = m.Update(stepTickMsg(time.Now()))
	m = next.(stepModel)
	view := StripANSI(m.View())
	if !strings.Contains(view, spinnerFrames[2]) || !strings.Contains(view, "5/10") || !strings.Contains(view, "2 живых") {
		t.Errorf("unexpected running view: %q", view)
	}
	if !strings.Contains(view, strings.Repeat("█", 10)+strings.Repeat("░", 10)) {
		t.Errorf("expected 20-cell progress bar in view: %q", view)
	}

	next, cmd = m.Update(stepDoneMsg{outcome: StepOutcome{Summary: "готово", Elapsed: "0.4s"}})
	m = next.(stepModel)
	if cmd == nil {
		t.Fatal("expected tea.Quit cmd on done")
	}
	doneView := StripANSI(m.View())
	if !strings.Contains(doneView, "✅ Сканирование") || !strings.Contains(doneView, "готово") {
		t.Errorf("unexpected done view: %q", doneView)
	}
	if strings.Contains(doneView, "\u2714") || strings.Contains(doneView, "\ufe0f") {
		t.Errorf("done checkmark must use ✅ without U+2714/U+FE0F: %q", doneView)
	}
	// Tick after finished should be a no-op.
	next, cmd = m.Update(stepTickMsg(time.Now()))
	if cmd != nil || next.(stepModel).frame != 2 {
		t.Errorf("tick after finish should be ignored")
	}

	// Atomic monotonic progress state must never regress done, total, or detail.
	var ps2 stepProgressState
	ma := newStepModel(Theme{Color: false}, "Атомик")
	ma.progress = &ps2
	ps2.update(3, 10, "step1")
	ps2.update(1, 5, "stale-detail") // must not regress done, total, or detail
	ps2.update(3, 10, "")            // empty detail keeps previous
	next, cmd = ma.Update(stepTickMsg(time.Now()))
	ma = next.(stepModel)
	if cmd == nil || ma.done != 3 || ma.total != 10 || ma.detail != "step1" {
		t.Errorf("atomic tick got done=%d total=%d detail=%q cmd=%v", ma.done, ma.total, ma.detail, cmd)
	}
	ps2.update(3, 10, "step1-updated") // equal done allows newer non-empty detail
	next, _ = ma.Update(stepTickMsg(time.Now()))
	ma = next.(stepModel)
	if ma.detail != "step1-updated" {
		t.Errorf("equal-done detail update got %q, want step1-updated", ma.detail)
	}
}

func TestStepModelFailureAndPlain(t *testing.T) {
	var ps stepProgressState
	m := newStepModel(Theme{Color: false}, "Запрос\x1b[31m")
	m.progress = &ps
	ps.update(1, 2, "ожидание\x1b]0;evil\x07\u202e")
	next, _ := m.Update(stepTickMsg(time.Now()))
	runningView := next.(stepModel).View()
	if strings.ContainsRune(runningView, '\x1b') || strings.Contains(runningView, "evil") || strings.ContainsRune(runningView, '\u202e') {
		t.Errorf("plain running view leaked ESC/OSC/BiDi: %q", runningView)
	}

	next, _ = next.Update(stepDoneMsg{err: errors.New("таймаут")})
	view := next.(stepModel).View()
	if strings.ContainsRune(view, '\x1b') {
		t.Errorf("plain failure view contains ESC")
	}
	if !strings.Contains(view, "❌ Запрос") || !strings.Contains(view, "таймаут") {
		t.Errorf("unexpected failure view: %q", view)
	}

	m2 := newStepModel(Theme{Color: true}, "Шаг")
	next, _ = m2.Update(stepDoneMsg{outcome: StepOutcome{Summary: "сбой", Failed: true}})
	if got := StripANSI(next.(stepModel).View()); !strings.Contains(got, "❌ Шаг") || !strings.Contains(got, "сбой") {
		t.Errorf("unexpected outcome-failed view: %q", got)
	}
}

func TestRunStepNonAnimatedAndAnimated(t *testing.T) {
	t.Run("non-animated ok", func(t *testing.T) {
		var buf bytes.Buffer
		err := RunStep(context.Background(), &buf, Theme{}, "Источники", func(_ context.Context, rep StepReporter) (StepOutcome, error) {
			rep.Update(1, 2, "x")
			return StepOutcome{Summary: "100 IP", Elapsed: "0.2s"}, nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		out := buf.String()
		if strings.ContainsRune(out, '\x1b') {
			t.Errorf("non-animated output contains ESC: %q", out)
		}
		if !strings.Contains(out, "✅ Источники") || !strings.Contains(out, "100 IP") {
			t.Errorf("unexpected output: %q", out)
		}
	})

	t.Run("non-animated error", func(t *testing.T) {
		var buf bytes.Buffer
		boom := errors.New("сеть недоступна")
		err := RunStep(context.Background(), &buf, Theme{}, "Проверка", func(_ context.Context, _ StepReporter) (StepOutcome, error) {
			return StepOutcome{}, boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v; want %v", err, boom)
		}
		if !strings.Contains(buf.String(), "❌ Проверка") || !strings.Contains(buf.String(), "сеть недоступна") {
			t.Errorf("unexpected error output: %q", buf.String())
		}
	})

	t.Run("animated inline ok", func(t *testing.T) {
		buf := &syncBuffer{}
		err := RunStep(context.Background(), buf, Theme{Color: true, Animate: true}, "Доступность", func(_ context.Context, rep StepReporter) (StepOutcome, error) {
			rep.Update(5, 10, "3 живых")
			rep.Update(10, 10, "5 живых")
			return StepOutcome{Summary: "5 живых", Elapsed: "0.1s"}, nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		out := StripANSI(buf.String())
		if !strings.Contains(out, "✅ Доступность") || !strings.Contains(out, "5 живых") {
			t.Errorf("unexpected animated output: %q", out)
		}
	})
}

func TestMenuModelNavigationAndHotkeys(t *testing.T) {
	items := sampleMenuItems()
	m := newMenuModel(Theme{Color: false}, "Spotify-ipfinder", "v2.0", "", items)
	if m.Init() != nil {
		t.Error("expected nil Init cmd")
	}
	if strings.ContainsRune(m.View(), '\x1b') {
		t.Error("plain menu View contains ESC")
	}
	if !strings.Contains(m.View(), "↑/↓ выбор") || !strings.Contains(m.View(), "❯") {
		t.Errorf("menu View missing hint or cursor:\n%s", m.View())
	}

	// Wrap upward from 0 to last.
	next, _ := m.Update(keyType(tea.KeyUp))
	m = next.(menuModel)
	if m.cursor != len(items)-1 {
		t.Errorf("up wrap cursor = %d; want %d", m.cursor, len(items)-1)
	}
	// Wrap downward back to 0.
	next, _ = m.Update(keyType(tea.KeyDown))
	m = next.(menuModel)
	if m.cursor != 0 {
		t.Errorf("down wrap cursor = %d; want 0", m.cursor)
	}
	// Vim j/k navigation.
	next, _ = m.Update(keyRunes('j'))
	m = next.(menuModel)
	if m.cursor != 1 {
		t.Errorf("j cursor = %d; want 1", m.cursor)
	}
	next, _ = m.Update(keyRunes('k'))
	m = next.(menuModel)
	if m.cursor != 0 {
		t.Errorf("k cursor = %d; want 0", m.cursor)
	}
	// Enter confirms focused item.
	next, cmd := m.Update(keyType(tea.KeyEnter))
	m = next.(menuModel)
	if cmd == nil || m.selected != "1" || !m.done {
		t.Errorf("enter result: selected=%q done=%v cmd=%v", m.selected, m.done, cmd)
	}
	if strings.Contains(m.View(), "↑/↓ выбор") {
		t.Errorf("done menu View should omit hint:\n%s", m.View())
	}

	// Direct hotkey.
	m2 := newMenuModel(Theme{Color: true}, "App", "v1", "ok", items)
	next, cmd = m2.Update(keyRunes('3'))
	if cmd == nil || next.(menuModel).selected != "3" {
		t.Errorf("hotkey 3 failed: %+v", next.(menuModel))
	}

	// q / esc / ctrl+c -> "0".
	for _, msg := range []tea.KeyMsg{keyRunes('q'), keyType(tea.KeyEsc), keyType(tea.KeyCtrlC)} {
		mc := newMenuModel(Theme{}, "App", "v1", "", items)
		next, cmd = mc.Update(msg)
		if cmd == nil || next.(menuModel).selected != "0" {
			t.Errorf("cancel %v returned selected=%q cmd=%v; want 0", msg, next.(menuModel).selected, cmd)
		}
	}

	// Empty items enter -> "0".
	empty := newMenuModel(Theme{}, "App", "v1", "", nil)
	next, cmd = empty.Update(keyType(tea.KeyEnter))
	if cmd == nil || next.(menuModel).selected != "0" {
		t.Errorf("empty enter returned %q", next.(menuModel).selected)
	}
}

func TestSelectModelNavigationAndHotkeys(t *testing.T) {
	rows := sampleRows()
	m := newSelectModel(Theme{Color: false}, rows, 15)
	if m.Init() != nil {
		t.Error("expected nil Init cmd")
	}
	v := m.View()
	if strings.ContainsRune(v, '\x1b') {
		t.Error("plain select View contains ESC")
	}
	assertWidth64(t, "select_plain", v)
	if !strings.Contains(v, "↑/↓ выбор IP") {
		t.Errorf("select View missing hint:\n%s", v)
	}

	// Wrap up and down.
	next, _ := m.Update(keyRunes('k'))
	m = next.(selectModel)
	if m.cursor != len(rows)-1 {
		t.Errorf("k wrap cursor = %d; want %d", m.cursor, len(rows)-1)
	}
	next, _ = m.Update(keyRunes('j'))
	m = next.(selectModel)
	if m.cursor != 0 {
		t.Errorf("j wrap cursor = %d; want 0", m.cursor)
	}
	next, _ = m.Update(keyType(tea.KeyDown))
	m = next.(selectModel)
	if m.cursor != 1 {
		t.Errorf("down cursor = %d; want 1", m.cursor)
	}
	next, _ = m.Update(keyType(tea.KeyUp))
	m = next.(selectModel)
	if m.cursor != 0 {
		t.Errorf("up cursor = %d; want 0", m.cursor)
	}

	// Enter selects cursor.
	next, cmd := m.Update(keyType(tea.KeyEnter))
	m = next.(selectModel)
	if cmd == nil || m.selected != 0 || m.cancelled {
		t.Errorf("enter failed: %+v", m)
	}
	if strings.Contains(m.View(), "↑/↓ выбор IP") {
		t.Errorf("done select View should omit hint:\n%s", m.View())
	}

	// Digit hotkey valid and out-of-range.
	m2 := newSelectModel(Theme{Color: true}, rows, 15)
	next, cmd = m2.Update(keyRunes('9'))
	if cmd != nil {
		t.Error("out-of-range digit 9 must not quit")
	}
	next, cmd = next.Update(keyRunes('2'))
	if cmd == nil || next.(selectModel).selected != 1 {
		t.Errorf("digit 2 expected selected=1, got %+v", next.(selectModel))
	}

	// Cancel keys.
	for _, msg := range []tea.KeyMsg{keyRunes('q'), keyType(tea.KeyEsc), keyType(tea.KeyCtrlC)} {
		mc := newSelectModel(Theme{}, rows, 15)
		next, cmd = mc.Update(msg)
		if cmd == nil || !next.(selectModel).cancelled {
			t.Errorf("cancel %v did not set cancelled", msg)
		}
		if strings.Contains(next.(selectModel).View(), "❯") {
			t.Errorf("cancelled select View should not show ❯")
		}
	}

	// RunSelectIP with empty rows returns ErrCancelled immediately.
	if _, err := RunSelectIP(context.Background(), strings.NewReader(""), &bytes.Buffer{}, Theme{}, nil, 15); !errors.Is(err, ErrCancelled) {
		t.Errorf("RunSelectIP empty err = %v; want ErrCancelled", err)
	}

	// WindowSizeMsg viewport windowing clamps visible rows and scrolls with cursor.
	mv := newSelectModel(Theme{Color: false}, rows, 15)
	next, _ = mv.Update(tea.WindowSizeMsg{Width: 80, Height: 10}) // maxVisible = 3
	mv = next.(selectModel)
	if mv.maxVisibleRows() != 3 || mv.offset != 0 {
		t.Fatalf("viewport init maxVisible=%d offset=%d", mv.maxVisibleRows(), mv.offset)
	}
	for range 4 {
		next, _ = mv.Update(keyType(tea.KeyDown))
		mv = next.(selectModel)
	}
	if mv.cursor != 4 || mv.offset != 2 {
		t.Fatalf("after 4 downs: cursor=%d offset=%d, want 4/2", mv.cursor, mv.offset)
	}
	viewSlice := mv.View()
	assertWidth64(t, "select_viewport", viewSlice)
	if strings.Contains(viewSlice, "104.199.65.1") || !strings.Contains(viewSlice, "10.0.0.5") {
		t.Errorf("expected viewport to scroll past row 0 and show row 4:\n%s", viewSlice)
	}
}

func TestConfirmModelNavigationAndHotkeys(t *testing.T) {
	m := newConfirmModel(Theme{Color: false}, "Перезапустить Spotify?", true)
	if m.Init() != nil {
		t.Error("expected nil Init cmd")
	}
	v := m.View()
	if strings.ContainsRune(v, '\x1b') {
		t.Error("plain confirm View contains ESC")
	}
	if !strings.Contains(v, "[ Да ]") || !strings.Contains(v, "[ Нет ]") {
		t.Errorf("confirm View missing pills: %q", v)
	}

	// Toggle keys.
	for _, msg := range []tea.KeyMsg{keyType(tea.KeyLeft), keyType(tea.KeyRight), keyRunes('h'), keyRunes('l'), keyType(tea.KeyTab)} {
		prev := m.choice
		next, _ := m.Update(msg)
		m = next.(confirmModel)
		if m.choice == prev {
			t.Errorf("toggle key %v did not flip choice", msg)
		}
	}

	// Color view renders pill styling.
	mc := newConfirmModel(Theme{Color: true}, "Применить?", false)
	if !strings.Contains(mc.View(), "48;2;241;94;108") {
		t.Errorf("expected coral-red background for active Нет pill: %q", mc.View())
	}
	mc.choice = true
	if !strings.Contains(mc.View(), "48;2;29;185;84") {
		t.Errorf("expected green background for active Да pill: %q", mc.View())
	}

	// Hotkeys including Russian д/н.
	cases := []struct {
		r    rune
		want bool
	}{
		{'y', true}, {'Y', true}, {'д', true}, {'Д', true},
		{'n', false}, {'N', false}, {'н', false}, {'Н', false},
	}
	for _, tc := range cases {
		mh := newConfirmModel(Theme{}, "Q?", !tc.want)
		next, cmd := mh.Update(keyRunes(tc.r))
		got := next.(confirmModel)
		if cmd == nil || got.choice != tc.want || !got.done {
			t.Errorf("key %q: choice=%v done=%v cmd=%v; want %v", tc.r, got.choice, got.done, cmd, tc.want)
		}
	}

	// Enter confirms active choice.
	me := newConfirmModel(Theme{}, "Q?", true)
	next, cmd := me.Update(keyType(tea.KeyEnter))
	if cmd == nil || !next.(confirmModel).choice {
		t.Errorf("enter failed: %+v", next.(confirmModel))
	}

	// Cancel keys.
	for _, msg := range []tea.KeyMsg{keyType(tea.KeyEsc), keyType(tea.KeyCtrlC)} {
		mx := newConfirmModel(Theme{}, "Q?", true)
		next, cmd = mx.Update(msg)
		if cmd == nil || !next.(confirmModel).cancelled {
			t.Errorf("cancel %v did not set cancelled", msg)
		}
		if !strings.Contains(next.(confirmModel).View(), "отменено") {
			t.Errorf("cancelled view missing отменено: %q", next.(confirmModel).View())
		}
	}
}
