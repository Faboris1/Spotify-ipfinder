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
	spotifyExeName      = "Spotify.exe"
	defaultGraceTimeout = 1500 * time.Millisecond
	defaultPollInterval = 100 * time.Millisecond
)

type statFunc func(string) (os.FileInfo, error)

type cmdRunner func(ctx context.Context, name string, args ...string) error

func taskkillPath(systemRoot string) string {
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(systemRoot, "System32", "taskkill.exe")
}

func findExecutableIn(appData, localAppData string, stat statFunc) (string, bool) {
	candidates := make([]string, 0, 2)
	if appData != "" {
		candidates = append(candidates, filepath.Join(appData, "Spotify", spotifyExeName))
	}
	if localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Microsoft", "WindowsApps", spotifyExeName))
	}
	for _, path := range candidates {
		info, err := stat(path)
		if err == nil && !info.IsDir() && info.Mode().IsRegular() {
			return path, true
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

// pathSource yields a candidate Spotify.exe path (running process, registry...).
type pathSource func() (string, bool)

// findExecutableFrom tries each source in order, accepting the first path that
// is a regular file, and finally falls back to the standard install directories.
func findExecutableFrom(sources []pathSource, appData, localAppData string, stat statFunc) (string, bool) {
	for _, source := range sources {
		path, ok := source()
		if !ok {
			continue
		}
		path = cleanExecutablePath(path)
		if path == "" {
			continue
		}
		if info, err := stat(path); err == nil && !info.IsDir() && info.Mode().IsRegular() {
			return path, true
		}
	}
	return findExecutableIn(appData, localAppData, stat)
}

// cleanExecutablePath trims whitespace and surrounding quotes and expands
// %VAR% references as found in REG_EXPAND_SZ registry values.
func cleanExecutablePath(raw string) string {
	path := strings.TrimSpace(raw)
	path = strings.Trim(path, `"`)
	path = strings.TrimSpace(path)
	return expandPercentVars(path, os.Getenv)
}

func expandPercentVars(s string, getenv func(string) string) string {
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
			sb.WriteString(s[:start+1])
			s = s[start+1:]
			continue
		}
		sb.WriteString(s[:start])
		sb.WriteString(value)
		s = s[start+end+2:]
	}
	sb.WriteString(s)
	return sb.String()
}
