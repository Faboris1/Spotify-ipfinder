package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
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

func resolveCLIBackupDir(d deps) (string, error) {
	if d.isAdmin == nil || !d.isAdmin() || d.allowCustomHostsPath {
		return d.baseDir, nil
	}
	protectedDir := d.protectedBackupDir
	if protectedDir == "" {
		protectedDir = hosts.ProtectedBackupDir()
	}
	if protectedDir == "" {
		if runtime.GOOS == "windows" {
			return "", errors.New(i18n.T("elev.err.backup_dir_unset"))
		}
		return d.baseDir, nil
	}
	ensureFn := d.ensureProtectedDir
	if ensureFn == nil {
		ensureFn = hosts.EnsureProtectedDir
	}
	if err := ensureFn(protectedDir); err != nil {
		return "", fmt.Errorf(i18n.T("elev.err.backup_dir_prep"), err)
	}
	return protectedDir, nil
}

func removeManagedViaDeps(d deps, managed []string) (bool, error) {
	backupDir, err := resolveCLIBackupDir(d)
	if err != nil {
		return false, err
	}
	if d.removeManagedResult != nil {
		return d.removeManagedResult(d.hostsPath, backupDir, managed)
	}
	if err := d.removeManaged(d.hostsPath, backupDir, managed); err != nil {
		return false, err
	}
	return true, nil
}

func checkOrigBackupExists(origBackup string, d deps) (bool, error) {
	err := validateRegularIfExists(origBackup, i18n.T("cli.label.backup"))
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
		ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.dry_run"), i18n.T("cli.dryrun.restore"))
		return 0
	}
	backupDir, err := resolveCLIBackupDir(d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.backup_check", hosts.OrigBackupName, err))
		return 1
	}
	origBackup := filepath.Join(backupDir, hosts.OrigBackupName)
	hasBackup, err := checkOrigBackupExists(origBackup, d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.backup_check", hosts.OrigBackupName, err))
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
		lines = append(lines, i18n.T("cli.scan.dns_not_flushed"))
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, i18n.T("cli.restore.summary"), formatElapsed(d.now().Sub(start)), lines, false)
	return 0
}

func performRestore(origBackup string, hasBackup bool, d deps) (string, bool, error) {
	if hasBackup {
		if err := d.restoreHosts(d.hostsPath, origBackup); err != nil {
			return "", false, fmt.Errorf(i18n.T("cli.err.restore_backup"), hosts.OrigBackupName, err)
		}
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.restore.from_backup", hosts.OrigBackupName), "")
		return i18n.Tf("cli.restore.from_backup_line", hosts.OrigBackupName), true, nil
	}
	changed, err := removeManagedViaDeps(d, domains.AllManagedHosts(true))
	if err != nil {
		return "", false, fmt.Errorf(i18n.T("cli.err.restore_block"), err)
	}
	if !changed {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.T("cli.remove.none_detail"), "")
		return i18n.Tf("cli.restore.none_line", hosts.OrigBackupName), false, nil
	}
	ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.restore.block_detail", hosts.BeginMarker), "")
	return i18n.Tf("cli.restore.block_line", hosts.BeginMarker, hosts.OrigBackupName), true, nil
}

func flushDNSReport(ctx context.Context, d deps) string {
	if err := d.flushDNS(ctx); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.scan.dns_flush_warn", err))
		return i18n.T("cli.scan.dns_flush_failed")
	}
	ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.dns"), i18n.T("cli.scan.dns_flushed"), "")
	return i18n.T("cli.scan.dns_flushed_line")
}

func renderNoCandidatesState(d deps) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, i18n.T("cli.empty.no_candidates_title"), []string{
		i18n.T("cli.empty.no_candidates_h1"),
		i18n.Tf("cli.empty.no_candidates_h2", ipsFileName),
		i18n.T("cli.empty.no_candidates_h3"),
	})
}

func renderNoAliveState(d deps) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, i18n.T("cli.empty.no_alive_title"), []string{
		i18n.T("cli.empty.no_alive_h1"),
		i18n.T("cli.empty.no_alive_h2"),
		i18n.T("cli.empty.no_alive_h3"),
	})
}

