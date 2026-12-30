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
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/elevate"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
)

func TestElevatedApplyValidationAndSuccess(t *testing.T) {
	dir := t.TempDir()
	hostsFile := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeReq := func(name string, v any) string {
		p := filepath.Join(dir, name)
		if err := elevate.WriteJSONAtomic(p, v); err != nil {
			t.Fatal(err)
		}
		return p
	}
	baseReq := func() elevate.ElevatedApplyRequest {
		return elevate.ElevatedApplyRequest{
			HostsPath:    hostsFile,
			BackupDir:    dir,
			IP:           "1.1.1.1",
			Domains:      []string{"open.spotify.com"},
			ManagedHosts: []string{"open.spotify.com"},
			KeepBackups:  5,
			FlushDNS:     true,
			ResultPath:   filepath.Join(dir, "res.json"),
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
		{"empty domains rejected", func(r *elevate.ElevatedApplyRequest) { r.Domains = nil }, false, "пустым"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseReq()
			req.ResultPath = filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".json")
			tc.mutate(&req)
			reqPath := writeReq(strings.ReplaceAll(tc.name, " ", "_")+"_req.json", req)
			var stderr bytes.Buffer
			flushed := false
			ed := elevatedDeps{
				readJSON:  elevate.ReadJSONBounded,
				writeJSON: elevate.WriteJSONAtomic,
				updateHostsOpts: func(hp, bd, ip string, passed, managed []string, keep int, force bool) (bool, error) {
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
			if tc.wantOK && !flushed {
				t.Fatal("expected DNS flush on changed apply")
			}
			var res elevate.ElevatedResult
			if err := elevate.ReadJSONBounded(req.ResultPath, elevate.DefaultMaxJSONBytes, &res); err != nil {
				t.Fatalf("read result: %v", err)
			}
			if res.OK != tc.wantOK || !strings.Contains(res.Message, tc.substr) {
				t.Fatalf("res=%+v wantOK=%v substr=%q", res, tc.wantOK, tc.substr)
			}
		})
	}
}

func TestElevatedApplyBadJSONAndUnchanged(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	ed := elevatedDeps{readJSON: elevate.ReadJSONBounded, writeJSON: elevate.WriteJSONAtomic, stderr: &stderr}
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
	reqPath := filepath.Join(dir, "unchanged.json")
	resPath := filepath.Join(dir, "unchanged_res.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedApplyRequest{
		HostsPath: hostsFile, BackupDir: dir, IP: "1.1.1.1",
		Domains: []string{"open.spotify.com"}, ManagedHosts: []string{"open.spotify.com"},
		KeepBackups: 999, FlushDNS: true, ResultPath: resPath,
	})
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
	hostsFile := filepath.Join(dir, "hosts")
	_ = os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600)
	reqPath := filepath.Join(dir, "act.json")
	resPath := filepath.Join(dir, "act_res.json")
	_ = elevate.WriteJSONAtomic(reqPath, elevate.ElevatedActionRequest{
		HostsPath: hostsFile, BackupDir: dir, ManagedHosts: []string{"open.spotify.com"}, FlushDNS: true, ResultPath: resPath,
	})
	var stderr bytes.Buffer
	var ops []string
	ed := elevatedDeps{
		readJSON:       elevate.ReadJSONBounded,
		writeJSON:      elevate.WriteJSONAtomic,
		removeManaged:  func(string, string, []string) error { ops = append(ops, "remove"); return nil },
		restoreHosts:   func(string, string) error { ops = append(ops, "restore"); return nil },
		flushDNS:       func(context.Context) error { ops = append(ops, "flush"); return nil },
		installTask:    func(context.Context, string) error { ops = append(ops, "install"); return nil },
		uninstallTask:  func(context.Context) error { ops = append(ops, "uninstall"); return nil },
		executablePath: func() (string, error) { return `C:\app\Spotify-ipfinder.exe`, nil },
		stderr:         &stderr,
	}

	if code := handleElevatedRemoveWith(context.Background(), reqPath, ed); code != 0 {
		t.Fatalf("remove code=%d stderr=%q", code, stderr.String())
	}
	if code := handleElevatedRestoreWith(context.Background(), reqPath, ed); code != 0 {
		t.Fatalf("restore fallback code=%d stderr=%q", code, stderr.String())
	}
	_ = os.WriteFile(filepath.Join(dir, hosts.OrigBackupName), []byte("orig"), 0o600)
	if code := handleElevatedRestoreWith(context.Background(), reqPath, ed); code != 0 {
		t.Fatalf("restore backup code=%d stderr=%q", code, stderr.String())
	}
	if code := handleElevatedAutostartWith(context.Background(), "install", resPath, ed); code != 0 {
		t.Fatalf("autostart install code=%d stderr=%q", code, stderr.String())
	}
	if code := handleElevatedAutostartWith(context.Background(), "uninstall", resPath, ed); code != 0 {
		t.Fatalf("autostart uninstall code=%d stderr=%q", code, stderr.String())
	}
	if code := handleElevatedAutostartWith(context.Background(), "bogus", resPath, ed); code != 1 {
		t.Fatalf("autostart bogus code=%d, want 1", code)
	}
	want := []string{"remove", "flush", "remove", "flush", "restore", "flush", "install", "uninstall"}
	if !slices.Equal(ops, want) {
		t.Fatalf("ops=%v want=%v", ops, want)
	}

	// Reject evil domain in remove and non-hosts path in restore
	badRemove := filepath.Join(dir, "bad_rm.json")
	_ = elevate.WriteJSONAtomic(badRemove, elevate.ElevatedActionRequest{
		HostsPath: hostsFile, BackupDir: dir, ManagedHosts: []string{"evil.com"}, ResultPath: resPath,
	})
	if code := handleElevatedRemoveWith(context.Background(), badRemove, ed); code != 1 {
		t.Fatalf("evil remove code=%d, want 1", code)
	}
	badRestore := filepath.Join(dir, "bad_rst.json")
	_ = elevate.WriteJSONAtomic(badRestore, elevate.ElevatedActionRequest{
		HostsPath: filepath.Join(dir, "other.txt"), BackupDir: dir, ResultPath: resPath,
	})
	if code := handleElevatedRestoreWith(context.Background(), badRestore, ed); code != 1 {
		t.Fatalf("bad restore hosts path code=%d, want 1", code)
	}
	ed.installTask = func(context.Context, string) error { return errors.New("schtasks fail") }
	if code := handleElevatedAutostartWith(context.Background(), "install", resPath, ed); code != 1 {
		t.Fatalf("install err code=%d, want 1", code)
	}
	_ = time.Second
}
