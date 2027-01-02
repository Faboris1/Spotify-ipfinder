package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

const maxUnbufferedLineBytes = 4096

func useInteractiveTUI(d deps) bool {
	return d.isInputTTY() && d.theme.Animate
}

func isCancelErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, tea.ErrProgramKilled)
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

func readLineUnbufferedCtx(ctx context.Context, r io.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ch := make(chan readLineResult, 1)
	go func() {
		var buf [1]byte
		var b strings.Builder
		for {
			n, err := r.Read(buf[:])
			if n > 0 {
				if buf[0] == '\n' {
					ch <- readLineResult{line: b.String()}
					return
				}
				if b.Len() < maxUnbufferedLineBytes {
					b.WriteByte(buf[0])
				}
			}
			if err != nil {
				ch <- readLineResult{line: b.String(), err: err}
				return
			}
		}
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
		return probe.IPResult{}, errors.New(i18n.T("cli.err.select_empty"))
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
			return probe.IPResult{}, fmt.Errorf(i18n.T("cli.err.select_read"), err)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if errors.Is(err, io.EOF) {
				return probe.IPResult{}, errors.New(i18n.T("cli.err.select_eof"))
			}
			return working[0], nil
		}
		idx, convErr := strconv.Atoi(trimmed)
		if convErr == nil && idx >= 1 && idx <= len(working) {
			return working[idx-1], nil
		}
		ui.RenderStepWarn(w, theme, i18n.Tf("cli.err.select_invalid", trimmed, len(working)))
		if errors.Is(err, io.EOF) {
			return probe.IPResult{}, errors.New(i18n.T("cli.err.select_eof_invalid"))
		}
	}
	return probe.IPResult{}, errors.New(i18n.Tf("cli.err.select_max_tries", maxSelectTries))
}

func pickIP(ctx context.Context, cfg config, working []probe.IPResult, totalDomains int, d deps) (probe.IPResult, error) {
	if cfg.Auto {
		sel := working[0]
		detail := i18n.Tf("cli.scan.auto_pick_detail", sel.IP, sel.PassedCount, totalDomains, storage.FormatLatency(sel.Latency, sel.LatencyFailed))
		ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.auto_pick"), detail)
		return sel, nil
	}
	if useInteractiveTUI(d) {
		fmt.Fprintln(d.stdout)
		idx, err := d.runSelectIP(ctx, d.stdin, d.stdout, d.theme, toTableRows(working, totalDomains, cfg.MinPass), totalDomains)
		if err != nil {
			if errors.Is(err, ui.ErrCancelled) || isCancelErr(err) {
				return probe.IPResult{}, ui.ErrCancelled
			}
			return probe.IPResult{}, fmt.Errorf(i18n.T("cli.err.select_wrap"), err)
		}
		if idx < 0 || idx >= len(working) {
			return probe.IPResult{}, errors.New(i18n.Tf("cli.err.select_oob", idx))
		}
		return working[idx], nil
	}
	sel, err := selectIP(ctx, d.stdin, d.stdout, d.theme, working)
	if err != nil {
		return probe.IPResult{}, fmt.Errorf(i18n.T("cli.err.select_wrap"), err)
	}
	return sel, nil
}

func doSpotifyRestart(ctx context.Context, d deps) string {
	if err := d.restartSpotify(ctx); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.spotify.restart_warn", err))
		return i18n.T("cli.spotify.restart_manual")
	}
	ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.spotify"), i18n.T("cli.spotify.restarted"), "")
	return i18n.T("cli.spotify.restarted_line")
}

func maybeRestartSpotify(ctx context.Context, cfg config, d deps) string {
	if !d.spotifyRunning() {
		return ""
	}
	if cfg.RestartSpotify {
		return doSpotifyRestart(ctx, d)
	}
	reminder := i18n.T("cli.spotify.restart_hint")
	if !d.isInputTTY() || cfg.Auto {
		return reminder
	}
	if useInteractiveTUI(d) {
		yes, err := d.runConfirm(ctx, d.stdin, d.stdout, d.theme, i18n.T("cli.spotify.restart_prompt"), true)
		if err != nil {
			if !errors.Is(err, ui.ErrCancelled) && !isCancelErr(err) {
				ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.spotify.confirm_err", err))
			}
			return reminder
		}
		if !yes {
			return reminder
		}
		return doSpotifyRestart(ctx, d)
	}
	ui.RenderPrompt(d.stdout, d.theme, i18n.T("cli.spotify.restart_prompt_yn"))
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
		{Key: "1", Title: i18n.T("cli.menu.item1_title"), Hint: i18n.T("cli.menu.item1_hint"), Primary: true},
		{Key: "2", Title: i18n.T("cli.menu.item2_title"), Hint: i18n.T("cli.menu.item2_hint")},
		{Key: "3", Title: i18n.T("cli.menu.item3_title"), Hint: i18n.T("cli.menu.item3_hint")},
		{Key: "4", Title: i18n.T("cli.menu.item4_title"), Hint: i18n.T("cli.menu.item4_hint")},
		{Key: "5", Title: i18n.T("cli.menu.item5_title"), Hint: i18n.T("cli.menu.item5_hint")},
		{Key: "6", Title: i18n.T("cli.menu.item6_title"), Hint: i18n.T("tray.toggle_language")},
		{Key: "0", Title: i18n.T("cli.menu.item0_title")},
	}
}

