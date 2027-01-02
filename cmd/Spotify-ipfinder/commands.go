package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	elevatedHelperTimeout  = 45 * time.Second
	elevatedHelperAutoname = "autostart"
)

func forwardDataDirArgs(cfg config, explicit map[string]bool) []string {
	var args []string
	args = appendLangFlag(args, cfg, explicit)
	if cfg.DataDir != "" {
		args = append(args, "--data-dir", cfg.DataDir)
	}
	if cfg.HostsPath != "" && !winutil.PathsEqual(cfg.HostsPath, hosts.DefaultHostsPath) {
		args = append(args, "--hosts-path", cfg.HostsPath)
	}
	args = appendBoolFlag(args, explicit, "extra-cdn", cfg.ExtraCDN)
	args = appendBoolFlag(args, explicit, "dry-run", cfg.DryRun)
	return args
}

func runDoctor(ctx context.Context, _ config, d deps) int {
	docDeps := d.doctorDeps
	if docDeps.HostsPath == "" {
		docDeps.HostsPath = d.hostsPath
	}
	if docDeps.DataDir == "" {
		docDeps.DataDir = d.baseDir
	}
	if docDeps.CurrentVersion == "" {
		docDeps.CurrentVersion = "v" + appVersion
	}
	if docDeps.ReadStatus == nil {
		docDeps.ReadStatus = d.readStatus
	}
	if docDeps.IsAdmin == nil {
		docDeps.IsAdmin = d.isAdmin
	}
	if docDeps.SpotifyRunning == nil {
		docDeps.SpotifyRunning = d.spotifyRunning
	}
	if docDeps.LoadIPs == nil {
		docDeps.LoadIPs = d.loadIPs
	}
	if docDeps.AutostartQuery == nil {
		if d.autostartQuery != nil {
			docDeps.AutostartQuery = d.autostartQuery
		} else {
			docDeps.AutostartQuery = autostart.QueryInstalled
		}
	}
	rep := doctor.Run(ctx, docDeps)
	ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(ui.StatusInfo{
		Active: rep.HostsStatus.Active, IP: rep.HostsStatus.IP,
		DomainCount: len(rep.HostsStatus.Domains), HasLikedCover: rep.HostsStatus.HasLikedCover,
	}))
	ui.RenderDoctor(d.stdout, d.theme, rep)
	return 0
}

func resolveElevatedRunner(d deps) func(context.Context, []string, time.Duration) (int, error) {
	if d.runElevatedWaitCtx != nil {
		return d.runElevatedWaitCtx
	}
	if d.runElevatedWait != nil {
		fn := d.runElevatedWait
		return func(_ context.Context, args []string, timeout time.Duration) (int, error) {
			return fn(args, timeout)
		}
	}
	return elevate.RunElevatedWaitCtx
}

func surfaceHelperWarning(res elevate.ElevatedResult, onWarn func(string)) {
	if onWarn == nil || res.Message == "" {
		return
	}
	lower := strings.ToLower(res.Message)
	if strings.Contains(lower, "предупреждение") || strings.Contains(lower, "warning") || strings.Contains(lower, "dns:") {
		onWarn(res.Message)
	}
}

func runElevatedApplyHelper(
	ctx context.Context,
	baseRunner func(context.Context, []string, time.Duration) (int, error),
	d deps,
	appCfg appcfg.Config,
	keep int,
	ip string,
	passed []string,
	overrides map[string]string,
	managed []string,
	onWarn func(string),
) (bool, error) {
	runner := func(args []string, timeout time.Duration) (int, error) { return baseRunner(ctx, args, timeout) }
	req := elevate.ElevatedApplyRequest{
		HostsPath: d.hostsPath, BackupDir: d.baseDir, IP: ip,
		Domains: passed, DomainOverrides: maps.Clone(overrides),
		ManagedHosts: managed, KeepBackups: keep, FlushDNS: appCfg.FlushDNSOnChange,
		Lang: string(i18n.Current()),
	}
	res, err := elevate.RunHelperWithResult("", "apply", runner, func(reqP, resP string) []string {
		return []string{"--elevated-apply", reqP, "--elevated-result", resP}
	}, req, elevatedHelperTimeout)
	if err == nil {
		surfaceHelperWarning(res, onWarn)
	}
	return res.Changed, err
}

