package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

func useInteractiveTUI(d deps) bool {
	return d.isInputTTY() && d.theme.Animate
}

type readLineResult struct {
	line string
	err  error
}

func asBufReader(r io.Reader) *bufio.Reader {
	if br, ok := r.(*bufio.Reader); ok {
		return br
	}
	return bufio.NewReader(r)
}

func readLineCtx(ctx context.Context, br *bufio.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ch := make(chan readLineResult, 1)
	go func() {
		line, err := br.ReadString('\n')
		ch <- readLineResult{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		return res.line, res.err
	}
}

func selectIP(ctx context.Context, r io.Reader, w io.Writer, theme ui.Theme, working []probe.IPResult) (probe.IPResult, error) {
	if len(working) == 0 {
		return probe.IPResult{}, errors.New("нет рабочих IP для выбора")
	}
	br := asBufReader(r)
	for attempt := 0; attempt < maxSelectTries; attempt++ {
		if err := ctx.Err(); err != nil {
			return probe.IPResult{}, err
		}
		fmt.Fprintln(w)
		ui.RenderSelectPrompt(w, theme, len(working))
		line, err := readLineCtx(ctx, br)
		if err != nil && !errors.Is(err, io.EOF) {
			return probe.IPResult{}, fmt.Errorf("чтение выбора: %w", err)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if errors.Is(err, io.EOF) {
				return probe.IPResult{}, errors.New("ввод завершён (EOF) без выбора IP; используйте --auto для автоматического режима")
			}
			return working[0], nil
		}
		idx, convErr := strconv.Atoi(trimmed)
		if convErr == nil && idx >= 1 && idx <= len(working) {
			return working[idx-1], nil
		}
		ui.RenderStepWarn(w, theme, fmt.Sprintf("Неверный ввод %q: введите число от 1 до %d.", trimmed, len(working)))
		if errors.Is(err, io.EOF) {
			return probe.IPResult{}, errors.New("некорректный выбор IP до завершения ввода")
		}
	}
	return probe.IPResult{}, fmt.Errorf("превышено число попыток выбора (%d)", maxSelectTries)
}

func pickIP(ctx context.Context, cfg config, working []probe.IPResult, totalDomains int, d deps) (probe.IPResult, error) {
	if cfg.Auto {
		sel := working[0]
		ui.RenderStepInfo(d.stdout, d.theme, "Автовыбор", fmt.Sprintf("%s (%d/%d, пинг %s)", sel.IP, sel.PassedCount, totalDomains, storage.FormatLatency(sel.Latency, sel.LatencyFailed)))
		return sel, nil
	}
	if useInteractiveTUI(d) {
		fmt.Fprintln(d.stdout)
		idx, err := d.runSelectIP(ctx, d.stdin, d.stdout, d.theme, toTableRows(working, totalDomains, cfg.MinPass), totalDomains)
		if err != nil {
			if errors.Is(err, ui.ErrCancelled) {
				return probe.IPResult{}, ui.ErrCancelled
			}
			return probe.IPResult{}, fmt.Errorf("ошибка выбора IP: %w", err)
		}
		if idx < 0 || idx >= len(working) {
			return probe.IPResult{}, fmt.Errorf("ошибка выбора IP: индекс %d вне диапазона", idx)
		}
		return working[idx], nil
	}
	sel, err := selectIP(ctx, d.stdin, d.stdout, d.theme, working)
	if err != nil {
		return probe.IPResult{}, fmt.Errorf("ошибка выбора IP: %w", err)
	}
	return sel, nil
}

func doSpotifyRestart(ctx context.Context, d deps) string {
	if err := d.restartSpotify(ctx); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось перезапустить Spotify: %v", err))
		return "Spotify: перезапустите вручную"
	}
	ui.RenderStepOK(d.stdout, d.theme, "Spotify", "перезапущен", "")
	return "Spotify перезапущен"
}

func maybeRestartSpotify(ctx context.Context, cfg config, d deps) string {
	if !d.spotifyRunning() {
		return ""
	}
	if cfg.RestartSpotify {
		return doSpotifyRestart(ctx, d)
	}
	const reminder = "Перезапустите Spotify, чтобы изменения вступили в силу"
	if !d.isInputTTY() || cfg.Auto {
		return reminder
	}
	if useInteractiveTUI(d) {
		yes, err := d.runConfirm(ctx, d.stdin, d.stdout, d.theme, "Перезапустить Spotify сейчас?", true)
		if err != nil {
			if !errors.Is(err, ui.ErrCancelled) {
				ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Ошибка подтверждения перезапуска Spotify: %v", err))
			}
			return reminder
		}
		if !yes {
			return reminder
		}
		return doSpotifyRestart(ctx, d)
	}
	ui.RenderPrompt(d.stdout, d.theme, "Перезапустить Spotify сейчас? [Y/n]:")
	line, err := readLineCtx(ctx, asBufReader(d.stdin))
	answer := strings.ToLower(strings.TrimSpace(line))
	if err != nil && (!errors.Is(err, io.EOF) || answer == "") {
		return reminder
	}
	switch answer {
	case "", "y", "yes", "д", "да":
		return doSpotifyRestart(ctx, d)
	default:
		return reminder
	}
}

func homeMenuItems() []ui.MenuItem {
	return []ui.MenuItem{
		{Key: "1", Title: "Найти и применить лучший IP", Hint: "Enter по умолчанию", Primary: true},
		{Key: "2", Title: "Только проверить IP", Hint: "без изменения hosts"},
		{Key: "3", Title: "Запустить в трее с автосторожем", Hint: "фоновый контроль"},
		{Key: "4", Title: "Диагностика и статус", Hint: "hosts, IPv6, обновления"},
		{Key: "5", Title: "Восстановить оригинальный hosts", Hint: "откат изменений"},
		{Key: "0", Title: "Выход"},
	}
}

