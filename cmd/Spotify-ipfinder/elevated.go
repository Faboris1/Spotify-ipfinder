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
	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
)

const (
	defaultKeepBackups      = 20
	maxKeepBackups          = 100
	elevatedOpTimeout       = 30 * time.Second
	elevatedAutostartExt    = "autostart"
	autostartResultBaseName = "autostart-result.json"
)

type elevatedDeps struct {
	readJSON             func(path string, maxBytes int64, dst any) error
	writeJSON            func(path string, v any) error
	updateHostsOpts      func(hostsPath, backupDir, ip string, passed, managed []string, keep int, force bool) (bool, error)
	updateHostsDomainIPs func(hostsPath, backupDir, defaultIP string, passedDomains []string, domainOverrides map[string]string, managedHosts []string, keep int, force bool) (bool, error)
	removeManagedResult  func(hostsPath, backupDir string, managed []string) (bool, error)
	restoreHosts         func(hostsPath, backupPath string) error
	flushDNS             func(ctx context.Context) error
	installTask          func(ctx context.Context, exePath string) error
	uninstallTask        func(ctx context.Context) error
	applyBinary          func(targetExe, stagedExe, expectedSHA256 string) error
	allowedSecondaryExe  string
	stagedRoots          []string
	executablePath       func() (string, error)
	expectedHostsPath    string
	protectedBackupDir   string
	ensureProtectedDir   func(dir string) error
	autostartRoots       []string
	stderr               io.Writer
}

func defaultElevatedDeps() elevatedDeps {
	return elevatedDeps{
		readJSON:             elevate.ReadJSONBounded,
		writeJSON:            elevate.WriteJSONAtomic,
		updateHostsOpts:      hosts.UpdateWithOptions,
		updateHostsDomainIPs: hosts.UpdateWithDomainIPs,
		removeManagedResult:  hosts.RemoveManagedWithResult,
		restoreHosts:         hosts.Restore,
		flushDNS:             hosts.FlushDNS,
		installTask:          autostart.InstallElevated,
		uninstallTask:        autostart.UninstallElevated,
		applyBinary:          updater.ApplyBinary,
		allowedSecondaryExe:  autostart.ProtectedExePath(),
		stagedRoots:          defaultStagedRoots(),
		executablePath:       resolveExecutablePath,
		expectedHostsPath:    hosts.DefaultHostsPath,
		protectedBackupDir:   hosts.ProtectedBackupDir(),
		ensureProtectedDir:   hosts.EnsureProtectedDir,
		autostartRoots:       defaultAutostartRoots(),
		stderr:               os.Stderr,
	}
}

