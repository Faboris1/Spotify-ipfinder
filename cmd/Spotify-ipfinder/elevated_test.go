package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
	"github.com/Faboris1/Spotify-ipfinder/internal/updater"
)

func TestElevatedApplyValidationAndSuccess(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangRU)

	dir := t.TempDir()
	backupDir := filepath.Join(dir, "protected-backup")
	hostsFile := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseReq := func(resPath string) elevate.ElevatedApplyRequest {
		return elevate.ElevatedApplyRequest{
			HostsPath:    hostsFile,
			BackupDir:    filepath.Join(dir, "user-writable-ignored"),
			IP:           "1.1.1.1",
			Domains:      []string{"open.spotify.com"},
			ManagedHosts: []string{"open.spotify.com"},
			KeepBackups:  5,
			FlushDNS:     true,
			Lang:         "ru",
			ResultPath:   resPath,
		}
	}

	cases := []struct {
		name   string
		mutate func(*elevate.ElevatedApplyRequest)
		wantOK bool
		substr string
	}{
		{"valid apply RU", func(*elevate.ElevatedApplyRequest) {}, true, "обновлён"},
		{"valid apply EN", func(r *elevate.ElevatedApplyRequest) { r.Lang = "en" }, true, "hosts updated"},
		{"private IP rejected", func(r *elevate.ElevatedApplyRequest) { r.IP = "127.0.0.1" }, false, "публичный IPv4"},
		{"RFC1918 IP rejected", func(r *elevate.ElevatedApplyRequest) { r.IP = "192.168.1.5" }, false, "публичный IPv4"},
		{"non-spotify domain rejected", func(r *elevate.ElevatedApplyRequest) { r.Domains = []string{"evil.com"} }, false, "evil.com"},
		{"non-spotify managed host rejected", func(r *elevate.ElevatedApplyRequest) { r.ManagedHosts = []string{"evil.com"} }, false, "evil.com"},
		{"non-hosts filename rejected", func(r *elevate.ElevatedApplyRequest) { r.HostsPath = filepath.Join(dir, "not_hosts.txt") }, false, "должно быть hosts"},
		{"hosts override rejected", func(r *elevate.ElevatedApplyRequest) { r.HostsPath = filepath.Join(dir, "other", "hosts") }, false, "запрещено"},
		{"empty domains rejected", func(r *elevate.ElevatedApplyRequest) { r.Domains = nil }, false, "пустым"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jobDir := t.TempDir()
			reqPath := filepath.Join(jobDir, "apply-request.json")
			resPath := filepath.Join(jobDir, "apply-result.json")
			req := baseReq(resPath)
			tc.mutate(&req)
			if err := elevate.WriteJSONAtomic(reqPath, req); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			flushed := false
			ensured := false
			var usedBackupDir string
			ed := elevatedDeps{
				readJSON:           elevate.ReadJSONBounded,
				writeJSON:          elevate.WriteJSONAtomic,
				expectedHostsPath:  hostsFile,
				protectedBackupDir: backupDir,
				ensureProtectedDir: func(d string) error { ensured = d == backupDir; return nil },
				updateHostsOpts: func(hp, bd, ip string, passed, managed []string, keep int, force bool) (bool, error) {
					usedBackupDir = bd
					return true, nil
				},
				flushDNS: func(context.Context) error { flushed = true; return nil },
				stderr:   &stderr,
			}
			code := handleElevatedApplyWith(context.Background(), reqPath, ed)
			wantCode := 1
			if tc.wantOK {
				wantCode = 0
			}
			if code != wantCode {
				t.Fatalf("code=%d want=%d stderr=%q", code, wantCode, stderr.String())
			}
			if tc.wantOK && (!flushed || !ensured || usedBackupDir != backupDir) {
				t.Fatalf("flushed=%v ensured=%v usedBackupDir=%q", flushed, ensured, usedBackupDir)
			}
			var res elevate.ElevatedResult
			if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
				t.Fatalf("read result: %v", err)
			}
			if res.OK != tc.wantOK || !strings.Contains(res.Message, tc.substr) {
				t.Fatalf("res=%+v wantOK=%v substr=%q", res, tc.wantOK, tc.substr)
			}
		})
	}
}

