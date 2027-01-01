package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/doctor"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/flyout"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/sources"
	"github.com/Faboris1/Spotify-ipfinder/internal/spotify"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/tray"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
	"github.com/Faboris1/Spotify-ipfinder/internal/watchdog"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

var appVersion = "2.3.7"

var errEmptyState = errors.New("empty state")

const (
	appName             = "Spotify-ipfinder"
	configFileName      = "config.json"
	ipsFileName         = "ips.txt"
	resultsFileName     = "results.txt"
	resultsJSONFileName = "results.json"
	miscCDNHost         = "misc.scdn.co"
	sourceFetchLimit    = 7
	maxSelectTries      = 5
	defaultConcurrency  = 32
	maxConcurrency      = 128
	defaultTimeout      = 4 * time.Second
	defaultMinPass      = 9
)

type config struct {
	Apply                bool
	Check                bool
	Status               bool
	Auto                 bool
	RestartSpotify       bool
	ExtraCDN             bool
	Prune                bool
	Restore              bool
	Tray                 bool
	Silent               bool
	Watch                bool
	Doctor               bool
	Pick                 string
	Remove               bool
	DryRun               bool
	DataDir              string
	HostsPath            string
	Autostart            string
	Concurrency          int
	Timeout              time.Duration
	MinPass              int
	NoColor              bool
	Lang                 string
	Version              bool
	KeepBackups          int
	ElevatedApply        string
	ElevatedRemove       string
	ElevatedRestore      string
	ElevatedAutostart    string
	ElevatedUpdate       string
	ElevatedResult       string
	FromElevationRestart bool
}

type stage1Func func(ctx context.Context, ips []string, onProgress func(done, total, alive int)) ([]string, error)
type fullCheckFunc func(ctx context.Context, aliveIPs []string, checks []domains.DomainCheck, onProgress func(done, total int)) ([]probe.IPResult, error)
type runStepFunc func(ctx context.Context, out io.Writer, t ui.Theme, label string, work func(ctx context.Context, rep ui.StepReporter) (ui.StepOutcome, error)) error
type runMenuFunc func(ctx context.Context, in io.Reader, out io.Writer, t ui.Theme, appName, version, statusLine string, items []ui.MenuItem) (string, error)
type runLangPickerFunc func(ctx context.Context, in io.Reader, out io.Writer, t ui.Theme, appName, version string) (i18n.Lang, error)
type runSelectIPFunc func(ctx context.Context, in io.Reader, out io.Writer, t ui.Theme, rows []ui.TableRow, totalDomains int) (int, error)
type runConfirmFunc func(ctx context.Context, in io.Reader, out io.Writer, t ui.Theme, prompt string, defaultYes bool) (bool, error)
type runWatchUIFunc func(ctx context.Context, in io.Reader, out io.Writer, t ui.Theme, snapFn func() watchdog.Snapshot, onAction func(string)) error

