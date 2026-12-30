package main

import (
	"bufio"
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

	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/probe"
	"github.com/Faboris1/Spotify-ipfinder/internal/sources"
	"github.com/Faboris1/Spotify-ipfinder/internal/spotify"
	"github.com/Faboris1/Spotify-ipfinder/internal/storage"
	"github.com/Faboris1/Spotify-ipfinder/internal/ui"
)

var appVersion = "1.0.0"

var errEmptyState = errors.New("empty state")

const (
	appName            = "Spotify-ipfinder"
	ipsFileName        = "ips.txt"
	resultsFileName    = "results.txt"
	miscCDNHost        = "misc.scdn.co"
	sourceFetchLimit   = 7
	maxSelectTries     = 5
	defaultConcurrency = 32
	defaultTimeout     = 4 * time.Second
	defaultMinPass     = 9
)

type config struct {
	Apply          bool
	Check          bool
	Status         bool
	Auto           bool
	RestartSpotify bool
	ExtraCDN       bool
	Prune          bool
	Restore        bool
	Concurrency    int
	Timeout        time.Duration
	MinPass        int
	NoColor        bool
	Version        bool
}

type stage1Func func(ctx context.Context, ips []string, onProgress func(done, total, alive int)) ([]string, error)
type fullCheckFunc func(ctx context.Context, aliveIPs []string, checks []domains.DomainCheck, onProgress func(done, total int)) ([]probe.IPResult, error)

type deps struct {
	baseDir          string
	hostsPath        string
	theme            ui.Theme
	isStandalone     func() bool
	isInputTTY       func() bool
	isAdmin          func() bool
	relaunchAdmin    func() error
	relaunchWithArgs func(args []string) error
	readStatus       func(hostsPath, backupDir string) (hosts.Status, error)
	spotifyRunning   func() bool
	restartSpotify   func(ctx context.Context) error
	loadIPs          func(path string) ([]string, error)
	fetchOnlineIPs   func(ctx context.Context, urls []string, client *http.Client, concurrency int) ([]string, []string)
	checkStage1      stage1Func
	fullCheck        fullCheckFunc
	saveIPs          func(path string, existing, working []string, pruneDead bool) error
	writeResults     func(path string, generatedAt time.Time, results []storage.ResultEntry, totalDomains int, minPass int) error
	updateHosts      func(hostsPath, backupDir, ip string, passedDomains, managedHosts []string) error
	removeManaged    func(hostsPath, backupDir string, managedHosts []string) error
	restoreHosts     func(hostsPath, backupPath string) error
	flushDNS         func(ctx context.Context) error
	fileExists       func(path string) bool
	now              func() time.Time
	stdin            io.Reader
	stdout           io.Writer
	stderr           io.Writer
	sourceURLs       []string
}

func makeProber(cfg config, onStage1 func(done, total, alive int), onStage2 func(done, total int)) *probe.Prober {
	return probe.New(probe.Options{
		Concurrency:      cfg.Concurrency,
		Timeout:          cfg.Timeout,
		OnStage1Progress: onStage1,
		OnStage2Progress: onStage2,
	})
}