func TestElevatedProtectedIPCDirWriteAndStaleCleanup(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	dir := t.TempDir()
	ipcDir := filepath.Join(dir, "ipc")
	if err := os.MkdirAll(ipcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(ipcDir, "res-apply-0123456789abcdef0123456789abcdef.json")
	if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	hostsFile := filepath.Join(dir, "hosts")
	_ = os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600)
	jobDir := t.TempDir()
	reqPath := filepath.Join(jobDir, "apply-request.json")
	tempResPath := filepath.Join(jobDir, "apply-result.json")
	ipcName, err := elevate.GenerateIPCResultName("apply")
	if err != nil {
		t.Fatal(err)
	}
	if err := elevate.WriteJSONAtomic(reqPath, elevate.ElevatedApplyRequest{
		HostsPath:     hostsFile,
		IP:            "1.1.1.1",
		Domains:       []string{"open.spotify.com"},
		ManagedHosts:  []string{"open.spotify.com"},
		Lang:          "en",
		ResultPath:    tempResPath,
		IPCResultName: ipcName,
	}); err != nil {
		t.Fatal(err)
	}

	var order []string
	var stderr bytes.Buffer
	backupDir := filepath.Join(dir, "bk")
	ed := elevatedDeps{
		readJSON:              elevate.ReadJSONBounded,
		writeJSON:             elevate.WriteJSONAtomic,
		expectedHostsPath:     hostsFile,
		protectedBackupDir:    backupDir,
		ensureProtectedDir:    func(d string) error { order = append(order, "backup:"+d); return nil },
		protectedIPCDir:       ipcDir,
		ensureProtectedIPCDir: func(d string) error { order = append(order, "ipc:"+d); return nil },
		isElevated:            func() bool { return true },
		updateHostsOpts:       func(string, string, string, []string, []string, int, bool) (bool, error) { return true, nil },
		flushDNS:              func(context.Context) error { return nil },
		stderr:                &stderr,
	}
	if code := handleElevatedApplyWith(context.Background(), reqPath, ed); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	if len(order) != 2 || order[0] != "backup:"+backupDir || order[1] != "ipc:"+ipcDir {
		t.Fatalf("expected parent backupDir secured ONCE strictly before ipcDir, got order=%v", order)
	}
	// If parent backupDir fails owner verification, ipcDir must NOT be created/secured.
	order = nil
	ed.ensureProtectedDir = func(string) error { return errors.New("parent untrusted") }
	if code := handleElevatedApplyWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected 1 when parent backupDir fails, got %d", code)
	}
	if len(order) != 0 {
		t.Fatalf("ensureProtectedIPCDir must not run when parent backupDir fails, got %v", order)
	}
	ed.ensureProtectedDir = func(d string) error { order = append(order, "backup:"+d); return nil }

	// --elevated-autostart must also secure parent backupDir strictly before ipcDir.
	autoRoot := t.TempDir()
	autoJob, err := os.MkdirTemp(autoRoot, "autostart-*")
	if err != nil {
		t.Fatal(err)
	}
	autoReq := filepath.Join(autoJob, "autostart-request.json")
	autoRes := filepath.Join(autoJob, autostartResultBaseName)
	autoIPC, err := elevate.GenerateIPCResultName(elevatedAutostartExt)
	if err != nil {
		t.Fatal(err)
	}
	if err := elevate.WriteJSONAtomic(autoReq, elevate.ElevatedAutostartRequest{
		Lang: "en", ResultPath: autoRes, IPCResultName: autoIPC,
	}); err != nil {
		t.Fatal(err)
	}
	order = nil
	// Simulate over-the-shoulder UAC: autostartRoots points to the elevated admin's
	// temp dir, while autoRes lives in a different non-admin user's temp dir.
	ed.autostartRoots = []string{t.TempDir()}
	ed.uninstallTask = func(context.Context) error { return nil }
	if code := handleElevatedAutostartWith(context.Background(), "uninstall", autoRes, ed); code != 0 {
		t.Fatalf("autostart over-the-shoulder UAC IPC code=%d stderr=%q", code, stderr.String())
	}
	if len(order) != 2 || order[0] != "backup:"+backupDir || order[1] != "ipc:"+ipcDir {
		t.Fatalf("autostart expected parent backupDir once before ipcDir, got %v", order)
	}
	if _, err := os.Stat(autoRes); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("over-the-shoulder autostart wrote to user autoRes instead of protectedIPCDir: %v", err)
	}
	// Corrupt/missing autostart request JSON must propagate readJSON error instead of
	// being swallowed into an "invalid IPC result filename" error.
	if err := os.WriteFile(autoReq, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := handleElevatedAutostartWith(context.Background(), "uninstall", autoRes, ed); code != 1 {
		t.Fatalf("expected 1 on corrupt autostart request JSON, got %d", code)
	}
	if !strings.Contains(stderr.String(), "decode json") || strings.Contains(stderr.String(), "invalid IPC result filename") {
		t.Fatalf("expected propagated readJSON error, got stderr=%q", stderr.String())
	}
	// Result MUST be written to Admin-owned ipcDir, NEVER to user-writable tempResPath.
	if _, err := os.Stat(tempResPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("elevated helper wrote to user tempResPath instead of protectedIPCDir: %v", err)
	}
	var res elevate.ElevatedResult
	if err := elevate.ReadJSONBounded(filepath.Join(ipcDir, ipcName), elevate.DefaultMaxJSONBytes, &res); err != nil {
		t.Fatalf("read IPC result: %v", err)
	}
	if !res.OK || !res.Changed || !strings.Contains(res.Message, "hosts updated") {
		t.Fatalf("unexpected IPC result: %+v", res)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale IPC result should have been cleaned: %v", err)
	}

	// Invalid IPCResultName must be rejected when elevated IPC is active.
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedApplyRequest{
		HostsPath:     hostsFile,
		IP:            "1.1.1.1",
		Domains:       []string{"open.spotify.com"},
		ManagedHosts:  []string{"open.spotify.com"},
		ResultPath:    tempResPath,
		IPCResultName: "../evil.json",
	})
	if code := handleElevatedApplyWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected 1 for invalid IPCResultName, got %d", code)
	}
}

