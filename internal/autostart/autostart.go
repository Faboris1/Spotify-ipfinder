package autostart

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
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
	TaskName      string
	Runner        Runner
	IsAdmin       func() bool
	ExePath       string
	InstallTarget string
	CopyFile      func(src, dst string) error
}

// BuildTaskCommand formats the scheduled task action command line for exePath.
func BuildTaskCommand(exePath string) string {
	return fmt.Sprintf(`"%s" --tray --silent`, strings.TrimSpace(exePath))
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
	if strings.TrimSpace(m.InstallTarget) != "" {
		return filepath.Clean(strings.TrimSpace(m.InstallTarget))
	}
	return ProtectedExePath()
}

func (m *Manager) isAdmin() bool {
	if m.IsAdmin != nil {
		return m.IsAdmin()
	}
	return elevate.IsAdmin()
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
// non-symlink .exe path without dangerous characters.
func validateExePath(exePath string) (string, error) {
	p := strings.TrimSpace(exePath)
	if p == "" {
		return "", errors.New("executable path must not be empty")
	}
	if strings.HasSuffix(p, `\`) {
		return "", errors.New("executable path must not end with backslash")
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c < 0x20 || c == 0x7f || c == '"' || c == '%' {
			return "", fmt.Errorf("executable path contains disallowed character %q", c)
		}
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) || !filepath.IsAbs(p) {
		return "", fmt.Errorf("executable path %q must be a local absolute path", p)
	}
	if !strings.EqualFold(filepath.Ext(p), ".exe") {
		return "", fmt.Errorf("executable path %q must end with .exe", p)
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

func isTaskNotFound(out []byte, err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(string(out) + "\n" + decodeOEM(out) + "\n" + err.Error())
	for _, marker := range []string{"cannot find", "не удается найти", "не найден"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		if !strings.Contains(text, "access is denied") && !strings.Contains(text, "access denied") && !strings.Contains(text, "отказано в доступе") {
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
	return false, fmt.Errorf("query autostart task (output: %s): %w", strings.TrimSpace(decodeOEM(out)), err)
}

// IsInstalled reports whether the autostart scheduled task exists.
func (m *Manager) IsInstalled(ctx context.Context) bool {
	ok, err := m.QueryInstalled(ctx)
	return err == nil && ok
}

// InstallElevated copies srcExePath into the protected install target (when
// configured and different) and creates or replaces the ONLOGON HIGHEST task.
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
	runPath := cleanSrc
	target := m.installTarget()
	if target != "" {
		if !pathsEqual(cleanSrc, target) {
			if err := m.copyExe(cleanSrc, target); err != nil {
				return fmt.Errorf("install autostart executable to %s: %w", target, err)
			}
		}
		runPath = target
	}
	cmd := BuildTaskCommand(runPath)
	out, err := m.run(ctx, "/Create", "/F", "/TN", m.taskName(), "/TR", cmd, "/SC", "ONLOGON", "/RL", "HIGHEST")
	if err != nil {
		return fmt.Errorf("create autostart task (output: %s): %w", strings.TrimSpace(decodeOEM(out)), err)
	}
	return nil
}

// UninstallElevated deletes the autostart scheduled task (succeeding when
// already absent) and removes the installed target binary when it is not the
// currently running executable.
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
		return fmt.Errorf("delete autostart task (output: %s): %w", strings.TrimSpace(decodeOEM(out)), err)
	}
	target := m.installTarget()
	if target != "" {
		if self, selfErr := os.Executable(); selfErr != nil || !pathsEqual(target, self) {
			if rmErr := os.Remove(target); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return fmt.Errorf("remove installed autostart executable %s: %w", target, rmErr)
			}
		}
	}
	return nil
}

func copyFileAtomic(src, dst string) error {
	dir := filepath.Dir(dst)
	if prot := ProtectedExePath(); prot != "" && pathsEqual(dst, prot) {
		if err := hosts.EnsureProtectedDir(dir); err != nil {
			return err
		}
	} else if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create install dir %s: %w", dir, err)
	}
	if err := checkNonSymlinkTarget(dst); err != nil {
		return err
	}
	linfo, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("lstat source %s: %w", src, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular or symlink source %s", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	finfo, err := in.Stat()
	if err != nil {
		return err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return fmt.Errorf("source %s changed or is not regular during open", src)
	}

	tmp, err := os.CreateTemp(dir, ".autostart-*.tmp")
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

func pathsEqual(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func resolveSystemDir(getSysDir func() (string, bool), systemRoot string) string {
	if dir, ok := getSysDir(); ok && strings.TrimSpace(dir) != "" {
		return filepath.Clean(strings.TrimSpace(dir))
	}
	if strings.TrimSpace(systemRoot) == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(strings.TrimSpace(systemRoot), "System32")
}

func defaultWindowsSchtasks(systemRoot string) string {
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(systemRoot, "System32", "schtasks.exe")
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
