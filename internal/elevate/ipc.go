package elevate

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	ipcTokenBytes = 16
	ipcTokenHex   = ipcTokenBytes * 2
)

// GenerateIPCResultName creates a random result filename of the form
// res-<prefix>-<32-hex>.json for Admin-owned IPC result exchange.
func GenerateIPCResultName(prefix string) (string, error) {
	p := normalizeIPCPrefix(prefix)
	var raw [ipcTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate IPC token: %w", err)
	}
	return "res-" + p + "-" + hex.EncodeToString(raw[:]) + ".json", nil
}

// ValidateIPCResultName verifies that name matches res-<prefix>-<32-hex>.json
// with no path separators or traversal components.
func ValidateIPCResultName(name, prefix string) error {
	p := normalizeIPCPrefix(prefix)
	wantPrefix := "res-" + p + "-"
	const wantSuffix = ".json"
	if filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("invalid IPC result filename %q", name)
	}
	if !strings.HasPrefix(name, wantPrefix) || !strings.HasSuffix(name, wantSuffix) {
		return fmt.Errorf("IPC result filename %q does not match %s<hex>%s", name, wantPrefix, wantSuffix)
	}
	tok := name[len(wantPrefix) : len(name)-len(wantSuffix)]
	if len(tok) != ipcTokenHex {
		return fmt.Errorf("invalid IPC result token length in %q", name)
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fmt.Errorf("invalid IPC result token character in %q", name)
		}
	}
	return nil
}

func normalizeIPCPrefix(prefix string) string {
	p := strings.ToLower(strings.TrimSpace(prefix))
	if p == "" {
		return "helper"
	}
	return p
}

// CleanupStaleIPCResults best-effort removes regular res-*.json files older
// than maxAge inside ipcDir without following symlinks or reparse points.
func CleanupStaleIPCResults(ipcDir string, maxAge time.Duration) {
	if strings.TrimSpace(ipcDir) == "" || maxAge <= 0 {
		return
	}
	if err := winutil.CheckNoSymlinkAncestors(ipcDir); err != nil {
		return
	}
	entries, err := os.ReadDir(ipcDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "res-") || !strings.HasSuffix(name, ".json") || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		full := filepath.Join(ipcDir, name)
		if rp, err := winutil.IsReparsePoint(full); err != nil || rp {
			continue
		}
		_ = os.Remove(full)
	}
}

// ValidateHelperResultPath verifies that resPath is a safe helper result file
// path inside the exact same directory as reqPath, with no symlink or reparse
// point anywhere along either path's ancestor chain.
func ValidateHelperResultPath(reqPath, resPath, prefix string) error {
	if strings.TrimSpace(reqPath) == "" || strings.TrimSpace(resPath) == "" {
		return errors.New("helper request and result paths must not be empty")
	}
	if prefix == "" {
		prefix = "helper"
	}
	if winutil.IsUNCPath(resPath) || !filepath.IsAbs(resPath) {
		return fmt.Errorf("invalid helper result path %q", resPath)
	}
	if winutil.IsUNCPath(reqPath) || !filepath.IsAbs(reqPath) {
		return fmt.Errorf("invalid helper request path %q", reqPath)
	}
	reqDir := filepath.Clean(filepath.Dir(reqPath))
	resDir := filepath.Clean(filepath.Dir(resPath))
	if !winutil.PathsEqual(reqDir, resDir) {
		return fmt.Errorf("helper result path %q must be in request directory %q", resPath, reqDir)
	}
	wantBase := prefix + "-result.json"
	if filepath.Base(resPath) != wantBase {
		return fmt.Errorf("helper result filename %q must be %q", filepath.Base(resPath), wantBase)
	}
	if err := winutil.CheckNoSymlinkAncestors(resDir); err != nil {
		return fmt.Errorf("validate helper directory: %w", err)
	}
	if err := checkDirExists(resDir); err != nil {
		return err
	}
	if err := checkNotSymlinkOrReparse(reqPath, false); err != nil {
		return fmt.Errorf("validate helper request path: %w", err)
	}
	return checkNotSymlinkOrReparse(resPath, false)
}

func checkDirExists(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("lstat %s: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink or reparse point %s", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected directory %s", dir)
	}
	return nil
}

func checkNotSymlinkOrReparse(path string, mustExistDir bool) error {
	if rp, err := winutil.IsReparsePoint(path); err != nil {
		if !mustExistDir && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect %s: %w", path, err)
	} else if rp {
		return fmt.Errorf("refusing symlink or reparse point %s", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		if !mustExistDir && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("lstat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink or reparse point %s", path)
	}
	if mustExistDir && !info.IsDir() {
		return fmt.Errorf("expected directory %s", path)
	}
	if !mustExistDir && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular file %s", path)
	}
	return nil
}

func defaultProtectedIPCDir() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	pd, err := winutil.KnownFolderProgramData()
	if err != nil || strings.TrimSpace(pd) == "" {
		return ""
	}
	return filepath.Join(pd, winutil.AppDirName, "ipc")
}