func attachElevatedHelpers(wd *watchdog.Deps, d deps, appCfg appcfg.Config, onWarn func(string)) {
	baseRunner := resolveElevatedRunner(d)
	keep := normalizeKeepBackups(appCfg.KeepBackups)
	wd.ElevatedApply = func(ctx context.Context, ip string, passed, managed []string) (bool, error) {
		return runElevatedApplyHelper(ctx, baseRunner, d, appCfg, keep, ip, passed, nil, managed, onWarn)
	}
	wd.ElevatedApplyDomainIPs = func(ctx context.Context, ip string, passed []string, domainOverrides map[string]string, managed []string) (bool, error) {
		return runElevatedApplyHelper(ctx, baseRunner, d, appCfg, keep, ip, passed, domainOverrides, managed, onWarn)
	}
	wd.ElevatedRemove = func(ctx context.Context, managed []string) error {
		runner := func(args []string, timeout time.Duration) (int, error) { return baseRunner(ctx, args, timeout) }
		req := elevate.ElevatedActionRequest{
			HostsPath: d.hostsPath, BackupDir: d.baseDir, ManagedHosts: managed, FlushDNS: appCfg.FlushDNSOnChange,
			Lang: string(i18n.Current()),
		}
		res, err := elevate.RunHelperWithResult("", "remove", runner, func(reqP, resP string) []string {
			return []string{"--elevated-remove", reqP, "--elevated-result", resP}
		}, req, elevatedHelperTimeout)
		if err == nil {
			surfaceHelperWarning(res, onWarn)
		}
		return err
	}
	wd.ElevatedRestore = func(ctx context.Context) error {
		runner := func(args []string, timeout time.Duration) (int, error) { return baseRunner(ctx, args, timeout) }
		req := elevate.ElevatedActionRequest{
			HostsPath: d.hostsPath, BackupDir: d.baseDir, ManagedHosts: domains.AllManagedHosts(true), FlushDNS: appCfg.FlushDNSOnChange,
			Lang: string(i18n.Current()),
		}
		res, err := elevate.RunHelperWithResult("", "restore", runner, func(reqP, resP string) []string {
			return []string{"--elevated-restore", reqP, "--elevated-result", resP}
		}, req, elevatedHelperTimeout)
		if err == nil {
			surfaceHelperWarning(res, onWarn)
		}
		return err
	}
}

func defaultCheckUpdate(ctx context.Context) (watchdog.UpdateInfo, error) {
	checker := updater.NewReleaseChecker()
	defer checker.Close()
	asset, avail, err := checker.CheckLatest(ctx, "v"+appVersion)
	if err != nil {
		return watchdog.UpdateInfo{}, err
	}
	return watchdog.UpdateInfo{LatestTag: asset.Tag, ReleaseURL: asset.ReleaseURL, Available: avail}, nil
}

func overlayWatchdogConfig(cfg config, appCfg appcfg.Config) appcfg.Config {
	out := appCfg
	if cfg.MinPass > 0 {
		out.MinPassedDomains = cfg.MinPass
	}
	out.ExtraCDN = cfg.ExtraCDN
	if cfg.Prune {
		out.PruneDead = true
	}
	if cfg.Concurrency > 0 {
		out.Concurrency = cfg.Concurrency
	}
	if cfg.Timeout > 0 {
		sec := int(cfg.Timeout.Round(time.Second).Seconds())
		if sec < 1 {
			sec = 1
		}
		if sec > 30 {
			sec = 30
		}
		out.TimeoutSec = sec
	}
	return out
}