type deps struct {
	baseDir              string
	hostsPath            string
	theme                ui.Theme
	explicitLang         bool
	configLoadErr        error
	saveConfig           func(string, appcfg.Config) error
	isStandalone         func() bool
	isInputTTY           func() bool
	isAdmin              func() bool
	allowCustomHostsPath bool
	protectedBackupDir   string
	ensureProtectedDir   func(string) error
	relaunchAdmin        func() error
	relaunchWithArgs     func(args []string) error
	runElevatedWait      func(args []string, timeout time.Duration) (int, error)
	runElevatedWaitCtx   func(ctx context.Context, args []string, timeout time.Duration) (int, error)
	readStatus           func(hostsPath, backupDir string) (hosts.Status, error)
	spotifyRunning       func() bool
	restartSpotify       func(ctx context.Context) error
	loadIPs              func(path string) ([]string, error)
	fetchOnlineIPs       func(ctx context.Context, urls []string, client *http.Client, concurrency int) ([]string, []string)
	fetchSmartCandidates func(ctx context.Context, client *http.Client) ([]string, []string)
	fetchRegionalDomains func(ctx context.Context, client *http.Client) []domains.DomainCheck
	prober               watchdog.Prober
	checkStage1          stage1Func
	fullCheck            fullCheckFunc
	checkSingleIP        func(ctx context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error)
	runStep              runStepFunc
	runMenu              runMenuFunc
	runLangPicker        runLangPickerFunc
	runSelectIP          runSelectIPFunc
	runConfirm           runConfirmFunc
	runWatchUI           runWatchUIFunc
	saveIPs              func(path string, existing, working []string, pruneDead bool) error
	writeResults         func(path string, generatedAt time.Time, results []storage.ResultEntry, totalDomains int, minPass int) error
	saveResultsJSON      func(path string, snap storage.ResultsSnapshot) error
	loadResultsJSON      func(path string) (storage.ResultsSnapshot, error)
	updateHosts          func(hostsPath, backupDir, ip string, passedDomains, managedHosts []string) error
	updateHostsOpts      func(hostsPath, backupDir, ip string, passedDomains, managedHosts []string, keep int, force bool) (bool, error)
	updateHostsDomainIPs func(hostsPath, backupDir, ip string, passedDomains []string, domainOverrides map[string]string, managedHosts []string, keep int, force bool) (bool, error)
	removeManaged        func(hostsPath, backupDir string, managedHosts []string) error
	removeManagedResult  func(hostsPath, backupDir string, managedHosts []string) (bool, error)
	restoreHosts         func(hostsPath, backupPath string) error
	flushDNS             func(ctx context.Context) error
	launchTrayDetached   func(exePath string, args []string) error
	autostartInstall     func(ctx context.Context, exePath string) error
	autostartUninstall   func(ctx context.Context) error
	autostartQuery       func(ctx context.Context) (bool, error)
	openTarget           func(target string) error
	checkUpdate          func(ctx context.Context) (watchdog.UpdateInfo, error)
	doctorDeps           doctor.Deps
	fileExists           func(path string) bool
	now                  func() time.Time
	stdin                io.Reader
	stdout               io.Writer
	stderr               io.Writer
	sourceURLs           []string
}

func makeProber(cfg config, onStage1 func(done, total, alive int), onStage2 func(done, total int)) *probe.Prober {
	return probe.New(probe.Options{
		Concurrency: cfg.Concurrency, Timeout: cfg.Timeout,
		OnStage1Progress: onStage1, OnStage2Progress: onStage2,
	})
}

func resolveBaseDir() string {
	exe, err := resolveExecutablePath()
	if err != nil {
		return "."
	}
	if dir := filepath.Dir(exe); dir != "" {
		return dir
	}
	return "."
}

func isReadOnlyMode(cfg config) bool {
	return cfg.Check || cfg.Status || cfg.Doctor || cfg.DryRun || cfg.Version || cfg.Autostart != "" || cfg.Remove || cfg.Restore
}

func modeRejectsExtraCDN(cfg config) bool {
	return cfg.Doctor || cfg.Remove || cfg.Restore || cfg.Version
}

func modeAllowsPrune(cfg config) bool {
	return !cfg.Tray && !cfg.Watch && !cfg.Doctor && !cfg.Status && !cfg.Check &&
		!cfg.Restore && !cfg.Remove && cfg.Pick == "" && cfg.Autostart == "" && !cfg.Version
}

func applyAppConfigDefaults(cfg config, explicit map[string]bool, appCfg appcfg.Config) config {
	if !explicit["concurrency"] {
		cfg.Concurrency = appCfg.Concurrency
	}
	if !explicit["timeout"] {
		cfg.Timeout = time.Duration(appCfg.TimeoutSec) * time.Second
	}
	if !explicit["extra-cdn"] && !modeRejectsExtraCDN(cfg) {
		cfg.ExtraCDN = appCfg.ExtraCDN
	}
	if !explicit["prune"] && modeAllowsPrune(cfg) {
		cfg.Prune = appCfg.PruneDead
	}
	if !explicit["min-pass"] {
		maxPass := len(domains.DefaultDomains(cfg.ExtraCDN))
		cfg.MinPass = min(max(appCfg.MinPassedDomains, 1), maxPass)
	}
	cfg.KeepBackups = appCfg.KeepBackups
	if cfg.KeepBackups <= 0 {
		cfg.KeepBackups = defaultKeepBackups
	}
	return cfg
}