func defaultDeps(cfg config) deps {
	return deps{
		baseDir:          resolveBaseDir(),
		hostsPath:        hosts.DefaultHostsPath,
		theme:            ui.NewTheme(os.Stdout, cfg.NoColor),
		isStandalone:     ui.IsStandaloneConsole,
		isInputTTY:       func() bool { return ui.IsTTY(os.Stdin) },
		isAdmin:          elevate.IsAdmin,
		relaunchAdmin:    elevate.RelaunchElevated,
		relaunchWithArgs: elevate.RelaunchElevatedWithArgs,
		readStatus:       hosts.ReadStatus,
		spotifyRunning:   spotify.IsRunning,
		restartSpotify:   spotify.Restart,
		loadIPs:          storage.LoadIPs,
		fetchOnlineIPs:   sources.FetchOnlineIPs,
		checkStage1: func(ctx context.Context, ips []string, onProgress func(done, total, alive int)) ([]string, error) {
			return makeProber(cfg, onProgress, nil).CheckStage1(ctx, ips)
		},
		fullCheck: func(ctx context.Context, alive []string, checks []domains.DomainCheck, onProgress func(done, total int)) ([]probe.IPResult, error) {
			return makeProber(cfg, nil, onProgress).FullCheck(ctx, alive, checks)
		},
		saveIPs:       storage.SaveIPs,
		writeResults:  storage.WriteResults,
		updateHosts:   hosts.Update,
		removeManaged: hosts.RemoveManaged,
		restoreHosts:  hosts.Restore,
		flushDNS:      hosts.FlushDNS,
		fileExists: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && !info.IsDir()
		},
		now:        time.Now,
		stdin:      os.Stdin,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
		sourceURLs: sources.DefaultURLs(),
	}
}

func resolveBaseDir() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "."
	}
	if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	if dir == "" {
		return "."
	}
	return dir
}

