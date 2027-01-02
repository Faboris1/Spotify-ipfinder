package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	appcfg "github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
)

func TestAuditFixesCLIAndTray(t *testing.T) {
	// --timeout cap matches config.Normalize (30s).
	if err := validateConfig(config{Concurrency: 4, Timeout: 31 * time.Second, MinPass: 1}); err == nil {
		t.Fatal("expected --timeout > 30s to fail validation")
	}
	// --pick validates --min-pass upper bound.
	if err := validateConfig(config{Concurrency: 4, Timeout: time.Second, Pick: "1.1.1.1", MinPass: 99}); err == nil {
		t.Fatal("expected --pick with --min-pass 99 to fail validation")
	}
	// Case-insensitive default HostsPath comparison in forwardDataDirArgs on Windows.
	defaultHostsArg := hosts.DefaultHostsPath
	if runtime.GOOS == "windows" {
		defaultHostsArg = strings.ToUpper(hosts.DefaultHostsPath)
	}
	fwd := forwardDataDirArgs(config{HostsPath: defaultHostsArg}, nil)
	if slices.Contains(fwd, "--hosts-path") {
		t.Fatalf("expected default hosts path omitted, got %v", fwd)
	}
	// buildWatchdogDeps honors d.saveConfig.
	d, _, _ := newTestDeps(t)
	var saved bool
	d.saveConfig = func(string, appcfg.Config) error { saved = true; return nil }
	wd := buildWatchdogDeps(config{Concurrency: 4, Timeout: time.Second, MinPass: 9}, appcfg.Default(), d, nil, nil, nil)
	if err := wd.SaveConfig("unused", appcfg.Default()); err != nil || !saved {
		t.Fatalf("expected d.saveConfig invoked, saved=%v err=%v", saved, err)
	}
	// buildStatusInfo detects backup in protectedBackupDir.
	protDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(protDir, hosts.OrigBackupName), []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.protectedBackupDir = protDir
	d.allowCustomHostsPath = false
	d.fileExists = nil
	d.readStatus = func(string, string) (hosts.Status, error) { return hosts.Status{}, nil }
	info, _, _ := buildStatusInfo(d)
	if !info.HasOrigBackup {
		t.Fatal("expected buildStatusInfo to detect backup in protectedBackupDir")
	}
	// durationToPingMs rounds sub-ms latency to 1ms.
	if got := durationToPingMs(200 * time.Microsecond); got != 1 {
		t.Fatalf("durationToPingMs(200us) = %d; want 1", got)
	}
	// LightCheck resets quickState when adapter is already closing.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := newWatchdogService(config{DryRun: true, Concurrency: 4, Timeout: time.Second, MinPass: 9}, appcfg.Default().Normalize(), d, nil, nil, nil)
	a := &trayAdapter{ctx: ctx, cancel: cancel, svc: svc, d: d, closing: true}
	a.LightCheck()
	if st, _, _ := a.quickStatus(); st != "" {
		t.Fatalf("expected quickState reset when closing, got %q", st)
	}
}