func resolveActiveLang(cfg config, explicit map[string]bool, appCfg appcfg.Config) i18n.Lang {
	if explicit["lang"] || cfg.Lang != "" {
		if l, ok := i18n.Parse(cfg.Lang); ok {
			return l
		}
	}
	return appCfg.EffectiveLang()
}

func defaultDepsWithConfig(cfg config, appCfg appcfg.Config, dataDir string, configLoadErr error) deps {
	hostsPath := cfg.HostsPath
	if hostsPath == "" {
		hostsPath = hosts.DefaultHostsPath
	}
	return deps{
		baseDir: dataDir, hostsPath: hostsPath, theme: ui.NewTheme(os.Stdout, cfg.NoColor),
		configLoadErr: configLoadErr, saveConfig: appcfg.Save,
		isStandalone: ui.IsStandaloneConsole, isInputTTY: func() bool { return ui.IsTTY(os.Stdin) },
		isAdmin: elevate.IsAdmin, relaunchAdmin: elevate.RelaunchElevated,
		relaunchWithArgs: elevate.RelaunchElevatedWithArgs, runElevatedWait: elevate.RunElevatedWait,
		runElevatedWaitCtx: elevate.RunElevatedWaitCtx,
		readStatus:         hosts.ReadStatus, spotifyRunning: spotify.IsRunning, restartSpotify: spotify.Restart,
		loadIPs: storage.LoadIPs, fetchOnlineIPs: sources.FetchOnlineIPs,
		checkStage1: func(ctx context.Context, ips []string, onP func(int, int, int)) ([]string, error) {
			return makeProber(cfg, onP, nil).CheckStage1(ctx, ips)
		},
		fullCheck: func(ctx context.Context, alive []string, checks []domains.DomainCheck, onP func(int, int)) ([]probe.IPResult, error) {
			return makeProber(cfg, nil, onP).FullCheck(ctx, alive, checks)
		},
		checkSingleIP: func(ctx context.Context, ip string, checks []domains.DomainCheck) (probe.IPResult, error) {
			return makeProber(cfg, nil, nil).CheckSingleIP(ctx, ip, checks)
		},
		runStep: ui.RunStep, runMenu: ui.RunMenu, runLangPicker: ui.RunLanguagePicker,
		runSelectIP: ui.RunSelectIP, runConfirm: ui.RunConfirm, runWatchUI: ui.RunWatchDashboard,
		saveIPs: storage.SaveIPs, writeResults: storage.WriteResults, saveResultsJSON: storage.SaveResultsJSON, loadResultsJSON: storage.LoadResultsJSON,
		updateHosts: hosts.Update, updateHostsOpts: hosts.UpdateWithOptions, updateHostsDomainIPs: hosts.UpdateWithDomainIPs,
		removeManaged: hosts.RemoveManaged, removeManagedResult: hosts.RemoveManagedWithResult,
		restoreHosts: hosts.Restore, flushDNS: hosts.FlushDNS,
		launchTrayDetached: tray.LaunchTrayDetached, autostartInstall: autostart.InstallElevated,
		autostartUninstall: autostart.UninstallElevated, autostartQuery: autostart.QueryInstalled,
		openTarget: tray.OpenTarget,
		fileExists: func(path string) bool {
			info, err := os.Lstat(path)
			return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
		},
		now: time.Now, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, sourceURLs: appCfg.ListURLs,
	}
}