func validateConfig(cfg config) error {
	if cfg.Concurrency < 1 {
		return fmt.Errorf("--concurrency должен быть >= 1 (получено %d)", cfg.Concurrency)
	}
	if cfg.Timeout <= 0 {
		return fmt.Errorf("--timeout должен быть > 0 (получено %s)", cfg.Timeout)
	}
	if cfg.MinPass < 1 {
		return fmt.Errorf("--min-pass должен быть >= 1 (получено %d)", cfg.MinPass)
	}
	if cfg.Status && (cfg.Check || cfg.Apply || cfg.Auto || cfg.Restore || cfg.Prune) {
		return errors.New("--status нельзя сочетать с --check, --apply, --auto, --restore или --prune")
	}
	if cfg.Apply && (cfg.Check || cfg.Restore) {
		return errors.New("--apply нельзя сочетать с --check или --restore")
	}
	if cfg.Restore && (cfg.Check || cfg.Auto || cfg.Prune || cfg.ExtraCDN) {
		return errors.New("--restore нельзя сочетать с --check, --auto, --prune или --extra-cdn")
	}
	if cfg.Check && (cfg.Auto || cfg.Prune) {
		return errors.New("--check нельзя сочетать с --auto или --prune")
	}
	maxPass := len(domains.DefaultDomains(cfg.ExtraCDN))
	if !cfg.Restore && !cfg.Version && !cfg.Status && cfg.MinPass > maxPass {
		return fmt.Errorf("--min-pass (%d) не может превышать число доменов (%d)", cfg.MinPass, maxPass)
	}
	return nil
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cfg config
	fs.BoolVar(&cfg.Apply, "apply", false, "найти и применить лучший IP (пропустить стартовое меню)")
	fs.BoolVar(&cfg.Check, "check", false, "только проверка IP (без прав администратора и без изменения hosts/ips.txt)")
	fs.BoolVar(&cfg.Status, "status", false, "показать текущий статус hosts, бэкапа и Spotify (без прав администратора)")
	fs.BoolVar(&cfg.Auto, "auto", false, "автоматически выбрать лучший рабочий IP без меню")
	fs.BoolVar(&cfg.RestartSpotify, "restart-spotify", false, "автоматически перезапустить Spotify после обновления hosts")
	fs.BoolVar(&cfg.ExtraCDN, "extra-cdn", false, "включить дополнительные CDN-домены Spotify (обложки)")
	fs.BoolVar(&cfg.Prune, "prune", false, "удалить нерабочие IP из ips.txt (только если найдены рабочие)")
	fs.BoolVar(&cfg.Restore, "restore", false, "восстановить hosts из hosts.orig.backup или удалить блок Spotify-ipfinder")
	fs.IntVar(&cfg.Concurrency, "concurrency", defaultConcurrency, "количество параллельных проверок (>= 1)")
	fs.DurationVar(&cfg.Timeout, "timeout", defaultTimeout, "таймаут одного запроса (> 0)")
	fs.IntVar(&cfg.MinPass, "min-pass", defaultMinPass, "минимум прошедших доменов для статуса РАБОТАЕТ (>= 1)")
	fs.BoolVar(&cfg.NoColor, "no-color", false, "отключить цвета и анимации в консоли")
	fs.BoolVar(&cfg.Version, "version", false, "показать версию и выйти")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if fs.NArg() > 0 {
		return config{}, fmt.Errorf("неожиданные аргументы: %s", strings.Join(fs.Args(), " "))
	}
	if err := validateConfig(cfg); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func hasActionFlag(cfg config) bool {
	return cfg.Check || cfg.Apply || cfg.Auto || cfg.Restore || cfg.Status || cfg.Version
}

func buildForwardArgs(cfg config, actionFlag string) []string {
	var args []string
	if actionFlag != "" {
		args = append(args, actionFlag)
	}
	if cfg.ExtraCDN {
		args = append(args, "--extra-cdn")
	}
	if cfg.Prune {
		args = append(args, "--prune")
	}
	if cfg.NoColor {
		args = append(args, "--no-color")
	}
	if cfg.RestartSpotify {
		args = append(args, "--restart-spotify")
	}
	if cfg.Concurrency != defaultConcurrency {
		args = append(args, "--concurrency", strconv.Itoa(cfg.Concurrency))
	}
	if cfg.Timeout != defaultTimeout {
		args = append(args, "--timeout", cfg.Timeout.String())
	}
	if cfg.MinPass != defaultMinPass {
		args = append(args, "--min-pass", strconv.Itoa(cfg.MinPass))
	}
	return args
}

func buildStatusInfo(d deps) ui.StatusInfo {
	st, err := d.readStatus(d.hostsPath, d.baseDir)
	info := ui.StatusInfo{}
	if err == nil {
		info.Active = st.Active
		info.IP = st.IP
		info.DomainCount = len(st.Domains)
		info.HasLikedCover = st.HasLikedCover
		info.HasOrigBackup = st.HasOrigBackup
	}
	if ips, loadErr := d.loadIPs(filepath.Join(d.baseDir, ipsFileName)); loadErr == nil {
		info.SavedIPCount = len(ips)
	}
	info.SpotifyRunning = d.spotifyRunning()
	return info
}

func formatHeaderStatus(info ui.StatusInfo) string {
	if !info.Active {
		return "hosts: стандартный · Обложки не настроены"
	}
	cover := "Обложки —"
	if info.HasLikedCover {
		cover = "Обложки ✓"
	}
	return fmt.Sprintf("Активен: %s · %d доменов · %s", info.IP, info.DomainCount, cover)
}

func formatElapsed(d time.Duration) string {
	return d.Round(time.Millisecond).String()
}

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
			IP:            r.IP,
			PassedCount:   r.PassedCount,
			TotalDomains:  r.TotalDomains,
			Latency:       r.Latency,
			LatencyFailed: r.LatencyFailed,
			Working:       r.PassedCount >= minPass,
			PassedDomains: r.PassedDomains,
			FailedDomains: r.FailedDomains,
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
			Index:         i + 1,
			IP:            r.IP,
			Passed:        r.PassedCount,
			Total:         totalDomains,
			Latency:       r.Latency,
			LatencyFailed: r.LatencyFailed,
			Working:       r.PassedCount >= minPass,
			MiscOK:        r.HasPassedDomain(miscCDNHost),
		}
	}
	return rows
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