func TestElevatedRejectsArbitraryResultPathAndSurfacesDNSErr(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangRU)

	dir := t.TempDir()
	jobDir := t.TempDir()
	outsideRes := filepath.Join(dir, "apply-result.json")
	reqPath := filepath.Join(jobDir, "apply-request.json")
	hostsFile := filepath.Join(dir, "hosts")
	_ = os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600)
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedApplyRequest{
		HostsPath: hostsFile, IP: "1.1.1.1", Domains: []string{"open.spotify.com"},
		ManagedHosts: []string{"open.spotify.com"}, ResultPath: outsideRes,
	})
	var stderr bytes.Buffer
	ed := elevatedDeps{
		readJSON:           elevate.ReadJSONBounded,
		writeJSON:          func(p string, v any) error { t.Fatalf("must not write unvalidated result path %q", p); return nil },
		expectedHostsPath:  hostsFile,
		protectedBackupDir: filepath.Join(dir, "bk"),
		stderr:             &stderr,
	}
	if code := handleElevatedApplyWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected 1 for outside ResultPath, got %d", code)
	}
	if _, err := os.Stat(outsideRes); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside result file must not be created: %v", err)
	}

	resPath := filepath.Join(jobDir, "apply-result.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedApplyRequest{
		HostsPath: hostsFile, IP: "1.1.1.1", Domains: []string{"open.spotify.com"},
		ManagedHosts: []string{"open.spotify.com"}, FlushDNS: true, ResultPath: resPath,
	})
	ed.writeJSON = elevate.WriteJSONAtomic
	ed.ensureProtectedDir = func(string) error { return nil }
	ed.updateHostsOpts = func(string, string, string, []string, []string, int, bool) (bool, error) { return true, nil }
	ed.flushDNS = func(context.Context) error { return errors.New("dns service stopped") }
	if code := handleElevatedApplyWith(context.Background(), reqPath, ed); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	var res elevate.ElevatedResult
	if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || !res.Changed || !strings.Contains(res.Message, "dns service stopped") {
		t.Fatalf("expected DNS warning in result: %+v", res)
	}
}

func TestElevatedApplyBadJSONAndUnchanged(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	ed := elevatedDeps{
		readJSON:  elevate.ReadJSONBounded,
		writeJSON: func(p string, v any) error { t.Fatalf("must not write on bad JSON: %q", p); return nil },
		stderr:    &stderr,
	}
	if code := handleElevatedApplyWith(context.Background(), bad, ed); code != 1 {
		t.Fatalf("bad JSON apply code=%d, want 1", code)
	}
	if code := handleElevatedRemoveWith(context.Background(), bad, ed); code != 1 {
		t.Fatalf("bad JSON remove code=%d, want 1", code)
	}
	if code := handleElevatedRestoreWith(context.Background(), bad, ed); code != 1 {
		t.Fatalf("bad JSON restore code=%d, want 1", code)
	}

	hostsFile := filepath.Join(dir, "hosts")
	_ = os.WriteFile(hostsFile, []byte(""), 0o600)
	jobDir := t.TempDir()
	reqPath := filepath.Join(jobDir, "apply-request.json")
	resPath := filepath.Join(jobDir, "apply-result.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedApplyRequest{
		HostsPath: hostsFile, BackupDir: dir, IP: "1.1.1.1",
		Domains: []string{"open.spotify.com"}, ManagedHosts: []string{"open.spotify.com"},
		KeepBackups: 999, FlushDNS: true, Lang: "en", ResultPath: resPath,
	})
	ed.writeJSON = elevate.WriteJSONAtomic
	ed.expectedHostsPath = hostsFile
	ed.protectedBackupDir = filepath.Join(dir, "bk")
	ed.ensureProtectedDir = func(string) error { return nil }
	ed.updateHostsOpts = func(_, _, _ string, _, _ []string, keep int, force bool) (bool, error) {
		if keep != maxKeepBackups || force {
			t.Fatalf("keep=%d force=%v", keep, force)
		}
		return false, nil
	}
	ed.flushDNS = func(context.Context) error { t.Fatal("must not flush when unchanged"); return nil }
	if code := handleElevatedApplyWith(context.Background(), reqPath, ed); code != 0 {
		t.Fatalf("unchanged code=%d, want 0", code)
	}
	var out elevate.ElevatedResult
	_ = elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &out)
	if !strings.Contains(out.Message, "already configured") {
		t.Fatalf("expected EN unchanged message, got %q", out.Message)
	}
}

