package spotify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	spotifyExeName       = "Spotify.exe"
	defaultGraceTimeout  = 1500 * time.Millisecond
	defaultPollInterval  = 100 * time.Millisecond
	maxRegStringBytes    = 32768
	maxExpandedPathBytes = 4096
)

type statFunc func(string) (os.FileInfo, error)

type cmdRunner func(ctx context.Context, name string, args ...string) error

func resolveSystemDir(getSysDir func() (string, bool), systemRoot string) string {
	if dir, ok := getSysDir(); ok && strings.TrimSpace(dir) != "" {
		return filepath.Clean(strings.TrimSpace(dir))
	}
	if strings.TrimSpace(systemRoot) == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(strings.TrimSpace(systemRoot), "System32")
}

func taskkillPathFromDir(sysDir string) string {
	return filepath.Join(sysDir, "taskkill.exe")
}

func taskkillPath(systemRoot string) string {
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return taskkillPathFromDir(filepath.Join(systemRoot, "System32"))
}

// validateSpotifyExePath verifies that raw points to an absolute, non-UNC,
// regular non-symlink .exe file.
func validateSpotifyExePath(raw string, lstat statFunc) (string, bool) {
	path := cleanExecutablePath(raw)
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return "", false
	}
	if isUNCPath(path) || !filepath.IsAbs(path) {
		return "", false
	}
	if !strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", false
	}
	info, err := lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", false
	}
	return path, true
}

func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

func findExecutableIn(appData, localAppData string, lstat statFunc) (string, bool) {
	candidates := make([]string, 0, 2)
	if appData != "" {
		candidates = append(candidates, filepath.Join(appData, "Spotify", spotifyExeName))
	}
	if localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Microsoft", "WindowsApps", spotifyExeName))
	}
	for _, path := range candidates {
		if valid, ok := validateSpotifyExePath(path, lstat); ok {
			return valid, true
		}
	}
	return "", false
}

func stopWith(
	ctx context.Context,
	tkPath string,
	run cmdRunner,
	isRunning func() bool,
	graceTimeout time.Duration,
	pollInterval time.Duration,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = run(ctx, tkPath, "/IM", spotifyExeName)
	if err := ctx.Err(); err != nil {
		return err
	}
	exited, err := waitForExit(ctx, isRunning, graceTimeout, pollInterval)
	if err != nil {
		return err
	}
	if exited {
		return nil
	}
	if err := run(ctx, tkPath, "/F", "/IM", spotifyExeName); err != nil && isRunning() {
		return fmt.Errorf("force stop Spotify: %w", err)
	}
	return nil
}

func waitForExit(
	ctx context.Context,
	isRunning func() bool,
	graceTimeout time.Duration,
	pollInterval time.Duration,
) (bool, error) {
	if !isRunning() {
		return true, nil
	}
	timer := time.NewTimer(graceTimeout)
	defer timer.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-timer.C:
			return !isRunning(), nil
		case <-ticker.C:
			if !isRunning() {
				return true, nil
			}
		}
	}
}

func restartWith(
	ctx context.Context,
	stopFn func(context.Context) error,
	findFn func() (string, bool),
	launchFn func(string) error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	exePath, ok := findFn()
	if !ok {
		return errors.New("не найден исполняемый файл Spotify.exe")
	}
	if err := stopFn(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := launchFn(exePath); err != nil {
		return fmt.Errorf("launch Spotify %s: %w", exePath, err)
	}
	return nil
}

// pathSource yields a candidate Spotify.exe path.
type pathSource func() (string, bool)

// findExecutableFrom tries each source in order, accepting the first path that
// passes validateSpotifyExePath.
func findExecutableFrom(sources []pathSource, lstat statFunc) (string, bool) {
	for _, source := range sources {
		if source == nil {
			continue
		}
		path, ok := source()
		if !ok {
			continue
		}
		if valid, ok := validateSpotifyExePath(path, lstat); ok {
			return valid, true
		}
	}
	return "", false
}

// cleanExecutablePath trims whitespace and surrounding quotes without expanding
// environment variables.
func cleanExecutablePath(raw string) string {
	path := strings.TrimSpace(raw)
	path = strings.Trim(path, `"`)
	return strings.TrimSpace(path)
}

func expandPercentVars(s string, getenv func(string) string) string {
	out, _ := expandPercentVarsLimited(s, getenv, maxExpandedPathBytes)
	return out
}

func expandPercentVarsLimited(s string, getenv func(string) string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		maxBytes = maxExpandedPathBytes
	}
	var sb strings.Builder
	for {
		start := strings.IndexByte(s, '%')
		if start < 0 {
			break
		}
		end := strings.IndexByte(s[start+1:], '%')
		if end < 0 {
			break
		}
		name := s[start+1 : start+1+end]
		value := getenv(name)
		if value == "" {
			if sb.Len()+start+1 > maxBytes {
				return "", false
			}
			sb.WriteString(s[:start+1])
			s = s[start+1:]
			continue
		}
		if sb.Len()+start+len(value) > maxBytes {
			return "", false
		}
		sb.WriteString(s[:start])
		sb.WriteString(value)
		s = s[start+end+2:]
	}
	if sb.Len()+len(s) > maxBytes {
		return "", false
	}
	sb.WriteString(s)
	return sb.String(), true
}
