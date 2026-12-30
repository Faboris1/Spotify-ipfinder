package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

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

func forwardDataDirArgs(cfg config) []string {
	var args []string
	if cfg.DataDir != "" {
		args = append(args, "--data-dir", cfg.DataDir)
	}
	if cfg.HostsPath != "" && cfg.HostsPath != hosts.DefaultHostsPath {
		args = append(args, "--hosts-path", cfg.HostsPath)
	}
	if cfg.ExtraCDN {
		args = append(args, "--extra-cdn")
	}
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
	rep := doctor.Run(ctx, docDeps)
	ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(ui.StatusInfo{
		Active: rep.HostsStatus.Active, IP: rep.HostsStatus.IP,
		DomainCount: len(rep.HostsStatus.Domains), HasLikedCover: rep.HostsStatus.HasLikedCover,
	}))
	ui.RenderDoctor(d.stdout, d.theme, rep)
	return 0
}

func attachElevatedHelpers(wd *watchdog.Deps, d deps, appCfg appcfg.Config) {
	runner := d.runElevatedWait
	if runner == nil {
		runner = elevate.RunElevatedWait
	}
	keep := normalizeKeepBackups(appCfg.KeepBackups)
	wd.ElevatedApply = func(_ context.Context, ip string, passed, managed []string) (bool, error) {
		req := elevate.ElevatedApplyRequest{
			HostsPath: d.hostsPath, BackupDir: d.baseDir, IP: ip,
			Domains: passed, ManagedHosts: managed, KeepBackups: keep, FlushDNS: appCfg.FlushDNSOnChange,
		}
		res, err := elevate.RunHelperWithResult("", "apply", runner, func(reqP, resP string) []string {
			return []string{"--elevated-apply", reqP, "--elevated-result", resP}
		}, req, elevatedHelperTimeout)
		return res.Changed, err
	}
	wd.ElevatedRemove = func(_ context.Context, managed []string) error {
		req := elevate.ElevatedActionRequest{
			HostsPath: d.hostsPath, BackupDir: d.baseDir, ManagedHosts: managed, FlushDNS: appCfg.FlushDNSOnChange,
		}
		_, err := elevate.RunHelperWithResult("", "remove", runner, func(reqP, resP string) []string {
			return []string{"--elevated-remove", reqP, "--elevated-result", resP}
		}, req, elevatedHelperTimeout)
		return err
	}
	wd.ElevatedRestore = func(_ context.Context) error {
		req := elevate.ElevatedActionRequest{
			HostsPath: d.hostsPath, BackupDir: d.baseDir, ManagedHosts: domains.AllManagedHosts(true), FlushDNS: appCfg.FlushDNSOnChange,
		}
		_, err := elevate.RunHelperWithResult("", "restore", runner, func(reqP, resP string) []string {
			return []string{"--elevated-restore", reqP, "--elevated-result", resP}
		}, req, elevatedHelperTimeout)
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

func newWatchdogService(cfg config, appCfg appcfg.Config, d deps, onUpdate func(watchdog.Snapshot), onNotify func(title, msg string)) *watchdog.Service {
	checkUpdate := d.checkUpdate
	if checkUpdate == nil {
		checkUpdate = defaultCheckUpdate
	}
	wd := watchdog.Deps{
		Config: appCfg, DataDir: d.baseDir, HostsPath: d.hostsPath,
		Prober: makeProber(cfg, nil, nil), Now: d.now, FetchOnlineIPs: d.fetchOnlineIPs,
		LoadIPs: d.loadIPs, SaveIPs: d.saveIPs, WriteResults: d.writeResults,
		SaveResultsJSON: d.saveResultsJSON, LoadResultsJSON: d.loadResultsJSON,
		ReadStatus: d.readStatus, UpdateHosts: d.updateHostsOpts,
		RemoveManaged: d.removeManaged, RestoreHosts: d.restoreHosts, FlushDNS: d.flushDNS,
		RestartSpotify: d.restartSpotify, SpotifyRunning: d.spotifyRunning, IsAdmin: d.isAdmin,
		CheckUpdate: checkUpdate, SaveConfig: appcfg.Save, OnUpdate: onUpdate, OnNotify: onNotify,
	}
	attachElevatedHelpers(&wd, d, appCfg)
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
	wd.RestoreHosts = func(string, string) error { return nil }
	wd.FlushDNS = func(context.Context) error { return nil }
}

func runWatch(ctx context.Context, cfg config, appCfg appcfg.Config, d deps) int {
	watchCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	svc := newWatchdogService(cfg, appCfg, d, nil, nil)
	wd := watchdog.NewWatchdog(svc, d.now)
	svc.SetWakeFunc(wd.Wake)
	wd.Start(watchCtx)

	onAction := func(action string) {
		switch action {
		case "pause":
			svc.SetManualPaused(!svc.Snapshot().ManualPaused)
		case "scan":
			wg.Add(1)
			go func() { defer wg.Done(); svc.FullScanAndApply(watchCtx, "manual", true, false) }()
		case "light":
			wg.Add(1)
			go func() { defer wg.Done(); svc.RunLightCheck(watchCtx) }()
		case "spotify":
			wg.Add(1)
			go func() { defer wg.Done(); _ = svc.RestartSpotify(watchCtx) }()
		}
	}

	err := d.runWatchUI(watchCtx, d.stdin, d.stdout, d.theme, svc.Snapshot, onAction)
	cancel()
	wd.Stop()
	wg.Wait()
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка панели --watch: %v", err))
		return 1
	}
	return 0
}

func runPick(ctx context.Context, cfg config, appCfg appcfg.Config, start time.Time, d deps) int {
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
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("IP %s прошёл только %d/%d доменов (ниже порога %d).", res.IP, res.PassedCount, len(checks), cfg.MinPass))
	}
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, "Режим --dry-run", fmt.Sprintf("%s (%d/%d доменов) — hosts не изменён", res.IP, res.PassedCount, len(checks)))
		return 0
	}
	return applyPickedIP(ctx, cfg, appCfg, res, len(checks), start, d)
}