func TestElevatedRemoveRestoreAndAutostart(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	dir := t.TempDir()
	backupDir := filepath.Join(dir, "protected-bk")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hostsFile := filepath.Join(dir, "hosts")
	_ = os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600)

	rmDir := t.TempDir()
	rmReq := filepath.Join(rmDir, "remove-request.json")
	rmRes := filepath.Join(rmDir, "remove-result.json")
	_ = elevate.WriteJSONAtomic(rmReq, elevate.ElevatedActionRequest{
		HostsPath: hostsFile, BackupDir: dir, ManagedHosts: []string{"open.spotify.com"}, FlushDNS: true, Lang: "en", ResultPath: rmRes,
	})
	rstDir := t.TempDir()
	rstReq := filepath.Join(rstDir, "restore-request.json")
	rstRes := filepath.Join(rstDir, "restore-result.json")
	_ = elevate.WriteJSONAtomic(rstReq, elevate.ElevatedActionRequest{
		HostsPath: hostsFile, BackupDir: dir, ManagedHosts: []string{"open.spotify.com"}, FlushDNS: true, Lang: "en", ResultPath: rstRes,
	})
	autoRoot := t.TempDir()
	autoJob, err := os.MkdirTemp(autoRoot, "autostart-*")
	if err != nil {
		t.Fatal(err)
	}
	autoReq := filepath.Join(autoJob, "autostart-request.json")
	autoRes := filepath.Join(autoJob, autostartResultBaseName)
	_ = elevate.WriteJSONAtomic(autoReq, elevate.ElevatedAutostartRequest{Lang: "en", ResultPath: autoRes})

	var stderr bytes.Buffer
	var ops []string
	rmChanged := true
	ed := elevatedDeps{
		readJSON:           elevate.ReadJSONBounded,
		writeJSON:          elevate.WriteJSONAtomic,
		expectedHostsPath:  hostsFile,
		protectedBackupDir: backupDir,
		ensureProtectedDir: func(string) error { return nil },
		removeManagedResult: func(_, bd string, _ []string) (bool, error) {
			if bd != backupDir {
				t.Fatalf("expected protected backup dir %q, got %q", backupDir, bd)
			}
			ops = append(ops, "remove")
			return rmChanged, nil
		},
		restoreHosts:   func(string, string) error { ops = append(ops, "restore"); return nil },
		flushDNS:       func(context.Context) error { ops = append(ops, "flush"); return nil },
		installTask:    func(context.Context, string) error { ops = append(ops, "install"); return nil },
		uninstallTask:  func(context.Context) error { ops = append(ops, "uninstall"); return nil },
		executablePath: func() (string, error) { return `C:\app\Spotify-ipfinder.exe`, nil },
		autostartRoots: []string{autoRoot},
		stderr:         &stderr,
	}

	if code := handleElevatedRemoveWith(context.Background(), rmReq, ed); code != 0 {
		t.Fatalf("remove code=%d stderr=%q", code, stderr.String())
	}
	rmChanged = false
	if code := handleElevatedRemoveWith(context.Background(), rmReq, ed); code != 0 {
		t.Fatalf("remove noop code=%d stderr=%q", code, stderr.String())
	}
	var rmOut elevate.ElevatedResult
	_ = elevate.ReadJSONBounded(rmRes, elevate.DefaultMaxJSONBytes, &rmOut)
	if !rmOut.OK || rmOut.Changed {
		t.Fatalf("expected Changed=false on noop remove: %+v", rmOut)
	}
	rmChanged = true
	if code := handleElevatedRestoreWith(context.Background(), rstReq, ed); code != 0 {
		t.Fatalf("restore fallback code=%d stderr=%q", code, stderr.String())
	}
	var rstOut elevate.ElevatedResult
	_ = elevate.ReadJSONBounded(rstRes, elevate.DefaultMaxJSONBytes, &rstOut)
	if !strings.Contains(rstOut.Message, "removed managed Spotify block") {
		t.Fatalf("expected EN restore fallback message, got %q", rstOut.Message)
	}
	_ = os.WriteFile(filepath.Join(backupDir, hosts.OrigBackupName), []byte("orig"), 0o600)
	if code := handleElevatedRestoreWith(context.Background(), rstReq, ed); code != 0 {
		t.Fatalf("restore backup code=%d stderr=%q", code, stderr.String())
	}
	if code := handleElevatedAutostartWith(context.Background(), "install", autoRes, ed); code != 0 {
		t.Fatalf("autostart install code=%d stderr=%q", code, stderr.String())
	}
	var autoOut elevate.ElevatedResult
	_ = elevate.ReadJSONBounded(autoRes, elevate.DefaultMaxJSONBytes, &autoOut)
	if autoOut.Message != "autostart installed" {
		t.Fatalf("expected EN autostart installed message, got %q", autoOut.Message)
	}
	if code := handleElevatedAutostartWith(context.Background(), "uninstall", autoRes, ed); code != 0 {
		t.Fatalf("autostart uninstall code=%d stderr=%q", code, stderr.String())
	}
	if code := handleElevatedAutostartWith(context.Background(), "bogus", autoRes, ed); code != 1 {
		t.Fatalf("autostart bogus code=%d, want 1", code)
	}
	want := []string{"remove", "flush", "remove", "remove", "flush", "restore", "flush", "install", "uninstall"}
	if !slices.Equal(ops, want) {
		t.Fatalf("ops=%v want=%v", ops, want)
	}

	for _, badPath := range []string{
		filepath.Join(dir, autostartResultBaseName),
		filepath.Join(autoJob, "other.json"),
		`\\server\share\autostart-1\autostart-result.json`,
	} {
		if code := handleElevatedAutostartWith(context.Background(), "install", badPath, ed); code != 1 {
			t.Fatalf("expected autostart rejection for %q, got %d", badPath, code)
		}
	}

	badRemove := filepath.Join(rmDir, "bad-remove-request.json")
	_ = elevate.WriteJSONAtomic(badRemove, elevate.ElevatedActionRequest{
		HostsPath: hostsFile, BackupDir: dir, ManagedHosts: []string{"evil.com"}, ResultPath: rmRes,
	})
	if code := handleElevatedRemoveWith(context.Background(), badRemove, ed); code != 1 {
		t.Fatalf("evil remove code=%d, want 1", code)
	}
	badRestore := filepath.Join(rstDir, "bad-restore-request.json")
	_ = elevate.WriteJSONAtomic(badRestore, elevate.ElevatedActionRequest{
		HostsPath: filepath.Join(dir, "other.txt"), BackupDir: dir, ResultPath: rstRes,
	})
	if code := handleElevatedRestoreWith(context.Background(), badRestore, ed); code != 1 {
		t.Fatalf("bad restore hosts path code=%d, want 1", code)
	}
	ed.installTask = func(context.Context, string) error { return errors.New("schtasks fail") }
	if code := handleElevatedAutostartWith(context.Background(), "install", autoRes, ed); code != 1 {
		t.Fatalf("install err code=%d, want 1", code)
	}
}

