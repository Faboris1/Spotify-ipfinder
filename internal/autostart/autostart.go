package autostart

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

// TaskName is the Windows Task Scheduler task name used for autostart.
const TaskName = "Spotify-ipfinder"

var (
	// ErrRequiresAdmin is returned when installing or removing the autostart
	// task without administrator privileges.
	ErrRequiresAdmin = errors.New("administrator privileges required")
	// ErrUnsupported is returned on non-Windows platforms.
	ErrUnsupported = errors.New("autostart task is only supported on Windows")
)

// Runner executes an external command and returns its combined output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Manager manages the Windows Task Scheduler autostart entry with injectable
// dependencies for testing.
type Manager struct {
	TaskName         string
	Runner           Runner
	IsAdmin          func() bool
	ExePath          string
	InstallTarget    string
	ProtectedExePath func() string
	CopyFile         func(src, dst string) error
	UserSID          func() (string, error)
	Executable       func() (string, error)
}

func (m *Manager) taskName() string {
	if m.TaskName != "" {
		return m.TaskName
	}
	return TaskName
}

func (m *Manager) schtasks() string {
	if m.ExePath != "" {
		return m.ExePath
	}
	return schtasksPath()
}

func (m *Manager) protectedExe() string {
	if m.ProtectedExePath != nil {
		return strings.TrimSpace(m.ProtectedExePath())
	}
	return strings.TrimSpace(ProtectedExePath())
}

func (m *Manager) installTarget() string {
	raw := m.InstallTarget
	if strings.TrimSpace(raw) == "" {
		raw = m.protectedExe()
	}
	if raw = strings.TrimSpace(raw); raw != "" {
		return filepath.Clean(raw)
	}
	return ""
}

func (m *Manager) isProtectedTarget(target string) bool {
	prot := m.protectedExe()
	return prot != "" && winutil.PathsEqual(target, prot)
}

func (m *Manager) isAdmin() bool {
	if m.IsAdmin != nil {
		return m.IsAdmin()
	}
	return elevate.IsAdmin()
}

func (m *Manager) userSID() (string, error) {
	if m.UserSID != nil {
		return m.UserSID()
	}
	return winutil.CurrentUserSID()
}

func (m *Manager) selfExecutable() (string, error) {
	if m.Executable != nil {
		return m.Executable()
	}
	return os.Executable()
}

func (m *Manager) run(ctx context.Context, args ...string) ([]byte, error) {
	if m.Runner != nil {
		return m.Runner(ctx, m.schtasks(), args...)
	}
	return defaultRunner(ctx, m.schtasks(), args...)
}

func (m *Manager) copyExe(src, dst string) error {
	if m.CopyFile != nil {
		return m.CopyFile(src, dst)
	}
	return copyFileAtomic(src, dst)
}

var (
	accessDeniedMarkers = []string{
		"access is denied",
		"access denied",
		"отказано в доступе",
		"відмовлено у доступі",
		"zugriff verweigert",
		"accès refusé",
		"acceso denegado",
		"accesso negato",
		"acesso negado",
		"odmowa dostępu",
		"0x80070005",
	}
	taskNotFoundMarkers = []string{
		"cannot find",
		"file specified",
		"does not exist",
		"не удается найти",
		"не удаётся найти",
		"не найден",
		"не вдається знайти",
		"не знайдено",
		"kann die angegebene datei nicht finden",
		"nicht gefunden",
		"introuvable",
		"no puede encontrar el archivo",
		"impossibile trovare il file",
		"não pode encontrar o arquivo",
		"nie można odnaleźć",
		"0x80070002",
	}
)