func runRestore(ctx context.Context, cfg config, start time.Time, d deps) int {
	origBackup := filepath.Join(d.baseDir, hosts.OrigBackupName)
	var hostDetail string
	if d.fileExists(origBackup) {
		if err := d.restoreHosts(d.hostsPath, origBackup); err != nil {
			ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка восстановления hosts из %s: %v", hosts.OrigBackupName, err))
			return 1
		}
		hostDetail = "hosts восстановлен из " + hosts.OrigBackupName
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", "восстановлен из "+hosts.OrigBackupName, "")
	} else {
		if err := d.removeManaged(d.hostsPath, d.baseDir, domains.AllManagedHosts(true)); err != nil {
			ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка очистки управляемого блока в hosts: %v", err))
			return 1
		}
		hostDetail = fmt.Sprintf("удалён блок %s (копия %s не найдена)", hosts.BeginMarker, hosts.OrigBackupName)
		ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("удалён блок %s и записи Spotify", hosts.BeginMarker), "")
	}

	dnsDetail := "DNS-кэш сброшен"
	if err := d.flushDNS(ctx); err != nil {
		dnsDetail = "DNS-кэш: не удалось сбросить"
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось сбросить DNS-кэш: %v", err))
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "DNS-кэш", "сброшен", "")
	}
	lines := []string{hostDetail, dnsDetail}
	if spLine := maybeRestartSpotify(ctx, cfg, d); spLine != "" {
		lines = append(lines, spLine)
	}
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, "Восстановление завершено", formatElapsed(d.now().Sub(start)), lines, false)
	return 0
}

func renderNoCandidatesState(d deps) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, "Не найдено ни одного IP-кандидата", []string{
		"Проверьте подключение к интернету, VPN или настройки фаервола.",
		"Добавьте рабочие IP в " + ipsFileName + " рядом с программой.",
		"Запустите --status для диагностики или --restore для отката hosts.",
	})
}

func renderNoAliveState(d deps) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, "Ни один IP не ответил на open.spotify.com", []string{
		"Проверьте интернет, отключите VPN/прокси и повторите попытку.",
		"Увеличьте --timeout или попробуйте флаг --extra-cdn.",
		"Запустите --status для диагностики или --restore для отката hosts.",
	})
}

func renderNoWorkingState(d deps, minPass, totalDomains int) {
	fmt.Fprintln(d.stdout)
	ui.RenderEmptyState(d.stdout, d.theme, fmt.Sprintf("Рабочие IP (минимум %d/%d доменов) не найдены", minPass, totalDomains), []string{
		fmt.Sprintf("Попробуйте снизить порог --min-pass (сейчас %d) или добавить --extra-cdn.", minPass),
		"Проверьте интернет/VPN и повторите проверку позже.",
		"Запустите --status для диагностики или --restore для отката hosts.",
	})
}

func collectCandidates(ctx context.Context, ipsPath string, d deps) ([]string, bool, []string, error) {
	localIPs, err := d.loadIPs(ipsPath)
	localLoadOK := err == nil
	if err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось прочитать %s: %v", ipsFileName, err))
	}

	fetchStart := d.now()
	sp := ui.NewSpinner(d.stdout, d.theme, "Источники")
	sp.Start()
	onlineIPs, warnings := d.fetchOnlineIPs(ctx, d.sourceURLs, nil, sourceFetchLimit)
	fetchElapsed := formatElapsed(d.now().Sub(fetchStart))
	if err := ctx.Err(); err != nil {
		sp.Fail("Источники", err.Error())
		emitWarnings(d, warnings)
		return localIPs, localLoadOK, nil, err
	}
	sp.Success("Источники", fmt.Sprintf("%d IP из %d списков", len(onlineIPs), len(d.sourceURLs)), fetchElapsed)
	emitWarnings(d, warnings)

	candidates := mergeCandidates(localIPs, onlineIPs)
	if len(candidates) == 0 {
		renderNoCandidatesState(d)
		return localIPs, localLoadOK, nil, errEmptyState
	}
	ui.RenderStepInfo(d.stdout, d.theme, "Кандидаты", fmt.Sprintf("%d локальных + %d онлайн → %d уникальных", len(localIPs), len(onlineIPs), len(candidates)))
	return localIPs, localLoadOK, candidates, nil
}