func TestElevatedApplyDomainOverrides(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangRU)

	dir := t.TempDir()
	backupDir := filepath.Join(dir, "protected-backup")
	hostsFile := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseReq := func(resPath string) elevate.ElevatedApplyRequest {
		return elevate.ElevatedApplyRequest{
			HostsPath:       hostsFile,
			IP:              "1.1.1.1",
			Domains:         []string{"open.spotify.com"},
			DomainOverrides: map[string]string{"misc.scdn.co": "8.8.8.8"},
			ManagedHosts:    []string{"open.spotify.com", "misc.scdn.co"},
			KeepBackups:     5,
			FlushDNS:        true,
			Lang:            "ru",
			ResultPath:      resPath,
		}
	}

	cases := []struct {
		name      string
		mutate    func(*elevate.ElevatedApplyRequest)
		noHandler bool
		wantOK    bool
		substr    string
	}{
		{"valid domain overrides", func(*elevate.ElevatedApplyRequest) {}, false, true, "обновлён"},
		{"invalid override domain", func(r *elevate.ElevatedApplyRequest) { r.DomainOverrides = map[string]string{"evil.com": "8.8.8.8"} }, false, false, "evil.com"},
		{"invalid override private IP", func(r *elevate.ElevatedApplyRequest) {
			r.DomainOverrides = map[string]string{"misc.scdn.co": "127.0.0.1"}
		}, false, false, "публичный IPv4"},
		{"nil domain override handler", func(*elevate.ElevatedApplyRequest) {}, true, false, "domain_overrides"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jobDir := t.TempDir()
			reqPath := filepath.Join(jobDir, "apply-request.json")
			resPath := filepath.Join(jobDir, "apply-result.json")
			req := baseReq(resPath)
			tc.mutate(&req)
			if err := elevate.WriteJSONAtomic(reqPath, req); err != nil {
				t.Fatal(err)
			}
			var gotOverrides map[string]string
			var stderr bytes.Buffer
			ed := elevatedDeps{
				readJSON:           elevate.ReadJSONBounded,
				writeJSON:          elevate.WriteJSONAtomic,
				expectedHostsPath:  hostsFile,
				protectedBackupDir: backupDir,
				ensureProtectedDir: func(string) error { return nil },
				updateHostsOpts: func(string, string, string, []string, []string, int, bool) (bool, error) {
					t.Fatal("must call updateHostsDomainIPs when overrides present")
					return false, nil
				},
				updateHostsDomainIPs: func(_, _, _ string, _ []string, ov map[string]string, _ []string, _ int, _ bool) (bool, error) {
					gotOverrides = ov
					return true, nil
				},
				flushDNS: func(context.Context) error { return nil },
				stderr:   &stderr,
			}
			if tc.noHandler {
				ed.updateHostsDomainIPs = nil
			}
			code := handleElevatedApplyWith(context.Background(), reqPath, ed)
			wantCode := 1
			if tc.wantOK {
				wantCode = 0
			}
			if code != wantCode {
				t.Fatalf("code=%d want=%d stderr=%q", code, wantCode, stderr.String())
			}
			if tc.wantOK && gotOverrides["misc.scdn.co"] != "8.8.8.8" {
				t.Fatalf("expected override passed through, got %v", gotOverrides)
			}
			var res elevate.ElevatedResult
			if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
				t.Fatalf("read result: %v", err)
			}
			if res.OK != tc.wantOK || !strings.Contains(res.Message, tc.substr) {
				t.Fatalf("res=%+v wantOK=%v substr=%q", res, tc.wantOK, tc.substr)
			}
		})
	}
}