func launchTrayFromMenu(cfg config, explicit map[string]bool, d deps) (int, bool) {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, "Режим --dry-run", "трей не запущен")
		return 0, true
	}
	exe, err := resolveExecutablePath()
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, err.Error())
		return 1, false
	}
	args := append([]string{"--tray"}, forwardDataDirArgs(cfg, explicit)...)
	if err := d.launchTrayDetached(exe, args); err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Не удалось запустить трей: %v", err))
		return 1, false
	}
	fmt.Fprintln(d.stdout, "\n  ✅ Трей запущен рядом с часами")
	return 0, true
}

func dispatchMenuChoice(ctx context.Context, cfg config, explicit map[string]bool, choice string, br *bufio.Reader, d deps) (handled bool, code int, skipPause bool) {
	nextDeps := d
	nextDeps.stdin = br
	switch choice {
	case "", "1":
		next := cfg
		next.Apply = true
		if !next.DryRun {
			if stop, c := elevateWith("обновления hosts", func() error {
				return nextDeps.relaunchWithArgs(buildForwardArgs(next, explicit, "--apply"))
			}, nextDeps); stop {
				return true, c, false
			}
		}
		return true, runApplyAction(ctx, next, nextDeps.now(), nextDeps), false
	case "2":
		next := cfg
		next.Check = true
		return true, runApplyAction(ctx, next, nextDeps.now(), nextDeps), false
	case "3":
		c, skip := launchTrayFromMenu(cfg, explicit, nextDeps)
		return true, c, skip
	case "5":
		next := cfg
		next.Restore = true
		if !next.DryRun {
			if stop, c := elevateWith("восстановления hosts", func() error {
				return nextDeps.relaunchWithArgs(buildForwardArgs(next, explicit, "--restore"))
			}, nextDeps); stop {
				return true, c, false
			}
		}
		return true, runRestore(ctx, next, nextDeps.now(), nextDeps), false
	case "0":
		fmt.Fprintln(nextDeps.stdout, "\n  До встречи!")
		return true, 0, true
	default:
		return false, 0, false
	}
}

func showDoctorAndWait(ctx context.Context, cfg config, br *bufio.Reader, d deps) bool {
	fmt.Fprintln(d.stdout)
	_ = runDoctor(ctx, cfg, d)
	fmt.Fprintln(d.stdout)
	ui.RenderPrompt(d.stdout, d.theme, "Нажмите Enter, чтобы вернуться в меню:")
	_, err := readLineCtx(ctx, br)
	return err == nil
}

func runHomeMenu(ctx context.Context, cfg config, explicit map[string]bool, d deps) (int, bool) {
	if useInteractiveTUI(d) {
		return runHomeMenuTUI(ctx, cfg, explicit, d)
	}
	return runHomeMenuPlain(ctx, cfg, explicit, d)
}

func runHomeMenuTUI(ctx context.Context, cfg config, explicit map[string]bool, d deps) (int, bool) {
	br := asBufReader(d.stdin)
	items := homeMenuItems()
	for {
		info, _, _ := buildStatusInfo(d)
		choice, err := d.runMenu(ctx, d.stdin, d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info), items)
		if err != nil {
			if errors.Is(err, ui.ErrCancelled) {
				return 0, true
			}
			ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка чтения ввода: %v", err))
			return 1, false
		}
		if choice == "4" {
			if !showDoctorAndWait(ctx, cfg, br, d) {
				return 0, true
			}
			continue
		}
		if handled, code, skipPause := dispatchMenuChoice(ctx, cfg, explicit, choice, br, d); handled {
			return code, skipPause
		}
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Неверный выбор %q: введите 1–5 или 0.", choice))
	}
}

func runHomeMenuPlain(ctx context.Context, cfg config, explicit map[string]bool, d deps) (int, bool) {
	br := asBufReader(d.stdin)
	items := homeMenuItems()
	for {
		info, _, _ := buildStatusInfo(d)
		ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info))
		ui.RenderMenu(d.stdout, d.theme, items)
		fmt.Fprintln(d.stdout)
		ui.RenderPrompt(d.stdout, d.theme, "Выберите действие [1–5, 0] (Enter = 1):")
		line, err := readLineCtx(ctx, br)
		if err != nil && !errors.Is(err, io.EOF) {
			ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка чтения ввода: %v", err))
			return 1, false
		}
		choice := strings.TrimSpace(line)
		if choice == "" && errors.Is(err, io.EOF) {
			return 0, true
		}
		if choice == "4" {
			if !showDoctorAndWait(ctx, cfg, br, d) {
				return 0, true
			}
			continue
		}
		if handled, code, skipPause := dispatchMenuChoice(ctx, cfg, explicit, choice, br, d); handled {
			return code, skipPause
		}
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Неверный выбор %q: введите 1–5 или 0.", choice))
		if errors.Is(err, io.EOF) {
			return 1, false
		}
	}
}

func maybePauseOnExit(d deps, cfg config) {
	if d.isStandalone == nil || !d.isStandalone() || cfg.Version || cfg.Auto || cfg.Tray || cfg.Watch {
		return
	}
	fmt.Fprint(d.stdout, "\n  Нажмите Enter для выхода...")
	_, _ = asBufReader(d.stdin).ReadString('\n')
}
