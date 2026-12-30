package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

func mergeCandidates(local, online []string) []string {
	seen := make(map[string]struct{}, len(local)+len(online))
	out := make([]string, 0, len(local)+len(online))
	for _, list := range [][]string{local, online} {
		for _, raw := range list {
			ip := strings.TrimSpace(raw)
			if ip == "" {
				continue
			}
			if _, ok := seen[ip]; ok {
				continue
			}
			seen[ip] = struct{}{}
			out = append(out, ip)
		}
	}
	return out
}

func toResultEntries(results []probe.IPResult, minPass int) []storage.ResultEntry {
	entries := make([]storage.ResultEntry, len(results))
	for i, r := range results {
		entries[i] = storage.ResultEntry{
			IP: r.IP, PassedCount: r.PassedCount, TotalDomains: r.TotalDomains,
			Latency: r.Latency, LatencyFailed: r.LatencyFailed,
			Working: r.PassedCount >= minPass, PassedDomains: r.PassedDomains, FailedDomains: r.FailedDomains,
		}
	}
	return entries
}

func filterWorking(results []probe.IPResult, minPass int) []probe.IPResult {
	working := make([]probe.IPResult, 0, len(results))
	for _, r := range results {
		if r.PassedCount >= minPass {
			working = append(working, r)
		}
	}
	return working
}

func toTableRows(working []probe.IPResult, totalDomains, minPass int) []ui.TableRow {
	rows := make([]ui.TableRow, len(working))
	for i, r := range working {
		rows[i] = ui.TableRow{
			Index: i + 1, IP: r.IP, Passed: r.PassedCount, Total: totalDomains,
			Latency: r.Latency, LatencyFailed: r.LatencyFailed,
			Working: r.PassedCount >= minPass, MiscOK: r.HasPassedDomain(miscCDNHost),
		}
	}
	return rows
}

func removeManagedViaDeps(d deps, managed []string) (bool, error) {
	if d.removeManagedResult != nil {
		return d.removeManagedResult(d.hostsPath, d.baseDir, managed)
	}
	if err := d.removeManaged(d.hostsPath, d.baseDir, managed); err != nil {
		return false, err
	}
	return true, nil
}

func checkOrigBackupExists(origBackup string, d deps) (bool, error) {
	err := validateRegularIfExists(origBackup, "резервная копия")
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return d.fileExists(origBackup), nil
	}
	return false, err
}

func runRestore(ctx context.Context, cfg config, start time.Time, d deps) int {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, "Режим --dry-run", "hosts не восстановлен")
		return 0
	}
	origBackup := filepath.Join(d.baseDir, hosts.OrigBackupName)
	hasBackup, err := checkOrigBackupExists(origBackup, d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка проверки %s: %v", hosts.OrigBackupName, err))
		return 1
	}
	hostDetail, changed, err := performRestore(origBackup, hasBackup, d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, err.Error())
		return 1
	}
	lines := []string{hostDetail}
	if changed {
		lines = append(lines, flushDNSReport(ctx, d))
		if spLine := maybeRestartSpotify(ctx, cfg, d); spLine != "" {
			lines = append(lines, spLine)
		}
	} else {
		lines = append(lines, "DNS-кэш не сбрасывался")
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, "Восстановление завершено", formatElapsed(d.now().Sub(start)), lines, false)
	return 0
}

func performRestore(origBackup string, hasBackup bool, d deps) (string, bool, error) {
	if hasBackup {
		if err := d.restoreHosts(d.hostsPath, origBackup); err != nil {
			return "", false, fmt.Errorf("ошибка восстановления hosts из %s: %w", hosts.OrigBackupName, err)
		}
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", "восстановлен из "+hosts.OrigBackupName, "")
		return "hosts восстановлен из " + hosts.OrigBackupName, true, nil
	}
	changed, err := removeManagedViaDeps(d, domains.AllManagedHosts(true))
	if err != nil {
		return "", false, fmt.Errorf("ошибка очистки управляемого блока в hosts: %w", err)
	}
	if !changed {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", "управляемые записи Spotify не найдены (без изменений)", "")
		return fmt.Sprintf("управляемые записи Spotify не найдены (копия %s не найдена)", hosts.OrigBackupName), false, nil
	}
	ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("удалён блок %s и записи Spotify", hosts.BeginMarker), "")
	return fmt.Sprintf("удалён блок %s (копия %s не найдена)", hosts.BeginMarker, hosts.OrigBackupName), true, nil
}

func flushDNSReport(ctx context.Context, d deps) string {
	if err := d.flushDNS(ctx); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось сбросить DNS-кэш: %v", err))
		return "DNS-кэш: не удалось сбросить"
	}
	ui.RenderStepOK(d.stdout, d.theme, "DNS-кэш", "сброшен", "")
	return "DNS-кэш сброшен"
}

