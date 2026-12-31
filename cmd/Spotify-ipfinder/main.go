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
	"strconv"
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

var appVersion = "2.3.6"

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
	lang                 string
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
		lang: cfg.Lang, configLoadErr: configLoadErr, saveConfig: appcfg.Save,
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

func validateModeConflicts(cfg config) error {
	if cfg.Autostart != "" && cfg.Autostart != "install" && cfg.Autostart != "uninstall" {
		return errors.New(i18n.Tf("cli.err.flag_autostart", cfg.Autostart))
	}
	if countElevatedModes(cfg) > 1 {
		return errors.New(i18n.T("cli.err.flag_multi_elevated"))
	}
	if cfg.Version && (hasNonVersionActionFlag(cfg) || cfg.Auto || cfg.Prune || cfg.ExtraCDN || cfg.RestartSpotify || cfg.DryRun || hasElevatedFlag(cfg)) {
		return errors.New(i18n.T("cli.err.flag_version_mix"))
	}
	if cfg.Doctor && (cfg.ExtraCDN || cfg.RestartSpotify) {
		return errors.New(i18n.T("cli.err.flag_doctor_mix"))
	}
	if cfg.Remove && cfg.ExtraCDN {
		return errors.New(i18n.T("cli.err.flag_remove_mix"))
	}
	if cfg.Silent && !cfg.Tray {
		return errors.New(i18n.T("cli.err.flag_silent_mix"))
	}
	return validateActionCombinations(cfg)
}

func validateActionCombinations(cfg config) error {
	if cfg.Status && (cfg.Check || cfg.Apply || cfg.Auto || cfg.Restore || cfg.Prune || cfg.Remove || cfg.Pick != "" || cfg.Doctor || cfg.Watch || cfg.Tray || cfg.Autostart != "") {
		return errors.New(i18n.T("cli.err.flag_status_mix"))
	}
	if cfg.Apply && (cfg.Check || cfg.Restore || cfg.Remove || cfg.Pick != "" || cfg.Doctor || cfg.Watch || cfg.Tray || cfg.Autostart != "") {
		return errors.New(i18n.T("cli.err.flag_apply_mix"))
	}
	if cfg.Restore && (cfg.Check || cfg.Auto || cfg.Prune || cfg.ExtraCDN || cfg.Remove || cfg.Pick != "" || cfg.Doctor || cfg.Watch || cfg.Tray || cfg.Autostart != "") {
		return errors.New(i18n.T("cli.err.flag_restore_mix"))
	}
	if cfg.Check && (cfg.Auto || cfg.Prune || cfg.Remove || cfg.Pick != "" || cfg.Doctor || cfg.Watch || cfg.Tray || cfg.Autostart != "") {
		return errors.New(i18n.T("cli.err.flag_check_mix"))
	}
	if countExtraModes(cfg) > 1 {
		return errors.New(i18n.T("cli.err.flag_multi_modes"))
	}
	if countExtraModes(cfg) > 0 && (cfg.Auto || cfg.Prune) {
		return errors.New(i18n.T("cli.err.flag_auto_prune_mix"))
	}
	return nil
}

func countElevatedModes(cfg config) int {
	n := 0
	for _, v := range []string{cfg.ElevatedApply, cfg.ElevatedRemove, cfg.ElevatedRestore, cfg.ElevatedAutostart, cfg.ElevatedUpdate} {
		if v != "" {
			n++
		}
	}
	return n
}

func countExtraModes(cfg config) int {
	n := 0
	for _, on := range []bool{cfg.Tray, cfg.Watch, cfg.Doctor, cfg.Remove, cfg.Pick != "", cfg.Autostart != ""} {
		if on {
			n++
		}
	}
	return n
}

func validateConfigBasic(cfg config) error {
	if cfg.Lang != "" {
		if _, ok := i18n.Parse(cfg.Lang); !ok {
			return errors.New(i18n.Tf("cli.err.flag_lang", cfg.Lang))
		}
	}
	if cfg.Concurrency < 1 || cfg.Concurrency > maxConcurrency {
		return errors.New(i18n.Tf("cli.err.flag_concurrency", maxConcurrency, cfg.Concurrency))
	}
	if cfg.Timeout <= 0 {
		return errors.New(i18n.Tf("cli.err.flag_timeout", cfg.Timeout))
	}
	if cfg.MinPass < 1 {
		return errors.New(i18n.Tf("cli.err.flag_min_pass", cfg.MinPass))
	}
	if err := validateModeConflicts(cfg); err != nil {
		return err
	}
	if cfg.Pick != "" {
		if err := validatePublicIPv4(cfg.Pick); err != nil {
			return fmt.Errorf("--pick: %w", err)
		}
	}
	return nil
}