func buildStatusInfo(d deps) (ui.StatusInfo, error, error) {
	st, statusErr := d.readStatus(d.hostsPath, d.baseDir)
	info := ui.StatusInfo{}
	if statusErr == nil {
		info.Active = st.Active
		info.IP = st.IP
		info.DomainCount = len(st.Domains)
		info.HasLikedCover = st.HasLikedCover
		info.HasOrigBackup = st.HasOrigBackup
		if !info.HasOrigBackup && !d.allowCustomHostsPath {
			protDir := d.protectedBackupDir
			if protDir == "" {
				protDir = hosts.ProtectedBackupDir()
			}
			if protDir != "" && !strings.EqualFold(filepath.Clean(protDir), filepath.Clean(d.baseDir)) {
				backupPath := filepath.Join(protDir, hosts.OrigBackupName)
				if d.fileExists != nil {
					info.HasOrigBackup = d.fileExists(backupPath)
				} else if bi, err := os.Lstat(backupPath); err == nil && bi.Mode()&os.ModeSymlink == 0 && bi.Mode().IsRegular() {
					info.HasOrigBackup = true
				}
			}
		}
	}
	ips, loadErr := d.loadIPs(filepath.Join(d.baseDir, ipsFileName))
	if loadErr == nil {
		info.SavedIPCount = len(ips)
	}
	info.SpotifyRunning = d.spotifyRunning()
	return info, statusErr, loadErr
}

func formatHeaderStatus(info ui.StatusInfo) string {
	if !info.Active {
		return i18n.T("ui.header.default")
	}
	cover := i18n.T("ui.header.covers_off")
	if info.HasLikedCover {
		cover = i18n.T("ui.header.covers_on")
	}
	return i18n.Tf("ui.header.active", info.IP, info.DomainCount, cover)
}

func formatElapsed(d time.Duration) string { return d.Round(time.Millisecond).String() }

func dispatchElevated(cfg config) (bool, int) {
	if cfg.ElevatedApply != "" {
		return true, handleElevatedApply(cfg.ElevatedApply)
	}
	if cfg.ElevatedRemove != "" {
		return true, handleElevatedRemove(cfg.ElevatedRemove)
	}
	if cfg.ElevatedRestore != "" {
		return true, handleElevatedRestore(cfg.ElevatedRestore)
	}
	if cfg.ElevatedAutostart != "" {
		return true, handleElevatedAutostart(cfg.ElevatedAutostart, cfg.ElevatedResult)
	}
	if cfg.ElevatedUpdate != "" {
		return true, handleElevatedUpdate(cfg.ElevatedUpdate)
	}
	return false, 0
}

func runWithAppConfig(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, d deps) (int, bool) {
	if explicit["lang"] || appCfg.Language != "" {
		i18n.Set(resolveActiveLang(cfg, explicit, appCfg))
	}
	if cfg.HostsPath != "" && !strings.EqualFold(filepath.Clean(cfg.HostsPath), filepath.Clean(hosts.DefaultHostsPath)) &&
		!d.allowCustomHostsPath && d.isAdmin != nil && d.isAdmin() {
		fmt.Fprint(d.stderr, i18n.Tf("cli.err.params", errors.New(i18n.T("cli.err.elevated_hosts_path"))))
		return 2, true
	}
	start := d.now()
	if cfg.NoColor {
		d.theme = ui.Theme{}
	}
	if cfg.Version {
		fmt.Fprintf(d.stdout, "%s v%s\n", appName, appVersion)
		return 0, true
	}
	if cfg.Doctor {
		return runDoctor(ctx, cfg, d), false
	}
	if cfg.Tray {
		return runTray(ctx, cfg, explicit, appCfg, d), true
	}
	if cfg.Watch {
		return runWatch(ctx, cfg, appCfg, d), true
	}
	if cfg.Autostart != "" {
		return runAutostart(ctx, cfg, d), false
	}
	return runConsoleMode(ctx, cfg, explicit, appCfg, start, d)
}

func runStatusCommand(d deps) int {
	info, statusErr, loadErr := buildStatusInfo(d)
	ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info))
	ui.RenderStatus(d.stdout, d.theme, info)
	code := 0
	if statusErr != nil {
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.err.hosts_read", statusErr))
		code = 1
	}
	if loadErr != nil {
		ui.RenderStepWarn(d.stderr, d.theme, i18n.Tf("cli.err.ips_read", ipsFileName, loadErr))
		code = 1
	}
	return code
}

