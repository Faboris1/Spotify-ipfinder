package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
)

const (
	elevatedHelperTimeout  = 45 * time.Second
	elevatedHelperAutoname = "autostart"
)

func forwardDataDirArgs(cfg config, explicit map[string]bool) []string {
	var args []string
	if cfg.DataDir != "" {
		args = append(args, "--data-dir", cfg.DataDir)
	}
	if cfg.HostsPath != "" && cfg.HostsPath != hosts.DefaultHostsPath {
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
	if strings.Contains(lower, "предупреждение") || strings.Contains(lower, "dns:") {
		onWarn(res.Message)
	}
}

func attachElevatedHelpers(wd *watchdog.Deps, d deps, appCfg appcfg.Config, onWarn func(string)) {
	baseRunner := resolveElevatedRunner(d)
	keep := normalizeKeepBackups(appCfg.KeepBackups)
	wd.ElevatedApply = func(ctx context.Context, ip string, passed, managed []string) (bool, error) {
		runner := func(args []string, timeout time.Duration) (int, error) { return baseRunner(ctx, args, timeout) }
		req := elevate.ElevatedApplyRequest{
			HostsPath: d.hostsPath, BackupDir: d.baseDir, IP: ip,
			Domains: passed, ManagedHosts: managed, KeepBackups: keep, FlushDNS: appCfg.FlushDNSOnChange,
		}
		res, err := elevate.RunHelperWithResult("", "apply", runner, func(reqP, resP string) []string {
			return []string{"--elevated-apply", reqP, "--elevated-result", resP}
		}, req, elevatedHelperTimeout)
		if err == nil {
			surfaceHelperWarning(res, onWarn)
		}
		return res.Changed, err
	}
	wd.ElevatedRemove = func(ctx context.Context, managed []string) error {
		runner := func(args []string, timeout time.Duration) (int, error) { return baseRunner(ctx, args, timeout) }
		req := elevate.ElevatedActionRequest{
			HostsPath: d.hostsPath, BackupDir: d.baseDir, ManagedHosts: managed, FlushDNS: appCfg.FlushDNSOnChange,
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
	info, avail, err := doctor.CheckLatestRelease(ctx, nil, doctor.LatestReleaseAPIURL, "v"+appVersion)
	if err != nil {
		return watchdog.UpdateInfo{}, err
	}
	return watchdog.UpdateInfo{LatestTag: info.TagName, ReleaseURL: info.HTMLURL, Available: avail}, nil
}

func overlayWatchdogConfig(cfg config, appCfg appcfg.Config) appcfg.Config {
	out := appCfg
	if cfg.MinPass > 0 {
		out.MinPassedDomains = cfg.MinPass
	}
	out.ExtraCDN = cfg.ExtraCDN
	out.PruneDead = cfg.Prune
	if cfg.Concurrency > 0 {
		out.Concurrency = cfg.Concurrency
	}
	if cfg.Timeout > 0 {
		sec := int(cfg.Timeout.Seconds())
		if sec <= 0 {
			sec = 1
		}
		out.TimeoutSec = sec
	}
	return out
}

func newWatchdogService(cfg config, appCfg appcfg.Config, d deps, onUpdate func(watchdog.Snapshot), onNotify func(title, msg string), onEvent func(watchdog.Event)) *watchdog.Service {
	checkUpdate := d.checkUpdate
	if checkUpdate == nil {
		checkUpdate = defaultCheckUpdate
	}
	svcCfg := overlayWatchdogConfig(cfg, appCfg)
	removeResult := d.removeManagedResult
	if removeResult == nil && d.removeManaged == nil {
		removeResult = hosts.RemoveManagedWithResult
	}
	wd := watchdog.Deps{
		Config: svcCfg, DataDir: d.baseDir, HostsPath: d.hostsPath,
		Prober: makeProber(cfg, nil, nil), Now: d.now, FetchOnlineIPs: d.fetchOnlineIPs,
		LoadIPs: d.loadIPs, SaveIPs: d.saveIPs, WriteResults: d.writeResults,
		SaveResultsJSON: d.saveResultsJSON, LoadResultsJSON: d.loadResultsJSON,
		ReadStatus: d.readStatus, UpdateHosts: d.updateHostsOpts,
		RemoveManaged: d.removeManaged, RemoveManagedResult: removeResult,
		RestoreHosts: d.restoreHosts, FlushDNS: d.flushDNS,
		RestartSpotify: d.restartSpotify, SpotifyRunning: d.spotifyRunning, IsAdmin: d.isAdmin,
		CheckUpdate: checkUpdate, SaveConfig: appcfg.Save,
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
	return watchdog.NewService(wd)
}

func disableWatchdogWrites(wd *watchdog.Deps) {
	wd.SaveIPs = func(string, []string, []string, bool) error { return nil }
	wd.WriteResults = func(string, time.Time, []storage.ResultEntry, int, int) error { return nil }
	wd.SaveResultsJSON = func(string, storage.ResultsSnapshot) error { return nil }
	wd.SaveConfig = func(string, appcfg.Config) error { return nil }
	wd.UpdateHosts = func(string, string, string, []string, []string, int, bool) (bool, error) { return false, nil }
	wd.RemoveManaged = func(string, string, []string) error { return nil }
	wd.RemoveManagedResult = func(string, string, []string) (bool, error) { return false, nil }
	wd.RestoreHosts = func(string, string) error { return nil }
	wd.FlushDNS = func(context.Context) error { return nil }
	// Use a no-op instead of nil because watchdog.applyDefaultIO replaces nil with spotify.Restart.
	wd.RestartSpotify = func(context.Context) error { return nil }
	wd.ElevatedApply = nil
	wd.ElevatedRemove = nil
	wd.ElevatedRestore = nil
}

func runWatch(ctx context.Context, cfg config, appCfg appcfg.Config, d deps) int {
	if d.configLoadErr != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Ошибка чтения config.json (запись отключена): %v", d.configLoadErr))
	}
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
	svc.SetWakeFunc(wd.Wake)
	wd.Start(watchCtx)

	onAction := func(action string) {
		switch action {
		case "pause":
			svc.SetManualPaused(!svc.Snapshot().ManualPaused)
		case "scan":
			spawn(func() { svc.FullScanAndApply(watchCtx, "manual", true, false) })
		case "light":
			spawn(func() { svc.RunLightCheck(watchCtx) })
		case "spotify":
			spawn(func() { _ = svc.RestartSpotify(watchCtx) })
		}
	}

	err := d.runWatchUI(watchCtx, d.stdin, d.stdout, d.theme, svc.Snapshot, onAction)
	cancel()
	wd.Stop()
	spawnMu.Lock()
	closing = true
	spawnMu.Unlock()
	wg.Wait()
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка панели --watch: %v", err))
		return 1
	}
	return 0
}

func runPick(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, start time.Time, d deps) int {
	addr, ok := iputil.ParseIPv4(cfg.Pick)
	if !ok || !iputil.IsPublicIPv4(addr) {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Недопустимый IP %q: укажите публичный IPv4-адрес.", cfg.Pick))
		return 1
	}
	checks := domains.DefaultDomains(cfg.ExtraCDN)
	res, err := d.checkSingleIP(ctx, addr.String(), checks)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка проверки %s: %v", addr, err))
		return 1
	}
	if res.PassedCount == 0 {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("IP %s не прошёл ни одного домена Spotify (0/%d).", res.IP, len(checks)))
		return 1
	}
	if res.PassedCount < cfg.MinPass {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("IP %s прошёл только %d/%d доменов (ниже порога --min-pass=%d).", res.IP, res.PassedCount, len(checks), cfg.MinPass))
		return 1
	}
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, "Режим --dry-run", fmt.Sprintf("%s (%d/%d доменов) — hosts не изменён", res.IP, res.PassedCount, len(checks)))
		return 0
	}
	return applyPickedIP(ctx, cfg, explicit, appCfg, res, len(checks), start, d)
}