func TestElevatedUpdateSelfFetchOrderAndValidation(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	var stderr bytes.Buffer
	cfg, err := parseFlags([]string{"--elevated-update", "req.json"}, &stderr)
	if err != nil || cfg.ElevatedUpdate != "req.json" || countElevatedModes(cfg) != 1 || !hasElevatedFlag(cfg) {
		t.Fatalf("unexpected parse result: cfg=%+v err=%v", cfg, err)
	}
	if _, err := parseFlags([]string{"--elevated-update", "a.json", "--elevated-apply", "b.json"}, &stderr); err == nil {
		t.Fatal("expected conflict between --elevated-update and --elevated-apply")
	}

	validSHA := strings.Repeat("ab", 32)
	dir := t.TempDir()
	backupDir := filepath.Join(dir, "protected-bk")
	targetExe := filepath.Join(dir, "Spotify-ipfinder.exe")
	secondaryExe := filepath.Join(dir, "ProgramCopy.exe")
	evilSecondary := filepath.Join(dir, "Evil.exe")
	arbitraryTarget := filepath.Join(dir, "SomeOtherApp.exe")
	nonExe := filepath.Join(dir, "Spotify-ipfinder.txt")
	for _, f := range []string{targetExe, secondaryExe, evilSecondary, arbitraryTarget, nonExe} {
		if err := os.WriteFile(f, []byte("MZ"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name      string
		mutate    func(*elevate.ElevatedUpdateRequest)
		editEd    func(*elevatedDeps)
		wantOK    bool
		wantOrder []string
		wantClean []string
	}{
		{
			name:      "primary only",
			mutate:    func(*elevate.ElevatedUpdateRequest) {},
			wantOK:    true,
			wantOrder: []string{targetExe},
		},
		{
			name:      "secondary applied FIRST with cleanup then primary SECOND",
			mutate:    func(r *elevate.ElevatedUpdateRequest) { r.SecondaryExe = secondaryExe },
			wantOK:    true,
			wantOrder: []string{secondaryExe, targetExe},
			wantClean: []string{secondaryExe},
		},
		{
			name: "secondary equal to target applied once",
			mutate: func(r *elevate.ElevatedUpdateRequest) {
				r.TargetExe = secondaryExe
				r.SecondaryExe = secondaryExe
			},
			wantOK:    true,
			wantOrder: []string{secondaryExe},
		},
		{
			name:   "tag mismatch rejected",
			mutate: func(r *elevate.ElevatedUpdateRequest) { r.ExpectedTag = "v9.9.9" },
			wantOK: false,
		},
		{
			name:   "control chars in expected tag rejected",
			mutate: func(r *elevate.ElevatedUpdateRequest) { r.ExpectedTag = "v2.4.0\n" },
			wantOK: false,
		},
		{
			name:   "arbitrary target rejected",
			mutate: func(r *elevate.ElevatedUpdateRequest) { r.TargetExe = arbitraryTarget },
			wantOK: false,
		},
		{
			name:   "arbitrary secondary rejected",
			mutate: func(r *elevate.ElevatedUpdateRequest) { r.SecondaryExe = evilSecondary },
			wantOK: false,
		},
		{
			name:   "non-exe target rejected",
			mutate: func(r *elevate.ElevatedUpdateRequest) { r.TargetExe = nonExe },
			wantOK: false,
		},
		{
			name:   "UNC target rejected",
			mutate: func(r *elevate.ElevatedUpdateRequest) { r.TargetExe = `\\server\share\a.exe` },
			wantOK: false,
		},
		{
			name:   "nil executablePath rejected",
			mutate: func(*elevate.ElevatedUpdateRequest) {},
			editEd: func(ed *elevatedDeps) { ed.executablePath = nil },
			wantOK: false,
		},
		{
			name:   "fetchAsset error rejected",
			mutate: func(*elevate.ElevatedUpdateRequest) {},
			editEd: func(ed *elevatedDeps) {
				ed.fetchAsset = func(context.Context, string) (updater.ReleaseAsset, bool, error) {
					return updater.ReleaseAsset{}, false, errors.New("api down")
				}
			},
			wantOK: false,
		},
		{
			name:   "download error rejected",
			mutate: func(*elevate.ElevatedUpdateRequest) {},
			editEd: func(ed *elevatedDeps) {
				ed.downloadVerify = func(context.Context, updater.ReleaseAsset, string, func(int64, int64)) (string, error) {
					return "", errors.New("sha mismatch")
				}
			},
			wantOK: false,
		},
		{
			name:   "staging dir ACL error rejected",
			mutate: func(*elevate.ElevatedUpdateRequest) {},
			editEd: func(ed *elevatedDeps) {
				ed.ensureAdminOnlyDir = func(string) error { return errors.New("staging acl fail") }
			},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jobDir := t.TempDir()
			reqPath := filepath.Join(jobDir, "update-request.json")
			resPath := filepath.Join(jobDir, "update-result.json")
			req := elevate.ElevatedUpdateRequest{
				TargetExe:   targetExe,
				ExpectedTag: "v2.4.0",
				CurrentVer:  "v0.0.1-tampered",
				Lang:        "en",
				ResultPath:  resPath,
			}
			tc.mutate(&req)
			if err := elevate.WriteJSONAtomic(reqPath, req); err != nil {
				t.Fatal(err)
			}
			var applied []string
			var cleaned []string
			var stagedInAdminDir bool
			var errBuf bytes.Buffer
			wantStagingRoot := filepath.Join(backupDir, "staging")
			ed := elevatedDeps{
				readJSON:            elevate.ReadJSONBounded,
				writeJSON:           elevate.WriteJSONAtomic,
				executablePath:      func() (string, error) { return targetExe, nil },
				allowedSecondaryExe: secondaryExe,
				protectedBackupDir:  backupDir,
				ensureProtectedDir:  func(d string) error { return os.MkdirAll(d, 0o700) },
				ensureAdminOnlyDir: func(d string) error {
					stagedInAdminDir = pathsEqual(d, wantStagingRoot)
					return os.MkdirAll(d, 0o700)
				},
				fetchAsset: func(_ context.Context, cur string) (updater.ReleaseAsset, bool, error) {
					if cur != "v"+appVersion {
						t.Fatalf("executeElevatedSelfUpdate trusted req.CurrentVer (%q) instead of v%s", cur, appVersion)
					}
					return updater.ReleaseAsset{Tag: "v2.4.0", SHA256: validSHA, DownloadURL: "https://github.com/test"}, true, nil
				},
				downloadVerify: func(_ context.Context, asset updater.ReleaseAsset, destDir string, _ func(int64, int64)) (string, error) {
					staged := filepath.Join(destDir, "staged.exe")
					if err := os.WriteFile(staged, []byte("NEWMZ"), 0o600); err != nil {
						return "", err
					}
					return staged, nil
				},
				applyBinary: func(tgt, stg, sha string) error {
					if sha != validSHA {
						t.Fatalf("sha = %q; want %q", sha, validSHA)
					}
					if _, err := os.Stat(stg); err != nil {
						t.Fatalf("staged file missing during apply: %v", err)
					}
					applied = append(applied, tgt)
					return nil
				},
				cleanupOldBinary: func(p string) { cleaned = append(cleaned, p) },
				stderr:           &errBuf,
			}
			if tc.editEd != nil {
				tc.editEd(&ed)
			}
			code := handleElevatedUpdateWith(context.Background(), reqPath, ed)
			wantCode := 1
			if tc.wantOK {
				wantCode = 0
			}
			if code != wantCode || !slices.Equal(applied, tc.wantOrder) || !slices.Equal(cleaned, tc.wantClean) {
				t.Fatalf("code=%d want=%d applied=%v want=%v cleaned=%v want=%v stderr=%q",
					code, wantCode, applied, tc.wantOrder, cleaned, tc.wantClean, errBuf.String())
			}
			if tc.wantOK && !stagedInAdminDir {
				t.Fatal("expected staging directory prepared inside ProtectedBackupDir/staging")
			}
			var res elevate.ElevatedResult
			if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
				t.Fatal(err)
			}
			if res.OK != tc.wantOK || (tc.wantOK && (!res.Changed || res.Message != "update installed")) {
				t.Fatalf("unexpected result: %+v", res)
			}
		})
	}
}

