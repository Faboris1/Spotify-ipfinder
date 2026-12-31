package elevate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	// DefaultMaxJSONBytes is the default size limit used when ReadJSONBounded
	// receives a non-positive maxBytes value.
	DefaultMaxJSONBytes int64 = 1 << 20

	ipcTokenBytes = 16
	ipcTokenHex   = ipcTokenBytes * 2
)

// ElevatedApplyRequest describes a hosts update performed by an elevated helper.
type ElevatedApplyRequest struct {
	HostsPath       string            `json:"hosts_path"`
	BackupDir       string            `json:"backup_dir"`
	IP              string            `json:"ip"`
	Domains         []string          `json:"domains"`
	DomainOverrides map[string]string `json:"domain_overrides,omitempty"`
	ManagedHosts    []string          `json:"managed_hosts"`
	KeepBackups     int               `json:"keep_backups"`
	FlushDNS        bool              `json:"flush_dns"`
	Lang            string            `json:"lang,omitempty"`
	ResultPath      string            `json:"result_path"`
	IPCResultName   string            `json:"ipc_result_name,omitempty"`
}

// ElevatedUpdateRequest describes a self-update performed by an elevated helper.
// The helper fetches, downloads, and SHA-256 verifies the release itself into
// an Admin-owned staging directory and never trusts user-supplied binaries.
type ElevatedUpdateRequest struct {
	TargetExe     string `json:"target_exe"`
	SecondaryExe  string `json:"secondary_exe,omitempty"`
	ExpectedTag   string `json:"expected_tag,omitempty"`
	CurrentVer    string `json:"current_ver,omitempty"`
	Lang          string `json:"lang,omitempty"`
	ResultPath    string `json:"result_path,omitempty"`
	IPCResultName string `json:"ipc_result_name,omitempty"`
}

// ElevatedActionRequest describes a hosts cleanup/restore action performed by
// an elevated helper.
type ElevatedActionRequest struct {
	HostsPath     string   `json:"hosts_path"`
	BackupDir     string   `json:"backup_dir"`
	ManagedHosts  []string `json:"managed_hosts"`
	FlushDNS      bool     `json:"flush_dns"`
	Lang          string   `json:"lang,omitempty"`
	ResultPath    string   `json:"result_path"`
	IPCResultName string   `json:"ipc_result_name,omitempty"`
}

// ElevatedAutostartRequest carries optional localization and IPC metadata for
// an elevated autostart helper invocation.
type ElevatedAutostartRequest struct {
	Lang          string `json:"lang,omitempty"`
	ResultPath    string `json:"result_path,omitempty"`
	IPCResultName string `json:"ipc_result_name,omitempty"`
}

// ElevatedResult is the JSON response written by an elevated helper.
type ElevatedResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Changed bool   `json:"changed,omitempty"`
}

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
		if !strings.HasPrefix(name, "res-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		full := filepath.Join(ipcDir, name)
		if rp, err := winutil.IsReparsePoint(full); err != nil || rp {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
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
	if isUNCPath(resPath) || !filepath.IsAbs(resPath) {
		return fmt.Errorf("invalid helper result path %q", resPath)
	}
	if isUNCPath(reqPath) || !filepath.IsAbs(reqPath) {
		return fmt.Errorf("invalid helper request path %q", reqPath)
	}
	reqDir := filepath.Clean(filepath.Dir(reqPath))
	resDir := filepath.Clean(filepath.Dir(resPath))
	if !dirsEqual(reqDir, resDir) {
		return fmt.Errorf("helper result path %q must be in request directory %q", resPath, reqDir)
	}
	wantBase := prefix + "-result.json"
	if filepath.Base(resPath) != wantBase {
		return fmt.Errorf("helper result filename %q must be %q", filepath.Base(resPath), wantBase)
	}
	if err := winutil.CheckNoSymlinkAncestors(reqPath); err != nil {
		return fmt.Errorf("validate helper request path: %w", err)
	}
	if err := winutil.CheckNoSymlinkAncestors(resPath); err != nil {
		return fmt.Errorf("validate helper result path: %w", err)
	}
	if err := checkNotSymlinkOrReparse(resDir, true); err != nil {
		return err
	}
	return checkNotSymlinkOrReparse(resPath, false)
}

func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

func dirsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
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

// WriteJSONAtomic marshals v as JSON and writes it to path using a temp file
// and rename, refusing symlinks, reparse points, and non-regular files.
func WriteJSONAtomic(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	if err := checkJSONTarget(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".elevate-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	if err := writeJSONTemp(tmp, data); err != nil {
		cleanup()
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0600); err != nil {
			cleanup()
			return fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
		}
	}
	if err := checkJSONTarget(path); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

func writeJSONTemp(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	return nil
}

func checkJSONTarget(path string) error {
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return fmt.Errorf("validate target %s: %w", path, err)
	}
	return checkNotSymlinkOrReparse(path, false)
}

