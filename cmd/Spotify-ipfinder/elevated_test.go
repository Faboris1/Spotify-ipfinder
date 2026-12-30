package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
)

func TestElevatedApplyValidationAndSuccess(t *testing.T) {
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
			ResultPath:   resPath,
		}
	}

	cases := []struct {
		name   string
		mutate func(*elevate.ElevatedApplyRequest)
		wantOK bool
		substr string
	}{
		{"valid apply", func(*elevate.ElevatedApplyRequest) {}, true, "обновлён"},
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

func TestElevatedRejectsArbitraryResultPathAndSurfacesDNSErr(t *testing.T) {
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

	// DNS error surfaced clearly with OK: true and Changed: true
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
		KeepBackups: 999, FlushDNS: true, ResultPath: resPath,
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
}

func TestElevatedRemoveRestoreAndAutostart(t *testing.T) {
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
		HostsPath: hostsFile, BackupDir: dir, ManagedHosts: []string{"open.spotify.com"}, FlushDNS: true, ResultPath: rmRes,
	})
	rstDir := t.TempDir()
	rstReq := filepath.Join(rstDir, "restore-request.json")
	rstRes := filepath.Join(rstDir, "restore-result.json")
	_ = elevate.WriteJSONAtomic(rstReq, elevate.ElevatedActionRequest{
		HostsPath: hostsFile, BackupDir: dir, ManagedHosts: []string{"open.spotify.com"}, FlushDNS: true, ResultPath: rstRes,
	})
	autoRoot := t.TempDir()
	autoJob, err := os.MkdirTemp(autoRoot, "autostart-*")
	if err != nil {
		t.Fatal(err)
	}
	autoRes := filepath.Join(autoJob, autostartResultBaseName)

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
	_ = os.WriteFile(filepath.Join(backupDir, hosts.OrigBackupName), []byte("orig"), 0o600)
	if code := handleElevatedRestoreWith(context.Background(), rstReq, ed); code != 0 {
		t.Fatalf("restore backup code=%d stderr=%q", code, stderr.String())
	}
	if code := handleElevatedAutostartWith(context.Background(), "install", autoRes, ed); code != 0 {
		t.Fatalf("autostart install code=%d stderr=%q", code, stderr.String())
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

	// Reject arbitrary autostart ResultPath (outside autostart-*, wrong filename, UNC)
	for _, badPath := range []string{
		filepath.Join(dir, autostartResultBaseName),
		filepath.Join(autoJob, "other.json"),
		`\\server\share\autostart-1\autostart-result.json`,
	} {
		if code := handleElevatedAutostartWith(context.Background(), "install", badPath, ed); code != 1 {
			t.Fatalf("expected autostart rejection for %q, got %d", badPath, code)
		}
	}

	// Reject evil domain in remove and non-hosts path in restore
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

func TestElevatedUpdateFlagAndValidation(t *testing.T) {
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
	stagedDir := t.TempDir()
	targetExe := filepath.Join(dir, "Spotify-ipfinder.exe")
	secondaryExe := filepath.Join(dir, "ProgramCopy.exe")
	evilSecondary := filepath.Join(dir, "Evil.exe")
	arbitraryTarget := filepath.Join(dir, "SomeOtherApp.exe")
	stagedExe := filepath.Join(stagedDir, ".spotify-ipfinder-update-1.exe.tmp")
	nonExe := filepath.Join(dir, "Spotify-ipfinder.txt")
	outsideDir := t.TempDir()
	outsideStaged := filepath.Join(outsideDir, "staged.exe")
	for _, f := range []string{targetExe, secondaryExe, evilSecondary, arbitraryTarget, stagedExe, nonExe, outsideStaged} {
		if err := os.WriteFile(f, []byte("MZ"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name   string
		mutate func(*elevate.ElevatedUpdateRequest)
		editEd func(*elevatedDeps)
		wantOK bool
		calls  int
	}{
		{"valid primary only", func(*elevate.ElevatedUpdateRequest) {}, nil, true, 1},
		{"valid target equals allowed secondary", func(r *elevate.ElevatedUpdateRequest) { r.TargetExe = secondaryExe }, nil, true, 1},
		{"valid primary and allowed secondary", func(r *elevate.ElevatedUpdateRequest) { r.SecondaryTargetExe = secondaryExe }, nil, true, 2},
		{"secondary equal to primary applied once", func(r *elevate.ElevatedUpdateRequest) {
			r.TargetExe = secondaryExe
			r.SecondaryTargetExe = secondaryExe
		}, nil, true, 1},
		{"arbitrary target rejected", func(r *elevate.ElevatedUpdateRequest) { r.TargetExe = arbitraryTarget }, nil, false, 0},
		{"nil executablePath rejected", func(*elevate.ElevatedUpdateRequest) {}, func(ed *elevatedDeps) { ed.executablePath = nil }, false, 0},
		{"executablePath error rejected", func(*elevate.ElevatedUpdateRequest) {}, func(ed *elevatedDeps) {
			ed.executablePath = func() (string, error) { return "", errors.New("boom") }
		}, false, 0},
		{"arbitrary secondary rejected", func(r *elevate.ElevatedUpdateRequest) { r.SecondaryTargetExe = evilSecondary }, nil, false, 0},
		{"invalid sha256 length rejected", func(r *elevate.ElevatedUpdateRequest) { r.ExpectedSHA256 = "abcd" }, nil, false, 0},
		{"invalid sha256 char rejected", func(r *elevate.ElevatedUpdateRequest) { r.ExpectedSHA256 = strings.Repeat("zz", 32) }, nil, false, 0},
		{"non-exe target rejected", func(r *elevate.ElevatedUpdateRequest) { r.TargetExe = nonExe }, nil, false, 0},
		{"UNC target rejected", func(r *elevate.ElevatedUpdateRequest) { r.TargetExe = `\\server\share\a.exe` }, nil, false, 0},
		{"staged outside allowed root rejected", func(r *elevate.ElevatedUpdateRequest) { r.StagedExe = outsideStaged }, nil, false, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jobDir := t.TempDir()
			reqPath := filepath.Join(jobDir, "update-request.json")
			resPath := filepath.Join(jobDir, "update-result.json")
			req := elevate.ElevatedUpdateRequest{
				TargetExe:      targetExe,
				StagedExe:      stagedExe,
				ExpectedSHA256: validSHA,
				ResultPath:     resPath,
			}
			tc.mutate(&req)
			if err := elevate.WriteJSONAtomic(reqPath, req); err != nil {
				t.Fatal(err)
			}
			var applied []string
			var errBuf bytes.Buffer
			ed := elevatedDeps{
				readJSON:            elevate.ReadJSONBounded,
				writeJSON:           elevate.WriteJSONAtomic,
				executablePath:      func() (string, error) { return targetExe, nil },
				allowedSecondaryExe: secondaryExe,
				stagedRoots:         []string{stagedDir},
				applyBinary: func(tgt, stg, sha string) error {
					applied = append(applied, tgt)
					if stg != req.StagedExe || sha != validSHA {
						t.Fatalf("unexpected apply args: stg=%q sha=%q", stg, sha)
					}
					return nil
				},
				stderr: &errBuf,
			}
			if tc.editEd != nil {
				tc.editEd(&ed)
			}
			code := handleElevatedUpdateWith(context.Background(), reqPath, ed)
			wantCode := 1
			if tc.wantOK {
				wantCode = 0
			}
			if code != wantCode || len(applied) != tc.calls {
				t.Fatalf("code=%d want=%d applied=%v wantCalls=%d stderr=%q", code, wantCode, applied, tc.calls, errBuf.String())
			}
			var res elevate.ElevatedResult
			if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
				t.Fatal(err)
			}
			if res.OK != tc.wantOK || (tc.wantOK && !res.Changed) {
				t.Fatalf("unexpected result: %+v", res)
			}
		})
	}
}

func TestElevatedUpdateRejectsBadJSONAndApplyError(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{bad"), 0o600)
	var stderr bytes.Buffer
	ed := elevatedDeps{readJSON: elevate.ReadJSONBounded, writeJSON: elevate.WriteJSONAtomic, stderr: &stderr}
	if code := handleElevatedUpdateWith(context.Background(), bad, ed); code != 1 {
		t.Fatalf("expected 1 for bad json, got %d", code)
	}

	targetExe := filepath.Join(dir, "app.exe")
	stagedExe := filepath.Join(dir, "staged.exe")
	_ = os.WriteFile(targetExe, []byte("MZ"), 0o600)
	_ = os.WriteFile(stagedExe, []byte("MZ"), 0o600)
	jobDir := t.TempDir()
	reqPath := filepath.Join(jobDir, "update-request.json")
	resPath := filepath.Join(jobDir, "update-result.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, StagedExe: stagedExe, ExpectedSHA256: strings.Repeat("01", 32), ResultPath: resPath,
	})
	ed.executablePath = func() (string, error) { return targetExe, nil }
	ed.stagedRoots = []string{dir}
	ed.applyBinary = func(string, string, string) error { return errors.New("swap boom") }
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected 1 for apply error, got %d", code)
	}
	var res elevate.ElevatedResult
	if err := elevate.ReadJSONBounded(resPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Message, "swap boom") {
		t.Fatalf("unexpected error result: %+v", res)
	}
	// Bad result path rejected before calling applyBinary
	outsideRes := filepath.Join(dir, "update-result.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, StagedExe: stagedExe, ExpectedSHA256: strings.Repeat("01", 32), ResultPath: outsideRes,
	})
	ed.applyBinary = func(string, string, string) error { t.Fatal("must not call applyBinary"); return nil }
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected 1 for outside result path, got %d", code)
	}
}

