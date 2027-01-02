package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

func TestUseInteractiveTUI(t *testing.T) {
	d, _, _ := newTestDeps(t)
	if useInteractiveTUI(d) {
		t.Fatal("expected false when non-TTY and Animate=false")
	}
	d.isInputTTY = func() bool { return true }
	if useInteractiveTUI(d) {
		t.Fatal("expected false when Animate=false")
	}
	d.theme = ui.Theme{Color: true, Animate: true}
	if !useInteractiveTUI(d) {
		t.Fatal("expected true when TTY and Animate=true")
	}
}

func TestInteractiveHomeMenuTUI(t *testing.T) {
	t.Run("choice 4 then invalid then 0", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.stdin = strings.NewReader("\n")
		seq := []string{"4", "9", "0"}
		calls := 0
		d.runMenu = func(_ context.Context, _ io.Reader, _ io.Writer, _ ui.Theme, name, ver, _ string, items []ui.MenuItem) (string, error) {
			if name != appName || ver != "v"+appVersion || len(items) != 7 {
				t.Fatalf("unexpected menu args: name=%q ver=%q items=%d", name, ver, len(items))
			}
			ch := seq[calls]
			calls++
			return ch, nil
		}

		code, skipPause := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: defaultTimeout, MinPass: defaultMinPass}, d)
		if code != 0 || !skipPause || calls != 3 {
			t.Fatalf("code=%d skipPause=%v calls=%d", code, skipPause, calls)
		}
		if !strings.Contains(stdout.String(), "До встречи!") || !strings.Contains(stderr.String(), "Неверный выбор") {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("choice 2 returns to menu after enter and exits on EOF", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.stdin = strings.NewReader("\n")
		seq := []string{"2", "0"}
		calls := 0
		d.runMenu = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string, string, []ui.MenuItem) (string, error) {
			ch := seq[calls]
			calls++
			return ch, nil
		}
		code, skipPause := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: defaultTimeout, MinPass: defaultMinPass}, d)
		if code != 0 || !skipPause || calls != 2 {
			t.Fatalf("code=%d skipPause=%v calls=%d; want 0, true, 2", code, skipPause, calls)
		}
		out := stdout.String()
		for _, want := range []string{"Режим --check", "вернуться в меню", "До встречи!"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in stdout:\n%s", want, out)
			}
		}

		dEOF, _, _ := newTestDeps(t)
		dEOF.isInputTTY = func() bool { return true }
		dEOF.theme = ui.Theme{Color: true, Animate: true}
		dEOF.stdin = strings.NewReader("")
		dEOF.runMenu = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string, string, []ui.MenuItem) (string, error) {
			return "2", nil
		}
		codeEOF, skipEOF := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: defaultTimeout, MinPass: defaultMinPass}, dEOF)
		if codeEOF != 0 || !skipEOF {
			t.Fatalf("EOF wait: code=%d skipPause=%v; want 0, true", codeEOF, skipEOF)
		}
	})

	t.Run("choice 4 cancelled on doctor wait", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.stdin = strings.NewReader("")
		d.runMenu = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string, string, []ui.MenuItem) (string, error) {
			return "4", nil
		}
		code, skipPause := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: defaultTimeout, MinPass: defaultMinPass}, d)
		if code != 0 || !skipPause {
			t.Fatalf("code=%d skipPause=%v; want 0, true", code, skipPause)
		}
	})

	t.Run("cancelled and error from runMenu", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.runMenu = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string, string, []ui.MenuItem) (string, error) {
			return "", ui.ErrCancelled
		}
		code, skipPause := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: defaultTimeout, MinPass: defaultMinPass}, d)
		if code != 0 || !skipPause {
			t.Fatalf("cancelled: code=%d skipPause=%v; want 0, true", code, skipPause)
		}

		d2, _, stderr2 := newTestDeps(t)
		d2.isInputTTY = func() bool { return true }
		d2.theme = ui.Theme{Color: true, Animate: true}
		d2.runMenu = func(context.Context, io.Reader, io.Writer, ui.Theme, string, string, string, []ui.MenuItem) (string, error) {
			return "", errors.New("tty boom")
		}
		code2, skipPause2 := runWithConfig(context.Background(), config{Concurrency: 32, Timeout: defaultTimeout, MinPass: defaultMinPass}, d2)
		if code2 != 1 || skipPause2 || !strings.Contains(stderr2.String(), "tty boom") {
			t.Fatalf("error: code=%d skip=%v stderr=%q", code2, skipPause2, stderr2.String())
		}
	})
}

