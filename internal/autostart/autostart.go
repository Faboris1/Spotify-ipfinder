package autostart

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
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
	TaskName string
	Runner   Runner
	IsAdmin  func() bool
	ExePath  string
}

// BuildTaskCommand formats the scheduled task action command line for exePath.
func BuildTaskCommand(exePath string) string {
	return fmt.Sprintf(`"%s" --tray`, strings.TrimSpace(exePath))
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

// IsInstalled reports whether the autostart scheduled task exists.
func (m *Manager) IsInstalled(ctx context.Context) bool {
	if !platformSupported() {
		return false
	}
	return m.queryInstalled(ctx)
}

func (m *Manager) queryInstalled(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	_, err := m.run(ctx, "/Query", "/TN", m.taskName())
	return err == nil
}

// InstallElevated creates or replaces the ONLOGON HIGHEST autostart task.
func (m *Manager) InstallElevated(ctx context.Context, exePath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !platformSupported() {
		return ErrUnsupported
	}
	return m.createTask(ctx, exePath)
}

func (m *Manager) createTask(ctx context.Context, exePath string) error {
	if strings.TrimSpace(exePath) == "" {
		return errors.New("executable path must not be empty")
	}
	if !m.isAdmin() {
		return ErrRequiresAdmin
	}
	cmd := BuildTaskCommand(exePath)
	out, err := m.run(ctx, "/Create", "/F", "/TN", m.taskName(), "/TR", cmd, "/SC", "ONLOGON", "/RL", "HIGHEST")
	if err != nil {
		return fmt.Errorf("create autostart task (output: %s): %w", strings.TrimSpace(decodeOEM(out)), err)
	}
	return nil
}

// UninstallElevated deletes the autostart scheduled task.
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
	if err != nil {
		return fmt.Errorf("delete autostart task (output: %s): %w", strings.TrimSpace(decodeOEM(out)), err)
	}
	return nil
}

func defaultWindowsSchtasks(systemRoot string) string {
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(systemRoot, "System32", "schtasks.exe")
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