func isTaskNotFound(out []byte, err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(string(out) + "\n" + winutil.DecodeOEM(out) + "\n" + err.Error())
	for _, denied := range accessDeniedMarkers {
		if strings.Contains(text, denied) {
			return false
		}
	}
	for _, denied := range osAccessDeniedMessages() {
		if denied != "" && strings.Contains(text, denied) {
			return false
		}
	}
	for _, marker := range taskNotFoundMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	for _, marker := range osNotFoundMessages() {
		if marker != "" && strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// QueryInstalled reports whether the autostart scheduled task exists,
// distinguishing task-not-found (false, nil) from real query failures.
func (m *Manager) QueryInstalled(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !platformSupported() {
		return false, nil
	}
	return m.queryInstalled(ctx)
}

func (m *Manager) queryInstalled(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	out, err := m.run(ctx, "/Query", "/TN", m.taskName())
	if err == nil {
		return true, nil
	}
	if isTaskNotFound(out, err) {
		return false, nil
	}
	return false, fmt.Errorf("query autostart task (output: %s): %w", strings.TrimSpace(winutil.DecodeOEM(out)), err)
}

// IsInstalled reports whether the autostart scheduled task exists.
func (m *Manager) IsInstalled(ctx context.Context) bool {
	ok, err := m.QueryInstalled(ctx)
	return err == nil && ok
}

// InstallElevated copies srcExePath into the protected install target (when
// configured and different) and creates or replaces the ONLOGON HIGHEST task
// via a generated Task Scheduler XML definition.
func (m *Manager) InstallElevated(ctx context.Context, srcExePath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !platformSupported() {
		return ErrUnsupported
	}
	return m.createTask(ctx, srcExePath)
}

func (m *Manager) ensureInstallTarget(cleanSrc, target string) error {
	if !winutil.PathsEqual(cleanSrc, target) {
		if err := m.copyExe(cleanSrc, target); err != nil {
			return fmt.Errorf("install autostart executable to %s: %w", target, err)
		}
	}
	if m.isProtectedTarget(target) {
		if err := verifyProtectedTarget(target); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) createTask(ctx context.Context, srcExePath string) error {
	cleanSrc, err := validateExePath(srcExePath)
	if err != nil {
		return err
	}
	if !m.isAdmin() {
		return ErrRequiresAdmin
	}
	target := m.installTarget()
	if target == "" {
		return errors.New("protected autostart install path unavailable")
	}
	if err := m.ensureInstallTarget(cleanSrc, target); err != nil {
		return err
	}
	sid, err := m.userSID()
	if err != nil {
		return fmt.Errorf("resolve user SID for autostart task: %w", err)
	}
	xmlBytes, err := buildTaskXML(target, filepath.Dir(target), sid)
	if err != nil {
		return fmt.Errorf("build autostart task XML: %w", err)
	}
	xmlDir, err := taskXMLTempDir(target)
	if err != nil {
		return err
	}
	tmpXML, err := writeTaskXMLTemp(xmlDir, xmlBytes)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmpXML) }()

	out, err := m.run(ctx, "/Create", "/F", "/TN", m.taskName(), "/XML", tmpXML)
	if err != nil {
		return fmt.Errorf("create autostart task (output: %s): %w", strings.TrimSpace(winutil.DecodeOEM(out)), err)
	}
	return nil
}

// UninstallElevated deletes the autostart scheduled task (succeeding when
// already absent) and removes the installed target binary (and any .old backup)
// when it is not the currently running executable.
func (m *Manager) UninstallElevated(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !platformSupported() {
		return ErrUnsupported
	}
	return m.deleteTask(ctx)
}

func (m *Manager) deleteTask(ctx context.Context) error {
	if !m.isAdmin() {
		return ErrRequiresAdmin
	}
	out, err := m.run(ctx, "/Delete", "/F", "/TN", m.taskName())
	if err != nil && !isTaskNotFound(out, err) {
		return fmt.Errorf("delete autostart task (output: %s): %w", strings.TrimSpace(winutil.DecodeOEM(out)), err)
	}
	target := m.installTarget()
	if target != "" {
		removeRegularFileBestEffort(target + ".old")
		if self, selfErr := m.selfExecutable(); selfErr == nil && !isSameExecutable(target, self) {
			if err := removeOrDeferLockedTarget(target); err != nil {
				return fmt.Errorf("remove installed autostart executable %s: %w", target, err)
			}
		}
	}
	return nil
}

// QueryInstalled reports whether the default autostart scheduled task exists.
func QueryInstalled(ctx context.Context) (bool, error) {
	return (&Manager{}).QueryInstalled(ctx)
}

// IsInstalled reports whether the default autostart scheduled task exists.
func IsInstalled(ctx context.Context) bool {
	return (&Manager{}).IsInstalled(ctx)
}

// InstallElevated creates or replaces the default autostart scheduled task.
func InstallElevated(ctx context.Context, exePath string) error {
	return (&Manager{}).InstallElevated(ctx, exePath)
}

// UninstallElevated deletes the default autostart scheduled task.
func UninstallElevated(ctx context.Context) error {
	return (&Manager{}).UninstallElevated(ctx)
}