func validateMinPass(cfg config) error {
	skipMax := cfg.Restore || cfg.Version || cfg.Status || cfg.Doctor || cfg.Remove || cfg.Autostart != "" || cfg.Tray || cfg.Watch || cfg.Pick != "" || hasElevatedFlag(cfg)
	maxPass := len(domains.DefaultDomains(cfg.ExtraCDN))
	if !skipMax && cfg.MinPass > maxPass {
		return errors.New(i18n.Tf("cli.err.flag_min_pass_max", cfg.MinPass, maxPass))
	}
	return nil
}

func validateConfig(cfg config) error {
	if err := validateConfigBasic(cfg); err != nil {
		return err
	}
	return validateMinPass(cfg)
}

func hasElevatedFlag(cfg config) bool {
	return countElevatedModes(cfg) > 0
}

func registerFlags(fs *flag.FlagSet, cfg *config) {
	fs.BoolVar(&cfg.Apply, "apply", false, i18n.T("cli.flag.apply"))
	fs.BoolVar(&cfg.Check, "check", false, i18n.T("cli.flag.check"))
	fs.BoolVar(&cfg.Status, "status", false, i18n.T("cli.flag.status"))
	fs.BoolVar(&cfg.Auto, "auto", false, i18n.T("cli.flag.auto"))
	fs.BoolVar(&cfg.RestartSpotify, "restart-spotify", false, i18n.T("cli.flag.restart_spotify"))
	fs.BoolVar(&cfg.ExtraCDN, "extra-cdn", false, i18n.T("cli.flag.extra_cdn"))
	fs.BoolVar(&cfg.Prune, "prune", false, i18n.T("cli.flag.prune"))
	fs.BoolVar(&cfg.Restore, "restore", false, i18n.T("cli.flag.restore"))
	fs.BoolVar(&cfg.Tray, "tray", false, i18n.T("cli.flag.tray"))
	fs.BoolVar(&cfg.Silent, "silent", false, i18n.T("cli.flag.silent"))
	fs.BoolVar(&cfg.Watch, "watch", false, i18n.T("cli.flag.watch"))
	fs.BoolVar(&cfg.Doctor, "doctor", false, i18n.T("cli.flag.doctor"))
	fs.StringVar(&cfg.Pick, "pick", "", i18n.T("cli.flag.pick"))
	fs.BoolVar(&cfg.Remove, "remove", false, i18n.T("cli.flag.remove"))
	fs.BoolVar(&cfg.DryRun, "dry-run", false, i18n.T("cli.flag.dry_run"))
	fs.StringVar(&cfg.DataDir, "data-dir", "", i18n.T("cli.flag.data_dir"))
	fs.StringVar(&cfg.HostsPath, "hosts-path", "", i18n.T("cli.flag.hosts_path"))
	fs.StringVar(&cfg.Autostart, "autostart", "", i18n.T("cli.flag.autostart"))
	fs.IntVar(&cfg.Concurrency, "concurrency", defaultConcurrency, i18n.T("cli.flag.concurrency"))
	fs.DurationVar(&cfg.Timeout, "timeout", defaultTimeout, i18n.T("cli.flag.timeout"))
	fs.IntVar(&cfg.MinPass, "min-pass", defaultMinPass, i18n.T("cli.flag.min_pass"))
	fs.BoolVar(&cfg.NoColor, "no-color", false, i18n.T("cli.flag.no_color"))
	fs.StringVar(&cfg.Lang, "lang", "", i18n.T("cli.flag.lang"))
	fs.BoolVar(&cfg.Version, "version", false, i18n.T("cli.flag.version"))
	fs.StringVar(&cfg.ElevatedApply, "elevated-apply", "", "")
	fs.StringVar(&cfg.ElevatedRemove, "elevated-remove", "", "")
	fs.StringVar(&cfg.ElevatedRestore, "elevated-restore", "", "")
	fs.StringVar(&cfg.ElevatedAutostart, "elevated-autostart", "", "")
	fs.StringVar(&cfg.ElevatedUpdate, "elevated-update", "", "")
	fs.StringVar(&cfg.ElevatedResult, "elevated-result", "", "")
	fs.BoolVar(&cfg.FromElevationRestart, "from-elevation-restart", false, "")
}

