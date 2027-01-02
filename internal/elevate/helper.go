package elevate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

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
	defer func() { cleanupHelperJob(jobDir, reqPath, resPath, runErr) }()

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

func cleanupHelperJob(jobDir, reqPath, resPath string, runErr error) {
	if errors.Is(runErr, ErrWaitTimeout) ||
		errors.Is(runErr, context.DeadlineExceeded) ||
		errors.Is(runErr, context.Canceled) {
		return
	}
	_ = os.Remove(reqPath)
	_ = os.Remove(resPath)
	_ = os.RemoveAll(jobDir)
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

func tryCreateRestrictedDir(base, prefix string, mkdir bool) (string, error) {
	if err := winutil.CheckNoSymlinkAncestors(base); err != nil {
		return "", err
	}
	if mkdir {
		if err := os.MkdirAll(base, 0o700); err != nil {
			return "", err
		}
	}
	dir, err := os.MkdirTemp(base, prefix+"-*")
	if err != nil {
		return "", err
	}
	if err := restrictHelperDir(dir); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func createHelperTempDir(runtimeDir, prefix string) (string, error) {
	if runtimeDir != "" {
		if dir, err := tryCreateRestrictedDir(runtimeDir, prefix, true); err == nil {
			return dir, nil
		}
	}
	dir, err := tryCreateRestrictedDir(os.TempDir(), prefix, false)
	if err != nil {
		return "", fmt.Errorf("create helper temp dir: %w", err)
	}
	return dir, nil
}

func emptyResultMap(resPath, ipcName string) map[string]any {
	return map[string]any{"result_path": resPath, "ipc_result_name": ipcName}
}

func injectResultFields(req any, resPath, ipcName string) (any, error) {
	if req == nil {
		return emptyResultMap(resPath, ipcName), nil
	}
	if out, ok := injectKnownRequest(req, resPath, ipcName); ok {
		return out, nil
	}
	if m, ok := req.(map[string]any); ok {
		cp := maps.Clone(m)
		if cp == nil {
			return emptyResultMap(resPath, ipcName), nil
		}
		cp["result_path"], cp["ipc_result_name"] = resPath, ipcName
		return cp, nil
	}
	return injectResultFieldsJSON(req, resPath, ipcName)
}

func injectKnownRequest(req any, resPath, ipcName string) (any, bool) {
	switch r := req.(type) {
	case ElevatedApplyRequest:
		r.ResultPath, r.IPCResultName = resPath, ipcName
		return r, true
	case *ElevatedApplyRequest:
		return injectApplyPtr(r, resPath, ipcName), true
	case ElevatedUpdateRequest:
		r.ResultPath, r.IPCResultName = resPath, ipcName
		return r, true
	case *ElevatedUpdateRequest:
		return injectUpdatePtr(r, resPath, ipcName), true
	case ElevatedActionRequest:
		r.ResultPath, r.IPCResultName = resPath, ipcName
		return r, true
	case *ElevatedActionRequest:
		return injectActionPtr(r, resPath, ipcName), true
	case ElevatedAutostartRequest:
		r.ResultPath, r.IPCResultName = resPath, ipcName
		return r, true
	case *ElevatedAutostartRequest:
		return injectAutostartPtr(r, resPath, ipcName), true
	default:
		return nil, false
	}
}

func injectApplyPtr(r *ElevatedApplyRequest, resPath, ipcName string) any {
	if r == nil {
		return emptyResultMap(resPath, ipcName)
	}
	cp := *r
	cp.ResultPath, cp.IPCResultName = resPath, ipcName
	return cp
}

func injectUpdatePtr(r *ElevatedUpdateRequest, resPath, ipcName string) any {
	if r == nil {
		return emptyResultMap(resPath, ipcName)
	}
	cp := *r
	cp.ResultPath, cp.IPCResultName = resPath, ipcName
	return cp
}

func injectActionPtr(r *ElevatedActionRequest, resPath, ipcName string) any {
	if r == nil {
		return emptyResultMap(resPath, ipcName)
	}
	cp := *r
	cp.ResultPath, cp.IPCResultName = resPath, ipcName
	return cp
}

func injectAutostartPtr(r *ElevatedAutostartRequest, resPath, ipcName string) any {
	if r == nil {
		return emptyResultMap(resPath, ipcName)
	}
	cp := *r
	cp.ResultPath, cp.IPCResultName = resPath, ipcName
	return cp
}

func injectResultFieldsJSON(req any, resPath, ipcName string) (any, error) {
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
		obj = make(map[string]any, 2)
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