func emitWarnings(d deps, warnings []string) {
	for _, warn := range warnings {
		ui.RenderStepWarn(d.stderr, d.theme, warn)
	}
}

func runStage1(ctx context.Context, candidates []string, d deps) ([]string, error) {
	start := d.now()
	sp := ui.NewSpinner(d.stdout, d.theme, "Доступность")
	sp.Start()
	alive, err := d.checkStage1(ctx, candidates, func(done, total, aliveCount int) {
		sp.Update(done, total, fmt.Sprintf("живых: %d", aliveCount))
	})
	elapsed := formatElapsed(d.now().Sub(start))
	if err != nil {
		sp.Fail("Доступность", err.Error())
		return nil, fmt.Errorf("ошибка проверки доступности: %w", err)
	}
	if len(alive) == 0 {
		sp.Fail("Доступность", fmt.Sprintf("живых 0/%d", len(candidates)))
		renderNoAliveState(d)
		return nil, errEmptyState
	}
	sp.Success("Доступность", fmt.Sprintf("живых %d/%d", len(alive), len(candidates)), elapsed)
	return alive, nil
}

func runStage2(ctx context.Context, alive []string, checks []domains.DomainCheck, d deps) ([]probe.IPResult, error) {
	totalDomains := len(checks)
	start := d.now()
	sp := ui.NewSpinner(d.stdout, d.theme, "Домены и обложки")
	sp.Start()
	results, err := d.fullCheck(ctx, alive, checks, func(done, total int) {
		sp.Update(done, total, fmt.Sprintf("%d IP × %d доменов", len(alive), totalDomains))
	})
	elapsed := formatElapsed(d.now().Sub(start))
	if err != nil {
		sp.Fail("Домены и обложки", err.Error())
		return nil, fmt.Errorf("ошибка проверки доменов и обложек: %w", err)
	}
	sp.Success("Домены и обложки", fmt.Sprintf("%d IP × %d доменов", len(results), totalDomains), elapsed)
	return results, nil
}