func persistMenuLanguage(cfg config, appCfg appcfg.Config, d deps) {
	if cfg.DryRun || d.configLoadErr != nil || d.saveConfig == nil {
		return
	}
	if err := d.saveConfig(filepath.Join(d.baseDir, configFileName), appCfg); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.lang.save_err", err))
	}
}

func maybePickFirstRunLanguage(ctx context.Context, cfg *config, explicit map[string]bool, appCfg *appcfg.Config, d deps) (stop bool, code int, skipPause bool) {
	if explicit["lang"] || d.explicitLang || appCfg.Language != "" {
		return false, 0, false
	}
	picker := d.runLangPicker
	if picker == nil {
		picker = ui.RunLanguagePicker
	}
	chosen, err := picker(ctx, d.stdin, d.stdout, d.theme, appName, "v"+appVersion)
	if err != nil {
		if errors.Is(err, ui.ErrCancelled) || isCancelErr(err) {
			return true, 0, true
		}
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.menu.read_err", err))
		return true, 1, false
	}
	i18n.Set(chosen)
	appCfg.Language = string(chosen)
	cfg.Lang = string(chosen)
	persistMenuLanguage(*cfg, *appCfg, d)
	return false, 0, false
}

func toggleMenuLanguage(cfg *config, appCfg *appcfg.Config, d deps) {
	next := i18n.Toggle()
	appCfg.Language = string(next)
	cfg.Lang = string(next)
	persistMenuLanguage(*cfg, *appCfg, d)
}

func launchTrayFromMenu(cfg config, explicit map[string]bool, d deps) (int, bool) {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.dry_run"), i18n.T("cli.dryrun.tray"))
		return 0, true
	}
	exe, err := resolveExecutablePath()
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, err.Error())
		return 1, false
	}
	args := append([]string{"--tray"}, forwardDataDirArgs(cfg, explicit)...)
	if err := d.launchTrayDetached(exe, args); err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.menu.tray_launch_err", err))
		return 1, false
	}
	fmt.Fprintf(d.stdout, "\n  ✅ %s\n", i18n.T("cli.menu.tray_launched"))
	return 0, true
}

func maybeElevateMenuAction(dryRun bool, actionKey, modeFlag string, next config, explicit map[string]bool, d deps) (bool, int, bool) {
	if dryRun {
		return false, 0, false
	}
	stop, c := elevateWith(i18n.T(actionKey), func() error {
		return d.relaunchWithArgs(buildForwardArgs(next, explicit, modeFlag))
	}, d)
	return stop, c, c == 0
}

func dispatchMenuChoice(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, choice string, br *bufio.Reader, d deps) (handled bool, code int, skipPause bool) {
	nextDeps := d
	// Keep raw term.File (d.stdin) for Bubble Tea prompts; only wrap for plain prompts.
	if br != nil {
		nextDeps.stdin = br
	}
	switch choice {
	case "", "1":
		next := cfg
		next.Apply = true
		if stop, c, skip := maybeElevateMenuAction(next.DryRun, "cli.action.update_hosts", "--apply", next, explicit, nextDeps); stop {
			return true, c, skip
		}
		return true, runApplyAction(ctx, next, appCfg, nextDeps.now(), nextDeps), ctx.Err() != nil
	case "3":
		c, skip := launchTrayFromMenu(cfg, explicit, nextDeps)
		return true, c, skip
	case "5":
		next := cfg
		next.Restore = true
		if stop, c, skip := maybeElevateMenuAction(next.DryRun, "cli.action.restore_hosts", "--restore", next, explicit, nextDeps); stop {
			return true, c, skip
		}
		return true, runRestore(ctx, next, appCfg, nextDeps.now(), nextDeps), false
	case "0":
		fmt.Fprintf(nextDeps.stdout, "\n  %s\n", i18n.T("cli.menu.goodbye"))
		return true, 0, true
	default:
		return false, 0, false
	}
}