func renderNoCandidatesState(d deps) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, "Не найдено ни одного IP-кандидата", []string{
		"Проверьте подключение к интернету, VPN или настройки фаервола.",
		"Добавьте рабочие IP в " + ipsFileName + " рядом с программой.",
		"Запустите --doctor для диагностики или --restore для отката hosts.",
	})
}

func renderNoAliveState(d deps) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, "Ни один IP не ответил на open.spotify.com", []string{
		"Проверьте интернет, отключите VPN/прокси и повторите попытку.",
		"Увеличьте --timeout или попробуйте флаг --extra-cdn.",
		"Запустите --doctor для диагностики или --restore для отката hosts.",
	})
}

func renderNoWorkingState(d deps, minPass, totalDomains int) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, fmt.Sprintf("Рабочие IP (минимум %d/%d доменов) не найдены", minPass, totalDomains), []string{
		fmt.Sprintf("Попробуйте снизить порог --min-pass (сейчас %d) или добавить --extra-cdn.", minPass),
		"Проверьте интернет/VPN и повторите проверку позже.",
		"Запустите --doctor для диагностики или --restore для отката hosts.",
	})
}

func emitWarnings(d deps, warnings []string) {
	for _, warn := range warnings {
		ui.RenderStepWarn(d.stderr, d.theme, warn)
	}
}

func collectCandidates(ctx context.Context, ipsPath string, d deps) ([]string, bool, []string, error) {
	localIPs, err := d.loadIPs(ipsPath)
	localLoadOK := err == nil
	if err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось прочитать %s: %v", ipsFileName, err))
	}
	seeded := localIPs
	if st, stErr := d.readStatus(d.hostsPath, d.baseDir); stErr == nil && st.Active {
		if addr, ok := iputil.ParseIPv4(st.IP); ok && iputil.IsPublicIPv4(addr) {
			seeded = mergeCandidates([]string{addr.String()}, localIPs)
		}
	}
	var onlineIPs, warnings []string
	stepErr := d.runStep(ctx, d.stdout, d.theme, "Источники", func(ctx context.Context, _ ui.StepReporter) (ui.StepOutcome, error) {
		fetchStart := d.now()
		onlineIPs, warnings = d.fetchOnlineIPs(ctx, d.sourceURLs, nil, sourceFetchLimit)
		if err := ctx.Err(); err != nil {
			return ui.StepOutcome{Failed: true, Summary: err.Error()}, err
		}
		return ui.StepOutcome{
			Summary: fmt.Sprintf("%d IP из %d списков", len(onlineIPs), len(d.sourceURLs)),
			Elapsed: formatElapsed(d.now().Sub(fetchStart)),
		}, nil
	})
	emitWarnings(d, warnings)
	if stepErr != nil {
		return localIPs, localLoadOK, nil, stepErr
	}
	candidates := mergeCandidates(seeded, onlineIPs)
	if len(candidates) == 0 {
		renderNoCandidatesState(d)
		return localIPs, localLoadOK, nil, errEmptyState
	}
	ui.RenderStepInfo(d.stdout, d.theme, "Кандидаты", fmt.Sprintf("%d локальных + %d онлайн → %d уникальных", len(localIPs), len(onlineIPs), len(candidates)))
	return localIPs, localLoadOK, candidates, nil
}

func runStage1(ctx context.Context, candidates []string, d deps) ([]string, error) {
	var alive []string
	stepErr := d.runStep(ctx, d.stdout, d.theme, "Доступность", func(ctx context.Context, rep ui.StepReporter) (ui.StepOutcome, error) {
		start := d.now()
		var err error
		alive, err = d.checkStage1(ctx, candidates, func(done, total, aliveCount int) {
			rep.Update(done, total, fmt.Sprintf("живых: %d", aliveCount))
		})
		elapsed := formatElapsed(d.now().Sub(start))
		if err != nil {
			return ui.StepOutcome{Failed: true, Summary: err.Error()}, err
		}
		if len(alive) == 0 {
			return ui.StepOutcome{Failed: true, Summary: fmt.Sprintf("живых 0/%d", len(candidates))}, errEmptyState
		}
		return ui.StepOutcome{Summary: fmt.Sprintf("живых %d/%d", len(alive), len(candidates)), Elapsed: elapsed}, nil
	})
	if stepErr != nil {
		if errors.Is(stepErr, errEmptyState) {
			renderNoAliveState(d)
			return nil, errEmptyState
		}
		return nil, fmt.Errorf("ошибка проверки доступности: %w", stepErr)
	}
	return alive, nil
}