func renderNoWorkingState(d deps, minPass, totalDomains int) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, i18n.Tf("cli.empty.no_working_title", minPass, totalDomains), []string{
		i18n.Tf("cli.empty.no_working_h1", minPass),
		i18n.T("cli.empty.no_working_h2"),
		i18n.T("cli.empty.no_working_h3"),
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
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.err.ips_read_warn", ipsFileName, err))
	}
	seeded := localIPs
	if st, stErr := d.readStatus(d.hostsPath, d.baseDir); stErr == nil && st.Active {
		if addr, ok := iputil.ParseIPv4(st.IP); ok && iputil.IsPublicIPv4(addr) {
			seeded = mergeCandidates([]string{addr.String()}, localIPs)
		}
	}
	var onlineIPs, warnings []string
	stepErr := d.runStep(ctx, d.stdout, d.theme, i18n.T("cli.step.sources"), func(ctx context.Context, _ ui.StepReporter) (ui.StepOutcome, error) {
		fetchStart := d.now()
		onlineIPs, warnings = d.fetchOnlineIPs(ctx, d.sourceURLs, nil, sourceFetchLimit)
		if err := ctx.Err(); err != nil {
			return ui.StepOutcome{Failed: true, Summary: err.Error()}, err
		}
		return ui.StepOutcome{
			Summary: i18n.Tf("cli.scan.sources_summary", len(onlineIPs), len(d.sourceURLs)),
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
	ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.candidates"), i18n.Tf("cli.scan.candidates_summary", len(localIPs), len(onlineIPs), len(candidates)))
	return localIPs, localLoadOK, candidates, nil
}

func runStage1(ctx context.Context, candidates []string, d deps) ([]string, error) {
	var alive []string
	stepErr := d.runStep(ctx, d.stdout, d.theme, i18n.T("cli.step.stage1"), func(ctx context.Context, rep ui.StepReporter) (ui.StepOutcome, error) {
		start := d.now()
		var err error
		alive, err = d.checkStage1(ctx, candidates, func(done, total, aliveCount int) {
			rep.Update(done, total, i18n.Tf("cli.scan.stage1_progress", aliveCount))
		})
		elapsed := formatElapsed(d.now().Sub(start))
		if err != nil {
			return ui.StepOutcome{Failed: true, Summary: err.Error()}, err
		}
		if len(alive) == 0 {
			return ui.StepOutcome{Failed: true, Summary: i18n.Tf("cli.scan.stage1_summary", 0, len(candidates))}, errEmptyState
		}
		return ui.StepOutcome{Summary: i18n.Tf("cli.scan.stage1_summary", len(alive), len(candidates)), Elapsed: elapsed}, nil
	})
	if stepErr != nil {
		if errors.Is(stepErr, errEmptyState) {
			renderNoAliveState(d)
			return nil, errEmptyState
		}
		return nil, fmt.Errorf(i18n.T("cli.err.stage1"), stepErr)
	}
	return alive, nil
}

func runStage2(ctx context.Context, alive []string, checks []domains.DomainCheck, d deps) ([]probe.IPResult, error) {
	totalDomains := len(checks)
	var results []probe.IPResult
	stepErr := d.runStep(ctx, d.stdout, d.theme, i18n.T("cli.step.stage2"), func(ctx context.Context, rep ui.StepReporter) (ui.StepOutcome, error) {
		start := d.now()
		var err error
		results, err = d.fullCheck(ctx, alive, checks, func(done, total int) {
			rep.Update(done, total, i18n.Tf("cli.scan.stage2_summary", len(alive), totalDomains))
		})
		elapsed := formatElapsed(d.now().Sub(start))
		if err != nil {
			return ui.StepOutcome{Failed: true, Summary: err.Error()}, err
		}
		return ui.StepOutcome{Summary: i18n.Tf("cli.scan.stage2_summary", len(results), totalDomains), Elapsed: elapsed}, nil
	})
	if stepErr != nil {
		return nil, fmt.Errorf(i18n.T("cli.err.stage2"), stepErr)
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
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.err.results_save_warn", resultsFileName, err))
	} else {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.report"), resultsFileName, "")
	}
	if d.saveResultsJSON != nil {
		jsonPath := filepath.Join(d.baseDir, resultsJSONFileName)
		snap := storage.ResultsSnapshot{
			Timestamp: now, TotalDomains: totalDomains, MinPass: cfg.MinPass,
			ElapsedSec: elapsed.Seconds(), Results: entries,
		}
		if err := d.saveResultsJSON(jsonPath, snap); err != nil {
			ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.err.results_save_warn", resultsJSONFileName, err))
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
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.err.ips_skip_update", ipsFileName))
		return nil
	}
	workingIPs := make([]string, len(working))
	for i, r := range working {
		workingIPs[i] = r.IP
	}
	if err := d.saveIPs(ipsPath, localIPs, workingIPs, cfg.Prune); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.err.ips_update_warn", ipsFileName, err))
	}
	return nil
}

func writeHostsChoice(cfg config, sel probe.IPResult, d deps) (bool, error) {
	backupDir, err := resolveCLIBackupDir(d)
	if err != nil {
		return false, err
	}
	managed := domains.AllManagedHosts(cfg.ExtraCDN)
	keep := cfg.KeepBackups
	if keep <= 0 {
		keep = defaultKeepBackups
	}
	if d.updateHostsOpts != nil {
		return d.updateHostsOpts(d.hostsPath, backupDir, sel.IP, sel.PassedDomains, managed, keep, false)
	}
	return true, d.updateHosts(d.hostsPath, backupDir, sel.IP, sel.PassedDomains, managed)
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
		return probe.IPResult{}, false, "", errors.New(i18n.Tf("cli.err.hosts_update", err))
	}
	if !changed {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.scan.hosts_unchanged", sel.IP), "")
		return sel, false, i18n.T("cli.scan.dns_unchanged"), nil
	}
	ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.scan.hosts_updated", sel.IP, len(sel.PassedDomains)), "")
	dnsLine := flushDNSReport(ctx, d)
	return sel, true, dnsLine, nil
}

func elevateWith(action string, fn func() error, d deps) (bool, int) {
	if d.isAdmin() {
		return false, 0
	}
	ui.RenderPermissionNotice(d.stdout, d.theme, action)
	if err := fn(); err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.elevate_relaunch", err))
		return true, 1
	}
	return true, 0
}