func extractFlagValue(args []string, name string) (string, bool) {
	long := "--" + name
	short := "-" + name
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return "", false
		}
		if a == long || a == short {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
		if val, ok := strings.CutPrefix(a, long+"="); ok {
			return val, true
		}
		if val, ok := strings.CutPrefix(a, short+"="); ok {
			return val, true
		}
	}
	return "", false
}

func detectInitialLang(args []string, dataDir string) i18n.Lang {
	if raw, ok := extractFlagValue(args, "lang"); ok {
		if l, valid := i18n.Parse(raw); valid {
			return l
		}
	}
	if dataDir != "" {
		if appCfg, err := appcfg.Load(filepath.Join(dataDir, configFileName), false); err == nil && appCfg.Language != "" {
			return appCfg.EffectiveLang()
		}
	}
	return i18n.LangRU
}

func parseFlagsRaw(args []string, stderr io.Writer) (config, map[string]bool, error) {
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfg config
	registerFlags(fs, &cfg)
	if err := fs.Parse(args); err != nil {
		return config{}, nil, err
	}
	if fs.NArg() > 0 {
		return config{}, nil, errors.New(i18n.Tf("cli.err.flag_unexpected", strings.Join(fs.Args(), " ")))
	}
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if err := validateConfigBasic(cfg); err != nil {
		return config{}, nil, err
	}
	return cfg, explicit, nil
}

func hasNonVersionActionFlag(cfg config) bool {
	return cfg.Check || cfg.Apply || cfg.Auto || cfg.Restore || cfg.Status || cfg.Tray || cfg.Watch || cfg.Doctor || cfg.Pick != "" || cfg.Remove || cfg.Autostart != ""
}

func hasActionFlag(cfg config) bool {
	return cfg.Version || hasNonVersionActionFlag(cfg)
}

func appendBoolFlag(args []string, explicit map[string]bool, name string, val bool) []string {
	if explicit[name] && !val {
		return append(args, "--"+name+"=false")
	}
	if val {
		return append(args, "--"+name)
	}
	return args
}

func appendLangFlag(args []string, cfg config, explicit map[string]bool) []string {
	if explicit["lang"] || cfg.Lang != "" {
		return append(args, "--lang", cfg.Lang)
	}
	return args
}

func buildForwardArgs(cfg config, explicit map[string]bool, actionFlag string) []string {
	var args []string
	mode := ""
	if actionFlag != "" {
		fields := strings.Fields(actionFlag)
		if len(fields) > 0 {
			mode = fields[0]
		}
		args = append(args, fields...)
	}
	if mode != "--restore" && mode != "--remove" && mode != "--doctor" && mode != "--version" {
		args = appendBoolFlag(args, explicit, "extra-cdn", cfg.ExtraCDN)
	}
	if mode == "" || mode == "--apply" {
		args = appendBoolFlag(args, explicit, "prune", cfg.Prune)
	}
	args = appendBoolFlag(args, explicit, "no-color", cfg.NoColor)
	args = appendBoolFlag(args, explicit, "restart-spotify", cfg.RestartSpotify)
	args = appendBoolFlag(args, explicit, "dry-run", cfg.DryRun)
	args = appendBoolFlag(args, explicit, "silent", cfg.Silent)
	args = appendLangFlag(args, cfg, explicit)
	if cfg.DataDir != "" {
		args = append(args, "--data-dir", cfg.DataDir)
	}
	if cfg.HostsPath != "" {
		args = append(args, "--hosts-path", cfg.HostsPath)
	}
	if explicit["concurrency"] || cfg.Concurrency != defaultConcurrency {
		args = append(args, "--concurrency", strconv.Itoa(cfg.Concurrency))
	}
	if explicit["timeout"] || cfg.Timeout != defaultTimeout {
		args = append(args, "--timeout", cfg.Timeout.String())
	}
	if explicit["min-pass"] || cfg.MinPass != defaultMinPass {
		args = append(args, "--min-pass", strconv.Itoa(cfg.MinPass))
	}
	return args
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