func runStage2(ctx context.Context, alive []string, checks []domains.DomainCheck, d deps) ([]probe.IPResult, error) {
	totalDomains := len(checks)
	var results []probe.IPResult
	stepErr := d.runStep(ctx, d.stdout, d.theme, "Домены и обложки", func(ctx context.Context, rep ui.StepReporter) (ui.StepOutcome, error) {
		start := d.now()
		var err error
		results, err = d.fullCheck(ctx, alive, checks, func(done, total int) {
			rep.Update(done, total, fmt.Sprintf("%d IP × %d доменов", len(alive), totalDomains))
		})
		elapsed := formatElapsed(d.now().Sub(start))
		if err != nil {
			return ui.StepOutcome{Failed: true, Summary: err.Error()}, err
		}
		return ui.StepOutcome{Summary: fmt.Sprintf("%d IP × %d доменов", len(results), totalDomains), Elapsed: elapsed}, nil
	})
	if stepErr != nil {
		return nil, fmt.Errorf("ошибка проверки доменов и обложек: %w", stepErr)
	}
	return results, nil
}

func saveScanReports(cfg config, resultsPath string, results []probe.IPResult, totalDomains int, elapsed time.Duration, d deps) {
	if cfg.Check || cfg.DryRun {
		return
	}
	entries := toResultEntries(results, cfg.MinPass)
	now := d.now()
	if err := d.writeResults(resultsPath, now, entries, totalDomains, cfg.MinPass); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось сохранить %s: %v", resultsFileName, err))
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "Отчёт", resultsFileName, "")
	}
	if d.saveResultsJSON != nil {
		jsonPath := filepath.Join(d.baseDir, resultsJSONFileName)
		snap := storage.ResultsSnapshot{
			Timestamp: now, TotalDomains: totalDomains, MinPass: cfg.MinPass,
			ElapsedSec: elapsed.Seconds(), Results: entries,
		}
		if err := d.saveResultsJSON(jsonPath, snap); err != nil {
			ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось сохранить %s: %v", resultsJSONFileName, err))
		}
	}
}

func runProbes(ctx context.Context, cfg config, candidates []string, resultsPath string, d deps) ([]probe.IPResult, int, error) {
	probeStart := d.now()
	alive, err := runStage1(ctx, candidates, d)
	if err != nil {
		return nil, 0, err
	}
	checks := domains.DefaultDomains(cfg.ExtraCDN)
	totalDomains := len(checks)
	results, err := runStage2(ctx, alive, checks, d)
	if err != nil {
		return nil, 0, err
	}
	saveScanReports(cfg, resultsPath, results, totalDomains, d.now().Sub(probeStart), d)
	working := filterWorking(results, cfg.MinPass)
	if len(working) > 0 && (cfg.Check || cfg.DryRun || cfg.Auto || !useInteractiveTUI(d)) {
		fmt.Fprintln(d.stdout)
		ui.RenderWorkingTable(d.stdout, d.theme, toTableRows(working, totalDomains, cfg.MinPass), totalDomains)
	}
	return working, totalDomains, nil
}

func saveWorkingIPs(ctx context.Context, cfg config, ipsPath string, localIPs []string, localLoadOK bool, working []probe.IPResult, d deps) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !localLoadOK {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Обновление %s пропущено из-за ошибки чтения файла.", ipsFileName))
		return nil
	}
	workingIPs := make([]string, len(working))
	for i, r := range working {
		workingIPs[i] = r.IP
	}
	if err := d.saveIPs(ipsPath, localIPs, workingIPs, cfg.Prune); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось обновить %s: %v", ipsFileName, err))
	}
	return nil
}

func writeHostsChoice(cfg config, sel probe.IPResult, d deps) (bool, error) {
	managed := domains.AllManagedHosts(cfg.ExtraCDN)
	keep := cfg.KeepBackups
	if keep <= 0 {
		keep = defaultKeepBackups
	}
	if d.updateHostsOpts != nil {
		return d.updateHostsOpts(d.hostsPath, d.baseDir, sel.IP, sel.PassedDomains, managed, keep, false)
	}
	return true, d.updateHosts(d.hostsPath, d.baseDir, sel.IP, sel.PassedDomains, managed)
}