func waitReturnToMenu(ctx context.Context, br *bufio.Reader, d deps) bool {
	fmt.Fprintln(d.stdout)
	ui.RenderPrompt(d.stdout, d.theme, i18n.T("cli.menu.press_enter_return"))
	var err error
	if br != nil {
		_, err = readLineCtx(ctx, br)
	} else {
		_, err = readLineUnbufferedCtx(ctx, d.stdin)
	}
	return err == nil
}

func showDoctorAndWait(ctx context.Context, cfg config, br *bufio.Reader, d deps) bool {
	fmt.Fprintln(d.stdout)
	_ = runDoctor(ctx, cfg, d)
	return waitReturnToMenu(ctx, br, d)
}

func runCheckAndWait(ctx context.Context, cfg config, appCfg appcfg.Config, br *bufio.Reader, d deps) (int, bool) {
	next := cfg
	next.Check = true
	code := runApplyAction(ctx, next, appCfg, d.now(), d)
	if ctx.Err() != nil {
		return code, false
	}
	return code, waitReturnToMenu(ctx, br, d)
}

func handleMenuSelection(ctx context.Context, cfg *config, explicit map[string]bool, appCfg *appcfg.Config, choice string, br *bufio.Reader, d deps) (done bool, code int, skipPause bool) {
	if choice == "2" {
		if code, ok := runCheckAndWait(ctx, *cfg, *appCfg, br, d); !ok {
			return true, code, true
		}
		return false, 0, false
	}
	if choice == "4" {
		if !showDoctorAndWait(ctx, *cfg, br, d) {
			return true, 0, true
		}
		return false, 0, false
	}
	if choice == "6" {
		toggleMenuLanguage(cfg, appCfg, d)
		return false, 0, false
	}
	if handled, c, skip := dispatchMenuChoice(ctx, *cfg, explicit, *appCfg, choice, br, d); handled {
		return true, c, skip
	}
	ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.menu.invalid_choice", choice))
	return false, 0, false
}

func runHomeMenu(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, d deps) (int, bool) {
	if stop, code, skip := maybePickFirstRunLanguage(ctx, &cfg, explicit, &appCfg, d); stop {
		return code, skip
	}
	if useInteractiveTUI(d) {
		return runHomeMenuTUI(ctx, cfg, explicit, appCfg, d)
	}
	return runHomeMenuPlain(ctx, cfg, explicit, appCfg, d)
}

func runHomeMenuTUI(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, d deps) (int, bool) {
	for {
		info, _, _ := buildStatusInfo(d)
		choice, err := d.runMenu(ctx, d.stdin, d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info), homeMenuItems())
		if err != nil {
			if errors.Is(err, ui.ErrCancelled) || isCancelErr(err) {
				return 0, true
			}
			ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.menu.read_err", err))
			return 1, false
		}
		if done, code, skip := handleMenuSelection(ctx, &cfg, explicit, &appCfg, choice, nil, d); done {
			return code, skip
		}
	}
}

func runHomeMenuPlain(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, d deps) (int, bool) {
	br := asBufReader(d.stdin)
	for {
		info, _, _ := buildStatusInfo(d)
		ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info))
		ui.RenderMenu(d.stdout, d.theme, homeMenuItems())
		fmt.Fprintln(d.stdout)
		ui.RenderPrompt(d.stdout, d.theme, i18n.T("cli.menu.prompt"))
		line, err := readLineCtx(ctx, br)
		if err != nil && !errors.Is(err, io.EOF) {
			if isCancelErr(err) {
				return 1, true
			}
			ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.menu.read_err", err))
			return 1, false
		}
		choice := strings.TrimSpace(line)
		if choice == "" && errors.Is(err, io.EOF) {
			return 0, true
		}
		if done, code, skip := handleMenuSelection(ctx, &cfg, explicit, &appCfg, choice, br, d); done {
			return code, skip
		}
		if errors.Is(err, io.EOF) {
			return 1, false
		}
	}
}

func maybePauseOnExit(d deps, cfg config) {
	if d.isStandalone == nil || !d.isStandalone() || cfg.Version || cfg.Auto || cfg.Tray || cfg.Watch {
		return
	}
	fmt.Fprintf(d.stdout, "\n  %s", i18n.T("cli.menu.press_enter_exit"))
	_, _ = asBufReader(d.stdin).ReadString('\n')
}