func applyPickedIP(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, res probe.IPResult, totalDomains int, start time.Time, d deps) int {
	if stop, code := elevateWith("обновления hosts", func() error {
		return d.relaunchWithArgs(buildForwardArgs(cfg, explicit, "--pick "+res.IP))
	}, d); stop {
		return code
	}
	keep := normalizeKeepBackups(appCfg.KeepBackups)
	changed, err := d.updateHostsOpts(d.hostsPath, d.baseDir, res.IP, res.PassedDomains, domains.AllManagedHosts(cfg.ExtraCDN), keep, false)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка обновления hosts: %v", err))
		return 1
	}
	dnsLine := "без изменений (DNS не сбрасывался)"
	var spLine string
	if changed {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("%s (%d доменов)", res.IP, len(res.PassedDomains)), "")
		dnsLine = flushDNSReport(ctx, d)
		spLine = maybeRestartSpotify(ctx, cfg, d)
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("%s (без изменений, DNS не сбрасывался)", res.IP), "")
	}
	reportApplySummary(res, totalDomains, dnsLine, spLine, start, d)
	return 0
}

func runRemove(ctx context.Context, cfg config, explicit map[string]bool, start time.Time, d deps) int {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, "Режим --dry-run", "управляемые записи Spotify не удалялись")
		return 0
	}
	if stop, code := elevateWith("очистки hosts", func() error {
		return d.relaunchWithArgs(buildForwardArgs(cfg, explicit, "--remove"))
	}, d); stop {
		return code
	}
	changed, err := removeManagedViaDeps(d, domains.AllManagedHosts(true))
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка удаления записей Spotify из hosts: %v", err))
		return 1
	}
	var lines []string
	if !changed {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", "управляемые записи Spotify не найдены (без изменений)", "")
		lines = []string{"Управляемые записи Spotify не найдены", "DNS-кэш не сбрасывался"}
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", "записи Spotify удалены", "")
		lines = []string{"Управляемый блок Spotify удалён (записи 0.0.0.0 сохранены)", flushDNSReport(ctx, d)}
		if spLine := maybeRestartSpotify(ctx, cfg, d); spLine != "" {
			lines = append(lines, spLine)
		}
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, "Очистка завершена", formatElapsed(d.now().Sub(start)), lines, false)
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
		return []string{"--elevated-autostart", mode, "--elevated-result", resPath}
	}, struct{}{}, elevatedHelperTimeout)
	return err
}

func runAutostart(ctx context.Context, cfg config, d deps) int {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, "Режим --dry-run", fmt.Sprintf("автозапуск (%s) не изменён", cfg.Autostart))
		return 0
	}
	if err := applyAutostartMode(ctx, cfg.Autostart, d); err != nil {
		if errors.Is(err, elevate.ErrUACCancelled) {
			ui.RenderStepInfo(d.stdout, d.theme, "Отменено", "запрос UAC отклонён")
			return 1
		}
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка управления автозапуском: %v", err))
		return 1
	}
	if cfg.Autostart == "install" {
		ui.RenderStepOK(d.stdout, d.theme, "Автозапуск", "задача Spotify-ipfinder создана", "")
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "Автозапуск", "задача Spotify-ipfinder удалена", "")
	}
	return 0
}