func resolveWatchdogDefaults(cfg config, d deps) (func(context.Context) (watchdog.UpdateInfo, error), func(string, string, []string) (bool, error), watchdog.Prober, func(string, appcfg.Config) error) {
	checkUpdate := d.checkUpdate
	if checkUpdate == nil {
		checkUpdate = defaultCheckUpdate
	}
	removeResult := d.removeManagedResult
	if removeResult == nil && d.removeManaged == nil {
		removeResult = hosts.RemoveManagedWithResult
	}
	prober := d.prober
	if prober == nil {
		prober = makeProber(cfg, nil, nil)
	}
	saveConfig := d.saveConfig
	if saveConfig == nil {
		saveConfig = appcfg.Save
	}
	return checkUpdate, removeResult, prober, saveConfig
}

func buildWatchdogDeps(cfg config, appCfg appcfg.Config, d deps, onUpdate func(watchdog.Snapshot), onNotify func(title, msg string), onEvent func(watchdog.Event)) watchdog.Deps {
	checkUpdate, removeResult, prober, saveConfig := resolveWatchdogDefaults(cfg, d)
	svcCfg := overlayWatchdogConfig(cfg, appCfg)
	wd := watchdog.Deps{
		Config: svcCfg, DataDir: d.baseDir, HostsPath: d.hostsPath,
		ProtectedBackupDir:        hosts.ProtectedBackupDir(),
		RequireProtectedBackupDir: runtime.GOOS == "windows",
		Prober:                    prober, Now: d.now, FetchOnlineIPs: d.fetchOnlineIPs,
		FetchSmartCandidates: d.fetchSmartCandidates, FetchRegionalDomains: d.fetchRegionalDomains,
		LoadIPs: d.loadIPs, SaveIPs: d.saveIPs, WriteResults: d.writeResults,
		SaveResultsJSON: d.saveResultsJSON, LoadResultsJSON: d.loadResultsJSON,
		ReadStatus: d.readStatus, UpdateHosts: d.updateHostsOpts, UpdateHostsDomainIPs: d.updateHostsDomainIPs,
		RemoveManaged: d.removeManaged, RemoveManagedResult: removeResult,
		RestoreHosts: d.restoreHosts, FlushDNS: d.flushDNS,
		RestartSpotify: d.restartSpotify, SpotifyRunning: d.spotifyRunning, IsAdmin: d.isAdmin,
		CheckUpdate: checkUpdate, SaveConfig: saveConfig,
		ConfigCorrupt: d.configLoadErr != nil,
		OnUpdate:      onUpdate, OnNotify: onNotify, OnEvent: onEvent,
	}
	onWarn := func(msg string) {
		if onEvent != nil {
			onEvent(watchdog.Event{At: d.now(), Level: "warn", Message: msg})
		}
	}
	attachElevatedHelpers(&wd, d, svcCfg, onWarn)
	if cfg.DryRun {
		disableWatchdogWrites(&wd)
	}
	return wd
}

func newWatchdogService(cfg config, appCfg appcfg.Config, d deps, onUpdate func(watchdog.Snapshot), onNotify func(title, msg string), onEvent func(watchdog.Event)) *watchdog.Service {
	return watchdog.NewService(buildWatchdogDeps(cfg, appCfg, d, onUpdate, onNotify, onEvent))
}

func disableWatchdogWrites(wd *watchdog.Deps) {
	wd.ProtectedBackupDir = ""
	wd.RequireProtectedBackupDir = false
	wd.SaveIPs = func(string, []string, []string, bool) error { return nil }
	wd.WriteResults = func(string, time.Time, []storage.ResultEntry, int, int) error { return nil }
	wd.SaveResultsJSON = func(string, storage.ResultsSnapshot) error { return nil }
	wd.SaveConfig = func(string, appcfg.Config) error { return nil }
	wd.UpdateHosts = func(string, string, string, []string, []string, int, bool) (bool, error) { return false, nil }
	wd.UpdateHostsDomainIPs = func(string, string, string, []string, map[string]string, []string, int, bool) (bool, error) {
		return false, nil
	}
	wd.RemoveManaged = func(string, string, []string) error { return nil }
	wd.RemoveManagedResult = func(string, string, []string) (bool, error) { return false, nil }
	wd.RestoreHosts = func(string, string) error { return nil }
	wd.FlushDNS = func(context.Context) error { return nil }
	// Use no-op stubs instead of nil so --dry-run stays strictly read-only for both admin and non-admin.
	wd.RestartSpotify = func(context.Context) error { return nil }
	wd.ElevatedApply = func(context.Context, string, []string, []string) (bool, error) { return false, nil }
	wd.ElevatedApplyDomainIPs = func(context.Context, string, []string, map[string]string, []string) (bool, error) {
		return false, nil
	}
	wd.ElevatedRemove = func(context.Context, []string) error { return nil }
	wd.ElevatedRestore = func(context.Context) error { return nil }
}