func TestElevatedUpdateUpToDateBadJSONAndApplyError(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	dir := t.TempDir()
	backupDir := filepath.Join(dir, "bk")
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{bad"), 0o600)
	var stderr bytes.Buffer
	ed := elevatedDeps{readJSON: elevate.ReadJSONBounded, writeJSON: elevate.WriteJSONAtomic, stderr: &stderr}
	if code := handleElevatedUpdateWith(context.Background(), bad, ed); code != 1 {
		t.Fatalf("expected 1 for bad json, got %d", code)
	}

	targetExe := filepath.Join(dir, "app.exe")
	_ = os.WriteFile(targetExe, []byte("MZ"), 0o600)
	jobDir := t.TempDir()
	reqPath := filepath.Join(jobDir, "update-request.json")
	resPath := filepath.Join(jobDir, "update-result.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, CurrentVer: "v2.4.0", Lang: "en", ResultPath: resPath,
	})
	ed.executablePath = func() (string, error) { return targetExe, nil }
	ed.protectedBackupDir = backupDir
	ed.ensureProtectedDir = func(d string) error { return os.MkdirAll(d, 0o700) }
	ed.ensureAdminOnlyDir = func(d string) error { return os.MkdirAll(d, 0o700) }
	ed.fetchAsset = func(context.Context, string) (updater.ReleaseAsset, bool, error) {
		return updater.ReleaseAsset{}, false, nil
	}
	ed.downloadVerify = func(context.Context, updater.ReleaseAsset, string, func(int64, int64)) (string, error) {
		t.Fatal("must not download when already up to date")
		return "", nil
	}
	ed.applyBinary = func(string, string, string) error {
		t.Fatal("must not apply when already up to date")
		return nil
	}
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 0 {
		t.Fatalf("expected 0 when up to date, got %d stderr=%q", code, stderr.String())
	}
	var res elevate.ElevatedResult
	if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Changed || res.Message != "already up to date" {
		t.Fatalf("unexpected up-to-date result: %+v", res)
	}

	// Apply failure surfaces error cleanly.
	ed.fetchAsset = func(context.Context, string) (updater.ReleaseAsset, bool, error) {
		return updater.ReleaseAsset{Tag: "v2.5.0", SHA256: strings.Repeat("01", 32)}, true, nil
	}
	ed.downloadVerify = func(_ context.Context, _ updater.ReleaseAsset, destDir string, _ func(int64, int64)) (string, error) {
		p := filepath.Join(destDir, "staged.exe")
		_ = os.WriteFile(p, []byte("MZ"), 0o600)
		return p, nil
	}
	ed.applyBinary = func(string, string, string) error { return errors.New("swap boom") }
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected 1 for apply error, got %d", code)
	}
	if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Message, "swap boom") {
		t.Fatalf("unexpected error result: %+v", res)
	}

	// Bad result path rejected before fetching.
	outsideRes := filepath.Join(dir, "update-result.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, ResultPath: outsideRes,
	})
	ed.fetchAsset = func(context.Context, string) (updater.ReleaseAsset, bool, error) {
		t.Fatal("must not fetch on invalid result path")
		return updater.ReleaseAsset{}, false, nil
	}
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected 1 for outside result path, got %d", code)
	}
}