func defaultStagedRoots() []string {
	roots := []string{os.TempDir()}
	if base := resolveBaseDir(); base != "" && base != "." {
		roots = append(roots, base)
	}
	if data := appcfg.ResolveDataDir("", false); data != "" && data != "." {
		roots = append(roots, data)
	}
	return roots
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
		return errors.New(i18n.Tf("cli.err.pick_invalid", raw))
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
	reqPath := filepath.Join(resDir, elevatedAutostartExt+"-request.json")
	if err := elevate.ValidateHelperResultPath(reqPath, resPath, elevatedAutostartExt); err != nil {
		return fmt.Errorf("проверка пути результата autostart: %w", err)
	}
	return nil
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
	changed, err := applyElevatedHosts(ed, backupDir, req)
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

func applyElevatedHosts(ed elevatedDeps, backupDir string, req elevate.ElevatedApplyRequest) (bool, error) {
	keep := normalizeKeepBackups(req.KeepBackups)
	if len(req.DomainOverrides) > 0 {
		if ed.updateHostsDomainIPs == nil {
			return false, errors.New("обработчик domain_overrides не настроен")
		}
		return ed.updateHostsDomainIPs(ed.expectedHostsPath, backupDir, req.IP, req.Domains, req.DomainOverrides, req.ManagedHosts, keep, false)
	}
	return ed.updateHostsOpts(ed.expectedHostsPath, backupDir, req.IP, req.Domains, req.ManagedHosts, keep, false)
}

func validateDomainOverrides(overrides map[string]string) error {
	for host, ip := range overrides {
		if !domains.IsSpotifyHostname(host) {
			return fmt.Errorf("недопустимый домен Spotify %q в domain_overrides", host)
		}
		if err := validatePublicIPv4(ip); err != nil {
			return fmt.Errorf("domain_overrides[%s]: %w", host, err)
		}
	}
	return nil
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
	if err := validateDomainOverrides(req.DomainOverrides); err != nil {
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
	msg := i18n.T("cli.remove.none_detail")
	if changed {
		msg = appendDNSWarning(opCtx, ed, req.FlushDNS, i18n.T("cli.remove.done_detail"))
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
		return i18n.Tf("cli.restore.from_backup_line", hosts.OrigBackupName), true, nil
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
		return i18n.T("cli.remove.none_detail"), false, nil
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

func hasPathControlChars(p string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateSHA256Hex(raw string) error {
	s := strings.TrimSpace(raw)
	if len(s) != 64 {
		return fmt.Errorf("ожидается SHA-256 длиной 64 hex-символа, получено %d", len(s))
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return errors.New("недопустимый символ в SHA-256")
		}
	}
	return nil
}

func validateRegularExeFile(path, label string, allowTmp bool) error {
	if strings.TrimSpace(path) == "" || hasPathControlChars(path) {
		return fmt.Errorf("недопустимый путь %s", label)
	}
	if isUNCPath(path) || !filepath.IsAbs(path) {
		return fmt.Errorf("%s должен быть локальным абсолютным путём: %q", label, path)
	}
	lower := strings.ToLower(path)
	extOK := strings.EqualFold(filepath.Ext(path), ".exe") || (allowTmp && strings.HasSuffix(lower, ".exe.tmp"))
	if !extOK {
		return fmt.Errorf("%s должен иметь расширение .exe: %q", label, path)
	}
	if err := validateRegularIfExists(path, label); err != nil {
		return err
	}
	return nil
}

func isWithinRoot(path, root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(root)
	if rP, err := filepath.EvalSymlinks(filepath.Dir(cleanPath)); err == nil {
		cleanPath = filepath.Join(rP, filepath.Base(cleanPath))
	}
	if rR, err := filepath.EvalSymlinks(cleanRoot); err == nil {
		cleanRoot = rR
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		rel = strings.ToLower(rel)
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func validateStagedLocation(reqPath, staged, target string, roots []string) error {
	if pathsEqual(filepath.Dir(staged), filepath.Dir(target)) {
		return nil
	}
	if reqPath != "" {
		jobDir := filepath.Clean(filepath.Dir(reqPath))
		if pathsEqual(filepath.Dir(staged), jobDir) {
			return nil
		}
		parentDir := filepath.Clean(filepath.Dir(jobDir))
		if strings.HasPrefix(filepath.Base(jobDir), "update-") && strings.HasPrefix(filepath.Base(parentDir), "spotify-ipfinder-update-") {
			if pathsEqual(filepath.Dir(staged), parentDir) {
				return nil
			}
		}
	}
	for _, root := range roots {
		if isWithinRoot(staged, root) {
			return nil
		}
	}
	return fmt.Errorf("staged_exe %q вне разрешённого каталога", staged)
}

func resolveUpdateTargetPins(ed elevatedDeps) (string, string, error) {
	if ed.executablePath == nil {
		return "", "", errors.New("обработчик executablePath не настроен")
	}
	selfExe, err := ed.executablePath()
	if err != nil || strings.TrimSpace(selfExe) == "" {
		return "", "", fmt.Errorf("не удалось определить текущий executable: %w", err)
	}
	resolvedSelf, err := filepath.EvalSymlinks(selfExe)
	if err != nil {
		return "", "", fmt.Errorf("проверка текущего executable: %w", err)
	}
	var resolvedAllowed string
	if strings.TrimSpace(ed.allowedSecondaryExe) != "" {
		if r, evalErr := filepath.EvalSymlinks(ed.allowedSecondaryExe); evalErr == nil {
			resolvedAllowed = r
		}
	}
	return resolvedSelf, resolvedAllowed, nil
}

func checkNoSymlinkAncestors(path string) error {
	cur := filepath.Clean(path)
	for {
		info, err := os.Lstat(cur)
		if err != nil {
			return fmt.Errorf("проверка каталога %q: %w", cur, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("путь содержит символическую ссылку: %q", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

func validatePinnedExe(path, label string, allowed ...string) error {
	if err := validateRegularExeFile(path, label, false); err != nil {
		return err
	}
	if err := checkNoSymlinkAncestors(path); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("проверка %s: %w", label, err)
	}
	for _, candidate := range allowed {
		if candidate != "" && pathsEqual(resolved, candidate) {
			return nil
		}
	}
	return fmt.Errorf("переопределение %s запрещено: %q", label, path)
}

func validateUpdateRequest(reqPath string, req elevate.ElevatedUpdateRequest, ed elevatedDeps) error {
	resolvedSelf, resolvedAllowed, err := resolveUpdateTargetPins(ed)
	if err != nil {
		return err
	}
	if err := validatePinnedExe(req.TargetExe, "target_exe", resolvedSelf, resolvedAllowed); err != nil {
		return err
	}
	if err := validateRegularExeFile(req.StagedExe, "staged_exe", true); err != nil {
		return err
	}
	roots := ed.stagedRoots
	if len(roots) == 0 {
		roots = defaultStagedRoots()
	}
	if err := validateStagedLocation(reqPath, req.StagedExe, req.TargetExe, roots); err != nil {
		return err
	}
	if err := validateSHA256Hex(req.ExpectedSHA256); err != nil {
		return err
	}
	if req.SecondaryTargetExe != "" {
		if resolvedAllowed == "" {
			return fmt.Errorf("переопределение secondary_target_exe запрещено: %q", req.SecondaryTargetExe)
		}
		if err := validatePinnedExe(req.SecondaryTargetExe, "secondary_target_exe", resolvedAllowed); err != nil {
			return err
		}
	}
	return nil
}

func handleElevatedUpdate(reqPath string) int {
	return handleElevatedUpdateWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedUpdateWith(_ context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedUpdateRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", fmt.Errorf("чтение запроса update: %w", err))
	}
	if err := elevate.ValidateHelperResultPath(reqPath, req.ResultPath, "update"); err != nil {
		return failElevated(ed, "", err)
	}
	if err := validateUpdateRequest(reqPath, req, ed); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if ed.applyBinary == nil {
		return failElevated(ed, req.ResultPath, errors.New("обработчик applyBinary не настроен"))
	}
	if err := ed.applyBinary(req.TargetExe, req.StagedExe, req.ExpectedSHA256); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if req.SecondaryTargetExe != "" && !pathsEqual(req.SecondaryTargetExe, req.TargetExe) {
		if err := ed.applyBinary(req.SecondaryTargetExe, req.StagedExe, req.ExpectedSHA256); err != nil {
			return failElevated(ed, req.ResultPath, err)
		}
	}
	writeElevatedResult(ed, req.ResultPath, elevate.ElevatedResult{OK: true, Message: "обновление установлено", Changed: true})
	return 0
}