func newWatchActionHandler(watchCtx context.Context, svc *watchdog.Service, spawn func(func())) func(string) {
	var lightBusy, spotifyBusy atomic.Bool
	return func(action string) {
		switch action {
		case "pause":
			svc.TogglePause()
		case "scan":
			spawn(func() { svc.FullScanAndApply(watchCtx, "manual", true, false) })
		case "light":
			if !lightBusy.CompareAndSwap(false, true) {
				return
			}
			spawn(func() {
				defer lightBusy.Store(false)
				svc.RunManualLightCheck(watchCtx)
			})
		case "spotify":
			if !spotifyBusy.CompareAndSwap(false, true) {
				return
			}
			spawn(func() {
				defer spotifyBusy.Store(false)
				_ = svc.RestartSpotify(watchCtx)
			})
		}
	}
}

func runWatch(ctx context.Context, cfg config, appCfg appcfg.Config, d deps) int {
	watchCtx, cancel := context.WithCancel(ctx)
	var spawnMu sync.Mutex
	var closing bool
	var wg sync.WaitGroup
	spawn := func(fn func()) {
		spawnMu.Lock()
		if closing {
			spawnMu.Unlock()
			return
		}
		wg.Add(1)
		spawnMu.Unlock()
		go func() { defer wg.Done(); fn() }()
	}
	svc := newWatchdogService(cfg, appCfg, d, nil, nil, nil)
	wd := watchdog.NewWatchdog(svc, d.now)
	wd.Start(watchCtx)

	err := d.runWatchUI(watchCtx, d.stdin, d.stdout, d.theme, svc.Snapshot, newWatchActionHandler(watchCtx, svc, spawn))
	cancel()
	spawnMu.Lock()
	closing = true
	spawnMu.Unlock()
	wd.Stop()
	wg.Wait()
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, tea.ErrProgramKilled) {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.watch_panel", err))
		return 1
	}
	return 0
}

func runPick(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, start time.Time, d deps) int {
	addr, ok := iputil.ParseIPv4(cfg.Pick)
	if !ok || !iputil.IsPublicIPv4(addr) {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.pick_invalid", cfg.Pick))
		return 1
	}
	checks := domains.DefaultDomains(cfg.ExtraCDN)
	res, err := d.checkSingleIP(ctx, addr.String(), checks)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.pick_check", addr, err))
		return 1
	}
	if res.PassedCount == 0 {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.pick_zero", res.IP, len(checks)))
		return 1
	}
	if res.PassedCount < cfg.MinPass {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.pick_below_min", res.IP, res.PassedCount, len(checks), cfg.MinPass))
		return 1
	}
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.dry_run"), i18n.Tf("cli.dryrun.pick", res.IP, res.PassedCount, len(checks)))
		return 0
	}
	return applyPickedIP(ctx, cfg, explicit, appCfg, res, len(checks), start, d)
}

