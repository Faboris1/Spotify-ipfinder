//go:build windows

package tray

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const (
	allowedReleasesPath = "/Faboris1/Spotify-ipfinder/releases"
	swShowNormal        = 1
)

// OpenTarget opens an allowlisted GitHub release URL, a local directory, or a
// local regular .log/.txt file using the default Windows handler. When running
// elevated, it launches via Explorer's verified medium-integrity token so
// browsers, editors, and Explorer never run at High Integrity.
func OpenTarget(target string) error {
	return openTargetWith(target, isProcessElevated(), openTargetShellExecute, openTargetDeElevated)
}

func openTargetWith(target string, elevated bool, shellFn, deElevFn func(string) error) error {
	safeTarget, err := validateOpenTarget(target)
	if err != nil {
		return err
	}
	if elevated {
		return deElevFn(safeTarget)
	}
	return shellFn(safeTarget)
}

func isProcessElevated() bool {
	return winutil.IsElevated()
}

var (
	shellExecuteFn = func(verb, target *uint16) (uintptr, error) {
		ret, _, callErr := procShellExecuteW.Call(
			0,
			uintptr(unsafe.Pointer(verb)),
			uintptr(unsafe.Pointer(target)),
			0,
			0,
			swShowNormal,
		)
		runtime.KeepAlive(verb)
		runtime.KeepAlive(target)
		return ret, callErr
	}
	windowsDirFn       = windows.GetWindowsDirectory
	launchDeElevatedFn = winutil.LaunchDeElevated
)

func openTargetShellExecute(safeTarget string) error {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	tPtr, err := syscall.UTF16PtrFromString(safeTarget)
	if err != nil {
		return err
	}
	ret, callErr := shellExecuteFn(verb, tPtr)
	if ret <= 32 {
		var errno syscall.Errno
		if callErr != nil && (!errors.As(callErr, &errno) || errno != 0) {
			return fmt.Errorf("tray: ShellExecuteW failed (code %d): %w", ret, callErr)
		}
		return fmt.Errorf("tray: ShellExecuteW failed (code %d)", ret)
	}
	return nil
}

func openTargetDeElevated(target string) error {
	if strings.ContainsRune(target, '"') {
		return errors.New("tray: target must not contain quotes")
	}
	winDir, err := windowsDirFn()
	if err != nil || strings.TrimSpace(winDir) == "" {
		return fmt.Errorf("tray: de-elevate open: windows dir: %w", err)
	}
	winDir = strings.TrimSpace(winDir)
	explorerExe := filepath.Join(winDir, "explorer.exe")
	if err := launchDeElevatedFn(explorerExe, []string{target}, winDir); err != nil {
		return fmt.Errorf("tray: de-elevate open: %w", err)
	}
	return nil
}

func validateOpenTarget(target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("tray: empty target")
	}
	if winutil.HasControlChars(target) {
		return "", fmt.Errorf("tray: target contains control characters")
	}
	trimmed := strings.TrimSpace(target)
	if u, err := url.Parse(trimmed); err == nil && len(u.Scheme) > 1 {
		return validateAllowedURL(u, trimmed)
	}
	return validateLocalTarget(target)
}

func isSafeRepoPath(p string) bool {
	if strings.Contains(p, `\`) || slices.Contains(strings.Split(p, "/"), "..") {
		return false
	}
	cleaned := path.Clean(p)
	return cleaned == allowedReleasesPath || strings.HasPrefix(cleaned, allowedReleasesPath+"/")
}

func validateAllowedURL(u *url.URL, trimmed string) (string, error) {
	if strings.ContainsRune(trimmed, '"') {
		return "", fmt.Errorf("tray: disallowed quote in URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("tray: disallowed URL scheme %q", u.Scheme)
	}
	if !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.Opaque != "" {
		return "", fmt.Errorf("tray: disallowed URL host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("tray: disallowed URL query or fragment")
	}
	if !isSafeRepoPath(u.Path) {
		return "", fmt.Errorf("tray: disallowed URL path")
	}
	return trimmed, nil
}

func hasNTFSADS(p string) bool {
	if idx := strings.IndexByte(p, ':'); idx >= 0 {
		if idx != 1 || strings.IndexByte(p[2:], ':') >= 0 {
			return true
		}
	}
	return false
}

func validateLocalTarget(target string) (string, error) {
	if winutil.IsUNCPath(target) {
		return "", fmt.Errorf("tray: UNC paths are not allowed")
	}
	if hasNTFSADS(target) {
		return "", fmt.Errorf("tray: NTFS alternate data streams are not allowed")
	}
	clean := filepath.Clean(target)
	if winutil.IsUNCPath(clean) || !filepath.IsAbs(clean) {
		return "", fmt.Errorf("tray: target must be a local absolute path")
	}
	if hasNTFSADS(clean) {
		return "", fmt.Errorf("tray: NTFS alternate data streams are not allowed")
	}
	// CheckNoSymlinkAncestors inspects clean itself on iteration 0 and all ancestors.
	if err := winutil.CheckNoSymlinkAncestors(clean); err != nil {
		return "", fmt.Errorf("tray: unsafe target ancestor: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("tray: resolve target: %w", err)
	}
	if winutil.IsUNCPath(resolved) || !filepath.IsAbs(resolved) || hasNTFSADS(resolved) {
		return "", fmt.Errorf("tray: resolved path must be local and absolute")
	}
	return checkResolvedTarget(resolved)
}

func checkResolvedTarget(resolved string) (string, error) {
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", fmt.Errorf("tray: stat resolved target: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("tray: resolved target is a symlink")
	}
	if rp, err := winutil.IsReparsePoint(resolved); err != nil {
		return "", fmt.Errorf("tray: check resolved target reparse point: %w", err)
	} else if rp {
		return "", fmt.Errorf("tray: resolved target is a reparse point")
	}
	if info.IsDir() {
		return resolved, nil
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("tray: target is not a regular file or directory")
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext != ".log" && ext != ".txt" {
		return "", fmt.Errorf("tray: disallowed file extension %q", ext)
	}
	return resolved, nil
}