func TestElevatedUpdateCustomDataDirStagedLocation(t *testing.T) {
	customDataDir := t.TempDir()
	stageDir, err := os.MkdirTemp(customDataDir, "spotify-ipfinder-update-*")
	if err != nil {
		t.Fatal(err)
	}
	jobDir, err := os.MkdirTemp(stageDir, "update-*")
	if err != nil {
		t.Fatal(err)
	}
	targetDir := t.TempDir()
	targetExe := filepath.Join(targetDir, "Spotify-ipfinder.exe")
	stagedExe := filepath.Join(stageDir, ".spotify-ipfinder-update-1.exe.tmp")
	for _, f := range []string{targetExe, stagedExe} {
		if err := os.WriteFile(f, []byte("MZ"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reqPath := filepath.Join(jobDir, "update-request.json")
	resPath := filepath.Join(jobDir, "update-result.json")
	if err := elevate.WriteJSONAtomic(reqPath, elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, StagedExe: stagedExe, ExpectedSHA256: strings.Repeat("cd", 32), ResultPath: resPath,
	}); err != nil {
		t.Fatal(err)
	}
	var applied bool
	expectedStaged := stagedExe
	var stderr bytes.Buffer
	ed := elevatedDeps{
		readJSON:       elevate.ReadJSONBounded,
		writeJSON:      elevate.WriteJSONAtomic,
		executablePath: func() (string, error) { return targetExe, nil },
		stagedRoots:    []string{filepath.Join(t.TempDir(), "unrelated")},
		applyBinary: func(tgt, stg, _ string) error {
			applied = tgt == targetExe && stg == expectedStaged
			return nil
		},
		stderr: &stderr,
	}
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 0 || !applied {
		t.Fatalf("expected custom dataDir stage dir accepted: code=%d applied=%v stderr=%q", code, applied, stderr.String())
	}
	inJobStaged := filepath.Join(jobDir, ".spotify-ipfinder-update-2.exe.tmp")
	if err := os.WriteFile(inJobStaged, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := elevate.WriteJSONAtomic(reqPath, elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, StagedExe: inJobStaged, ExpectedSHA256: strings.Repeat("cd", 32), ResultPath: resPath,
	}); err != nil {
		t.Fatal(err)
	}
	applied = false
	expectedStaged = inJobStaged
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 0 || !applied {
		t.Fatalf("expected jobDir staged exe accepted: code=%d applied=%v stderr=%q", code, applied, stderr.String())
	}
	outsideStage := filepath.Join(t.TempDir(), "evil.exe")
	if err := os.WriteFile(outsideStage, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := elevate.WriteJSONAtomic(reqPath, elevate.ElevatedUpdateRequest{
		TargetExe: targetExe, StagedExe: outsideStage, ExpectedSHA256: strings.Repeat("cd", 32), ResultPath: resPath,
	}); err != nil {
		t.Fatal(err)
	}
	if code := handleElevatedUpdateWith(context.Background(), reqPath, ed); code != 1 {
		t.Fatalf("expected outside staged exe rejected, got %d", code)
	}
}
