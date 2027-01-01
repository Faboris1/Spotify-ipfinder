package autostart

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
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

// BuildTaskCommand formats the scheduled task action command line for exePath.
func BuildTaskCommand(exePath string) string {
	return fmt.Sprintf(`"%s" %s`, strings.TrimSpace(exePath), taskArguments)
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

func (m *Manager) installTarget() string {
	raw := m.InstallTarget
	if strings.TrimSpace(raw) == "" {
		if m.ProtectedExePath != nil {
			raw = m.ProtectedExePath()
		} else {
			raw = ProtectedExePath()
		}
	}
	if raw = strings.TrimSpace(raw); raw != "" {
		return filepath.Clean(raw)
	}
	return ""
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

// validateExePath verifies that exePath is an absolute, non-UNC, regular
// non-symlink, non-reparse .exe path without dangerous characters or symlink
// ancestors.
func validateExePath(exePath string) (string, error) {
	p := strings.TrimSpace(exePath)
	if p == "" {
		return "", errors.New("executable path must not be empty")
	}
	if strings.HasSuffix(p, `\`) {
		return "", errors.New("executable path must not end with backslash")
	}
	if winutil.HasControlChars(p) || strings.ContainsAny(p, `"%`) {
		return "", fmt.Errorf("executable path %q contains disallowed character", p)
	}
	if winutil.IsUNCPath(p) || !filepath.IsAbs(p) {
		return "", fmt.Errorf("executable path %q must be a local absolute path", p)
	}
	if !strings.EqualFold(filepath.Ext(p), ".exe") {
		return "", fmt.Errorf("executable path %q must end with .exe", p)
	}
	if err := winutil.CheckNoSymlinkAncestors(p); err != nil {
		return "", fmt.Errorf("executable path %q: %w", p, err)
	}
	info, err := os.Lstat(p)
	if err != nil {
		return "", fmt.Errorf("lstat executable %q: %w", p, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", fmt.Errorf("executable path %q must be a regular non-symlink file", p)
	}
	return filepath.Clean(p), nil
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
	if !winutil.PathsEqual(cleanSrc, target) {
		if err := m.copyExe(cleanSrc, target); err != nil {
			return fmt.Errorf("install autostart executable to %s: %w", target, err)
		}
	}
	sid, err := m.userSID()
	if err != nil {
		return fmt.Errorf("resolve user SID for autostart task: %w", err)
	}
	xmlBytes, err := buildTaskXML(target, filepath.Dir(target), sid)
	if err != nil {
		return fmt.Errorf("build autostart task XML: %w", err)
	}
	tmpXML, err := writeTaskXMLTemp(taskXMLTempDir(target), xmlBytes)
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
			if err := removeRegularTarget(target); err != nil {
				return fmt.Errorf("remove installed autostart executable %s: %w", target, err)
			}
		}
	}
	return nil
}

func isSameExecutable(target, self string) bool {
	if winutil.PathsEqual(target, self) {
		return true
	}
	rt, tErr := filepath.EvalSymlinks(target)
	rs, sErr := filepath.EvalSymlinks(self)
	if tErr == nil && sErr == nil && winutil.PathsEqual(rt, rs) {
		return true
	}
	ti, tStatErr := os.Lstat(target)
	si, sStatErr := os.Lstat(self)
	return tStatErr == nil && sStatErr == nil && os.SameFile(ti, si)
}

func removeRegularTarget(path string) error {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return err
	}
	if err := checkNonSymlinkTarget(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func removeRegularFileBestEffort(path string) {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return
	}
	if rp, err := winutil.IsReparsePoint(path); err != nil || rp {
		return
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() {
		_ = os.Remove(path)
	}
}

func copyFileAtomic(src, dst string) error {
	if err := winutil.CheckNoSymlinkAncestors(src); err != nil {
		return fmt.Errorf("validate source %s: %w", src, err)
	}
	if err := prepareInstallDir(dst); err != nil {
		return err
	}
	if err := checkNonSymlinkTarget(dst); err != nil {
		return err
	}
	in, err := openRegularSource(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return writeAtomicCopy(in, dst)
}

func prepareInstallDir(dst string) error {
	if err := winutil.CheckNoSymlinkAncestors(dst); err != nil {
		return fmt.Errorf("validate destination %s: %w", dst, err)
	}
	dir := filepath.Dir(dst)
	if prot := ProtectedExePath(); prot != "" && winutil.PathsEqual(dst, prot) {
		return winutil.EnsureAdminOwnedDir(dir, true)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create install dir %s: %w", dir, err)
	}
	return nil
}

func openRegularSource(src string) (*os.File, error) {
	if rp, err := winutil.IsReparsePoint(src); err != nil {
		return nil, fmt.Errorf("inspect source %s: %w", src, err)
	} else if rp {
		return nil, fmt.Errorf("refusing reparse source %s", src)
	}
	linfo, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("lstat source %s: %w", src, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular or symlink source %s", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	finfo, err := in.Stat()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = in.Close()
		return nil, fmt.Errorf("source %s changed or is not regular during open", src)
	}
	return in, nil
}

func writeAtomicCopy(in io.Reader, dst string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".autostart-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := copySyncClose(in, tmp); err != nil {
		cleanup()
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0755); err != nil {
			cleanup()
			return err
		}
	}
	if err := checkNonSymlinkTarget(dst); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		cleanup()
		return err
	}
	info, err := os.Lstat(dst)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("installed file %s failed verification", dst)
	}
	return nil
}

func copySyncClose(src io.Reader, dst *os.File) error {
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

func checkNonSymlinkTarget(dst string) error {
	if rp, err := winutil.IsReparsePoint(dst); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if rp {
		return fmt.Errorf("refusing reparse target %s", dst)
	}
	info, err := os.Lstat(dst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular or symlink target %s", dst)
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