func applyPickedIP(ctx context.Context, cfg config, appCfg appcfg.Config, res probe.IPResult, totalDomains int, start time.Time, d deps) int {
	if stop, code := elevateWith("обновления hosts", func() error {
		return d.relaunchWithArgs(buildForwardArgs(cfg, "--pick "+res.IP))
	}, d); stop {
		return code
	}
	keep := normalizeKeepBackups(appCfg.KeepBackups)
	changed, err := d.updateHostsOpts(d.hostsPath, d.baseDir, res.IP, res.PassedDomains, domains.AllManagedHosts(cfg.ExtraCDN), keep, false)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка обновления hosts: %v", err))
		return 1
	}
	dnsOK := true
	if changed {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("%s (%d доменов)", res.IP, len(res.PassedDomains)), "")
		if err := d.flushDNS(ctx); err != nil {
			dnsOK = false
			ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось сбросить DNS-кэш: %v", err))
		} else {
			ui.RenderStepOK(d.stdout, d.theme, "DNS-кэш", "сброшен", "")
		}
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("%s (без изменений)", res.IP), "")
	}
	spLine := maybeRestartSpotify(ctx, cfg, d)
	reportApplySummary(res, totalDomains, dnsOK, spLine, start, d)
	return 0
}

func runRemove(ctx context.Context, cfg config, start time.Time, d deps) int {
	if cfg.DryRun {
		ui.RenderStepInfo(d.stdout, d.theme, "Режим --dry-run", "управляемые записи Spotify не удалялись")
		return 0
	}
	if stop, code := elevateWith("очистки hosts", func() error {
		return d.relaunchWithArgs(buildForwardArgs(cfg, "--remove"))
	}, d); stop {
		return code
	}
	if err := d.removeManaged(d.hostsPath, d.baseDir, domains.AllManagedHosts(true)); err != nil {
		ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка удаления записей Spotify из hosts: %v", err))
		return 1
	}
	ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", "записи Spotify удалены", "")
	dnsDetail := flushDNSReport(ctx, d)
	lines := []string{"Управляемый блок Spotify удалён (записи 0.0.0.0 сохранены)", dnsDetail}
	if spLine := maybeRestartSpotify(ctx, cfg, d); spLine != "" {
		lines = append(lines, spLine)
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
	runner := d.runElevatedWait
	if runner == nil {
		runner = elevate.RunElevatedWait
	}
	_, err := elevate.RunHelperWithResult("", elevatedHelperAutoname, runner, func(_, resPath string) []string {
		return []string{"--elevated-autostart", mode, "--elevated-result", resPath}
	}, struct{}{}, elevatedHelperTimeout)
	return err
}

func runAutostart(ctx context.Context, cfg config, d deps) int {
	if err := applyAutostartMode(ctx, cfg.Autostart, d); err != nil {
		if errors.Is(err, elevate.ErrUACCancelled) {
			ui.RenderStepInfo(d.stdout, d.theme, "Отменено", "запрос UAC отклонён")
			return 0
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