func TestElevatedHelpersFailClosedWhenProtectedIPCEmpty(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.LangRU) })
	i18n.Set(i18n.LangEN)

	if def := defaultElevatedDeps(); def.requireProtectedIPC != (runtime.GOOS == "windows") {
		t.Fatalf("defaultElevatedDeps().requireProtectedIPC = %v; want %v", def.requireProtectedIPC, runtime.GOOS == "windows")
	}

	dir := t.TempDir()
	hostsFile := filepath.Join(dir, "hosts")
	targetExe := filepath.Join(dir, "Spotify-ipfinder.exe")
	for _, f := range []string{hostsFile, targetExe} {
		if err := os.WriteFile(f, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	makeBaseDeps := func(stderr *bytes.Buffer, ipcDir string, elevated bool) elevatedDeps {
		return elevatedDeps{
			readJSON: elevate.ReadJSONBounded,
			writeJSON: func(p string, _ any) error {
				t.Fatalf("must not write fallback result file %q when elevated protectedIPCDir is empty", p)
				return nil
			},
			expectedHostsPath:   hostsFile,
			protectedBackupDir:  filepath.Join(dir, "bk"),
			ensureProtectedDir:  func(string) error { return nil },
			protectedIPCDir:     ipcDir,
			requireProtectedIPC: true,
			isElevated:          func() bool { return elevated },
			executablePath:      func() (string, error) { return targetExe, nil },
			updateHostsOpts: func(string, string, string, []string, []string, int, bool) (bool, error) {
				t.Fatal("must not update hosts when protected IPC dir is empty")
				return false, nil
			},
			removeManagedResult: func(string, string, []string) (bool, error) {
				t.Fatal("must not remove hosts when protected IPC dir is empty")
				return false, nil
			},
			restoreHosts: func(string, string) error {
				t.Fatal("must not restore hosts when protected IPC dir is empty")
				return nil
			},
			installTask: func(context.Context, string) error {
				t.Fatal("must not install autostart when protected IPC dir is empty")
				return nil
			},
			uninstallTask: func(context.Context) error {
				t.Fatal("must not uninstall autostart when protected IPC dir is empty")
				return nil
			},
			fetchAsset: func(context.Context, string) (updater.ReleaseAsset, bool, error) {
				t.Fatal("must not fetch update when protected IPC dir is empty")
				return updater.ReleaseAsset{}, false, nil
			},
			stderr: stderr,
		}
	}

	wantErr := i18n.T("elev.err.backup_dir_unset")
	for _, emptyIPC := range []string{"", "   "} {
		// apply
		applyDir := t.TempDir()
		applyReq := filepath.Join(applyDir, "apply-request.json")
		applyRes := filepath.Join(applyDir, "apply-result.json")
		_ = elevate.WriteJSONAtomic(applyReq, elevate.ElevatedApplyRequest{
			HostsPath: hostsFile, IP: "1.1.1.1", Domains: []string{"open.spotify.com"},
			ManagedHosts: []string{"open.spotify.com"}, Lang: "en", ResultPath: applyRes,
		})
		var applyErr bytes.Buffer
		if code := handleElevatedApplyWith(context.Background(), applyReq, makeBaseDeps(&applyErr, emptyIPC, true)); code != 1 {
			t.Fatalf("apply(ipc=%q) code=%d; want 1", emptyIPC, code)
		}
		if _, err := os.Stat(applyRes); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("apply wrote fallbackResPath %q: %v", applyRes, err)
		}
		if !strings.Contains(applyErr.String(), wantErr) {
			t.Fatalf("apply stderr=%q; want %q", applyErr.String(), wantErr)
		}

		// remove
		rmDir := t.TempDir()
		rmReq := filepath.Join(rmDir, "remove-request.json")
		rmRes := filepath.Join(rmDir, "remove-result.json")
		_ = elevate.WriteJSONAtomic(rmReq, elevate.ElevatedActionRequest{
			HostsPath: hostsFile, ManagedHosts: []string{"open.spotify.com"}, Lang: "en", ResultPath: rmRes,
		})
		var rmErr bytes.Buffer
		if code := handleElevatedRemoveWith(context.Background(), rmReq, makeBaseDeps(&rmErr, emptyIPC, true)); code != 1 {
			t.Fatalf("remove(ipc=%q) code=%d; want 1", emptyIPC, code)
		}
		if _, err := os.Stat(rmRes); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("remove wrote fallbackResPath %q: %v", rmRes, err)
		}

		// restore
		rstDir := t.TempDir()
		rstReq := filepath.Join(rstDir, "restore-request.json")
		rstRes := filepath.Join(rstDir, "restore-result.json")
		_ = elevate.WriteJSONAtomic(rstReq, elevate.ElevatedActionRequest{
			HostsPath: hostsFile, ManagedHosts: []string{"open.spotify.com"}, Lang: "en", ResultPath: rstRes,
		})
		var rstErr bytes.Buffer
		if code := handleElevatedRestoreWith(context.Background(), rstReq, makeBaseDeps(&rstErr, emptyIPC, true)); code != 1 {
			t.Fatalf("restore(ipc=%q) code=%d; want 1", emptyIPC, code)
		}
		if _, err := os.Stat(rstRes); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restore wrote fallbackResPath %q: %v", rstRes, err)
		}

		// autostart
		autoRoot := t.TempDir()
		autoJob, err := os.MkdirTemp(autoRoot, "autostart-*")
		if err != nil {
			t.Fatal(err)
		}
		autoReq := filepath.Join(autoJob, "autostart-request.json")
		autoRes := filepath.Join(autoJob, autostartResultBaseName)
		_ = elevate.WriteJSONAtomic(autoReq, elevate.ElevatedAutostartRequest{Lang: "en", ResultPath: autoRes})
		var autoErr bytes.Buffer
		autoDeps := makeBaseDeps(&autoErr, emptyIPC, true)
		autoDeps.autostartRoots = []string{autoRoot}
		if code := handleElevatedAutostartWith(context.Background(), "install", autoRes, autoDeps); code != 1 {
			t.Fatalf("autostart(ipc=%q) code=%d; want 1", emptyIPC, code)
		}
		if _, err := os.Stat(autoRes); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("autostart wrote fallbackResPath %q: %v", autoRes, err)
		}
		if !strings.Contains(autoErr.String(), wantErr) {
			t.Fatalf("autostart stderr=%q; want %q", autoErr.String(), wantErr)
		}

		// update
		updDir := t.TempDir()
		updReq := filepath.Join(updDir, "update-request.json")
		updRes := filepath.Join(updDir, "update-result.json")
		_ = elevate.WriteJSONAtomic(updReq, elevate.ElevatedUpdateRequest{
			TargetExe: targetExe, Lang: "en", ResultPath: updRes,
		})
		var updErr bytes.Buffer
		if code := handleElevatedUpdateWith(context.Background(), updReq, makeBaseDeps(&updErr, emptyIPC, true)); code != 1 {
			t.Fatalf("update(ipc=%q) code=%d; want 1", emptyIPC, code)
		}
		if _, err := os.Stat(updRes); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("update wrote fallbackResPath %q: %v", updRes, err)
		}
	}

	// Non-elevated process with requireProtectedIPC=true and empty ipcDir may still use fallbackResPath.
	nonElevDir := t.TempDir()
	nonElevReq := filepath.Join(nonElevDir, "apply-request.json")
	nonElevRes := filepath.Join(nonElevDir, "apply-result.json")
	edNonElev := elevatedDeps{
		requireProtectedIPC: true,
		isElevated:          func() bool { return false },
	}
	gotPath, prepDir, err := resolveElevatedResultPath(nonElevReq, nonElevRes, "", "apply", edNonElev)
	if err != nil || gotPath != nonElevRes || prepDir != "" {
		t.Fatalf("non-elevated resolveElevatedResultPath = (%q, %q, %v); want (%q, \"\", nil)", gotPath, prepDir, err, nonElevRes)
	}
}
