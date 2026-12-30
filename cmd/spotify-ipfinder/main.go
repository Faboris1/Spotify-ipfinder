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

	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/domains"
	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/elevate"
	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/hosts"
	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/probe"
	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/sources"
	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/storage"
)

const (
	appName          = "zapret-spotify-ipfinder"
	appVersion       = "1.0.0"
	ipsFileName      = "ips.txt"
	resultsFileName  = "results.txt"
	origBackupName   = "hosts.orig.backup"
	sourceFetchLimit = 7
	maxSelectTries   = 5
)

type config struct {
	Check       bool
	Auto        bool
	ExtraCDN    bool
	Prune       bool
	Restore     bool
	Version     bool
	Concurrency int
	Timeout     time.Duration
	MinPass     int
}

type deps struct {
	baseDir        string
	hostsPath      string
	isAdmin        func() bool
	relaunchAdmin  func() error
	loadIPs        func(path string) ([]string, error)
	fetchOnlineIPs func(ctx context.Context, urls []string, client *http.Client, concurrency int) ([]string, []string)
	checkStage1    func(ctx context.Context, ips []string) ([]string, error)
	fullCheck      func(ctx context.Context, aliveIPs []string, checks []domains.DomainCheck) ([]probe.IPResult, error)
	saveIPs        func(path string, existing, working []string, pruneDead bool) error
	writeResults   func(path string, generatedAt time.Time, results []storage.ResultEntry, totalDomains int, minPass int) error
	updateHosts    func(hostsPath, backupDir, ip string, passedDomains, managedHosts []string) error
	removeManaged  func(hostsPath, backupDir string, managedHosts []string) error
	restoreHosts   func(hostsPath, backupPath string) error
	flushDNS       func(ctx context.Context) error
	fileExists     func(path string) bool
	now            func() time.Time
	stdin          io.Reader
	stdout         io.Writer
	stderr         io.Writer
	sourceURLs     []string
}

