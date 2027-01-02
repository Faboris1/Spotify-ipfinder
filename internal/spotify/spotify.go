package spotify

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	spotifyExeName          = "Spotify.exe"
	defaultGraceTimeout     = 1500 * time.Millisecond
	defaultForceExitTimeout = 500 * time.Millisecond
	defaultPollInterval     = 100 * time.Millisecond
	maxRegStringBytes       = 32768
	maxExpandedPathBytes    = 4096
	ioReparseTagAppExecLink = 0x8000001B
)

type statFunc func(string) (os.FileInfo, error)

type cmdRunner func(ctx context.Context, name string, args ...string) error

func taskkillPathFromDir(sysDir string) string {
	return winutil.JoinWindowsPath(sysDir, "taskkill.exe")
}

// validateSpotifyExePath verifies that raw points to an absolute, non-UNC,
// regular non-symlink/non-reparse Spotify.exe file (or an MSIX App Execution
// Alias under %LOCALAPPDATA%\Microsoft\WindowsApps\) with clean ancestors.
func validateSpotifyExePath(raw string, lstat statFunc) (string, bool) {
	return validateSpotifyExePathIn(raw, os.Getenv("LOCALAPPDATA"), lstat, isAppExecLink)
}

func validateSpotifyExePathIn(
	raw string,
	localAppData string,
	lstat statFunc,
	checkAlias func(string) bool,
) (string, bool) {
	path := cleanExecutablePath(raw)
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return "", false
	}
	if winutil.IsUNCPath(path) || !filepath.IsAbs(path) {
		return "", false
	}
	if !strings.EqualFold(filepath.Base(path), spotifyExeName) {
		return "", false
	}
	if err := winutil.CheckNoSymlinkAncestors(filepath.Dir(path)); err != nil {
		return "", false
	}
	rp, err := winutil.IsReparsePoint(path)
	if err != nil {
		return "", false
	}
	if rp {
		if isAllowedStoreAlias(path, localAppData, checkAlias) {
			return path, true
		}
		return "", false
	}
	info, err := lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", false
	}
	return path, true
}

func isAllowedStoreAlias(path, localAppData string, checkAlias func(string) bool) bool {
	if strings.TrimSpace(localAppData) == "" || checkAlias == nil {
		return false
	}
	wantDir := filepath.Join(localAppData, "Microsoft", "WindowsApps")
	if !winutil.PathsEqual(filepath.Dir(path), wantDir) {
		return false
	}
	return checkAlias(path)
}

// parseAppExecLinkBuffer decodes a Windows IO_REPARSE_TAG_APPEXECLINK (v3)
// REPARSE_DATA_BUFFER into package family name, AppUserModelID, and target path.
func parseAppExecLinkBuffer(buf []byte) (pkgFamily, aumid, targetExe string, ok bool) {
	if len(buf) < 12 {
		return "", "", "", false
	}
	if binary.LittleEndian.Uint32(buf[0:4]) != ioReparseTagAppExecLink {
		return "", "", "", false
	}
	dataLen := int(binary.LittleEndian.Uint16(buf[4:6]))
	if dataLen < 4 || 8+dataLen > len(buf) {
		return "", "", "", false
	}
	if binary.LittleEndian.Uint32(buf[8:12]) != 3 {
		return "", "", "", false
	}
	fields := splitUTF16ZStrings(buf[12:8+dataLen], 3)
	if len(fields) < 3 || fields[0] == "" || fields[1] == "" {
		return "", "", "", false
	}
	return fields[0], fields[1], fields[2], true
}

func splitUTF16ZStrings(raw []byte, limit int) []string {
	out := make([]string, 0, limit)
	var cur []uint16
	for i := 0; i+1 < len(raw) && len(out) < limit; i += 2 {
		u := binary.LittleEndian.Uint16(raw[i : i+2])
		if u == 0 {
			out = append(out, string(utf16.Decode(cur)))
			cur = cur[:0]
			continue
		}
		cur = append(cur, u)
	}
	return out
}

func isSafeAUMID(aumid string) bool {
	if len(aumid) == 0 || len(aumid) > 256 || strings.Contains(aumid, "..") {
		return false
	}
	if strings.Count(aumid, "!") != 1 || aumid[0] == '!' || aumid[len(aumid)-1] == '!' {
		return false
	}
	for i := 0; i < len(aumid); i++ {
		c := aumid[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '!' || c == '+' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func findExecutableIn(appData, localAppData string, lstat statFunc) (string, bool) {
	return findExecutableInWith(appData, localAppData, lstat, isAppExecLink)
}

func findExecutableInWith(appData, localAppData string, lstat statFunc, checkAlias func(string) bool) (string, bool) {
	candidates := make([]string, 0, 2)
	if appData != "" {
		candidates = append(candidates, filepath.Join(appData, "Spotify", spotifyExeName))
	}
	if localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Microsoft", "WindowsApps", spotifyExeName))
	}
	for _, path := range candidates {
		if valid, ok := validateSpotifyExePathIn(path, localAppData, lstat, checkAlias); ok {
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
	if !isRunning() {
		return nil
	}
	_ = run(ctx, tkPath, taskkillArgs(false, sessionID)...)
	if err := ctx.Err(); err != nil {
		return err
	}
	exited, err := waitForExit(ctx, isRunning, graceTimeout, pollInterval)
	if err != nil || exited {
		return err
	}
	return forceStopAndWait(ctx, tkPath, sessionID, run, isRunning, graceTimeout, pollInterval)
}

func forceStopAndWait(
	ctx context.Context,
	tkPath string,
	sessionID int,
	run cmdRunner,
	isRunning func() bool,
	graceTimeout time.Duration,
	pollInterval time.Duration,
) error {
	if err := run(ctx, tkPath, taskkillArgs(true, sessionID)...); err != nil && isRunning() {
		return fmt.Errorf("force stop Spotify: %w", err)
	}
	forceWait := min(defaultForceExitTimeout, graceTimeout)
	if forceWait <= 0 {
		forceWait = defaultForceExitTimeout
	}
	exited, err := waitForExit(ctx, isRunning, forceWait, pollInterval)
	if err != nil {
		return err
	}
	if !exited {
		return errors.New("Spotify is still running after force stop")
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
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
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
