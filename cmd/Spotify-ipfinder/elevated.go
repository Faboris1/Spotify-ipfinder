package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	defaultKeepBackups      = 20
	maxKeepBackups          = 100
	elevatedOpTimeout       = 30 * time.Second
	elevatedAutostartExt    = "autostart"
	autostartResultBaseName = "autostart-result.json"
)

type elevatedDeps struct {
	readJSON            func(path string, maxBytes int64, dst any) error
	writeJSON           func(path string, v any) error
	updateHostsOpts     func(hostsPath, backupDir, ip string, passed, managed []string, keep int, force bool) (bool, error)
	removeManagedResult func(hostsPath, backupDir string, managed []string) (bool, error)
	restoreHosts        func(hostsPath, backupPath string) error
	flushDNS            func(ctx context.Context) error
	installTask         func(ctx context.Context, exePath string) error
	uninstallTask       func(ctx context.Context) error
	executablePath      func() (string, error)
	expectedHostsPath   string
	protectedBackupDir  string
	ensureProtectedDir  func(dir string) error
	autostartRoots      []string
	stderr              io.Writer
}

func defaultElevatedDeps() elevatedDeps {
	return elevatedDeps{
		readJSON:            elevate.ReadJSONBounded,
		writeJSON:           elevate.WriteJSONAtomic,
		updateHostsOpts:     hosts.UpdateWithOptions,
		removeManagedResult: hosts.RemoveManagedWithResult,
		restoreHosts:        hosts.Restore,
		flushDNS:            hosts.FlushDNS,
		installTask:         autostart.InstallElevated,
		uninstallTask:       autostart.UninstallElevated,
		executablePath:      resolveExecutablePath,
		expectedHostsPath:   hosts.DefaultHostsPath,
		protectedBackupDir:  hosts.ProtectedBackupDir(),
		ensureProtectedDir:  hosts.EnsureProtectedDir,
		autostartRoots:      defaultAutostartRoots(),
		stderr:              os.Stderr,
	}
}

func defaultAutostartRoots() []string {
	roots := []string{os.TempDir()}
	if base := resolveBaseDir(); base != "" && base != "." {
		roots = append(roots, base)
	}
	return roots
}

func resolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return "", fmt.Errorf("не удалось определить путь к исполняемому файлу: %w", err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
		exe = resolved
	}
	return exe, nil
}

func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

func pathsEqual(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func validatePublicIPv4(raw string) error {
	addr, ok := iputil.ParseIPv4(raw)
	if !ok || !iputil.IsPublicIPv4(addr) {
		return fmt.Errorf("недопустимый IPv4-адрес %q: требуется публичный IPv4", raw)
	}
	return nil
}

func validateSpotifyDomains(list []string, requireNonEmpty bool, label string) error {
	if requireNonEmpty && len(list) == 0 {
		return fmt.Errorf("список %s не может быть пустым", label)
	}
	for _, h := range list {
		if !domains.IsSpotifyHostname(h) {
			return fmt.Errorf("недопустимый домен Spotify %q в %s", h, label)
		}
	}
	return nil
}

func validateHostsPath(p string) error {
	clean := strings.TrimSpace(p)
	if clean == "" {
		return errors.New("путь к файлу hosts не может быть пустым")
	}
	if !strings.EqualFold(filepath.Base(clean), "hosts") {
		return fmt.Errorf("недопустимый путь к hosts %q: имя файла должно быть hosts", clean)
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("файл hosts %q является ссылкой или нерегулярным файлом", clean)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("проверка файла hosts %q: %w", clean, err)
	}
	return nil
}

func validatePinnedHostsPath(reqPath, expectedPath string) error {
	if strings.TrimSpace(expectedPath) == "" {
		return errors.New("эталонный путь к файлу hosts не настроен")
	}
	if err := validateHostsPath(reqPath); err != nil {
		return err
	}
	if isUNCPath(reqPath) && !isUNCPath(expectedPath) {
		return fmt.Errorf("недопустимый UNC-путь к hosts %q", reqPath)
	}
	if !pathsEqual(reqPath, expectedPath) {
		return fmt.Errorf("переопределение пути к hosts запрещено: %q", reqPath)
	}
	return nil
}

func matchesAllowedRoot(parent string, roots []string) bool {
	parentResolved, parentErr := filepath.EvalSymlinks(parent)
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		if pathsEqual(parent, root) {
			return true
		}
		if parentErr == nil {
			if rootResolved, err := filepath.EvalSymlinks(root); err == nil && pathsEqual(parentResolved, rootResolved) {
				return true
			}
		}
	}
	return false
}

