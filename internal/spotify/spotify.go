package spotify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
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

func joinWindowsPath(base string, elems ...string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(base), `\/`)
	parts := make([]string, 0, len(elems)+1)
	if trimmed != "" {
		parts = append(parts, trimmed)
	}
	for _, elem := range elems {
		if e := strings.Trim(strings.TrimSpace(elem), `\/`); e != "" {
			parts = append(parts, e)
		}
	}
	return strings.Join(parts, `\`)
}

func resolveSystemDir(getSysDir func() (string, error), systemRoot string) string {
	if dir, err := getSysDir(); err == nil && strings.TrimSpace(dir) != "" {
		return strings.TrimRight(strings.TrimSpace(dir), `\/`)
	}
	if strings.TrimSpace(systemRoot) == "" {
		systemRoot = `C:\Windows`
	}
	return joinWindowsPath(systemRoot, "System32")
}

func taskkillPathFromDir(sysDir string) string {
	return joinWindowsPath(sysDir, "taskkill.exe")
}

// validateSpotifyExePath verifies that raw points to an absolute, non-UNC,
// regular non-symlink/non-reparse Spotify.exe file with clean ancestors.
func validateSpotifyExePath(raw string, lstat statFunc) (string, bool) {
	path := cleanExecutablePath(raw)
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return "", false
	}
	if isUNCPath(path) || !filepath.IsAbs(path) {
		return "", false
	}
	if !strings.EqualFold(filepath.Base(path), spotifyExeName) {
		return "", false
	}
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return "", false
	}
	if rp, err := winutil.IsReparsePoint(path); err != nil || rp {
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

func taskkillArgs(force bool, sessionID int) []string {
	args := make([]string, 0, 5)
	if force {
		args = append(args, "/F")
	}
	if sessionID >= 0 {
		args = append(args, "/FI", fmt.Sprintf("SESSION eq %d", sessionID))
	}
	return append(args, "/IM", spotifyExeName)
}

func stopWith(
	ctx context.Context,
	tkPath string,
	sessionID int,
	run cmdRunner,
	isRunning func() bool,
	graceTimeout time.Duration,
	pollInterval time.Duration,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = run(ctx, tkPath, taskkillArgs(false, sessionID)...)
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
	if err := run(ctx, tkPath, taskkillArgs(true, sessionID)...); err != nil && isRunning() {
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
		return errors.New(i18n.T("spotify.err.not_found"))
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
