package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/autostart"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/iputil"
)

const (
	defaultKeepBackups   = 20
	maxKeepBackups       = 100
	elevatedOpTimeout    = 30 * time.Second
	elevatedAutostartExt = "autostart"
)

type elevatedDeps struct {
	readJSON        func(path string, maxBytes int64, dst any) error
	writeJSON       func(path string, v any) error
	updateHostsOpts func(hostsPath, backupDir, ip string, passed, managed []string, keep int, force bool) (bool, error)
	removeManaged   func(hostsPath, backupDir string, managed []string) error
	restoreHosts    func(hostsPath, backupPath string) error
	flushDNS        func(ctx context.Context) error
	installTask     func(ctx context.Context, exePath string) error
	uninstallTask   func(ctx context.Context) error
	executablePath  func() (string, error)
	stderr          io.Writer
}

func defaultElevatedDeps() elevatedDeps {
	return elevatedDeps{
		readJSON:        elevate.ReadJSONBounded,
		writeJSON:       elevate.WriteJSONAtomic,
		updateHostsOpts: hosts.UpdateWithOptions,
		removeManaged:   hosts.RemoveManaged,
		restoreHosts:    hosts.Restore,
		flushDNS:        hosts.FlushDNS,
		installTask:     autostart.InstallElevated,
		uninstallTask:   autostart.UninstallElevated,
		executablePath:  resolveExecutablePath,
		stderr:          os.Stderr,
	}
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

func handleElevatedApply(reqPath string) int {
	return handleElevatedApplyWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedApplyWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedApplyRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", fmt.Errorf("чтение запроса apply: %w", err))
	}
	if err := validateHostsPath(req.HostsPath); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if err := validatePublicIPv4(req.IP); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if err := validateSpotifyDomains(req.Domains, true, "domains"); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if err := validateSpotifyDomains(req.ManagedHosts, true, "managed_hosts"); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	changed, err := ed.updateHostsOpts(req.HostsPath, req.BackupDir, req.IP, req.Domains, req.ManagedHosts, normalizeKeepBackups(req.KeepBackups), false)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	msg := fmt.Sprintf("hosts уже настроен на %s", req.IP)
	if changed {
		msg = fmt.Sprintf("hosts обновлён: %s (%d доменов)", req.IP, len(req.Domains))
		if req.FlushDNS {
			if dnsErr := ed.flushDNS(opCtx); dnsErr != nil {
				msg += fmt.Sprintf(" (DNS: %v)", dnsErr)
			}
		}
	}
	writeElevatedResult(ed, req.ResultPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: changed})
	return 0
}

func handleElevatedRemove(reqPath string) int {
	return handleElevatedRemoveWith(context.Background(), reqPath, defaultElevatedDeps())
}

func handleElevatedRemoveWith(ctx context.Context, reqPath string, ed elevatedDeps) int {
	var req elevate.ElevatedActionRequest
	if err := ed.readJSON(reqPath, elevate.DefaultMaxJSONBytes, &req); err != nil {
		return failElevated(ed, "", fmt.Errorf("чтение запроса remove: %w", err))
	}
	if err := validateHostsPath(req.HostsPath); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if err := validateSpotifyDomains(req.ManagedHosts, true, "managed_hosts"); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	if err := ed.removeManaged(req.HostsPath, req.BackupDir, req.ManagedHosts); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	msg := "записи Spotify удалены из hosts"
	if req.FlushDNS {
		if dnsErr := ed.flushDNS(opCtx); dnsErr != nil {
			msg += fmt.Sprintf(" (DNS: %v)", dnsErr)
		}
	}
	writeElevatedResult(ed, req.ResultPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: true})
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
	if err := validateHostsPath(req.HostsPath); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if err := validateSpotifyDomains(req.ManagedHosts, false, "managed_hosts"); err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	opCtx, cancel := context.WithTimeout(ctx, elevatedOpTimeout)
	defer cancel()
	msg, err := applyRestoreAction(req, ed)
	if err != nil {
		return failElevated(ed, req.ResultPath, err)
	}
	if req.FlushDNS {
		if dnsErr := ed.flushDNS(opCtx); dnsErr != nil {
			msg += fmt.Sprintf(" (DNS: %v)", dnsErr)
		}
	}
	writeElevatedResult(ed, req.ResultPath, elevate.ElevatedResult{OK: true, Message: msg, Changed: true})
	return 0
}

func applyRestoreAction(req elevate.ElevatedActionRequest, ed elevatedDeps) (string, error) {
	origBackup := filepath.Join(req.BackupDir, hosts.OrigBackupName)
	err := validateRegularIfExists(origBackup, "резервная копия")
	if err == nil {
		if rErr := ed.restoreHosts(req.HostsPath, origBackup); rErr != nil {
			return "", rErr
		}
		return "hosts восстановлен из " + hosts.OrigBackupName, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	managed := req.ManagedHosts
	if len(managed) == 0 {
		managed = domains.AllManagedHosts(true)
	}
	if rErr := ed.removeManaged(req.HostsPath, req.BackupDir, managed); rErr != nil {
		return "", rErr
	}
	return "удалён управляемый блок Spotify из hosts", nil
}

func handleElevatedAutostart(mode, resPath string) int {
	return handleElevatedAutostartWith(context.Background(), mode, resPath, defaultElevatedDeps())
}

func handleElevatedAutostartWith(ctx context.Context, mode, resPath string, ed elevatedDeps) int {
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
