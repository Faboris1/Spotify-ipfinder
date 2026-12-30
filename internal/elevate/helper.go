package elevate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	// DefaultMaxJSONBytes is the default size limit used when ReadJSONBounded
	// receives a non-positive maxBytes value.
	DefaultMaxJSONBytes int64 = 1 << 20
)

// ElevatedApplyRequest describes a hosts update performed by an elevated helper.
type ElevatedApplyRequest struct {
	HostsPath    string   `json:"hosts_path"`
	BackupDir    string   `json:"backup_dir"`
	IP           string   `json:"ip"`
	Domains      []string `json:"domains"`
	ManagedHosts []string `json:"managed_hosts"`
	KeepBackups  int      `json:"keep_backups"`
	FlushDNS     bool     `json:"flush_dns"`
	ResultPath   string   `json:"result_path"`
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
// ElevatedResult from resPath if present, and removes both temp files on return.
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
	defer func() {
		_ = os.Remove(reqPath)
		_ = os.Remove(resPath)
		_ = os.RemoveAll(jobDir)
	}()

	exitCode, runErr := runner(argsFn(reqPath, resPath), timeout)
	if errors.Is(runErr, ErrUACCancelled) {
		return ElevatedResult{}, runErr
	}
	res, hasResult, readErr := readOptionalResult(resPath)
	if readErr != nil {
		if runErr != nil {
			return ElevatedResult{}, runErr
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
				return dir, nil
			}
		}
	}
	dir, err := os.MkdirTemp(os.TempDir(), prefix+"-*")
	if err != nil {
		return "", fmt.Errorf("create helper temp dir: %w", err)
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
		return req, nil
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
	return res, nil
}