func maybeElevate(cfg config, d deps) (bool, int) {
	if cfg.Check || cfg.Status || cfg.Doctor || cfg.DryRun || cfg.Tray || cfg.Watch || cfg.Autostart != "" || cfg.Pick != "" || cfg.Remove {
		return false, 0
	}
	action := i18n.T("cli.action.update_hosts")
	if cfg.Restore {
		action = i18n.T("cli.action.restore_hosts")
	}
	return elevateWith(action, d.relaunchAdmin, d)
}

func reportCheckResult(cfg config, workingCount, totalDomains int, start time.Time, d deps) int {
	if workingCount == 0 {
		renderNoWorkingState(d, cfg.MinPass, totalDomains)
	}
	status := i18n.Tf("cli.scan.check_found", workingCount, cfg.MinPass, totalDomains)
	if workingCount == 0 {
		status = i18n.Tf("cli.scan.check_none", cfg.MinPass, totalDomains)
	}
	note := i18n.T("cli.scan.check_mode_note")
	if cfg.DryRun {
		note = i18n.T("cli.scan.dry_mode_note")
	}
	isErr := workingCount == 0
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, i18n.T("cli.scan.check_done"), formatElapsed(d.now().Sub(start)), []string{status, note}, isErr)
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
		i18n.Tf("cli.scan.apply_ip_line", sel.IP, sel.PassedCount, totalDomains, storage.FormatLatency(sel.Latency, sel.LatencyFailed)),
		i18n.Tf("cli.scan.apply_covers_line", miscCDNHost, miscMark, dnsLine),
	}
	if spotifyLine != "" {
		lines = append(lines, spotifyLine)
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, i18n.T("cli.scan.apply_done"), formatElapsed(d.now().Sub(start)), lines, false)
}

func runApplyAction(ctx context.Context, cfg config, start time.Time, d deps) int {
	ipsPath := filepath.Join(d.baseDir, ipsFileName)
	resultsPath := filepath.Join(d.baseDir, resultsFileName)
	localIPs, localLoadOK, candidates, err := collectCandidates(ctx, ipsPath, d)
	if err != nil {
		if !errors.Is(err, errEmptyState) {
			ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.generic", err))
		}
		return 1
	}
	working, totalDomains, err := runProbes(ctx, cfg, candidates, resultsPath, d)
	if err != nil {
		if !errors.Is(err, errEmptyState) {
			ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.generic", err))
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
			ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.scan.selection_cancel"), i18n.T("cli.scan.selection_cancel_d"))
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