func defaultDeps(cfg config) deps {
	prober := probe.New(probe.Options{
		Concurrency: cfg.Concurrency,
		Timeout:     cfg.Timeout,
	})
	return deps{
		baseDir:        resolveBaseDir(),
		hostsPath:      hosts.DefaultHostsPath,
		isAdmin:        elevate.IsAdmin,
		relaunchAdmin:  elevate.RelaunchElevated,
		loadIPs:        storage.LoadIPs,
		fetchOnlineIPs: sources.FetchOnlineIPs,
		checkStage1:    prober.CheckStage1,
		fullCheck:      prober.FullCheck,
		saveIPs:        storage.SaveIPs,
		writeResults:   storage.WriteResults,
		updateHosts:    hosts.Update,
		removeManaged:  hosts.RemoveManaged,
		restoreHosts:   hosts.Restore,
		flushDNS:       hosts.FlushDNS,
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
	dir := filepath.Dir(exe)
	if dir == "" {
		return "."
	}
	return dir
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cfg config
	fs.BoolVar(&cfg.Check, "check", false, "только проверка IP (без прав администратора и без изменения hosts/ips.txt)")
	fs.BoolVar(&cfg.Auto, "auto", false, "автоматически выбрать лучший рабочий IP без меню")
	fs.BoolVar(&cfg.ExtraCDN, "extra-cdn", false, "включить дополнительные CDN-домены Spotify (обложки)")
	fs.BoolVar(&cfg.Prune, "prune", false, "удалить нерабочие IP из ips.txt (только если найдены рабочие)")
	fs.BoolVar(&cfg.Restore, "restore", false, "восстановить hosts из hosts.orig.backup или удалить блок zapret-spotify-ipfinder")
	fs.BoolVar(&cfg.Version, "version", false, "показать версию и выйти")
	fs.IntVar(&cfg.Concurrency, "concurrency", 32, "количество параллельных проверок (>= 1)")
	fs.DurationVar(&cfg.Timeout, "timeout", 4*time.Second, "таймаут одного запроса (> 0)")
	fs.IntVar(&cfg.MinPass, "min-pass", 9, "минимум прошедших доменов для статуса РАБОТАЕТ (>= 1)")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if fs.NArg() > 0 {
		return config{}, fmt.Errorf("неожиданные аргументы: %s", strings.Join(fs.Args(), " "))
	}
	if cfg.Concurrency < 1 {
		return config{}, fmt.Errorf("--concurrency должен быть >= 1 (получено %d)", cfg.Concurrency)
	}
	if cfg.Timeout <= 0 {
		return config{}, fmt.Errorf("--timeout должен быть > 0 (получено %s)", cfg.Timeout)
	}
	if cfg.MinPass < 1 {
		return config{}, fmt.Errorf("--min-pass должен быть >= 1 (получено %d)", cfg.MinPass)
	}
	return cfg, nil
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

func printWorkingTable(w io.Writer, working []probe.IPResult, totalDomains int) {
	fmt.Fprintf(w, "\nНайдено рабочих IP: %d (всего доменов: %d)\n", len(working), totalDomains)
	fmt.Fprintf(w, "%-4s %-16s %-10s %s\n", "№", "IP", "Домены", "Пинг")
	fmt.Fprintf(w, "%s\n", strings.Repeat("-", 44))
	for i, r := range working {
		score := fmt.Sprintf("%d/%d", r.PassedCount, totalDomains)
		fmt.Fprintf(w, "%-4d %-16s %-10s %s\n", i+1, r.IP, score, storage.FormatLatency(r.Latency, r.LatencyFailed))
	}
}

func selectIP(r io.Reader, w io.Writer, working []probe.IPResult) (probe.IPResult, error) {
	if len(working) == 0 {
		return probe.IPResult{}, errors.New("нет рабочих IP для выбора")
	}
	br := bufio.NewReader(r)
	for attempt := 0; attempt < maxSelectTries; attempt++ {
		fmt.Fprintf(w, "\nВыберите IP [1-%d] (Enter = 1): ", len(working))
		line, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return probe.IPResult{}, fmt.Errorf("чтение выбора: %w", err)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if errors.Is(err, io.EOF) {
				fmt.Fprintf(w, "\nВвод завершён — выбран вариант 1 (%s).\n", working[0].IP)
			}
			return working[0], nil
		}
		idx, convErr := strconv.Atoi(trimmed)
		if convErr == nil && idx >= 1 && idx <= len(working) {
			return working[idx-1], nil
		}
		fmt.Fprintf(w, "Неверный ввод %q: введите число от 1 до %d.\n", trimmed, len(working))
		if errors.Is(err, io.EOF) {
			return probe.IPResult{}, errors.New("некорректный выбор IP до завершения ввода")
		}
	}
	return probe.IPResult{}, fmt.Errorf("превышено число попыток выбора (%d)", maxSelectTries)
}

func runRestore(ctx context.Context, d deps) int {
	origBackup := filepath.Join(d.baseDir, origBackupName)
	if d.fileExists(origBackup) {
		if err := d.restoreHosts(d.hostsPath, origBackup); err != nil {
			fmt.Fprintf(d.stderr, "Ошибка восстановления hosts из %s: %v\n", origBackup, err)
			return 1
		}
		fmt.Fprintf(d.stdout, "Файл hosts восстановлен из %s.\n", origBackup)
	} else {
		managed := domains.AllManagedHosts(true)
		if err := d.removeManaged(d.hostsPath, d.baseDir, managed); err != nil {
			fmt.Fprintf(d.stderr, "Ошибка очистки управляемого блока в hosts: %v\n", err)
			return 1
		}
		fmt.Fprintf(d.stdout, "Резервная копия %s не найдена — удалён блок %s и записи Spotify.\n", origBackupName, hosts.BeginMarker)
	}

	if err := d.flushDNS(ctx); err != nil {
		fmt.Fprintf(d.stderr, "Предупреждение: не удалось сбросить DNS-кэш: %v\n", err)
	} else {
		fmt.Fprintln(d.stdout, "DNS-кэш сброшен.")
	}
	fmt.Fprintln(d.stdout, "Перезапустите Spotify, если он был открыт.")
	return 0
}

func collectCandidates(ctx context.Context, ipsPath string, d deps) ([]string, []string, error) {
	localIPs, err := d.loadIPs(ipsPath)
	if err != nil {
		fmt.Fprintf(d.stderr, "Предупреждение: не удалось прочитать %s: %v\n", ipsPath, err)
	} else {
		fmt.Fprintf(d.stdout, "Локальных IP из %s: %d\n", ipsFileName, len(localIPs))
	}

	fmt.Fprintf(d.stdout, "Загрузка онлайн-списков (%d источников)...\n", len(d.sourceURLs))
	onlineIPs, warnings := d.fetchOnlineIPs(ctx, d.sourceURLs, nil, sourceFetchLimit)
	for _, warn := range warnings {
		fmt.Fprintf(d.stderr, "Предупреждение: %s\n", warn)
	}
	fmt.Fprintf(d.stdout, "Онлайн IP получено: %d\n", len(onlineIPs))

	candidates := mergeCandidates(localIPs, onlineIPs)
	if len(candidates) == 0 {
		return nil, nil, errors.New("не найдено ни одного IP-кандидата для проверки")
	}
	fmt.Fprintf(d.stdout, "Уникальных кандидатов для проверки: %d\n", len(candidates))
	return localIPs, candidates, nil
}

func runProbes(ctx context.Context, cfg config, candidates []string, resultsPath string, d deps) ([]probe.IPResult, int, error) {
	stage1Start := d.now()
	alive, err := d.checkStage1(ctx, candidates)
	if err != nil {
		return nil, 0, fmt.Errorf("ошибка этапа 1 (проверка open.spotify.com): %w", err)
	}
	fmt.Fprintf(d.stdout, "Этап 1 завершён: живых IP %d/%d (за %s)\n", len(alive), len(candidates), d.now().Sub(stage1Start).Round(time.Millisecond))
	if len(alive) == 0 {
		return nil, 0, errors.New("ни один IP не прошёл проверку open.spotify.com")
	}

	checks := domains.DefaultDomains(cfg.ExtraCDN)
	totalDomains := len(checks)
	stage2Start := d.now()
	results, err := d.fullCheck(ctx, alive, checks)
	if err != nil {
		return nil, 0, fmt.Errorf("ошибка этапа 2 (полная проверка доменов): %w", err)
	}
	fmt.Fprintf(d.stdout, "Этап 2 завершён: проверено %d IP по %d доменам (за %s)\n", len(results), totalDomains, d.now().Sub(stage2Start).Round(time.Millisecond))

	entries := toResultEntries(results, cfg.MinPass)
	if err := d.writeResults(resultsPath, d.now(), entries, totalDomains, cfg.MinPass); err != nil {
		fmt.Fprintf(d.stderr, "Предупреждение: не удалось сохранить %s: %v\n", resultsPath, err)
	} else {
		fmt.Fprintf(d.stdout, "Отчёт сохранён: %s\n", resultsPath)
	}

	working := filterWorking(results, cfg.MinPass)
	if len(working) > 0 {
		printWorkingTable(d.stdout, working, totalDomains)
	}
	return working, totalDomains, nil
}

func applySelection(ctx context.Context, cfg config, ipsPath string, localIPs []string, working []probe.IPResult, totalDomains int, d deps) error {
	workingIPs := make([]string, len(working))
	for i, r := range working {
		workingIPs[i] = r.IP
	}
	if err := d.saveIPs(ipsPath, localIPs, workingIPs, cfg.Prune); err != nil {
		fmt.Fprintf(d.stderr, "Предупреждение: не удалось обновить %s: %v\n", ipsPath, err)
	}

	var (
		sel probe.IPResult
		err error
	)
	if cfg.Auto {
		sel = working[0]
		fmt.Fprintf(d.stdout, "\nАвтовыбор (--auto): %s (%d/%d, пинг %s)\n", sel.IP, sel.PassedCount, totalDomains, storage.FormatLatency(sel.Latency, sel.LatencyFailed))
	} else {
		sel, err = selectIP(d.stdin, d.stdout, working)
		if err != nil {
			return fmt.Errorf("ошибка выбора IP: %w", err)
		}
	}

	managedHosts := domains.AllManagedHosts(cfg.ExtraCDN)
	if err := d.updateHosts(d.hostsPath, d.baseDir, sel.IP, sel.PassedDomains, managedHosts); err != nil {
		return fmt.Errorf("ошибка обновления hosts: %w", err)
	}
	fmt.Fprintf(d.stdout, "Файл hosts обновлён: %s (%d доменов).\n", sel.IP, len(sel.PassedDomains))

	if err := d.flushDNS(ctx); err != nil {
		fmt.Fprintf(d.stderr, "Предупреждение: не удалось сбросить DNS-кэш: %v\n", err)
	} else {
		fmt.Fprintln(d.stdout, "DNS-кэш сброшен.")
	}
	return nil
}

func maybeElevate(cfg config, d deps) (bool, int) {
	if cfg.Check || d.isAdmin() {
		return false, 0
	}
	fmt.Fprintln(d.stdout, "Запрос прав администратора для изменения hosts...")
	if err := d.relaunchAdmin(); err != nil {
		fmt.Fprintf(d.stderr, "Не удалось перезапустить с правами администратора: %v\n", err)
		return true, 1
	}
	return true, 0
}

func reportCheckResult(cfg config, workingCount, totalDomains int, start time.Time, d deps) int {
	if workingCount == 0 {
		fmt.Fprintf(d.stdout, "\nРабочих IP (минимум %d/%d доменов) не найдено.\n", cfg.MinPass, totalDomains)
	}
	fmt.Fprintf(d.stdout, "\nРежим --check: файлы ips.txt и hosts не изменены. Всего времени: %s\n", d.now().Sub(start).Round(time.Millisecond))
	return 0
}

func runWithConfig(ctx context.Context, cfg config, d deps) int {
	start := d.now()
	if cfg.Version {
		fmt.Fprintf(d.stdout, "%s v%s\n", appName, appVersion)
		return 0
	}
	if stop, code := maybeElevate(cfg, d); stop {
		return code
	}
	if cfg.Restore {
		return runRestore(ctx, d)
	}

	ipsPath := filepath.Join(d.baseDir, ipsFileName)
	resultsPath := filepath.Join(d.baseDir, resultsFileName)
	localIPs, candidates, err := collectCandidates(ctx, ipsPath, d)
	if err != nil {
		fmt.Fprintf(d.stderr, "Ошибка: %v.\n", err)
		return 1
	}

	working, totalDomains, err := runProbes(ctx, cfg, candidates, resultsPath, d)
	if err != nil {
		fmt.Fprintf(d.stderr, "Ошибка: %v.\n", err)
		return 1
	}
	if cfg.Check {
		return reportCheckResult(cfg, len(working), totalDomains, start, d)
	}
	if len(working) == 0 {
		fmt.Fprintf(d.stderr, "Рабочих IP (минимум %d/%d доменов) не найдено. Файл ips.txt не очищен.\n", cfg.MinPass, totalDomains)
		return 1
	}
	if err := applySelection(ctx, cfg, ipsPath, localIPs, working, totalDomains, d); err != nil {
		fmt.Fprintf(d.stderr, "%v\n", err)
		return 1
	}
	fmt.Fprintf(d.stdout, "Готово! Перезапустите Spotify. Всего времени: %s\n", d.now().Sub(start).Round(time.Millisecond))
	return 0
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
	return runWithConfig(ctx, cfg, d)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := parseFlags(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "Ошибка параметров: %v\n", err)
		os.Exit(2)
	}

	d := defaultDeps(cfg)
	os.Exit(runWithConfig(ctx, cfg, d))
}