func runProbes(ctx context.Context, cfg config, candidates []string, resultsPath string, d deps) ([]probe.IPResult, int, error) {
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

	entries := toResultEntries(results, cfg.MinPass)
	if err := d.writeResults(resultsPath, d.now(), entries, totalDomains, cfg.MinPass); err != nil {
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось сохранить %s: %v", resultsFileName, err))
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "Отчёт", resultsFileName, "")
	}

	working := filterWorking(results, cfg.MinPass)
	if len(working) > 0 {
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

func applySelection(ctx context.Context, cfg config, ipsPath string, localIPs []string, localLoadOK bool, working []probe.IPResult, totalDomains int, d deps) (probe.IPResult, bool, error) {
	if err := saveWorkingIPs(ctx, cfg, ipsPath, localIPs, localLoadOK, working, d); err != nil {
		return probe.IPResult{}, false, err
	}
	sel, err := pickIP(ctx, cfg, working, totalDomains, d)
	if err != nil {
		return probe.IPResult{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return probe.IPResult{}, false, err
	}
	if err := d.updateHosts(d.hostsPath, d.baseDir, sel.IP, sel.PassedDomains, domains.AllManagedHosts(cfg.ExtraCDN)); err != nil {
		return probe.IPResult{}, false, fmt.Errorf("ошибка обновления hosts: %w", err)
	}
	ui.RenderStepOK(d.stdout, d.theme, "Файл hosts", fmt.Sprintf("%s (%d доменов)", sel.IP, len(sel.PassedDomains)), "")
	dnsOK := true
	if err := d.flushDNS(ctx); err != nil {
		dnsOK = false
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Не удалось сбросить DNS-кэш: %v", err))
	} else {
		ui.RenderStepOK(d.stdout, d.theme, "DNS-кэш", "сброшен", "")
	}
	return sel, dnsOK, nil
}

func pickIP(ctx context.Context, cfg config, working []probe.IPResult, totalDomains int, d deps) (probe.IPResult, error) {
	if cfg.Auto {
		sel := working[0]
		ui.RenderStepInfo(d.stdout, d.theme, "Автовыбор", fmt.Sprintf("%s (%d/%d, пинг %s)", sel.IP, sel.PassedCount, totalDomains, storage.FormatLatency(sel.Latency, sel.LatencyFailed)))
		return sel, nil
	}
	sel, err := selectIP(ctx, d.stdin, d.stdout, d.theme, working)
	if err != nil {
		return probe.IPResult{}, fmt.Errorf("ошибка выбора IP: %w", err)
	}
	return sel, nil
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
	if cfg.Check || cfg.Status {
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
	fmt.Fprintln(d.stdout)
	ui.RenderSummary(d.stdout, d.theme, "Проверка завершена", formatElapsed(d.now().Sub(start)), []string{
		status,
		"Режим --check: hosts и ips.txt не изменены",
	}, false)
	return 0
}

func reportApplySummary(sel probe.IPResult, totalDomains int, dnsOK bool, spotifyLine string, start time.Time, d deps) {
	miscMark := "—"
	if sel.HasPassedDomain(miscCDNHost) {
		miscMark = "✓"
	}
	dnsLine := "DNS-кэш сброшен"
	if !dnsOK {
		dnsLine = "DNS-кэш: не удалось сбросить"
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
	if cfg.Check {
		return reportCheckResult(cfg, len(working), totalDomains, start, d)
	}
	if len(working) == 0 {
		renderNoWorkingState(d, cfg.MinPass, totalDomains)
		return 1
	}
	sel, dnsOK, err := applySelection(ctx, cfg, ipsPath, localIPs, localLoadOK, working, totalDomains, d)
	if err != nil {
		ui.RenderStepErr(d.stderr, d.theme, err.Error())
		return 1
	}
	spLine := maybeRestartSpotify(ctx, cfg, d)
	reportApplySummary(sel, totalDomains, dnsOK, spLine, start, d)
	return 0
}

func homeMenuItems() []ui.MenuItem {
	return []ui.MenuItem{
		{Key: "1", Title: "Найти и применить лучший IP", Hint: "Enter по умолчанию", Primary: true},
		{Key: "2", Title: "Только проверить IP", Hint: "без изменения hosts"},
		{Key: "3", Title: "Статус и диагностика", Hint: "hosts, бэкап и Spotify"},
		{Key: "4", Title: "Восстановить оригинальный hosts", Hint: "откат изменений"},
		{Key: "0", Title: "Выход"},
	}
}

func dispatchMenuChoice(ctx context.Context, cfg config, choice string, br *bufio.Reader, d deps) (handled bool, code int, skipPause bool) {
	nextDeps := d
	nextDeps.stdin = br
	switch choice {
	case "", "1":
		next := cfg
		next.Apply = true
		if stop, c := elevateWith("обновления hosts", func() error {
			return nextDeps.relaunchWithArgs(buildForwardArgs(next, "--apply"))
		}, nextDeps); stop {
			return true, c, false
		}
		return true, runApplyAction(ctx, next, nextDeps.now(), nextDeps), false
	case "2":
		next := cfg
		next.Check = true
		return true, runApplyAction(ctx, next, nextDeps.now(), nextDeps), false
	case "4":
		next := cfg
		next.Restore = true
		if stop, c := elevateWith("восстановления hosts", func() error {
			return nextDeps.relaunchWithArgs(buildForwardArgs(next, "--restore"))
		}, nextDeps); stop {
			return true, c, false
		}
		return true, runRestore(ctx, next, nextDeps.now(), nextDeps), false
	case "0":
		fmt.Fprintln(nextDeps.stdout, "\n  До встречи!")
		return true, 0, true
	default:
		return false, 0, false
	}
}

func showStatusAndWait(ctx context.Context, br *bufio.Reader, d deps) bool {
	fmt.Fprintln(d.stdout)
	ui.RenderStatus(d.stdout, d.theme, buildStatusInfo(d))
	fmt.Fprintln(d.stdout)
	ui.RenderPrompt(d.stdout, d.theme, "Нажмите Enter, чтобы вернуться в меню:")
	_, err := readLineCtx(ctx, br)
	return err == nil
}

func runHomeMenu(ctx context.Context, cfg config, d deps) (int, bool) {
	br := asBufReader(d.stdin)
	items := homeMenuItems()
	for {
		info := buildStatusInfo(d)
		ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info))
		ui.RenderMenu(d.stdout, d.theme, items)
		fmt.Fprintln(d.stdout)
		ui.RenderPrompt(d.stdout, d.theme, "Выберите действие [1–4, 0] (Enter = 1):")
		line, err := readLineCtx(ctx, br)
		if err != nil && !errors.Is(err, io.EOF) {
			ui.RenderStepErr(d.stderr, d.theme, fmt.Sprintf("Ошибка чтения ввода: %v", err))
			return 1, false
		}
		choice := strings.TrimSpace(line)
		if choice == "" && errors.Is(err, io.EOF) {
			return 0, true
		}
		if choice == "3" {
			if !showStatusAndWait(ctx, br, d) {
				return 0, true
			}
			continue
		}
		if handled, code, skipPause := dispatchMenuChoice(ctx, cfg, choice, br, d); handled {
			return code, skipPause
		}
		ui.RenderStepWarn(d.stderr, d.theme, fmt.Sprintf("Неверный выбор %q: введите 1–4 или 0.", choice))
		if errors.Is(err, io.EOF) {
			return 1, false
		}
	}
}

func maybePauseOnExit(d deps, cfg config) {
	if d.isStandalone == nil || !d.isStandalone() || cfg.Version || cfg.Auto {
		return
	}
	fmt.Fprint(d.stdout, "\n  Нажмите Enter для выхода...")
	_, _ = asBufReader(d.stdin).ReadString('\n')
}

func runWithConfig(ctx context.Context, cfg config, d deps) (int, bool) {
	start := d.now()
	if cfg.NoColor {
		d.theme = ui.Theme{}
	}
	if cfg.Version {
		fmt.Fprintf(d.stdout, "%s v%s\n", appName, appVersion)
		return 0, true
	}
	if cfg.Status {
		info := buildStatusInfo(d)
		ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info))
		ui.RenderStatus(d.stdout, d.theme, info)
		return 0, false
	}
	if !hasActionFlag(cfg) && d.isInputTTY() {
		return runHomeMenu(ctx, cfg, d)
	}
	info := buildStatusInfo(d)
	ui.RenderHeader(d.stdout, d.theme, appName, "v"+appVersion, formatHeaderStatus(info))
	if stop, code := maybeElevate(cfg, d); stop {
		return code, false
	}
	if cfg.Restore {
		return runRestore(ctx, cfg, start, d), false
	}
	return runApplyAction(ctx, cfg, start, d), false
}

func run(ctx context.Context, args []string, d deps) int {
	cfg, err := parseFlags(args, d.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(d.stderr, "Ошибка параметров: %v\n", err)
		return 2
	}
	code, _ := runWithConfig(ctx, cfg, d)
	return code
}

func main() {
	restoreConsole := ui.InitConsole()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	cfg, err := parseFlags(os.Args[1:], os.Stderr)
	if err != nil {
		stop()
		restoreConsole()
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "Ошибка параметров: %v\n", err)
		os.Exit(2)
	}

	d := defaultDeps(cfg)
	code, skipPause := runWithConfig(ctx, cfg, d)
	if !skipPause {
		maybePauseOnExit(d, cfg)
	}
	stop()
	restoreConsole()
	os.Exit(code)
}