func runConsoleMode(ctx context.Context, cfg config, explicit map[string]bool, appCfg appcfg.Config, start time.Time, d deps) (int, bool) {
	if cfg.Status {
		return runStatusCommand(d), false
	}
	if !hasActionFlag(cfg) && d.isInputTTY() {
		return runHomeMenu(ctx, cfg, explicit, appCfg, d)
	}
	info, _, _ := buildStatusInfo(d)
	ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info))
	if cfg.Pick != "" {
		return runPick(ctx, cfg, explicit, appCfg, start, d), false
	}
	if cfg.Remove {
		return runRemove(ctx, cfg, explicit, start, d), false
	}
	if stop, code := maybeElevate(cfg, d); stop {
		return code, false
	}
	if cfg.Restore {
		return runRestore(ctx, cfg, start, d), false
	}
	return runApplyAction(ctx, cfg, start, d), false
}

func shouldHideConsole(args []string) bool {
	for _, a := range args {
		if a == "--tray" || a == "-tray" || strings.HasPrefix(a, "--elevated-") || strings.HasPrefix(a, "-elevated-") {
			return true
		}
	}
	return false
}

func shouldCleanupOldBinary(cfg config) bool {
	return !isReadOnlyMode(cfg) && !cfg.Tray
}

func cleanupOldBinaryIfNeeded(cfg config) {
	if !shouldCleanupOldBinary(cfg) {
		return
	}
	if exe, exeErr := resolveExecutablePath(); exeErr == nil {
		updater.CleanupOldBinary(exe)
	}
}

func parseCLIOrExit(args []string, stop func(), restoreConsole func()) (config, map[string]bool) {
	explicitDataDir, _ := extractFlagValue(args, "data-dir")
	i18n.Set(detectInitialLang(args, appcfg.ResolveDataDir(explicitDataDir, false)))
	cfg, explicit, err := parseFlagsRaw(args, os.Stderr)
	if err != nil {
		stop()
		restoreConsole()
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprint(os.Stderr, i18n.Tf("cli.err.params", err))
		os.Exit(2)
	}
	return cfg, explicit
}

func main() {
	_ = winutil.EnableSafeDLLSearch()
	flyout.EnableDPIAwareness()
	if shouldHideConsole(os.Args[1:]) {
		tray.HideConsoleWindow()
	}
	restoreConsole := ui.InitConsole()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	cfg, explicit := parseCLIOrExit(os.Args[1:], stop, restoreConsole)
	if handled, code := dispatchElevated(cfg); handled {
		stop()
		restoreConsole()
		os.Exit(code)
	}
	cleanupOldBinaryIfNeeded(cfg)
	allowFallback := !isReadOnlyMode(cfg)
	allowCreate := allowFallback && hasActionFlag(cfg)
	dataDir := appcfg.ResolveDataDir(cfg.DataDir, allowFallback)
	appCfg, loadErr := appcfg.Load(filepath.Join(dataDir, configFileName), allowCreate)
	i18n.Set(resolveActiveLang(cfg, explicit, appCfg))
	if loadErr != nil {
		fmt.Fprint(os.Stderr, i18n.Tf("cli.err.config_warn", loadErr))
	}
	cfg = applyAppConfigDefaults(cfg, explicit, appCfg)
	if err := validateMinPass(cfg); err != nil {
		stop()
		restoreConsole()
		fmt.Fprint(os.Stderr, i18n.Tf("cli.err.params", err))
		os.Exit(2)
	}
	d := defaultDepsWithConfig(cfg, appCfg, dataDir, loadErr)
	d.explicitLang = explicit["lang"]
	code, skipPause := runWithAppConfig(ctx, cfg, explicit, appCfg, d)
	stop()
	if !skipPause && ctx.Err() == nil {
		maybePauseOnExit(d, cfg)
	}
	restoreConsole()
	os.Exit(code)
}
