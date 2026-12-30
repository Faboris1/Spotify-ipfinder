package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/domains"
	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/probe"
	"github.com/Faboris1/zapret-spotify-ipfinder-go/internal/storage"
)

func newTestDeps(t *testing.T) (deps, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	baseDir := t.TempDir()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	d := deps{
		baseDir:       baseDir,
		hostsPath:     filepath.Join(baseDir, "hosts"),
		isAdmin:       func() bool { return true },
		relaunchAdmin: func() error { return nil },
		loadIPs:       func(string) ([]string, error) { return []string{"1.1.1.1"}, nil },
		fetchOnlineIPs: func(context.Context, []string, *http.Client, int) ([]string, []string) {
			return []string{"8.8.8.8", "1.1.1.1"}, nil
		},
		checkStage1: func(_ context.Context, ips []string) ([]string, error) { return ips, nil },
		fullCheck: func(_ context.Context, alive []string, checks []domains.DomainCheck) ([]probe.IPResult, error) {
			return []probe.IPResult{
				{
					IP:            "1.1.1.1",
					PassedDomains: []string{"open.spotify.com", "api.spotify.com"},
					PassedCount:   15,
					TotalDomains:  len(checks),
					Latency:       42 * time.Millisecond,
				},
				{
					IP:            "8.8.8.8",
					PassedDomains: []string{"open.spotify.com"},
					PassedCount:   10,
					TotalDomains:  len(checks),
					LatencyFailed: true,
				},
			}, nil
		},
		saveIPs:       func(string, []string, []string, bool) error { return nil },
		writeResults:  func(string, time.Time, []storage.ResultEntry, int, int) error { return nil },
		updateHosts:   func(string, string, string, []string, []string) error { return nil },
		removeManaged: func(string, string, []string) error { return nil },
		restoreHosts:  func(string, string) error { return nil },
		flushDNS:      func(context.Context) error { return nil },
		fileExists:    func(string) bool { return false },
		now: func() time.Time {
			now = now.Add(25 * time.Millisecond)
			return now
		},
		stdin:      strings.NewReader(""),
		stdout:     &stdout,
		stderr:     &stderr,
		sourceURLs: []string{"https://example.com/hosts"},
	}
	return d, &stdout, &stderr
}

func TestParseFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    config
		wantErr bool
	}{
		{
			name: "defaults",
			args: nil,
			want: config{
				Concurrency: 32,
				Timeout:     4 * time.Second,
				MinPass:     9,
			},
		},
		{
			name: "all flags",
			args: []string{"--check", "--auto", "--extra-cdn", "--prune", "--restore", "--version", "--concurrency", "16", "--timeout", "2s", "--min-pass", "12"},
			want: config{
				Check:       true,
				Auto:        true,
				ExtraCDN:    true,
				Prune:       true,
				Restore:     true,
				Version:     true,
				Concurrency: 16,
				Timeout:     2 * time.Second,
				MinPass:     12,
			},
		},
		{
			name:    "invalid concurrency",
			args:    []string{"--concurrency", "0"},
			wantErr: true,
		},
		{
			name:    "invalid timeout",
			args:    []string{"--timeout", "0s"},
			wantErr: true,
		},
		{
			name:    "negative timeout",
			args:    []string{"--timeout", "-1s"},
			wantErr: true,
		},
		{
			name:    "invalid min-pass",
			args:    []string{"--min-pass", "0"},
			wantErr: true,
		},
		{
			name:    "unknown flag",
			args:    []string{"--does-not-exist"},
			wantErr: true,
		},
		{
			name:    "unexpected positional arg",
			args:    []string{"check"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			got, err := parseFlags(tt.args, &stderr)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error for args %v, got nil", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestMergeCandidates(t *testing.T) {
	tests := []struct {
		name   string
		local  []string
		online []string
		want   []string
	}{
		{
			name:   "dedup preserving order",
			local:  []string{"1.1.1.1", " 2.2.2.2 ", "", "1.1.1.1"},
			online: []string{"2.2.2.2", "3.3.3.3", "  "},
			want:   []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"},
		},
		{
			name:   "empty inputs",
			local:  nil,
			online: nil,
			want:   []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeCandidates(tt.local, tt.online)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestToResultEntriesAndFilterWorking(t *testing.T) {
	results := []probe.IPResult{
		{IP: "1.1.1.1", PassedCount: 12, TotalDomains: 18, Latency: 50 * time.Millisecond},
		{IP: "2.2.2.2", PassedCount: 9, TotalDomains: 18, LatencyFailed: true},
		{IP: "3.3.3.3", PassedCount: 8, TotalDomains: 18, Latency: 10 * time.Millisecond},
	}

	entries := toResultEntries(results, 9)
	if len(entries) != 3 {
		t.Fatalf("len(entries) = %d, want 3", len(entries))
	}
	if !entries[0].Working || !entries[1].Working || entries[2].Working {
		t.Fatalf("unexpected working flags: %+v", entries)
	}
	if !entries[1].LatencyFailed {
		t.Fatalf("expected LatencyFailed=true on entry 1")
	}

	working := filterWorking(results, 9)
	if len(working) != 2 {
		t.Fatalf("len(working) = %d, want 2", len(working))
	}
}

func TestSelectIP(t *testing.T) {
	working := []probe.IPResult{
		{IP: "1.1.1.1", PassedCount: 15, TotalDomains: 18, Latency: 20 * time.Millisecond},
		{IP: "8.8.8.8", PassedCount: 12, TotalDomains: 18, LatencyFailed: true},
	}

	tests := []struct {
		name    string
		input   string
		wantIP  string
		wantErr bool
	}{
		{"default enter", "\n", "1.1.1.1", false},
		{"whitespace enter", "   \r\n", "1.1.1.1", false},
		{"eof empty fallback", "", "1.1.1.1", false},
		{"valid second", "2\n", "8.8.8.8", false},
		{"invalid then valid", "abc\n99\n2\n", "8.8.8.8", false},
		{"invalid eof", "abc", "", true},
		{"too many invalid", "x\ny\nz\n0\n-1\n", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			got, err := selectIP(strings.NewReader(tt.input), &out, working)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (result %+v)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.IP != tt.wantIP {
				t.Fatalf("got IP %q, want %q", got.IP, tt.wantIP)
			}
			if got.PassedCount == 0 {
				t.Fatalf("expected populated PassedCount, got %+v", got)
			}
		})
	}

	t.Run("empty working slice", func(t *testing.T) {
		var out bytes.Buffer
		if _, err := selectIP(strings.NewReader("\n"), &out, nil); err == nil {
			t.Fatal("expected error for empty working list")
		}
	})
}

func TestRunVersionAndHelp(t *testing.T) {
	d, stdout, stderr := newTestDeps(t)
	elevated := false
	d.isAdmin = func() bool { elevated = true; return false }

	if code := run(context.Background(), []string{"--version"}, d); code != 0 {
		t.Fatalf("version exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), appName) || !strings.Contains(stdout.String(), appVersion) {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}
	if elevated {
		t.Fatal("--version must not check/trigger elevation")
	}

	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"--help"}, d); code != 0 {
		t.Fatalf("help exit code = %d, want 0", code)
	}

	if code := run(context.Background(), []string{"--min-pass", "0"}, d); code != 2 {
		t.Fatalf("invalid flag exit code = %d, want 2", code)
	}
}

func TestRunElevation(t *testing.T) {
	t.Run("relaunches when not admin", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		relaunched := false
		d.isAdmin = func() bool { return false }
		d.relaunchAdmin = func() error { relaunched = true; return nil }
		d.updateHosts = func(string, string, string, []string, []string) error {
			t.Fatal("must not update hosts before elevation")
			return nil
		}

		if code := run(context.Background(), []string{"--auto"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !relaunched {
			t.Fatal("expected relaunchAdmin to be called")
		}
		if !strings.Contains(stdout.String(), "администратора") {
			t.Fatalf("expected elevation message, got %q", stdout.String())
		}
	})

	t.Run("returns error if relaunch fails", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.isAdmin = func() bool { return false }
		d.relaunchAdmin = func() error { return errors.New("cancelled") }

		if code := run(context.Background(), []string{"--auto"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "cancelled") {
			t.Fatalf("expected error in stderr, got %q", stderr.String())
		}
	})
}

func TestRunCheckMode(t *testing.T) {
	d, stdout, _ := newTestDeps(t)
	d.isAdmin = func() bool {
		t.Fatal("--check must not call isAdmin")
		return false
	}
	d.saveIPs = func(string, []string, []string, bool) error {
		t.Fatal("--check must not save ips.txt")
		return nil
	}
	d.updateHosts = func(string, string, string, []string, []string) error {
		t.Fatal("--check must not update hosts")
		return nil
	}
	resultsSaved := false
	d.writeResults = func(_ string, _ time.Time, entries []storage.ResultEntry, totalDomains, minPass int) error {
		resultsSaved = true
		if len(entries) != 2 || totalDomains != 18 || minPass != 9 {
			t.Fatalf("unexpected writeResults args: entries=%d total=%d min=%d", len(entries), totalDomains, minPass)
		}
		return nil
	}

	if code := run(context.Background(), []string{"--check"}, d); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !resultsSaved {
		t.Fatal("expected results.txt to be written")
	}
	out := stdout.String()
	if !strings.Contains(out, "1.1.1.1") || !strings.Contains(out, "ошибка") || !strings.Contains(out, "не изменены") {
		t.Fatalf("unexpected check output:\n%s", out)
	}
}

func TestRunAutoAndInteractive(t *testing.T) {
	t.Run("auto selects best IP and prunes", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		var savedPrune bool
		var updatedIP string
		var flushed bool
		d.saveIPs = func(_ string, existing, working []string, pruneDead bool) error {
			savedPrune = pruneDead
			if !slices.Equal(existing, []string{"1.1.1.1"}) || !slices.Equal(working, []string{"1.1.1.1", "8.8.8.8"}) {
				t.Fatalf("unexpected saveIPs args: existing=%v working=%v", existing, working)
			}
			return nil
		}
		d.updateHosts = func(_, _, ip string, passed, managed []string) error {
			updatedIP = ip
			if len(passed) == 0 || len(managed) != 22 {
				t.Fatalf("unexpected updateHosts args: passed=%v len(managed)=%d", passed, len(managed))
			}
			return nil
		}
		d.flushDNS = func(context.Context) error { flushed = true; return nil }

		if code := run(context.Background(), []string{"--auto", "--prune", "--extra-cdn"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !savedPrune || updatedIP != "1.1.1.1" || !flushed {
			t.Fatalf("savedPrune=%v updatedIP=%q flushed=%v", savedPrune, updatedIP, flushed)
		}
		if !strings.Contains(stdout.String(), "Автовыбор") {
			t.Fatalf("expected auto notice, got:\n%s", stdout.String())
		}
	})

	t.Run("interactive selects second IP", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.stdin = strings.NewReader("2\n")
		var updatedIP string
		d.updateHosts = func(_, _, ip string, _, _ []string) error {
			updatedIP = ip
			return nil
		}

		if code := run(context.Background(), nil, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if updatedIP != "8.8.8.8" {
			t.Fatalf("updatedIP = %q, want 8.8.8.8", updatedIP)
		}
	})
}

func TestRunErrorPaths(t *testing.T) {
	t.Run("no candidates", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.loadIPs = func(string) ([]string, error) { return nil, nil }
		d.fetchOnlineIPs = func(context.Context, []string, *http.Client, int) ([]string, []string) {
			return nil, []string{"timeout"}
		}
		if code := run(context.Background(), []string{"--check"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "timeout") || !strings.Contains(stderr.String(), "кандидата") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("stage1 error", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.checkStage1 = func(context.Context, []string) ([]string, error) { return nil, errors.New("canceled") }
		if code := run(context.Background(), []string{"--check"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	})

	t.Run("stage1 no alive", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.checkStage1 = func(context.Context, []string) ([]string, error) { return nil, nil }
		if code := run(context.Background(), []string{"--check"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "open.spotify.com") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("stage2 error", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.fullCheck = func(context.Context, []string, []domains.DomainCheck) ([]probe.IPResult, error) {
			return nil, errors.New("boom")
		}
		if code := run(context.Background(), []string{"--check"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	})

	t.Run("no working IPs does not save ips.txt", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.saveIPs = func(string, []string, []string, bool) error {
			t.Fatal("must not call saveIPs when zero working IPs")
			return nil
		}
		if code := run(context.Background(), []string{"--min-pass", "18"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "не очищен") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("updateHosts failure", func(t *testing.T) {
		d, _, stderr := newTestDeps(t)
		d.updateHosts = func(string, string, string, []string, []string) error { return errors.New("locked") }
		if code := run(context.Background(), []string{"--auto"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "locked") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})
}

func TestRunRestore(t *testing.T) {
	t.Run("restores from orig backup when present", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.fileExists = func(path string) bool { return strings.HasSuffix(path, origBackupName) }
		restored := false
		d.restoreHosts = func(hostsPath, backupPath string) error {
			restored = true
			if !strings.HasSuffix(backupPath, origBackupName) {
				t.Fatalf("unexpected backupPath: %s", backupPath)
			}
			return nil
		}
		d.removeManaged = func(string, string, []string) error {
			t.Fatal("must not call removeManaged when orig backup exists")
			return nil
		}

		if code := run(context.Background(), []string{"--restore"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !restored || !strings.Contains(stdout.String(), "восстановлен") {
			t.Fatalf("restored=%v stdout=%q", restored, stdout.String())
		}
	})

	t.Run("removes managed block when orig backup absent", func(t *testing.T) {
		d, stdout, _ := newTestDeps(t)
		d.fileExists = func(string) bool { return false }
		removed := false
		d.removeManaged = func(_, _ string, managed []string) error {
			removed = true
			if len(managed) != 22 {
				t.Fatalf("expected all 22 managed hosts (incl extra-cdn), got %d", len(managed))
			}
			return nil
		}

		if code := run(context.Background(), []string{"--restore"}, d); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !removed || !strings.Contains(stdout.String(), "не найдена") {
			t.Fatalf("removed=%v stdout=%q", removed, stdout.String())
		}
	})

	t.Run("restore error returns 1", func(t *testing.T) {
		d, _, _ := newTestDeps(t)
		d.fileExists = func(string) bool { return true }
		d.restoreHosts = func(string, string) error { return errors.New("read failed") }
		if code := run(context.Background(), []string{"--restore"}, d); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	})
}

func TestResolveBaseDir(t *testing.T) {
	dir := resolveBaseDir()
	if dir == "" {
		t.Fatal("resolveBaseDir returned empty string")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("resolveBaseDir %q does not exist: %v", dir, err)
	}
}