func applySelection(ctx context.Context, cfg config, ipsPath string, localIPs []string, localLoadOK bool, working []probe.IPResult, totalDomains int, d deps) (probe.IPResult, bool, string, error) {
	sel, err := pickIP(ctx, cfg, working, totalDomains, d)
	if err != nil {
		return probe.IPResult{}, false, "", err
	}
	if err := saveWorkingIPs(ctx, cfg, ipsPath, localIPs, localLoadOK, working, d); err != nil {
		return probe.IPResult{}, false, "", err
	}
	if err := ctx.Err(); err != nil {
		return probe.IPResult{}, false, "", err
	}
	changed, err := writeHostsChoice(cfg, sel, d)
	if err != nil {
		return probe.IPResult{}, false, "", fmt.Errorf("ошибка обновления hosts: %w", err)
	}
	if !changed {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("%s (без изменений, DNS не сбрасывался)", sel.IP), "")
		return sel, false, "без изменений (DNS не сбрасывался)", nil
	}
	ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("%s (%d доменов)", sel.IP, len(sel.PassedDomains)), "")
	dnsLine := flushDNSReport(ctx, d)
	return sel, true, dnsLine, nil
}

func elevateWith(action string, fn func() error, d deps) (bool, int) {
	if d.isAdmin() {
		return false, 0
	}
	ui.RenderPermissionNotice(d.stdout, d.theme, action)
	if err := fn(); err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Не удалось перезапустить с правами администратора: %v", err))
		return true, 1
	}
	return true, 0
}

func maybeElevate(cfg config, d deps) (bool, int) {
	if cfg.Check || cfg.Status || cfg.Doctor || cfg.DryRun || cfg.Tray || cfg.Watch || cfg.Autostart != "" || cfg.Pick != "" || cfg.Remove {
		return false, 0
	}
	action := "обновления hosts"
	if cfg.Restore {
		action = "восстановления hosts"
	}
	return elevateWith(action, d.relaunchAdmin, d)
}

func reportCheckResult(cfg config, workingCount, totalDomains int, start time.Time, d deps) int {
	if workingCount == 0 {
		renderNoWorkingState(d, cfg.MinPass, totalDomains)
	}
	status := fmt.Sprintf("Найдено рабочих IP: %d (минимум %d/%d доменов)", workingCount, cfg.MinPass, totalDomains)
	if workingCount == 0 {
		status = fmt.Sprintf("Рабочих IP (минимум %d/%d доменов) не найдено", cfg.MinPass, totalDomains)
	}
	note := "Режим --check: файлы и hosts не изменены"
	if cfg.DryRun {
		note = "Режим --dry-run: файлы и hosts не изменены"
	}
	isErr := workingCount == 0
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, "Проверка завершена", formatElapsed(d.now().Sub(start)), []string{status, note}, isErr)
	if isErr {
		return 1
	}
	return 0
}

func reportApplySummary(sel probe.IPResult, totalDomains int, dnsLine, spotifyLine string, start time.Time, d deps) {
	miscMark := "—"
	if sel.HasPassedDomain(miscCDNHost) {
		miscMark = "✅"
	}
	lines := []string{
		fmt.Sprintf("IP: %s · %d/%d доменов · пинг %s", sel.IP, sel.PassedCount, totalDomains, storage.FormatLatency(sel.Latency, sel.LatencyFailed)),
		fmt.Sprintf("Обложки (%s): %s · %s", miscCDNHost, miscMark, dnsLine),
	}
	if spotifyLine != "" {
		lines = append(lines, spotifyLine)
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, "Готово", formatElapsed(d.now().Sub(start)), lines, false)
}

func runApplyAction(ctx context.Context, cfg config, start time.Time, d deps) int {
	ipsPath := filepath.Join(d.baseDir, ipsFileName)
	resultsPath := filepath.Join(d.baseDir, resultsFileName)
	localIPs, localLoadOK, candidates, err := collectCandidates(ctx, ipsPath, d)
	if err != nil {
		if !errors.Is(err, errEmptyState) {
			ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка: %v.", err))
		}
		return 1
	}
	working, totalDomains, err := runProbes(ctx, cfg, candidates, resultsPath, d)
	if err != nil {
		if !errors.Is(err, errEmptyState) {
			ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка: %v.", err))
		}
		return 1
	}
	if cfg.Check || cfg.DryRun {
		return reportCheckResult(cfg, len(working), totalDomains, start, d)
	}
	if len(working) == 0 {
		renderNoWorkingState(d, cfg.MinPass, totalDomains)
		return 1
	}
	sel, changed, dnsLine, err := applySelection(ctx, cfg, ipsPath, localIPs, localLoadOK, working, totalDomains, d)
	if err != nil {
		if errors.Is(err, ui.ErrCancelled) {
			ui.RenderStepInfo(d.stdout, d.theme, "Выбор отменён", "hosts и ips.txt не изменены")
			return 0
		}
		ui.RenderStepErr(d.stderr, d.theme, err.Error())
		return 1
	}
	var spLine string
	if changed {
		spLine = maybeRestartSpotify(ctx, cfg, d)
	}
	reportApplySummary(sel, totalDomains, dnsLine, spLine, start, d)
	return 0
}