func validateAutostartResultPath(resPath string, roots []string) error {
	if strings.TrimSpace(resPath) == "" || isUNCPath(resPath) || !filepath.IsAbs(resPath) {
		return fmt.Errorf("недопустимый путь результата autostart: %q", resPath)
	}
	if filepath.Base(resPath) != autostartResultBaseName {
		return fmt.Errorf("недопустимое имя файла результата autostart: %q", filepath.Base(resPath))
	}
	resDir := filepath.Clean(filepath.Dir(resPath))
	if !strings.HasPrefix(filepath.Base(resDir), "autostart-") {
		return fmt.Errorf("каталог результата autostart должен начинаться с autostart-: %q", resDir)
	}
	if !matchesAllowedRoot(filepath.Dir(resDir), roots) {
		return fmt.Errorf("каталог результата autostart вне разрешённого корня: %q", resDir)
	}
	dirInfo, err := os.Lstat(resDir)
	if err != nil {
		return fmt.Errorf("проверка каталога результата autostart: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return fmt.Errorf("каталог результата autostart является ссылкой или не каталогом: %q", resDir)
	}
	return validateRegularIfAbsentOK(resPath, "файл результата autostart")
}

func validateRegularIfAbsentOK(path, label string) error {
	err := validateRegularIfExists(path, label)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func validateRegularIfExists(path string, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s %q является ссылкой или нерегулярным файлом", label, path)
	}
	return nil
}

func prepareProtectedBackupDir(ed elevatedDeps) (string, error) {
	backupDir := strings.TrimSpace(ed.protectedBackupDir)
	if backupDir == "" {
		return "", errors.New("защищённый каталог резервных копий не настроен")
	}
	if ed.ensureProtectedDir != nil {
		if err := ed.ensureProtectedDir(backupDir); err != nil {
			return "", fmt.Errorf("подготовка защищённого каталога бэкапов: %w", err)
		}
	}
	return backupDir, nil
}

func normalizeKeepBackups(n int) int {
	if n <= 0 {
		return defaultKeepBackups
	}
	if n > maxKeepBackups {
		return maxKeepBackups
	}
	return n
}

func writeElevatedResult(ed elevatedDeps, resPath string, res elevate.ElevatedResult) {
	if strings.TrimSpace(resPath) == "" {
		return
	}
	if err := ed.writeJSON(resPath, res); err != nil && ed.stderr != nil {
		fmt.Fprintf(ed.stderr, "Ошибка записи результата помощника: %v\n", err)
	}
}

func failElevated(ed elevatedDeps, resPath string, err error) int {
	if ed.stderr != nil {
		fmt.Fprintf(ed.stderr, "Ошибка elevated-помощника: %v\n", err)
	}
	writeElevatedResult(ed, resPath, elevate.ElevatedResult{OK: false, Message: err.Error()})
	return 1
}

func appendDNSWarning(ctx context.Context, ed elevatedDeps, flush bool, msg string) string {
	if !flush {
		return msg
	}
	if dnsErr := ed.flushDNS(ctx); dnsErr != nil {
		return msg + fmt.Sprintf(" (предупреждение DNS: %v)", dnsErr)
	}
	return msg
}

func handleElevatedApply(reqPath string) int {
	return handleElevatedApplyWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedApplyWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedApplyRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", fmt.Errorf("чтение запроса apply: %w", err))
	}
	if err := elevate.ValidateHelperResultPath(reqPath, req.ResultPath, "apply"); err != nil {
		return failElevated(ed, "", err)
	}
	if err := validateApplyRequest(req, ed); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	backupDir, err := prepareProtectedBackupDir(ed)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	changed, err := ed.updateHostsOpts(ed.expectedHostsPath, backupDir, req.IP, req.Domains, req.ManagedHosts, normalizeKeepBackups(req.KeepBackups), false)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	msg := fmt.Sprintf("hosts уже настроен на %s", req.IP)
	if changed {
		msg = appendDNSWarning(opCtx, ed, req.FlushDNS, fmt.Sprintf("hosts обновлён: %s (%d доменов)", req.IP, len(req.Domains)))
	}
	writeElevatedResult(ed, req.ResultPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func validateApplyRequest(req elevate.ElevatedApplyRequest, ed elevatedDeps) error {
	if err := validatePinnedHostsPath(req.HostsPath, ed.expectedHostsPath); err != nil {
		return err
	}
	if err := validatePublicIPv4(req.IP); err != nil {
		return err
	}
	if err := validateSpotifyDomains(req.Domains, true, "domains"); err != nil {
		return err
	}
	return validateSpotifyDomains(req.ManagedHosts, true, "managed_hosts")
}

func handleElevatedRemove(reqPath string) int {
	return handleElevatedRemoveWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedRemoveWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedActionRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", fmt.Errorf("чтение запроса remove: %w", err))
	}
	if err := elevate.ValidateHelperResultPath(reqPath, req.ResultPath, "remove"); err != nil {
		return failElevated(ed, "", err)
	}
	if err := validatePinnedHostsPath(req.HostsPath, ed.expectedHostsPath); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if err := validateSpotifyDomains(req.ManagedHosts, true, "managed_hosts"); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	backupDir, err := prepareProtectedBackupDir(ed)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	changed, err := ed.removeManagedResult(ed.expectedHostsPath, backupDir, req.ManagedHosts)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	msg := "управляемые записи Spotify не найдены (без изменений)"
	if changed {
		msg = appendDNSWarning(opCtx, ed, req.FlushDNS, "записи Spotify удалены из hosts")
	}
	writeElevatedResult(ed, req.ResultPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func handleElevatedRestore(reqPath string) int {
	return handleElevatedRestoreWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedRestoreWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedActionRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", fmt.Errorf("чтение запроса restore: %w", err))
	}
	if err := elevate.ValidateHelperResultPath(reqPath, req.ResultPath, "restore"); err != nil {
		return failElevated(ed, "", err)
	}
	if err := validatePinnedHostsPath(req.HostsPath, ed.expectedHostsPath); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if err := validateSpotifyDomains(req.ManagedHosts, false, "managed_hosts"); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	backupDir, err := prepareProtectedBackupDir(ed)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	msg, changed, err := applyRestoreAction(ed, backupDir, req.ManagedHosts)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if changed {
		msg = appendDNSWarning(opCtx, ed, req.FlushDNS, msg)
	}
	writeElevatedResult(ed, req.ResultPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func applyRestoreAction(ed elevatedDeps, backupDir string, managed []string) (string, bool, error) {
	origBackup := filepath.Join(backupDir, hosts.OrigBackupName)
	err := validateRegularIfExists(origBackup, "резервная копия")
	if err == nil {
		if rErr := ed.restoreHosts(ed.expectedHostsPath, origBackup); rErr != nil {
			return "", false, rErr
		}
		return "hosts восстановлен из " + hosts.OrigBackupName, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	if len(managed) == 0 {
		managed = domains.AllManagedHosts(true)
	}
	changed, rErr := ed.removeManagedResult(ed.expectedHostsPath, backupDir, managed)
	if rErr != nil {
		return "", false, rErr
	}
	if !changed {
		return "управляемые записи Spotify не найдены (без изменений)", false, nil
	}
	return "удалён управляемый блок Spotify из hosts", true, nil
}

func handleElevatedAutostart(mode, resPath string) int {
	return handleElevatedAutostartWith(context.Background(), mode, resPath, defaultElevatedDeps())
}

func handleElevatedAutostartWith(ctx context.Context, mode, resPath string, ed elevatedDeps) int {
	roots := ed.autostartRoots
	if len(roots) == 0 {
		roots = defaultAutostartRoots()
	}
	if err := validateAutostartResultPath(resPath, roots); err != nil {
		return failElevated(ed, "", err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "install":
		exe, err := ed.executablePath()
		if err != nil {
			return failElevated(ed, resPath, err)
		}
		if err := ed.installTask(opCtx, exe); err != nil {
			return failElevated(ed, resPath, err)
		}
		writeElevatedResult(ed, resPath, elevate.ElevatedResult{OK: true, Message: "автозапуск установлен", Changed: true})
		return 0
	case "uninstall":
		if err := ed.uninstallTask(opCtx); err != nil {
			return failElevated(ed, resPath, err)
		}
		writeElevatedResult(ed, resPath, elevate.ElevatedResult{OK: true, Message: "автозапуск удалён", Changed: true})
		return 0
	default:
		return failElevated(ed, resPath, fmt.Errorf("неизвестный режим autostart: %q", mode))
	}
}
