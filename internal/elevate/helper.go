package elevate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	// DefaultMaxJSONBytes is the default size limit used when ReadJSONBounded
	// receives a non-positive maxBytes value.
	DefaultMaxJSONBytes int64 = 1 << 20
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
	ResultPath      string            `json:"result_path"`
}

// ElevatedUpdateRequest describes a self-update replacement performed by an
// elevated helper.
type ElevatedUpdateRequest struct {
	TargetExe          string `json:"target_exe"`
	SecondaryTargetExe string `json:"secondary_target_exe,omitempty"`
	StagedExe          string `json:"staged_exe"`
	ExpectedSHA256     string `json:"expected_sha256"`
	ResultPath         string `json:"result_path"`
}

// ElevatedActionRequest describes a hosts cleanup/restore/autostart action
// performed by an elevated helper.
type ElevatedActionRequest struct {
	HostsPath    string   `json:"hosts_path"`
	BackupDir    string   `json:"backup_dir"`
	ManagedHosts []string `json:"managed_hosts"`
	FlushDNS     bool     `json:"flush_dns"`
	ResultPath   string   `json:"result_path"`
}

// ElevatedResult is the JSON response written by an elevated helper.
type ElevatedResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Changed bool   `json:"changed,omitempty"`
}

// ValidateHelperResultPath verifies that resPath is a safe helper result file
// path inside the exact same directory as reqPath.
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
	if err := checkNotSymlinkOrReparse(resDir, true); err != nil {
		return err
	}
	if err := checkNotSymlinkOrReparse(resPath, false); err != nil {
		return err
	}
	return nil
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
	info, err := os.Lstat(path)
	if err != nil {
		if !mustExistDir && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("lstat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || isReparsePoint(info) {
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
// and rename, refusing to replace symlinks or non-regular files.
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
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("lstat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular or symlink file %s", path)
	}
	return nil
}

// ReadJSONBounded reads a regular non-symlink file capped at maxBytes and
// decodes its JSON payload into dst.
func ReadJSONBounded(path string, maxBytes int64, dst any) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxJSONBytes
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular or symlink file %s", path)
	}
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

// RunHelperWithResult creates a private temp directory (under runtimeDir, with
// fallback to os.TempDir()), writes req as JSON with result_path set to the
// result file path, invokes runner(argsFn(reqPath, resPath), timeout), reads
// ElevatedResult from resPath if present, and removes temp files on return
// (except when waiting times out, to avoid racing a late-approved helper).
func RunHelperWithResult(
	runtimeDir string,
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
	jobDir, reqPath, resPath, err := prepareHelperJob(runtimeDir, prefix, req)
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
	res, hasResult, readErr := readOptionalResult(resPath)
	if readErr != nil {
		if runErr != nil {
			return ElevatedResult{}, errors.Join(runErr, readErr)
		}
		return ElevatedResult{}, readErr
	}
	return finalizeHelperOutcome(res, hasResult, exitCode, runErr)
}

func prepareHelperJob(runtimeDir, prefix string, req any) (jobDir, reqPath, resPath string, err error) {
	if prefix == "" {
		prefix = "helper"
	}
	jobDir, err = createHelperTempDir(runtimeDir, prefix)
	if err != nil {
		return "", "", "", err
	}
	reqPath = filepath.Join(jobDir, prefix+"-request.json")
	resPath = filepath.Join(jobDir, prefix+"-result.json")
	payload, err := injectResultPath(req, resPath)
	if err != nil {
		_ = os.RemoveAll(jobDir)
		return "", "", "", err
	}
	if err := WriteJSONAtomic(reqPath, payload); err != nil {
		_ = os.RemoveAll(jobDir)
		return "", "", "", err
	}
	return jobDir, reqPath, resPath, nil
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

func injectResultPath(req any, resPath string) (any, error) {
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
	return obj, nil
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
