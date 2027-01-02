package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
)

const maxTimeout = 30 * time.Second

var valueFlagNames = map[string]bool{
	"pick":               true,
	"data-dir":           true,
	"hosts-path":         true,
	"autostart":          true,
	"concurrency":        true,
	"timeout":            true,
	"min-pass":           true,
	"lang":               true,
	"elevated-apply":     true,
	"elevated-remove":    true,
	"elevated-restore":   true,
	"elevated-autostart": true,
	"elevated-update":    true,
	"elevated-result":    true,
}

func isValueFlag(arg string) bool {
	if strings.Contains(arg, "=") {
		return false
	}
	if name, ok := strings.CutPrefix(arg, "--"); ok {
		return valueFlagNames[name]
	}
	if name, ok := strings.CutPrefix(arg, "-"); ok {
		return valueFlagNames[name]
	}
	return false
}

func validateModeConflicts(cfg config) error {
	if cfg.Autostart != "" && cfg.Autostart != "install" && cfg.Autostart != "uninstall" {
		return errors.New(i18n.Tf("cli.err.flag_autostart", cfg.Autostart))
	}
	if countElevatedModes(cfg) > 1 {
		return errors.New(i18n.T("cli.err.flag_multi_elevated"))
	}
	if hasElevatedFlag(cfg) && (hasNonVersionActionFlag(cfg) || cfg.Auto || cfg.Prune || cfg.ExtraCDN || cfg.RestartSpotify || cfg.DryRun || cfg.Silent) {
		return errors.New(i18n.T("cli.err.flag_multi_modes"))
	}
	if cfg.Version && (hasNonVersionActionFlag(cfg) || cfg.Auto || cfg.Prune || cfg.ExtraCDN || cfg.RestartSpotify || cfg.DryRun || hasElevatedFlag(cfg)) {
		return errors.New(i18n.T("cli.err.flag_version_mix"))
	}
	if cfg.Doctor && (cfg.ExtraCDN || cfg.RestartSpotify) {
		return errors.New(i18n.T("cli.err.flag_doctor_mix"))
	}
	if cfg.RestartSpotify && (cfg.Status || cfg.Check || cfg.Autostart != "" || cfg.Tray || cfg.Watch) {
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
	if cfg.Timeout <= 0 || cfg.Timeout > maxTimeout {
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
	skipMax := cfg.Restore || cfg.Version || cfg.Status || cfg.Doctor || cfg.Remove || cfg.Autostart != "" || hasElevatedFlag(cfg)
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
	var lastVal string
	found := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a == long || a == short {
			if i+1 < len(args) {
				lastVal = args[i+1]
				found = true
				i++
			}
			continue
		}
		if val, ok := strings.CutPrefix(a, long+"="); ok {
			lastVal, found = val, true
			continue
		}
		if val, ok := strings.CutPrefix(a, short+"="); ok {
			lastVal, found = val, true
			continue
		}
		if isValueFlag(a) && i+1 < len(args) {
			i++
		}
	}
	return lastVal, found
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

func isElevatedArgs(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return false
		}
		if strings.HasPrefix(a, "--elevated-") || strings.HasPrefix(a, "-elevated-") {
			return true
		}
		if isValueFlag(a) && i+1 < len(args) {
			i++
		}
	}
	return false
}

func shouldHideConsole(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return false
		}
		if a == "--tray" || a == "-tray" || a == "--tray=true" || a == "-tray=true" {
			return true
		}
		if a == "--tray=false" || a == "-tray=false" {
			continue
		}
		if strings.HasPrefix(a, "--elevated-") || strings.HasPrefix(a, "-elevated-") {
			return true
		}
		if isValueFlag(a) && i+1 < len(args) {
			i++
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