func TestInteractiveSelectIP(t *testing.T) {
	t.Run("renders table via runSelectIP only once and applies choice", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.runStep = func(ctx context.Context, _ io.Writer, _ ui.Theme, _ string, work func(context.Context, ui.StepReporter) (ui.StepOutcome, error)) error {
			_, err := work(ctx, noopTestReporter{})
			return err
		}
		selectCalled := 0
		d.runSelectIP = func(_ context.Context, _ io.Reader, _ io.Writer, _ ui.Theme, rows []ui.TableRow, total int) (int, error) {
			selectCalled++
			if len(rows) != 2 || total != 18 {
				t.Fatalf("unexpected rows=%d total=%d", len(rows), total)
			}
			return 1, nil
		}
		var updatedIP string
		d.updateHosts = func(_, _, ip string, _, _ []string) error { updatedIP = ip; return nil }

		if code := run(context.Background(), []string{"--apply"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if selectCalled != 1 || updatedIP != "8.8.8.8" {
			t.Fatalf("selectCalled=%d updatedIP=%q", selectCalled, updatedIP)
		}
		if strings.Contains(stdout.String(), "Рабочие IP (") {
			t.Fatalf("static table must not be printed before interactive runSelectIP:\n%s", stdout.String())
		}
		if !strings.Contains(stdout.String(), "misc.scdn.co") {
			t.Fatalf("expected apply summary in stdout:\n%s", stdout.String())
		}
	})

	t.Run("cancelled exits 0 without saving ips or updating hosts", func(t *testing.T) {
		d, stdout, stderr := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.runStep = func(ctx context.Context, _ io.Writer, _ ui.Theme, _ string, work func(context.Context, ui.StepReporter) (ui.StepOutcome, error)) error {
			_, err := work(ctx, noopTestReporter{})
			return err
		}
		d.runSelectIP = func(context.Context, io.Reader, io.Writer, ui.Theme, []ui.TableRow, int) (int, error) {
			return -1, ui.ErrCancelled
		}
		d.saveIPs = func(string, []string, []string, bool) error { t.Fatal("saveIPs must not run on cancel"); return nil }
		d.updateHosts = func(string, string, string, []string, []string) error {
			t.Fatal("updateHosts must not run on cancel")
			return nil
		}

		if code := run(context.Background(), []string{"--apply"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "Выбор отменён") || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("out of range and generic error return 1", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.isInputTTY = func() bool { return true }
		d.theme = ui.Theme{Color: true, Animate: true}
		d.runStep = func(ctx context.Context, _ io.Writer, _ ui.Theme, _ string, work func(context.Context, ui.StepReporter) (ui.StepOutcome, error)) error {
			_, err := work(ctx, noopTestReporter{})
			return err
		}
		d.runSelectIP = func(context.Context, io.Reader, io.Writer, ui.Theme, []ui.TableRow, int) (int, error) {
			return 5, nil
		}
		if code := run(context.Background(), []string{"--apply"}, d); code != 1 || !strings.Contains(stderr.String(), "вне диапазона") {
			t.Fatalf("out of range: code=%d stderr=%q", code, stderr.String())
		}

		d2, _, stderr2 := newTestDeps(t)
		d2.isInputTTY = func() bool { return true }
		d2.theme = ui.Theme{Color: true, Animate: true}
		d2.runStep = d.runStep
		d2.runSelectIP = func(context.Context, io.Reader, io.Writer, ui.Theme, []ui.TableRow, int) (int, error) {
			return -1, errors.New("select failed")
		}
		if code := run(context.Background(), []string{"--apply"}, d2); code != 1 || !strings.Contains(stderr2.String(), "select failed") {
			t.Fatalf("generic err: code=%d stderr=%q", code, stderr2.String())
		}
	})
}

func TestInteractiveConfirmSpotify(t *testing.T) {
	cases := []struct {
		name        string
		yes         bool
		err         error
		wantRestart bool
		wantSubstr  string
	}{
		{"yes restarts", true, nil, true, "Spotify перезапущен"},
		{"no reminds", false, nil, false, "Перезапустите Spotify"},
		{"cancelled reminds", false, ui.ErrCancelled, false, "Перезапустите Spotify"},
		{"error reminds", true, errors.New("confirm err"), false, "Перезапустите Spotify"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _ := newTestDeps(t)
			d.isInputTTY = func() bool { return true }
			d.theme = ui.Theme{Color: true, Animate: true}
			d.spotifyRunning = func() bool { return true }
			restarted := false
			d.restartSpotify = func(context.Context) error { restarted = true; return nil }
			d.runConfirm = func(_ context.Context, _ io.Reader, _ io.Writer, _ ui.Theme, prompt string, defaultYes bool) (bool, error) {
				if !defaultYes || !strings.Contains(prompt, "Spotify") {
					t.Fatalf("unexpected confirm args: prompt=%q defaultYes=%v", prompt, defaultYes)
				}
				return tc.yes, tc.err
			}
			got := maybeRestartSpotify(context.Background(), config{}, d)
			if restarted != tc.wantRestart || !strings.Contains(got, tc.wantSubstr) {
				t.Fatalf("restarted=%v got=%q; want %v, %q", restarted, got, tc.wantRestart, tc.wantSubstr)
			}
		})
	}
}

type noopTestReporter struct{}

func (noopTestReporter) Update(int, int, string) {}

type recordingReporter struct {
	updates []string
}

func (r *recordingReporter) Update(_, _ int, detail string) {
	r.updates = append(r.updates, detail)
}

func TestRunStepProgressAndWarningOrder(t *testing.T) {
	t.Run("records progress updates and emits warnings after step completes", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		var order []string
		var rep recordingReporter
		d.fetchOnlineIPs = func(context.Context, []string, *http.Client, int) ([]string, []string) {
			order = append(order, "fetch")
			return []string{"8.8.8.8"}, []string{"late warn"}
		}
		d.runStep = func(ctx context.Context, _ io.Writer, _ ui.Theme, label string, work func(context.Context, ui.StepReporter) (ui.StepOutcome, error)) error {
			beforeStderr := stderr.Len()
			order = append(order, "start:"+label)
			outcome, err := work(ctx, &rep)
			order = append(order, "end:"+label)
			if stderr.Len() != beforeStderr {
				t.Errorf("stderr written while runStep %q was active: %q", label, stderr.String()[beforeStderr:])
			}
			if outcome.Failed || err != nil {
				t.Errorf("unexpected failure in %q: outcome=%+v err=%v", label, outcome, err)
			}
			return err
		}
		if code := run(context.Background(), []string{"--check"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if len(rep.updates) != 2 {
			t.Fatalf("expected 2 progress updates (stage1+stage2), got %v", rep.updates)
		}
		if !strings.Contains(stderr.String(), "late warn") {
			t.Fatalf("expected warning in stderr: %q", stderr.String())
		}
		if len(order) == 0 || order[0] != "start:Источники" || order[2] != "end:Источники" {
			t.Fatalf("unexpected step order: %v", order)
		}
	})

	t.Run("zero alive marks outcome Failed", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.checkStage1 = func(context.Context, []string, func(int, int, int)) ([]string, error) {
			return nil, nil
		}
		sawFailed := false
		d.runStep = func(ctx context.Context, _ io.Writer, _ ui.Theme, label string, work func(context.Context, ui.StepReporter) (ui.StepOutcome, error)) error {
			outcome, err := work(ctx, noopTestReporter{})
			if label == "Доступность" && outcome.Failed && errors.Is(err, errEmptyState) {
				sawFailed = true
			}
			return err
		}
		if code := run(context.Background(), []string{"--check"}, d); code != 1 || !sawFailed {
			t.Fatalf("code=%d sawFailed=%v", code, sawFailed)
		}
	})

	t.Run("apply summary shows misc checkmark emoji", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		if code := run(context.Background(), []string{"--apply", "--auto"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "Обложки (misc.scdn.co): ✅") {
			t.Fatalf("expected misc checkmark in summary:\n%s", stdout.String())
		}
	})
}