func applyPickedIP(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, res probe.IPResult, totalDomains int, start time.Time, d deps) int {
	if err := ctx.Err(); err != nil {
		return 1
	}
	if stop, code := elevateWith(i18n.T("cli.action.update_hosts"), func() error {
		return d.relaunchWithArgs(buildForwardArgs(cfg, explicit, "--pick "+res.IP))
	}, d); stop {
		return code
	}
	keep := normalizeKeepBackups(appCfg.KeepBackups)
	backupDir, err := resolveCLIBackupDir(d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.hosts_update", err))
		return 1
	}
	changed := true
	managed := domains.AllManagedHosts(cfg.ExtraCDN)
	if d.updateHostsOpts != nil {
		changed, err = d.updateHostsOpts(d.hostsPath, backupDir, res.IP, res.PassedDomains, managed, keep, false)
	} else if d.updateHosts != nil {
		err = d.updateHosts(d.hostsPath, backupDir, res.IP, res.PassedDomains, managed)
	} else {
		err = errors.New("hosts update handler is not configured")
	}
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.hosts_update", err))
		return 1
	}
	dnsLine := i18n.T("cli.scan.dns_unchanged")
	var spLine string
	if changed {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.scan.hosts_updated", res.IP, len(res.PassedDomains)), "")
		dnsLine = maybeFlushDNSReport(ctx, appCfg.FlushDNSOnChange, d)
		spLine = maybeRestartSpotify(ctx, cfg, d)
	} else {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.Tf("cli.scan.hosts_unchanged", res.IP), "")
	}
	reportApplySummary(res, totalDomains, dnsLine, spLine, start, d)
	return 0
}

func runRemove(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, start time.Time, d deps) int {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.dry_run"), i18n.T("cli.dryrun.remove"))
		return 0
	}
	if stop, code := elevateWith(i18n.T("cli.action.clean_hosts"), func() error {
		return d.relaunchWithArgs(buildForwardArgs(cfg, explicit, "--remove"))
	}, d); stop {
		return code
	}
	changed, err := removeManagedViaDeps(d, domains.AllManagedHosts(true))
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.err.hosts_remove", err))
		return 1
	}
	var lines []string
	if !changed {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.T("cli.remove.none_detail"), "")
		lines = []string{i18n.T("cli.remove.none_line"), i18n.T("cli.scan.dns_not_flushed")}
	} else {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.hosts"), i18n.T("cli.remove.done_detail"), "")
		lines = []string{i18n.T("cli.remove.done_line"), maybeFlushDNSReport(ctx, appCfg.FlushDNSOnChange, d)}
		if spLine := maybeRestartSpotify(ctx, cfg, d); spLine != "" {
			lines = append(lines, spLine)
		}
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, i18n.T("cli.remove.summary"), formatElapsed(d.now().Sub(start)), lines, false)
	return 0
}

func applyAutostartMode(ctx context.Context, mode string, d deps) error {
	if d.isAdmin() {
		if mode == "install" {
			exe, err := resolveExecutablePath()
			if err != nil {
				return err
			}
			return d.autostartInstall(ctx, exe)
		}
		return d.autostartUninstall(ctx)
	}
	baseRunner := resolveElevatedRunner(d)
	runner := func(args []string, timeout time.Duration) (int, error) { return baseRunner(ctx, args, timeout) }
	_, err := elevate.RunHelperWithResult("", elevatedHelperAutoname, runner, func(_, resPath string) []string {
		return []string{"--elevated-autostart", mode, "--elevated-result", resPath, "--lang", string(i18n.Current())}
	}, elevate.ElevatedAutostartRequest{Lang: string(i18n.Current())}, elevatedHelperTimeout)
	return err
}

func runAutostart(ctx context.Context, cfg config, d deps) int {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.dry_run"), i18n.Tf("cli.dryrun.autostart", cfg.Autostart))
		return 0
	}
	if err := applyAutostartMode(ctx, cfg.Autostart, d); err != nil {
		if errors.Is(err, elevate.ErrUACCancelled) {
			ui.RenderStepInfo(d.stdout, d.theme, i18n.T("cli.step.cancelled"), i18n.T("cli.autostart.uac_cancelled"))
			return 1
		}
		ui.RenderStepErr(d.stderr, d.theme, i18n.Tf("cli.autostart.err", err))
		return 1
	}
	if cfg.Autostart == "install" {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.autostart"), i18n.T("cli.autostart.installed"), "")
	} else {
		ui.RenderStepOK(d.stdout, d.theme, i18n.T("cli.step.autostart"), i18n.T("cli.autostart.removed"), "")
	}
	return 0
}