// ReadJSONBounded reads a regular non-symlink, non-reparse file capped at
// maxBytes and decodes its JSON payload into dst.
func ReadJSONBounded(path string, maxBytes int64, dst any) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxJSONBytes
	}
	if err := winutil.CheckNoSymlinkAncestors(path); err != nil {
		return err
	}
	if rp, err := winutil.IsReparsePoint(path); err != nil {
		return err
	} else if rp {
		return fmt.Errorf("refusing symlink or reparse point %s", path)
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular or symlink file %s", path)
	}
	return readOpenedJSON(path, linfo, maxBytes, dst)
}

func readOpenedJSON(path string, linfo os.FileInfo, maxBytes int64, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	finfo, err := f.Stat()
	if err != nil {
		return err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return fmt.Errorf("file %s changed or is not regular during open", path)
	}
	if finfo.Size() > maxBytes {
		return fmt.Errorf("file %s exceeds maximum size (%d bytes)", path, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > maxBytes {
		return fmt.Errorf("file %s exceeds maximum size (%d bytes)", path, maxBytes)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("decode json %s: %w", path, err)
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
	return filepath.Join(pd, "Spotify-ipfinder", "ipc")
}

// RunHelperWithResult creates a private temp directory (under runtimeDir, with
// fallback to os.TempDir()), writes req as JSON with result_path and
// ipc_result_name set, invokes runner(argsFn(reqPath, resPath), timeout),
// reads ElevatedResult from the Admin-owned IPC dir first (falling back to
// resPath for non-elevated/test runners), and removes temp files on return.
func RunHelperWithResult(
	runtimeDir string,
	prefix string,
	runner func(args []string, timeout time.Duration) (int, error),
	argsFn func(reqPath, resPath string) []string,
	req any,
	timeout time.Duration,
) (ElevatedResult, error) {
	return runHelperWithResultIn(runtimeDir, defaultProtectedIPCDir(), prefix, runner, argsFn, req, timeout)
}

func runHelperWithResultIn(
	runtimeDir string,
	ipcDir string,
	prefix string,
	runner func(args []string, timeout time.Duration) (int, error),
	argsFn func(reqPath, resPath string) []string,
	req any,
	timeout time.Duration,
) (ElevatedResult, error) {
	if runner == nil {
		return ElevatedResult{}, errors.New("runner must not be nil")
	}
	if argsFn == nil {
		return ElevatedResult{}, errors.New("argsFn must not be nil")
	}
	jobDir, reqPath, resPath, ipcName, err := prepareHelperJob(runtimeDir, prefix, req)
	if err != nil {
		return ElevatedResult{}, err
	}
	var runErr error
	defer func() {
		if errors.Is(runErr, ErrWaitTimeout) || errors.Is(runErr, context.DeadlineExceeded) {
			return
		}
		_ = os.Remove(reqPath)
		_ = os.Remove(resPath)
		_ = os.RemoveAll(jobDir)
	}()

	exitCode, err := runner(argsFn(reqPath, resPath), timeout)
	runErr = err
	if errors.Is(runErr, ErrUACCancelled) {
		return ElevatedResult{}, runErr
	}
	res, hasResult, readErr := readHelperResult(ipcDir, ipcName, resPath)
	if readErr != nil {
		if runErr != nil {
			return ElevatedResult{}, errors.Join(runErr, readErr)
		}
		return ElevatedResult{}, readErr
	}
	return finalizeHelperOutcome(res, hasResult, exitCode, runErr)
}

func prepareHelperJob(runtimeDir, prefix string, req any) (jobDir, reqPath, resPath, ipcName string, err error) {
	if prefix == "" {
		prefix = "helper"
	}
	ipcName, err = GenerateIPCResultName(prefix)
	if err != nil {
		return "", "", "", "", err
	}
	jobDir, err = createHelperTempDir(runtimeDir, prefix)
	if err != nil {
		return "", "", "", "", err
	}
	reqPath = filepath.Join(jobDir, prefix+"-request.json")
	resPath = filepath.Join(jobDir, prefix+"-result.json")
	payload, err := injectResultFields(req, resPath, ipcName)
	if err != nil {
		_ = os.RemoveAll(jobDir)
		return "", "", "", "", err
	}
	if err := WriteJSONAtomic(reqPath, payload); err != nil {
		_ = os.RemoveAll(jobDir)
		return "", "", "", "", err
	}
	return jobDir, reqPath, resPath, ipcName, nil
}

func createHelperTempDir(runtimeDir, prefix string) (string, error) {
	if runtimeDir != "" {
		if err := os.MkdirAll(runtimeDir, 0700); err == nil {
			if dir, err := os.MkdirTemp(runtimeDir, prefix+"-*"); err == nil {
				if err := restrictHelperDir(dir); err != nil {
					_ = os.RemoveAll(dir)
					return "", err
				}
				return dir, nil
			}
		}
	}
	dir, err := os.MkdirTemp(os.TempDir(), prefix+"-*")
	if err != nil {
		return "", fmt.Errorf("create helper temp dir: %w", err)
	}
	if err := restrictHelperDir(dir); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func injectResultFields(req any, resPath, ipcName string) (any, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal helper request: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("helper request must be a JSON object: %w", err)
	}
	if obj == nil {
		obj = make(map[string]any)
	}
	obj["result_path"] = resPath
	obj["ipc_result_name"] = ipcName
	return obj, nil
}

func readHelperResult(ipcDir, ipcName, fallbackPath string) (ElevatedResult, bool, error) {
	if ipcDir != "" && ipcName != "" {
		ipcPath := filepath.Join(ipcDir, ipcName)
		res, ok, err := readOptionalResult(ipcPath)
		if err != nil || ok {
			return res, ok, err
		}
	}
	return readOptionalResult(fallbackPath)
}

func readOptionalResult(resPath string) (ElevatedResult, bool, error) {
	var res ElevatedResult
	err := ReadJSONBounded(resPath, DefaultMaxJSONBytes, &res)
	if err == nil {
		return res, true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return ElevatedResult{}, false, nil
	}
	return ElevatedResult{}, false, err
}

func finalizeHelperOutcome(res ElevatedResult, hasResult bool, exitCode int, runErr error) (ElevatedResult, error) {
	if runErr != nil {
		if hasResult && res.Message != "" {
			return res, fmt.Errorf("%s: %w", res.Message, runErr)
		}
		return res, runErr
	}
	if exitCode != 0 {
		if hasResult && res.Message != "" {
			return res, fmt.Errorf("%s (exit code %d)", res.Message, exitCode)
		}
		return res, fmt.Errorf("elevated helper exited with code %d", exitCode)
	}
	if !hasResult {
		return res, errors.New("elevated helper returned no result")
	}
	if !res.OK {
		if res.Message != "" {
			return res, errors.New(res.Message)
		}
		return res, errors.New("elevated helper reported failure")
	}
	return res, nil
}
